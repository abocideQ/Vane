package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"

	"vane/core/platform"
	"vane/core/script"
)

// DNSAnswer is the result of the Step 0 anti-pollution DNS check.
type DNSAnswer struct {
	IPs      []net.IP
	Poisoned bool
	Reason   string
	From     string // domestic | doh | literal | ""
}

// Resolver resolves a target host for Smart Router probes.
type Resolver interface {
	Resolve(ctx context.Context, host string) DNSAnswer
}

// SmartResolver queries a fast domestic DNS (UDP) in parallel with a trusted
// DoH endpoint reached through the proxy channel.
type SmartResolver struct {
	DomesticServers []string
	DoHURLs         []string
	DoHClient       *http.Client
	DirectDial      platform.DialFunc
	DomesticTimeout time.Duration
	DoHTimeout      time.Duration
}

// NewDoHClient builds an HTTP client whose TCP connections are tunnelled
// through the local Vane-Proxy relay listener (trusted DoH via proxy channel).
func NewDoHClient(relayAddr string) *http.Client {
	tr := &http.Transport{
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 5 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			port, err := strconv.Atoi(portStr)
			if err != nil {
				return nil, err
			}
			return DialViaRelay(ctx, relayAddr, host, port, 10*time.Second)
		},
	}
	return &http.Client{Transport: tr, Timeout: 8 * time.Second}
}

// NewSmartResolver creates the production resolver.
func NewSmartResolver(direct platform.DialFunc, dohClient *http.Client) *SmartResolver {
	if direct == nil {
		d := &net.Dialer{Timeout: 3 * time.Second}
		direct = d.DialContext
	}
	return &SmartResolver{
		DomesticServers: []string{"223.5.5.5:53", "119.29.29.29:53"},
		DoHURLs:         []string{"https://cloudflare-dns.com/dns-query", "https://dns.google/resolve"},
		DoHClient:       dohClient,
		DirectDial:      direct,
		DomesticTimeout: 900 * time.Millisecond,
		DoHTimeout:      2500 * time.Millisecond,
	}
}

// classifyIPs separates public answers from poisoned/private ones. It reports
// poisoned=true when DNS returned answers and every single one is private,
// reserved, loopback, unspecified or otherwise a known blackhole.
func classifyIPs(ips []net.IP) (public []net.IP, poisoned bool) {
	if len(ips) == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	bad := 0
	total := 0
	for _, ip := range ips {
		if ip == nil {
			continue
		}
		key := ip.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		total++
		if script.IsPrivateIP(ip) {
			bad++
			continue
		}
		public = append(public, ip)
	}
	if total > 0 && bad == total {
		return nil, true
	}
	return public, false
}

func (r *SmartResolver) domesticTimeout() time.Duration {
	if r.DomesticTimeout > 0 {
		return r.DomesticTimeout
	}
	return 900 * time.Millisecond
}

func (r *SmartResolver) dohTimeout() time.Duration {
	if r.DoHTimeout > 0 {
		return r.DoHTimeout
	}
	return 2500 * time.Millisecond
}

// Resolve implements the DNS fast-judgment step.
func (r *SmartResolver) Resolve(ctx context.Context, host string) DNSAnswer {
	h := strings.TrimSpace(strings.Trim(host, "[]"))
	if h == "" {
		return DNSAnswer{Reason: "empty host"}
	}
	if ip := net.ParseIP(h); ip != nil {
		return DNSAnswer{IPs: []net.IP{ip}, From: "literal"}
	}

	dohCtx, cancelDoH := context.WithTimeout(ctx, r.dohTimeout())
	defer cancelDoH()
	dohCh := make(chan []net.IP, 1)
	if r.DoHClient != nil && len(r.DoHURLs) > 0 {
		go func() {
			ips, err := r.queryDoH(dohCtx, h)
			if err != nil {
				dohCh <- nil
				return
			}
			dohCh <- ips
		}()
	} else {
		dohCh <- nil
	}

	domCtx, cancelDom := context.WithTimeout(ctx, r.domesticTimeout())
	ips, derr := r.queryDomestic(domCtx, h)
	cancelDom()
	public, poisoned := classifyIPs(ips)
	if poisoned {
		return DNSAnswer{
			IPs:      ips,
			Poisoned: true,
			Reason:   "domestic DNS returned private/reserved address",
			From:     "domestic",
		}
	}
	if len(public) > 0 {
		return DNSAnswer{IPs: public, From: "domestic"}
	}

	// Domestic DNS failed or returned nothing usable: fall back to trusted DoH.
	select {
	case dips := <-dohCh:
		dpublic, dpoison := classifyIPs(dips)
		if len(dpublic) > 0 {
			return DNSAnswer{IPs: dpublic, From: "doh"}
		}
		if dpoison {
			return DNSAnswer{IPs: dips, Poisoned: true, Reason: "DoH returned private/reserved address", From: "doh"}
		}
	case <-dohCtx.Done():
	}
	reason := "domestic DNS returned no answer"
	if derr != nil {
		reason = "domestic DNS failed: " + derr.Error()
	}
	return DNSAnswer{Reason: reason}
}

func (r *SmartResolver) queryDomestic(ctx context.Context, host string) ([]net.IP, error) {
	var lastErr error
	for _, server := range r.DomesticServers {
		ips, err := r.exchangeUDP(ctx, server, host, dns.TypeA)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		if len(ips) == 0 {
			// Try AAAA if no IPv4 answer; not fatal if it fails.
			if ips6, err6 := r.exchangeUDP(ctx, server, host, dns.TypeAAAA); err6 == nil && len(ips6) > 0 {
				return ips6, nil
			}
			return nil, nil
		}
		return ips, nil
	}
	if lastErr == nil {
		lastErr = errors.New("all domestic DNS servers failed")
	}
	return nil, lastErr
}

func (r *SmartResolver) exchangeUDP(ctx context.Context, server, host string, qtype uint16) ([]net.IP, error) {
	msg := new(dns.Msg)
	msg.SetQuestion(dns.Fqdn(host), qtype)
	msg.RecursionDesired = true
	dial := r.DirectDial
	if dial == nil {
		d := &net.Dialer{Timeout: 500 * time.Millisecond}
		dial = d.DialContext
	}
	deadline := time.Now().Add(600 * time.Millisecond)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	conn, err := dial(ctx, "udp", server)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)
	dc := &dns.Conn{Conn: conn}
	if err := dc.WriteMsg(msg); err != nil {
		return nil, err
	}
	resp, err := dc.ReadMsg()
	if err != nil {
		return nil, err
	}
	if resp.Rcode != dns.RcodeSuccess {
		return nil, fmt.Errorf("dns rcode %s", dns.RcodeToString[resp.Rcode])
	}
	var out []net.IP
	for _, rr := range resp.Answer {
		switch a := rr.(type) {
		case *dns.A:
			if a.A != nil {
				out = append(out, append(net.IP(nil), a.A...))
			}
		case *dns.AAAA:
			if a.AAAA != nil {
				out = append(out, append(net.IP(nil), a.AAAA...))
			}
		}
	}
	return out, nil
}

func (r *SmartResolver) queryDoH(ctx context.Context, host string) ([]net.IP, error) {
	var lastErr error
	for _, base := range r.DoHURLs {
		u, err := url.Parse(base)
		if err != nil {
			lastErr = err
			continue
		}
		q := u.Query()
		q.Set("name", host)
		q.Set("type", "A")
		u.RawQuery = q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Accept", "application/dns-json")
		resp, err := r.DoHClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		var payload struct {
			Answer []struct {
				Type uint16 `json:"type"`
				Data string `json:"data"`
			} `json:"Answer"`
		}
		err = json.NewDecoder(resp.Body).Decode(&payload)
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		var ips []net.IP
		for _, ans := range payload.Answer {
			if ans.Type != 1 && ans.Type != 28 {
				continue
			}
			if ip := net.ParseIP(strings.TrimSpace(ans.Data)); ip != nil {
				ips = append(ips, ip)
			}
		}
		if len(ips) > 0 {
			return ips, nil
		}
		lastErr = errors.New("DoH returned no A/AAAA answers")
	}
	if lastErr == nil {
		lastErr = errors.New("no DoH URLs configured")
	}
	return nil, lastErr
}

// MemResolver is a deterministic in-memory resolver for tests.
type MemResolver struct {
	mu    sync.Mutex
	Table map[string]DNSAnswer
}

// Resolve implements Resolver.
func (m *MemResolver) Resolve(ctx context.Context, host string) DNSAnswer {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.Table[strings.ToLower(host)]; ok {
		return a
	}
	return DNSAnswer{Reason: "not found"}
}

package router

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func startTestDNSServer(t *testing.T, handler dns.HandlerFunc) (string, func()) {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	mux := dns.NewServeMux()
	mux.HandleFunc(".", handler)
	srv := &dns.Server{PacketConn: pc, Handler: mux}
	started := make(chan struct{})
	srv.NotifyStartedFunc = func() { close(started) }
	go func() { _ = srv.ActivateAndServe() }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatalf("dns test server did not start")
	}
	return pc.LocalAddr().String(), func() { _ = srv.Shutdown() }
}

func TestClassifyIPs(t *testing.T) {
	ips := func(ss ...string) []net.IP {
		var out []net.IP
		for _, s := range ss {
			out = append(out, net.ParseIP(s))
		}
		return out
	}
	if pub, poisoned := classifyIPs(nil); len(pub) != 0 || poisoned {
		t.Errorf("empty answers: pub=%v poisoned=%v", pub, poisoned)
	}
	if pub, poisoned := classifyIPs(ips("0.0.0.0", "127.0.0.1", "10.0.0.8")); len(pub) != 0 || !poisoned {
		t.Errorf("all private/reserved should be poisoned: pub=%v poisoned=%v", pub, poisoned)
	}
	pub, poisoned := classifyIPs(ips("10.0.0.8", "93.184.216.34", "93.184.216.34"))
	if poisoned || len(pub) != 1 || pub[0].String() != "93.184.216.34" {
		t.Errorf("mixed answers: pub=%v poisoned=%v", pub, poisoned)
	}
	if pub, poisoned := classifyIPs(ips("2606:4700:4700::1111")); poisoned || len(pub) != 1 {
		t.Errorf("public v6: pub=%v poisoned=%v", pub, poisoned)
	}
	if pub, poisoned := classifyIPs(ips("fc00::1", "fe80::1", "::1")); len(pub) != 0 || !poisoned {
		t.Errorf("reserved v6 should be poisoned: pub=%v poisoned=%v", pub, poisoned)
	}
	// Known GFW poisoning artifacts / spoofed ranges must be classified as poisoned.
	for _, bad := range []string{"31.13.64.10", "46.82.174.68", "243.185.187.39", "199.16.156.5"} {
		if pub, poisoned := classifyIPs(ips(bad)); !poisoned || len(pub) != 0 {
			t.Errorf("%s should be recognized as known poisoned IP: pub=%v poisoned=%v", bad, pub, poisoned)
		}
	}
	if !IsKnownPoisonIP(net.ParseIP("46.82.174.68")) || IsKnownPoisonIP(net.ParseIP("93.184.216.34")) {
		t.Errorf("IsKnownPoisonIP mismatch")
	}
}

func TestSmartResolverNoDoHForCleanDomestic(t *testing.T) {
	addr, stop := startTestDNSServer(t, func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		hdr := dns.RR_Header{Name: r.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}
		q := strings.ToLower(r.Question[0].Name)
		switch q {
		case "clean.test.":
			m.Answer = append(m.Answer, &dns.A{Hdr: hdr, A: net.IPv4(93, 184, 216, 34)})
		case "spoof.test.":
			m.Answer = append(m.Answer, &dns.A{Hdr: hdr, A: net.IPv4(31, 13, 64, 10)})
		default:
			m.Rcode = dns.RcodeNameError
		}
		_ = w.WriteMsg(m)
	})
	defer stop()

	dohHits := 0
	doh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dohHits++
		_ = json.NewEncoder(w).Encode(map[string]any{"Status": 0, "Answer": []map[string]any{{"type": 1, "data": "8.8.8.8"}}})
	}))
	defer doh.Close()

	direct := (&net.Dialer{Timeout: time.Second}).DialContext
	r := NewSmartResolver(direct, doh.Client())
	r.DomesticServers = []string{addr}
	r.DoHURLs = []string{doh.URL + "/dns-query"}
	r.DomesticTimeout = 600 * time.Millisecond

	ans := r.Resolve(context.Background(), "clean.test")
	if ans.Poisoned || ans.From != "domestic" || len(ans.IPs) != 1 {
		t.Fatalf("clean domestic answer wrong: %+v", ans)
	}
	if dohHits != 0 {
		t.Errorf("clean domestic resolution must not spend DoH proxy traffic, hits=%d", dohHits)
	}
	ans = r.Resolve(context.Background(), "spoof.test")
	if !ans.Poisoned || ans.From != "domestic" {
		t.Errorf("spoofed public IP must be detected as poisoned: %+v", ans)
	}
	if dohHits != 0 {
		t.Errorf("known poisoning answer should short-circuit without DoH, hits=%d", dohHits)
	}
}

func TestSmartResolverDomesticPoisonAndClean(t *testing.T) {
	addr, stop := startTestDNSServer(t, func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		q := strings.ToLower(r.Question[0].Name)
		hdr := dns.RR_Header{Name: r.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}
		switch q {
		case "poisoned.test.":
			m.Answer = append(m.Answer, &dns.A{Hdr: hdr, A: net.IPv4(0, 0, 0, 0)})
		case "private.test.":
			m.Answer = append(m.Answer, &dns.A{Hdr: hdr, A: net.IPv4(10, 1, 2, 3)})
		case "clean.test.":
			m.Answer = append(m.Answer, &dns.A{Hdr: hdr, A: net.IPv4(93, 184, 216, 34)})
		default:
			m.Rcode = dns.RcodeNameError
		}
		_ = w.WriteMsg(m)
	})
	defer stop()

	direct := (&net.Dialer{Timeout: time.Second}).DialContext
	r := NewSmartResolver(direct, nil)
	r.DomesticServers = []string{addr}
	r.DomesticTimeout = 800 * time.Millisecond

	ctx := context.Background()
	ans := r.Resolve(ctx, "poisoned.test")
	if !ans.Poisoned || ans.From != "domestic" {
		t.Errorf("poisoned.test: %+v", ans)
	}
	ans = r.Resolve(ctx, "private.test")
	if !ans.Poisoned {
		t.Errorf("private.test should be poisoned: %+v", ans)
	}
	ans = r.Resolve(ctx, "clean.test")
	if ans.Poisoned || ans.From != "domestic" || len(ans.IPs) != 1 || ans.IPs[0].String() != "93.184.216.34" {
		t.Errorf("clean.test: %+v", ans)
	}
	ans = r.Resolve(ctx, "1.1.1.1")
	if ans.From != "literal" || len(ans.IPs) != 1 || ans.IPs[0].String() != "1.1.1.1" {
		t.Errorf("literal: %+v", ans)
	}
	ans = r.Resolve(ctx, "nxdomain.test")
	if ans.Poisoned || len(ans.IPs) != 0 {
		t.Errorf("nxdomain should have no IPs and not be poisoned: %+v", ans)
	}
}

func TestSmartResolverDoHFallback(t *testing.T) {
	// Domestic DNS always fails (SERVFAIL).
	addr, stop := startTestDNSServer(t, func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		m.Rcode = dns.RcodeServerFailure
		_ = w.WriteMsg(m)
	})
	defer stop()

	dohQueries := 0
	doh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dohQueries++
		name := r.URL.Query().Get("name")
		w.Header().Set("Content-Type", "application/dns-json")
		resp := map[string]any{"Status": 0}
		if name == "doh.test" {
			resp["Answer"] = []map[string]any{
				{"name": name, "type": 1, "TTL": 60, "data": "1.2.3.4"},
				{"name": name, "type": 5, "TTL": 60, "data": "cname.example."},
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer doh.Close()

	direct := (&net.Dialer{Timeout: time.Second}).DialContext
	r := NewSmartResolver(direct, doh.Client())
	r.DomesticServers = []string{addr}
	r.DoHURLs = []string{doh.URL + "/dns-query"}
	r.DomesticTimeout = 600 * time.Millisecond
	r.DoHTimeout = 2 * time.Second

	ans := r.Resolve(context.Background(), "doh.test")
	if ans.Poisoned || ans.From != "doh" || len(ans.IPs) != 1 || ans.IPs[0].String() != "1.2.3.4" {
		t.Fatalf("DoH fallback answer wrong: %+v", ans)
	}
	if dohQueries == 0 {
		t.Errorf("DoH was not queried")
	}
	ans = r.Resolve(context.Background(), "unknown.test")
	if len(ans.IPs) != 0 || ans.Poisoned {
		t.Errorf("unknown DoH host should return empty non-poisoned: %+v", ans)
	}
}

func TestMemResolver(t *testing.T) {
	m := &MemResolver{Table: map[string]DNSAnswer{
		"example.test": {IPs: []net.IP{net.ParseIP("203.0.114.1")}, From: "domestic"},
	}}
	if ans := m.Resolve(context.Background(), "EXAMPLE.TEST"); len(ans.IPs) != 1 {
		t.Errorf("expected table hit: %+v", ans)
	}
	if ans := m.Resolve(context.Background(), "missing.test"); ans.Reason != "not found" {
		t.Errorf("expected not found: %+v", ans)
	}
}

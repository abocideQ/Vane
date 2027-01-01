// Package router implements Vane's Smart Router: a local SOCKS5 fallback
// gateway registered in mihomo as Vane-SmartRouter. It executes the decision
// pipeline: permanent overrides -> JS hook -> learning cache -> DNS
// anti-pollution check -> staggered direct/proxy racing with TLS first-packet
// replay and ServerHello validation.
package router

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/publicsuffix"

	"vane/core/platform"
	"vane/core/script"
	"vane/core/store"
)

// Cache is the persistence interface used for tiered learning cache entries.
type Cache interface {
	CacheGet(host string) (store.CacheEntry, bool, error)
	CacheSet(entry store.CacheEntry) error
}

// Entry is one learning stream record shown in the UI.
type Entry struct {
	ID          uint64    `json:"id"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
	Decision    string    `json:"decision"` // DIRECT | PROXY | REJECT | FAILED
	Reason      string    `json:"reason"`
	Source      string    `json:"source"` // override | script | cache | dns-pollution | race
	ElapsedMs   float64   `json:"elapsedMs"`
	CacheTTLSec int64     `json:"cacheTtlSec"`
	Group       string    `json:"group,omitempty"`
	Time        time.Time `json:"time"`
}

// Config configures a Router Server.
type Config struct {
	ListenAddr        string
	RelayAddr         string            // mihomo vane-proxy-relay socks listener
	RegionRelays      map[string]string // group -> 127.0.0.1:port
	Stagger           time.Duration
	ValidationTimeout time.Duration
	DirectDial        platform.DialFunc
	Resolver          Resolver
	GeoIPLookup       func(ip string) string // optional: ISO country code, e.g. from Country.mmdb
	Cache             Cache
	Overrides         func() []store.Override
	Script            *script.Engine
	Logf              func(format string, args ...any)
	OnLearning        func(Entry)
}

// Server is the local Smart Router SOCKS5 gateway.
type Server struct {
	mu       sync.RWMutex
	cfg      Config
	stagger  time.Duration
	resolver Resolver
	geoIP    func(string) string
	cache    Cache
	script   *script.Engine
	learning *learningLog
	ln       net.Listener
	ctx      context.Context
	cancel   context.CancelFunc
	seq      atomic.Uint64
	wg       sync.WaitGroup
}

// NewServer creates a Smart Router server.
func NewServer(cfg Config) *Server {
	if cfg.Stagger <= 0 {
		cfg.Stagger = 300 * time.Millisecond
	}
	if cfg.ValidationTimeout <= 0 {
		cfg.ValidationTimeout = 4 * time.Second
	}
	if cfg.DirectDial == nil {
		d := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
		cfg.DirectDial = d.DialContext
	}
	if cfg.Resolver == nil {
		cfg.Resolver = &MemResolver{Table: map[string]DNSAnswer{}}
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	return &Server{
		cfg:      cfg,
		stagger:  cfg.Stagger,
		resolver: cfg.Resolver,
		geoIP:    cfg.GeoIPLookup,
		cache:    cfg.Cache,
		script:   cfg.Script,
		learning: newLearningLog(300),
	}
}

// SetStagger updates the stagger threshold at runtime.
func (s *Server) SetStagger(d time.Duration) {
	if d < 150*time.Millisecond {
		d = 150 * time.Millisecond
	}
	if d > 600*time.Millisecond {
		d = 600 * time.Millisecond
	}
	s.mu.Lock()
	s.stagger = d
	s.mu.Unlock()
}

// SetScript swaps the active script engine.
func (s *Server) SetScript(e *script.Engine) {
	s.mu.Lock()
	s.script = e
	s.mu.Unlock()
}

// SetResolver swaps the DNS resolver.
func (s *Server) SetResolver(r Resolver) {
	if r == nil {
		return
	}
	s.mu.Lock()
	s.resolver = r
	s.mu.Unlock()
}

// SetCache swaps the learning cache.
func (s *Server) SetCache(c Cache) {
	s.mu.Lock()
	s.cache = c
	s.mu.Unlock()
}

// Start binds the SOCKS5 listener and begins serving.
func (s *Server) Start() error {
	addr := s.cfg.ListenAddr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("router listen %s: %w", addr, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.ln = ln
	s.ctx = ctx
	s.cancel = cancel
	s.mu.Unlock()
	s.wg.Add(1)
	go s.acceptLoop(ln, ctx)
	return nil
}

// Addr returns the bound listener address (useful when ListenAddr uses :0).
func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Port returns the bound TCP port.
func (s *Server) Port() int {
	addr := s.Addr()
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

// Close stops the listener and all active handlers.
func (s *Server) Close() error {
	s.mu.Lock()
	ln := s.ln
	cancel := s.cancel
	s.ln = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	var err error
	if ln != nil {
		err = ln.Close()
	}
	return err
}

func (s *Server) acceptLoop(ln net.Listener, ctx context.Context) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
			}
			if ne, ok := err.(net.Error); ok && ne.Temporary() {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConn(conn)
		}()
	}
}

// Learning returns up to limit recent learning entries, newest first.
func (s *Server) Learning(limit int) []Entry {
	return s.learning.list(limit)
}

func (s *Server) record(e Entry) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	e.ID = s.seq.Add(1)
	if e.Host == "" {
		return
	}
	s.learning.add(e)
	s.mu.RLock()
	cb := s.cfg.OnLearning
	logf := s.cfg.Logf
	s.mu.RUnlock()
	if logf != nil {
		logf("[smart] %s:%d -> %s (%s, %.0fms, ttl=%ds)", e.Host, e.Port, e.Decision, e.Reason, e.ElapsedMs, e.CacheTTLSec)
	}
	if cb != nil {
		cb(e)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	defer conn.Close()
	if err := socks5ServerNegotiate(conn); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	cmd, host, port, err := readSocks5Request(conn)
	if err != nil {
		_ = writeSocks5Reply(conn, 0x01)
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	switch cmd {
	case 0x01:
		s.handleConnect(conn, host, port)
	case 0x03:
		s.handleUDPAssociate(conn)
	default:
		_ = writeSocks5Reply(conn, 0x07)
	}
}

func normalizeHost(host string) string {
	h := strings.TrimSpace(strings.ToLower(host))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	h = strings.TrimSuffix(h, ".")
	return h
}

func (s *Server) getScript() *script.Engine {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.script
}

func (s *Server) getStagger() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stagger
}

func (s *Server) getResolver() Resolver {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.resolver
}

func (s *Server) getCache() Cache {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cache
}

func (s *Server) getGeoIP() func(string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.geoIP
}

// isLoopbackTarget reports whether host is localhost/.localhost or a loopback
// IP. Such targets must always go DIRECT, never enter the learning stream or
// learning cache (otherwise localhost would be misclassified as PROXY).
func isLoopbackTarget(host string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func (s *Server) forwardLoopback(client net.Conn, host string, port int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	up, err := s.cfg.DirectDial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		_ = writeSocks5Reply(client, 0x05)
		return
	}
	if err := writeSocks5Reply(client, 0x00); err != nil {
		_ = up.Close()
		return
	}
	s.pipe(client, up)
}

func (s *Server) handleConnect(client net.Conn, host string, port int) {
	start := time.Now()
	host = normalizeHost(host)
	if host == "" || port <= 0 || port > 65535 {
		_ = writeSocks5Reply(client, 0x01)
		return
	}

	// Loopback targets (localhost / 127.0.0.0/8 / ::1) always short-circuit to
	// DIRECT without touching overrides, script, cache or the learning stream.
	if isLoopbackTarget(host) {
		s.forwardLoopback(client, host, port)
		return
	}

	// 1. Permanent overrides (exact host, then eTLD+1).
	if ov, ok := s.matchOverride(host); ok {
		s.forwardFast(client, host, port, ov.Target, "override", "override: "+ov.Target, start)
		return
	}

	// 2. User JS hook (goja, 50ms hard timeout, degrade to AUTO).
	var preDNS *DNSAnswer
	if eng := s.getScript(); eng != nil {
		ip := ipLiteralOrEmpty(host)
		if ip == "" {
			// Best-effort resolution so ctx.ip / ctx.geoip are real values; the
			// same answer is reused by the racing step below (no duplicate query).
			ans := s.getResolver().Resolve(context.Background(), host)
			preDNS = &ans
			if len(ans.IPs) > 0 {
				ip = ans.IPs[0].String()
			}
		}
		geo := ""
		if ip != "" {
			if lookup := s.getGeoIP(); lookup != nil {
				geo = lookup(ip)
			}
		}
		res := eng.Eval(script.RouteContext{
			Host:     host,
			Port:     port,
			Protocol: "tcp",
			IP:       ip,
			GeoIP:    geo,
		})
		if res.Degraded && res.Error != "" {
			s.cfg.Logf("[smart] script degraded for %s: %s", host, res.Error)
		}
		if res.Decision != "" && res.Decision != "AUTO" {
			reason := "script: " + res.Decision
			if res.Degraded {
				reason = "script-degraded: " + res.Error
			}
			s.forwardFast(client, host, port, res.Decision, "script", reason, start)
			return
		}
	}

	// 3. Tiered learning cache (exact host, then eTLD+1).
	if cached, ok := s.lookupCache(host); ok {
		decision := strings.ToUpper(cached.Decision)
		if decision == "DIRECT" || decision == "PROXY" || decision == "REJECT" {
			s.forwardFast(client, host, port, decision, "cache", "cache: "+cached.Reason, start)
			return
		}
	}

	// 4. DNS anti-pollution + staggered racing.
	s.handleRaceConnect(client, host, port, start, preDNS)
}

func ipLiteralOrEmpty(host string) string {
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return ""
}

func (s *Server) matchOverride(host string) (store.Override, bool) {
	if s.cfg.Overrides == nil {
		return store.Override{}, false
	}
	overrides := s.cfg.Overrides()
	if len(overrides) == 0 {
		return store.Override{}, false
	}
	var root string
	if net.ParseIP(host) == nil {
		if r, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
			root = r
		}
	}
	var rootMatch *store.Override
	for i := range overrides {
		oh := normalizeHost(overrides[i].Host)
		if oh == host {
			return overrides[i], true
		}
		if root != "" && oh == root && !strings.EqualFold(overrides[i].Type, "domain") && rootMatch == nil {
			rootMatch = &overrides[i]
		}
	}
	if rootMatch != nil {
		return *rootMatch, true
	}
	return store.Override{}, false
}

func rootDomain(host string) string {
	if net.ParseIP(host) != nil {
		return ""
	}
	r, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil || r == host {
		return ""
	}
	return r
}

func (s *Server) lookupCache(host string) (store.CacheEntry, bool) {
	c := s.getCache()
	if c == nil {
		return store.CacheEntry{}, false
	}
	if e, ok, err := c.CacheGet(host); err == nil && ok {
		return e, true
	}
	if root := rootDomain(host); root != "" {
		if e, ok, err := c.CacheGet(root); err == nil && ok {
			return e, true
		}
	}
	return store.CacheEntry{}, false
}

func (s *Server) writeCache(host, decision, reason string, ttl time.Duration, now time.Time) {
	if ttl <= 0 {
		return
	}
	if net.ParseIP(host) != nil {
		return
	}
	c := s.getCache()
	if c == nil {
		return
	}
	entry := store.CacheEntry{
		Host:      host,
		Decision:  decision,
		Reason:    reason,
		UpdatedAt: now,
		ExpiresAt: now.Add(ttl),
	}
	if err := c.CacheSet(entry); err != nil {
		s.cfg.Logf("[smart] cache write failed for %s: %v", host, err)
	}
}

// parseTarget splits a routing target into (DIRECT|PROXY|REJECT, group).
func parseTarget(target string) (decision, group string) {
	t := strings.TrimSpace(target)
	upper := strings.ToUpper(t)
	switch {
	case upper == "DIRECT":
		return "DIRECT", ""
	case upper == "REJECT" || upper == "REJECT-DROP":
		return "REJECT", ""
	case upper == "PROXY" || upper == "VANE-PROXY":
		return "PROXY", ""
	case strings.HasPrefix(upper, "PROXY:"):
		g := strings.TrimSpace(t[len("PROXY:"):])
		gu := strings.ToUpper(g)
		if gu == "" || gu == "PROXY" || gu == "VANE-PROXY" {
			return "PROXY", ""
		}
		if gu == "DIRECT" {
			return "DIRECT", ""
		}
		if gu == "REJECT" {
			return "REJECT", ""
		}
		return "PROXY", gu
	default:
		if upper == "" || upper == "AUTO" {
			return "", ""
		}
		return "PROXY", upper
	}
}

func (s *Server) forwardFast(client net.Conn, host string, port int, target, source, reason string, start time.Time) {
	decision, group := parseTarget(target)
	elapsed := func() float64 { return float64(time.Since(start).Microseconds()) / 1000 }
	switch decision {
	case "REJECT":
		// Record before replying so a client that observes the rejection is
		// guaranteed to see the learning entry as well.
		s.record(Entry{Host: host, Port: port, Decision: "REJECT", Reason: reason, Source: source, ElapsedMs: elapsed()})
		_ = writeSocks5Reply(client, 0x02)
		return
	case "DIRECT":
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		up, err := s.cfg.DirectDial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			_ = writeSocks5Reply(client, 0x05)
			s.cfg.Logf("[smart] direct forward %s:%d failed: %v", host, port, err)
			s.record(Entry{Host: host, Port: port, Decision: "FAILED", Reason: reason + "; dial: " + err.Error(), Source: source, ElapsedMs: elapsed()})
			return
		}
		repErr := writeSocks5Reply(client, 0x00)
		s.record(Entry{Host: host, Port: port, Decision: "DIRECT", Reason: reason, Source: source, ElapsedMs: elapsed()})
		if repErr != nil {
			_ = up.Close()
			return
		}
		s.pipe(client, up)
	case "PROXY":
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		up, err := s.dialProxy(ctx, group, host, port)
		if err != nil {
			_ = writeSocks5Reply(client, 0x05)
			s.cfg.Logf("[smart] proxy forward %s:%d failed: %v", host, port, err)
			s.record(Entry{Host: host, Port: port, Decision: "FAILED", Reason: reason + "; dial: " + err.Error(), Source: source, ElapsedMs: elapsed(), Group: group})
			return
		}
		repErr := writeSocks5Reply(client, 0x00)
		s.record(Entry{Host: host, Port: port, Decision: "PROXY", Reason: reason, Source: source, ElapsedMs: elapsed(), Group: group})
		if repErr != nil {
			_ = up.Close()
			return
		}
		s.pipe(client, up)
	default:
		_ = writeSocks5Reply(client, 0x01)
	}
}

func (s *Server) handleRaceConnect(client net.Conn, host string, port int, start time.Time, pre *DNSAnswer) {
	resolver := s.getResolver()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	elapsed := func() float64 { return float64(time.Since(start).Microseconds()) / 1000 }

	// Step 0: DNS anti-pollution fast check. Reuse the answer already fetched
	// for the script context, if any.
	var dnsAns DNSAnswer
	if pre != nil {
		dnsAns = *pre
	} else {
		dnsAns = resolver.Resolve(ctx, host)
	}
	if dnsAns.Poisoned {
		up, err := s.dialProxy(ctx, "", host, port)
		if err != nil {
			_ = writeSocks5Reply(client, 0x05)
			s.record(Entry{Host: host, Port: port, Decision: "FAILED", Reason: "dns-pollution; proxy dial: " + err.Error(), Source: "dns-pollution", ElapsedMs: elapsed()})
			return
		}
		now := time.Now()
		s.writeCache(host, "PROXY", "dns-pollution", TTLProxyBlocked, now)
		repErr := writeSocks5Reply(client, 0x00)
		s.record(Entry{Host: host, Port: port, Decision: "PROXY", Reason: "dns-pollution: " + dnsAns.Reason, Source: "dns-pollution", ElapsedMs: elapsed(), CacheTTLSec: int64(TTLProxyBlocked.Seconds())})
		if repErr != nil {
			_ = up.Close()
			return
		}
		s.pipe(client, up)
		return
	}

	directHost := host
	if len(dnsAns.IPs) > 0 {
		directHost = dnsAns.IPs[0].String()
	}
	directAddr := net.JoinHostPort(directHost, strconv.Itoa(port))

	// Success reply first: mihomo will now send the first packet (e.g. TLS ClientHello)
	// which we buffer and replay to both direct and proxy attempts.
	if err := writeSocks5Reply(client, 0x00); err != nil {
		return
	}
	fp := StartFirstPacket(client, 120*time.Millisecond)
	outcome := Race(ctx, RaceOptions{
		First: fp,
		Direct: func(rctx context.Context) (net.Conn, error) {
			return s.cfg.DirectDial(rctx, "tcp", directAddr)
		},
		Proxy: func(rctx context.Context) (net.Conn, error) {
			return s.dialProxy(rctx, "", host, port)
		},
		Stagger:           s.getStagger(),
		ValidationTimeout: s.cfg.ValidationTimeout,
	})
	if outcome.Err != nil {
		s.record(Entry{Host: host, Port: port, Decision: "FAILED", Reason: outcome.Err.Error(), Source: "race", ElapsedMs: elapsed()})
		return
	}

	now := time.Now()
	s.writeCache(host, outcome.Decision, outcome.Reason, outcome.CacheTTL, now)
	reason := outcome.Reason
	if outcome.SNI != "" {
		reason += " (sni=" + outcome.SNI + ")"
	}
	s.record(Entry{
		Host:        host,
		Port:        port,
		Decision:    outcome.Decision,
		Reason:      reason,
		Source:      "race",
		ElapsedMs:   elapsed(),
		CacheTTLSec: int64(outcome.CacheTTL.Seconds()),
	})
	if outcome.Conn == nil {
		return
	}
	s.pipe(client, outcome.Conn)
}

// SetRegionRelays updates the region group -> relay listener address map.
func (s *Server) SetRegionRelays(m map[string]string) {
	cp := make(map[string]string, len(m))
	for k, v := range m {
		cp[strings.ToUpper(strings.TrimSpace(k))] = v
	}
	s.mu.Lock()
	s.cfg.RegionRelays = cp
	s.mu.Unlock()
}

func (s *Server) relayAddrFor(group string) (string, error) {
	g := strings.ToUpper(strings.TrimSpace(group))
	if g != "" && g != "PROXY" && g != "VANE-PROXY" {
		s.mu.RLock()
		addr := s.cfg.RegionRelays[g]
		s.mu.RUnlock()
		if addr != "" {
			return addr, nil
		}
	}
	if s.cfg.RelayAddr == "" {
		return "", errors.New("proxy relay listener address not configured")
	}
	return s.cfg.RelayAddr, nil
}

// DialViaRelay opens a SOCKS5 CONNECT tunnel through a local mihomo relay
// listener (used by the DoH-through-proxy client and diagnostics).
func DialViaRelay(ctx context.Context, relayAddr, host string, port int, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	d := &net.Dialer{Timeout: 8 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", relayAddr)
	if err != nil {
		return nil, fmt.Errorf("dial relay %s: %w", relayAddr, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := socks5ClientConnect(conn, host, port, timeout); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// dialProxy connects to mihomo's dedicated relay socks listener bound to the
// target strategy group and performs a SOCKS5 CONNECT for host:port.
func (s *Server) dialProxy(ctx context.Context, group, host string, port int) (net.Conn, error) {
	relay, err := s.relayAddrFor(group)
	if err != nil {
		return nil, err
	}
	d := &net.Dialer{Timeout: 8 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", relay)
	if err != nil {
		return nil, fmt.Errorf("dial relay %s: %w", relay, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := socks5ClientConnect(conn, host, port, 8*time.Second); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("relay handshake: %w", err)
	}
	return conn, nil
}

// pipe bidirectionally copies client <-> upstream until either side closes.
func (s *Server) pipe(client, up net.Conn) {
	defer client.Close()
	defer up.Close()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(up, client)
		if cw, ok := up.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = up.Close()
		}
	}()
	_, _ = io.Copy(client, up)
	_ = up.Close()
	_ = client.Close()
	wg.Wait()
}

// ---------------------------------------------------------------------------
// SOCKS5 protocol helpers
// ---------------------------------------------------------------------------

func socks5ServerNegotiate(conn net.Conn) error {
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	defer conn.SetDeadline(time.Time{})
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		return err
	}
	if hdr[0] != 0x05 || hdr[1] == 0 {
		return errors.New("not socks5")
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return err
	}
	noAuth := false
	for _, m := range methods {
		if m == 0x00 {
			noAuth = true
			break
		}
	}
	if !noAuth {
		_, _ = conn.Write([]byte{0x05, 0xff})
		return errors.New("socks5 client does not offer no-auth")
	}
	_, err := conn.Write([]byte{0x05, 0x00})
	return err
}

func readSocks5Request(conn net.Conn) (cmd byte, host string, port int, err error) {
	hdr := make([]byte, 4)
	if _, err = io.ReadFull(conn, hdr); err != nil {
		return
	}
	if hdr[0] != 0x05 {
		err = errors.New("invalid socks version")
		return
	}
	cmd = hdr[1]
	switch hdr[3] {
	case 0x01:
		b := make([]byte, 4)
		if _, err = io.ReadFull(conn, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 0x03:
		l := make([]byte, 1)
		if _, err = io.ReadFull(conn, l); err != nil {
			return
		}
		d := make([]byte, int(l[0]))
		if _, err = io.ReadFull(conn, d); err != nil {
			return
		}
		host = string(d)
	case 0x04:
		b := make([]byte, 16)
		if _, err = io.ReadFull(conn, b); err != nil {
			return
		}
		host = net.IP(b).String()
	default:
		err = errors.New("unsupported address type")
		return
	}
	pb := make([]byte, 2)
	if _, err = io.ReadFull(conn, pb); err != nil {
		return
	}
	port = int(binary.BigEndian.Uint16(pb))
	return
}

func writeSocks5Reply(conn net.Conn, rep byte) error {
	_, err := conn.Write([]byte{0x05, rep, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
	return err
}

// socks5ClientConnect performs a SOCKS5 no-auth CONNECT handshake on conn.
func socks5ClientConnect(conn net.Conn, host string, port int, timeout time.Duration) error {
	_ = conn.SetDeadline(time.Now().Add(timeout))
	defer conn.SetDeadline(time.Time{})
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return err
	}
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		return err
	}
	if hdr[0] != 0x05 || hdr[1] != 0x00 {
		return fmt.Errorf("socks5 auth rejected (0x%02x)", hdr[1])
	}
	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return errors.New("host too long")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, []byte(host)...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		return err
	}
	rh := make([]byte, 4)
	if _, err := io.ReadFull(conn, rh); err != nil {
		return err
	}
	if rh[0] != 0x05 || rh[1] != 0x00 {
		return fmt.Errorf("socks5 connect failed (rep=0x%02x)", rh[1])
	}
	var addrLen int
	switch rh[3] {
	case 0x01:
		addrLen = 4
	case 0x04:
		addrLen = 16
	case 0x03:
		l := make([]byte, 1)
		if _, err := io.ReadFull(conn, l); err != nil {
			return err
		}
		addrLen = int(l[0])
	default:
		return errors.New("invalid socks5 reply address type")
	}
	skip := make([]byte, addrLen+2)
	_, err := io.ReadFull(conn, skip)
	return err
}

// ---------------------------------------------------------------------------
// Learning log ring buffer
// ---------------------------------------------------------------------------

type learningLog struct {
	mu      sync.Mutex
	max     int
	entries []Entry
}

func newLearningLog(max int) *learningLog {
	if max <= 0 {
		max = 200
	}
	return &learningLog{max: max}
}

func (l *learningLog) add(e Entry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, e)
	if len(l.entries) > l.max {
		l.entries = append([]Entry(nil), l.entries[len(l.entries)-l.max:]...)
	}
}

func (l *learningLog) list(limit int) []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(l.entries)
	if n == 0 {
		return []Entry{}
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]Entry, 0, limit)
	for i := n - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, l.entries[i])
	}
	return out
}

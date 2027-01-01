package router

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"vane/core/script"
	"vane/core/store"
)

type countingResolver struct {
	inner Resolver
	calls atomic.Int32
}

func (c *countingResolver) Resolve(ctx context.Context, host string) DNSAnswer {
	c.calls.Add(1)
	return c.inner.Resolve(ctx, host)
}

func startEchoServer(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

// startFakeRelay mimics mihomo's dedicated socks relay listener: it accepts a
// SOCKS5 client handshake and forwards to the echo server regardless of target.
func startFakeRelay(t *testing.T, echoAddr string) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if err := socks5ServerNegotiate(c); err != nil {
					return
				}
				cmd, _, _, err := readSocks5Request(c)
				if err != nil || cmd != 0x01 {
					return
				}
				up, err := net.Dial("tcp", echoAddr)
				if err != nil {
					_ = writeSocks5Reply(c, 0x05)
					return
				}
				defer up.Close()
				if err := writeSocks5Reply(c, 0x00); err != nil {
					return
				}
				done := make(chan struct{})
				go func() { _, _ = io.Copy(up, c); close(done) }()
				_, _ = io.Copy(c, up)
				<-done
			}()
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func startTestRouter(t *testing.T, cfg Config) *Server {
	t.Helper()
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:0"
	}
	srv := NewServer(cfg)
	if err := srv.Start(); err != nil {
		t.Fatalf("router start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func socksRoundTrip(t *testing.T, routerAddr, host string, port int, payload string) error {
	t.Helper()
	conn, err := net.DialTimeout("tcp", routerAddr, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := socks5ClientConnect(conn, host, port, 3*time.Second); err != nil {
		return err
	}
	if _, err := conn.Write([]byte(payload)); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		return err
	}
	if string(buf) != payload {
		return errors.New("echo payload mismatch")
	}
	return nil
}

func findEntry(entries []Entry, host, source string) *Entry {
	for i := range entries {
		if entries[i].Host == host && entries[i].Source == source {
			return &entries[i]
		}
	}
	return nil
}

func TestServerOverrideCacheScriptPipeline(t *testing.T) {
	echoAddr, stopEcho := startEchoServer(t)
	defer stopEcho()
	st, err := store.Open(filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Pre-populate learning cache for cached.test.
	if err := st.CacheSet(store.CacheEntry{
		Host: "cached.test", Decision: "DIRECT", Reason: "direct-ok",
		ExpiresAt: time.Now().Add(TTLDirect),
	}); err != nil {
		t.Fatal(err)
	}
	eng := script.NewEngine(`function onRoute(ctx) {
		if (ctx.host === "script-direct.test") return "DIRECT";
		return "AUTO";
	}`)
	overrides := []store.Override{
		{Host: "override.test", Target: "DIRECT"},
		{Host: "reject.test", Target: "REJECT"},
	}
	srv := startTestRouter(t, Config{
		RelayAddr: "",
		Cache:     st,
		Script:    eng,
		Overrides: func() []store.Override { return overrides },
		DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			// ignore requested host:port; forward to echo server
			return (&net.Dialer{}).DialContext(ctx, network, echoAddr)
		},
	})
	addr := srv.Addr()

	for _, host := range []string{"override.test", "cached.test", "script-direct.test"} {
		if err := socksRoundTrip(t, addr, host, 80, "ping-"+host); err != nil {
			t.Errorf("%s round trip failed: %v", host, err)
		}
	}
	if err := socksRoundTrip(t, addr, "reject.test", 80, "x"); err == nil {
		t.Errorf("reject.test should be rejected")
	} else if !containsStr(err.Error(), "rep=0x02") {
		t.Errorf("reject should reply 0x02, got: %v", err)
	}

	entries := srv.Learning(50)
	checks := []struct{ host, source, decision string }{
		{"override.test", "override", "DIRECT"},
		{"cached.test", "cache", "DIRECT"},
		{"script-direct.test", "script", "DIRECT"},
		{"reject.test", "override", "REJECT"},
	}
	for _, c := range checks {
		e := findEntry(entries, c.host, c.source)
		if e == nil {
			t.Errorf("learning entry missing for %s/%s: %+v", c.host, c.source, entries)
			continue
		}
		if e.Decision != c.decision {
			t.Errorf("%s decision=%s want %s", c.host, e.Decision, c.decision)
		}
		if e.ID == 0 || e.Time.IsZero() {
			t.Errorf("%s entry missing id/time", c.host)
		}
	}
}

func TestServerDNSPollutionFastPath(t *testing.T) {
	echoAddr, stopEcho := startEchoServer(t)
	defer stopEcho()
	relayAddr, stopRelay := startFakeRelay(t, echoAddr)
	defer stopRelay()
	st, err := store.Open(filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	res := &MemResolver{Table: map[string]DNSAnswer{
		"poisoned.test": {IPs: []net.IP{net.ParseIP("0.0.0.0")}, Poisoned: true, Reason: "domestic DNS returned private/reserved address", From: "domestic"},
	}}
	srv := startTestRouter(t, Config{
		RelayAddr: relayAddr,
		Resolver:  res,
		Cache:     st,
	})
	start := time.Now()
	if err := socksRoundTrip(t, srv.Addr(), "poisoned.test", 443, "hello-poison"); err != nil {
		t.Fatalf("poisoned path failed: %v", err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("poisoned path too slow: %v", d)
	}
	entries := srv.Learning(10)
	e := findEntry(entries, "poisoned.test", "dns-pollution")
	if e == nil || e.Decision != "PROXY" {
		t.Fatalf("expected dns-pollution PROXY entry, got %+v", entries)
	}
	if e.CacheTTLSec != int64(TTLProxyBlocked.Seconds()) {
		t.Errorf("pollution cache ttl=%d want 7d", e.CacheTTLSec)
	}
	cached, ok, err := st.CacheGet("poisoned.test")
	if err != nil || !ok || cached.Decision != "PROXY" {
		t.Errorf("pollution result should be cached as PROXY 7d: %+v ok=%v err=%v", cached, ok, err)
	}
	if !cached.ExpiresAt.After(time.Now().Add(6 * 24 * time.Hour)) {
		t.Errorf("pollution cache should expire in ~7 days: %v", cached.ExpiresAt)
	}
}

func TestExactOverrideDoesNotMatchSubdomain(t *testing.T) {
	srv := &Server{cfg: Config{Overrides: func() []store.Override {
		return []store.Override{
			{Host: "example.test", Target: "REJECT", Type: "domain"},
			{Host: "parent.test", Target: "DIRECT"},
		}
	}}}
	if _, ok := srv.matchOverride("child.example.test"); ok {
		t.Errorf("exact override must not match child.example.test")
	}
	if ov, ok := srv.matchOverride("example.test"); !ok || ov.Target != "REJECT" {
		t.Errorf("exact override should match root: %+v %v", ov, ok)
	}
	if ov, ok := srv.matchOverride("www.parent.test"); !ok || ov.Target != "DIRECT" {
		t.Errorf("suffix override should match subdomain: %+v %v", ov, ok)
	}
}

func TestCacheEntryRootDomainFallback(t *testing.T) {
	echoAddr, stopEcho := startEchoServer(t)
	defer stopEcho()
	st, _ := store.Open(filepath.Join(t.TempDir(), "router.db"))
	defer st.Close()
	if err := st.CacheSet(store.CacheEntry{Host: "example.org", Decision: "DIRECT", Reason: "direct-ok", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	srv := startTestRouter(t, Config{
		Cache: st,
		DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, echoAddr)
		},
	})
	if err := socksRoundTrip(t, srv.Addr(), "www.example.org", 80, "root-cache"); err != nil {
		t.Fatalf("root domain cache fallback failed: %v", err)
	}
	if e := findEntry(srv.Learning(5), "www.example.org", "cache"); e == nil {
		t.Errorf("expected cache hit via eTLD+1")
	}
}

func TestServerLoopbackShortCircuitsDirectWithoutLearning(t *testing.T) {
	echoAddr, stopEcho := startEchoServer(t)
	defer stopEcho()
	st, err := store.Open(filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Even a script that would return PROXY and an override targeting PROXY
	// must not affect localhost / loopback IPs.
	eng := script.NewEngine(`function onRoute(ctx) { return "PROXY"; }`)
	srv := startTestRouter(t, Config{
		Cache:  st,
		Script: eng,
		Overrides: func() []store.Override {
			return []store.Override{{Host: "localhost", Target: "PROXY"}, {Host: "127.0.0.1", Target: "REJECT"}}
		},
		DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, echoAddr)
		},
	})
	for _, host := range []string{"localhost", "127.0.0.1", "127.0.0.2", "::1"} {
		if err := socksRoundTrip(t, srv.Addr(), host, 80, "loopback-"+host); err != nil {
			t.Errorf("loopback host %s should be forwarded DIRECT: %v", host, err)
		}
	}
	if entries := srv.Learning(50); len(entries) != 0 {
		t.Errorf("loopback traffic must not appear in learning stream, got %+v", entries)
	}
	if list, _ := st.CacheList(); len(list) != 0 {
		t.Errorf("loopback traffic must not write learning cache, got %+v", list)
	}
}

func TestScriptContextGetsResolvedIPAndGeoIP(t *testing.T) {
	echoAddr, stopEcho := startEchoServer(t)
	defer stopEcho()
	st, err := store.Open(filepath.Join(t.TempDir(), "router.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	base := &MemResolver{Table: map[string]DNSAnswer{
		"geo.test": {IPs: []net.IP{net.ParseIP("1.2.3.4")}, From: "domestic"},
	}}
	res := &countingResolver{inner: base}
	// ctx.process is intentionally removed (not a dead field); ctx.ip and
	// ctx.geoip must be real values. Return AUTO on success so the race path
	// also runs and proves the pre-resolved DNS answer is reused (calls == 1).
	eng := script.NewEngine(`function onRoute(ctx) {
		if (typeof ctx.process !== "undefined") return "REJECT";
		if (ctx.host === "geo.test" && ctx.ip === "1.2.3.4" && ctx.geoip === "US") return "AUTO";
		return "REJECT";
	}`)
	srv := startTestRouter(t, Config{
		Cache:    st,
		Script:   eng,
		Resolver: res,
		GeoIPLookup: func(ip string) string {
			if ip == "1.2.3.4" {
				return "US"
			}
			return ""
		},
		DirectDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, echoAddr)
		},
	})
	if err := socksRoundTrip(t, srv.Addr(), "geo.test", 80, "geo-ip-ok"); err != nil {
		t.Fatalf("script with ctx.ip/ctx.geoip should allow DIRECT/AUTO path: %v", err)
	}
	entries := srv.Learning(10)
	e := findEntry(entries, "geo.test", "race")
	if e == nil || e.Decision != "DIRECT" {
		t.Fatalf("expected race DIRECT entry after script AUTO, got %+v", entries)
	}
	if c := res.calls.Load(); c != 1 {
		t.Errorf("DNS answer should be resolved once and reused by the race step, calls=%d", c)
	}
}

func TestGeoIPResolverNilSafe(t *testing.T) {
	var g *GeoIPResolver
	if g.LookupString("1.1.1.1") != "" || g.Lookup(net.ParseIP("1.1.1.1")) != "" || g.Close() != nil {
		t.Errorf("nil GeoIPResolver must be safe")
	}
	if OpenGeoIP("") != nil || OpenGeoIP(filepath.Join(t.TempDir(), "missing.mmdb")) != nil {
		t.Errorf("missing mmdb should return nil without panic")
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

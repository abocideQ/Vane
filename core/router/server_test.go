package router

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"vane/core/script"
	"vane/core/store"
)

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

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

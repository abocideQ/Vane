package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"vane/core/mode"
	"vane/core/store"
)

func TestUpdateSettingsRejectsOccupiedPort(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	c := newAPIClient(t, app)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	code, _ := c.req("PUT", "/api/settings", map[string]any{"mixedPort": port})
	if code < 400 {
		t.Fatalf("occupied port should fail, got HTTP %d", code)
	}
	if got := app.settingsSnapshot().MixedPort; got == port {
		t.Fatalf("mixed port was changed to occupied port %d", port)
	}
	saved, _ := app.store.GetSettings()
	if saved.MixedPort == port {
		t.Fatalf("occupied port was persisted: %d", saved.MixedPort)
	}
}

func TestInvalidKernelPathPreservesSettings(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	c := newAPIClient(t, app)
	old := app.settingsSnapshot()
	bad := filepath.Join(t.TempDir(), "does-not-exist-mihomo")
	code, _ := c.req("PUT", "/api/settings", map[string]any{"mihomoPath": bad})
	if code < 400 {
		t.Fatalf("invalid kernel path should fail, got HTTP %d", code)
	}
	if got := app.settingsSnapshot().MihomoPath; got != old.MihomoPath {
		t.Fatalf("settings changed to invalid path %q", got)
	}
	saved, _ := app.store.GetSettings()
	if saved.MihomoPath != old.MihomoPath {
		t.Fatalf("invalid kernel path persisted: %q", saved.MihomoPath)
	}
}

func TestKernelUnexpectedExitRestoresSystemProxy(t *testing.T) {
	fp := newFakePlatform()
	app := newTestApp(t, fp)
	app.mu.Lock()
	app.settings.Takeover = store.TakeoverSystemProxy
	app.settings.LastTakeover = store.TakeoverSystemProxy
	st := app.settings
	app.mu.Unlock()
	if err := app.store.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	if err := app.enableSystemProxy(7890); err != nil {
		t.Fatal(err)
	}
	fp.mu.Lock()
	before := fp.restoreCount
	fp.mu.Unlock()

	app.handleKernelUnexpectedExit(app.mihomoMgr)

	if df, _ := app.store.GetDirtyFlag(); df != nil {
		t.Fatalf("dirty flag should be cleared after kernel exit")
	}
	fp.mu.Lock()
	if fp.restoreCount != before+1 {
		t.Errorf("RestoreSystemProxy calls = %d, want %d", fp.restoreCount, before+1)
	}
	fp.mu.Unlock()
	s := app.settingsSnapshot()
	if s.Takeover != store.TakeoverPortOnly {
		t.Errorf("takeover = %q, want port_only", s.Takeover)
	}
	if s.LastTakeover != store.TakeoverSystemProxy {
		t.Errorf("lastTakeover = %q, want system_proxy", s.LastTakeover)
	}
}

func TestGlobalModeRequiresNodesAndFallsBack(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	if _, err := app.SetMode(context.Background(), mode.Global); err == nil {
		t.Fatalf("global mode with no nodes should fail")
	}
	if app.modeSw.Current() == mode.Global {
		t.Fatalf("global mode should not be active without nodes")
	}
	app.modeSw.SetCurrent(mode.Global)
	app.mu.Lock()
	app.settings.Mode = string(mode.Global)
	app.mu.Unlock()
	app.fallbackGlobalWithoutNodes(context.Background(), "test")
	if app.modeSw.Current() != mode.Smart || app.settingsSnapshot().Mode != string(mode.Smart) {
		t.Fatalf("global mode without nodes should fall back to smart")
	}
}

func TestOverrideRejectsURLAndMissingRegion(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	c := newAPIClient(t, app)

	code, _ := c.req("POST", "/api/overrides", map[string]any{"host": "https://demo.test/path", "target": "DIRECT"})
	if code < 400 {
		t.Fatalf("full URL override should be rejected, got %d", code)
	}
	// Import only a JP node, then try to lock PROXY:US.
	content := "vless://11111111-1111-1111-1111-111111111111@jp.example.com:443?security=tls&sni=jp.example.com#JP01"
	var rec store.Subscription
	if code, body := c.req("POST", "/api/subscriptions", map[string]any{"name": "jp", "content": content}); code >= 400 {
		t.Fatalf("add sub: %d %s", code, body)
	} else {
		_ = rec
	}
	code, _ = c.req("POST", "/api/overrides", map[string]any{"host": "amazon.com", "target": "PROXY:US"})
	if code < 400 {
		t.Fatalf("missing US region group should be rejected, got %d", code)
	}
	var ov store.Override
	c.mustOK("POST", "/api/overrides", map[string]any{"host": "amazon.com", "target": "PROXY:JP"}, &ov)
	if ov.Target != "PROXY:JP" {
		t.Fatalf("target = %q", ov.Target)
	}
	var st Status
	c.mustOK("GET", "/api/status", nil, &st)
	found := false
	for _, g := range st.RegionGroups {
		if g == "JP" {
			found = true
		}
	}
	if !found {
		t.Fatalf("status regionGroups missing JP: %v", st.RegionGroups)
	}
}

func TestDeleteSubscriptionDuringRefreshDoesNotResurrect(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	requests := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		n := requests
		mu.Unlock()
		if n == 1 {
			_, _ = w.Write([]byte("vless://11111111-1111-1111-1111-111111111111@a.example.com:443?security=tls&sni=a.example.com#Init-1"))
			return
		}
		once.Do(func() { close(started) })
		<-release
		_, _ = w.Write([]byte("vless://22222222-2222-2222-2222-222222222222@b.example.com:443?security=tls&sni=b.example.com#Slow-2"))
	}))
	defer ts.Close()

	app := newTestApp(t, newFakePlatform())
	sub, err := app.AddSubscription(context.Background(), SubscriptionRequest{Name: "race", URL: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := app.RefreshSubscription(context.Background(), sub.ID)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("refresh did not start")
	}
	if err := app.DeleteSubscription(context.Background(), sub.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("refresh did not finish")
	}
	list, err := app.store.ListSubscriptions()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("deleted subscription was resurrected: %+v", list)
	}
}

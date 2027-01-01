package store

import (
	"path/filepath"
	"testing"
	"time"

	"vane/core/guard"
	"vane/core/platform"
	"vane/core/sub"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "vane.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSettingsDefaultsAndNormalize(t *testing.T) {
	st := openTemp(t)
	s, err := st.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if s.MixedPort != 7890 || s.Takeover != TakeoverPortOnly || s.Mode != "smart" || s.StaggerMs != 300 {
		t.Errorf("unexpected defaults: %+v", s)
	}
	s.MixedPort = 99999
	s.Takeover = "bogus"
	s.StaggerMs = 20
	s.Mode = "weird"
	if err := st.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetSettings()
	if got.MixedPort != 7890 || got.Takeover != TakeoverPortOnly || got.StaggerMs != 150 || got.Mode != "smart" {
		t.Errorf("normalize failed: %+v", got)
	}
	got.StaggerMs = 5000
	if err := st.SaveSettings(got); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetSettings()
	if got.StaggerMs != 600 {
		t.Errorf("stagger should clamp to 600, got %d", got.StaggerMs)
	}
}

func TestSubscriptionsPersistence(t *testing.T) {
	st := openTemp(t)
	u := &sub.UserInfo{Upload: 1, Download: 2, Total: 100, Expire: 1800000000}
	sub1 := Subscription{
		ID: "s1", Name: "airport", URL: "https://example.com/sub", Kind: "url",
		Nodes:     []sub.Proxy{{"name": "HK 01", "type": "ss", "server": "a", "port": 1}},
		UserInfo:  u,
		UpdatedAt: time.Now(),
	}
	if err := st.SaveSubscription(sub1); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetSubscription("s1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "airport" || len(got.Nodes) != 1 || got.UserInfo.Total != 100 {
		t.Errorf("subscription mismatch: %+v", got)
	}
	list, _ := st.ListSubscriptions()
	if len(list) != 1 {
		t.Errorf("expected 1 subscription, got %d", len(list))
	}
	if err := st.DeleteSubscription("s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSubscription("s1"); err == nil {
		t.Errorf("expected not found after delete")
	}
}

func TestSaveSubscriptionIfCurrent(t *testing.T) {
	st := openTemp(t)
	now := time.Now()
	rec := Subscription{ID: "s1", Name: "a", UpdatedAt: now}
	if err := st.SaveSubscription(rec); err != nil {
		t.Fatal(err)
	}
	next := rec
	next.Name = "b"
	next.UpdatedAt = now.Add(time.Minute)
	if err := st.SaveSubscriptionIfCurrent(next, now); err != nil {
		t.Fatalf("matching version should save: %v", err)
	}
	stale := rec
	stale.Name = "stale"
	if err := st.SaveSubscriptionIfCurrent(stale, now); err != ErrSubscriptionConflict {
		t.Fatalf("stale write should conflict, got %v", err)
	}
	if err := st.DeleteSubscription("s1"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSubscriptionIfCurrent(rec, now); err != ErrSubscriptionConflict {
		t.Fatalf("deleted subscription write should conflict, got %v", err)
	}
}

func TestOverridesAndScript(t *testing.T) {
	st := openTemp(t)
	if err := st.UpsertOverride(Override{Host: "Amazon.COM", Target: "PROXY"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertOverride(Override{Host: "direct.example.com", Target: "DIRECT", Type: "domain"}); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListOverrides()
	if len(list) != 2 || list[0].Host != "amazon.com" {
		t.Errorf("overrides mismatch: %+v", list)
	}
	if err := st.DeleteOverride("AMAZON.com"); err != nil {
		t.Fatal(err)
	}
	list, _ = st.ListOverrides()
	if len(list) != 1 {
		t.Errorf("override not deleted: %+v", list)
	}
	if _, err := st.GetScript(); err != nil {
		t.Fatal(err)
	}
	if err := st.SetScript("function onRoute(ctx){return 'AUTO';}"); err != nil {
		t.Fatal(err)
	}
	src, _ := st.GetScript()
	if src == "" {
		t.Errorf("script not persisted")
	}
}

func TestCacheTTLWithClock(t *testing.T) {
	st := openTemp(t)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	st.SetClock(func() time.Time { return now })

	// direct cache: 24h
	if err := st.CacheSet(CacheEntry{Host: "Direct.Example.com", Decision: "DIRECT", Reason: "direct-ok", ExpiresAt: now.Add(24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	// proxy timeout cache: 30m
	if err := st.CacheSet(CacheEntry{Host: "slow.example.com", Decision: "PROXY", Reason: "stagger-timeout", ExpiresAt: now.Add(30 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	// proxy blocked cache: 7d
	if err := st.CacheSet(CacheEntry{Host: "blocked.example.com", Decision: "PROXY", Reason: "direct-blocked", ExpiresAt: now.Add(7 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}

	if e, ok, _ := st.CacheGet("direct.example.com"); !ok || e.Decision != "DIRECT" {
		t.Errorf("direct cache should hit: %+v %v", e, ok)
	}
	now = now.Add(29 * time.Minute)
	if _, ok, _ := st.CacheGet("slow.example.com"); !ok {
		t.Errorf("30m cache should still be valid at 29m")
	}
	now = now.Add(2 * time.Minute)
	if _, ok, _ := st.CacheGet("slow.example.com"); ok {
		t.Errorf("30m cache should expire at 31m")
	}
	if e, ok, _ := st.CacheGet("direct.example.com"); !ok || e.Decision != "DIRECT" {
		t.Errorf("24h cache should still be valid")
	}
	now = now.Add(24 * time.Hour)
	if _, ok, _ := st.CacheGet("direct.example.com"); ok {
		t.Errorf("24h cache should expire after 24h")
	}
	if _, ok, _ := st.CacheGet("blocked.example.com"); !ok {
		t.Errorf("7d cache should still be valid after ~24h")
	}
	now = now.Add(6 * 24 * time.Hour)
	if _, ok, _ := st.CacheGet("blocked.example.com"); ok {
		t.Errorf("7d cache should expire after 7d")
	}

	removed, err := st.CachePrune()
	if err != nil || removed != 3 {
		t.Errorf("CachePrune = %d, %v; want 3 entries removed", removed, err)
	}
	if list, _ := st.CacheList(); len(list) != 0 {
		t.Errorf("cache list should be empty after prune: %+v", list)
	}
}

func TestDirtyFlagAndGuardState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vane.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if df, _ := st.GetDirtyFlag(); df != nil {
		t.Errorf("new store should have no dirty flag")
	}
	df := DirtyFlag{
		State: platform.SystemProxyState{Backend: "windows", Raw: map[string]string{"ProxyEnable": "0", "ProxyServer": platform.AbsentMarker}},
		Addr:  "127.0.0.1:7890",
	}
	if err := st.SetDirtyFlag(df); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	st2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	got, err := st2.GetDirtyFlag()
	if err != nil || got == nil {
		t.Fatalf("dirty flag should persist across reopen: %v", err)
	}
	if got.State.Backend != "windows" || got.State.Raw["ProxyServer"] != platform.AbsentMarker || got.Addr != "127.0.0.1:7890" {
		t.Errorf("dirty flag content mismatch: %+v", got)
	}
	if err := st2.ClearDirtyFlag(); err != nil {
		t.Fatal(err)
	}
	if got, _ := st2.GetDirtyFlag(); got != nil {
		t.Errorf("dirty flag not cleared")
	}

	gs := guard.State{PresetEnabled: map[string]bool{"cloudflare-tunnel": false}}
	if err := st2.SaveGuardState(gs); err != nil {
		t.Fatal(err)
	}
	loaded, err := st2.GetGuardState()
	if err != nil || loaded.PresetEnabled["cloudflare-tunnel"] != false {
		t.Errorf("guard state mismatch: %+v %v", loaded, err)
	}
}

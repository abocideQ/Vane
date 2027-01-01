package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorilla/websocket"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"

	"vane/core/mode"
	"vane/core/platform"
	"vane/core/store"
	"vane/core/update"
)

type fakePlatform struct {
	mu           sync.Mutex
	state        platform.SystemProxyState
	setAddr      string
	setCalled    int
	restoreCount int
	restored     *platform.SystemProxyState
	cleared      int
	elevated     bool
	tunReady     bool
	autoStart    bool
	elevateCalls int
}

func newFakePlatform() *fakePlatform {
	return &fakePlatform{
		state: platform.SystemProxyState{
			Backend: "fake",
			Raw:     map[string]string{"ProxyEnable": "0", "ProxyServer": platform.AbsentMarker},
		},
		tunReady: true,
	}
}

func (f *fakePlatform) Name() string { return "fake" }
func (f *fakePlatform) GetSystemProxy() (platform.SystemProxyState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw := map[string]string{}
	for k, v := range f.state.Raw {
		raw[k] = v
	}
	return platform.SystemProxyState{Backend: f.state.Backend, Raw: raw}, nil
}
func (f *fakePlatform) SetSystemProxy(addr string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setAddr = addr
	f.setCalled++
	return nil
}
func (f *fakePlatform) RestoreSystemProxy(state platform.SystemProxyState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := platform.SystemProxyState{Backend: state.Backend, Raw: map[string]string{}}
	for k, v := range state.Raw {
		cp.Raw[k] = v
	}
	f.restored = &cp
	f.restoreCount++
	return nil
}
func (f *fakePlatform) ClearSystemProxy() error {
	f.mu.Lock()
	f.cleared++
	f.mu.Unlock()
	return nil
}
func (f *fakePlatform) IsElevated() bool { return f.elevated }
func (f *fakePlatform) CheckTunPrivilege(bin string) (bool, string) {
	if f.tunReady {
		return true, "fake-tun-ready"
	}
	return false, "fake-tun-not-ready"
}
func (f *fakePlatform) GrantTunPrivilege(bin string) error { return nil }
func (f *fakePlatform) RequestElevation() error {
	f.mu.Lock()
	f.elevateCalls++
	f.mu.Unlock()
	return nil
}
func (f *fakePlatform) SetAutoStart(enabled bool, exe string) error {
	f.mu.Lock()
	f.autoStart = enabled
	f.mu.Unlock()
	return nil
}
func (f *fakePlatform) IsAutoStart(exe string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.autoStart
}

func newTestApp(t *testing.T, fp platform.Platform) *App {
	t.Helper()
	t.Setenv("VANE_DISABLE_UPDATE_CHECK", "1")
	app, err := NewApp(Options{
		DataDir:    t.TempDir(),
		MihomoPath: filepath.Join(t.TempDir(), "missing-mihomo-binary"),
		Platform:   fp,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	if err := app.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = app.Shutdown(ctx)
	})
	return app
}

type apiClient struct {
	t   *testing.T
	ts  *httptest.Server
	app *App
}

func newAPIClient(t *testing.T, app *App) *apiClient {
	srv := NewServer(app, nil)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &apiClient{t: t, ts: ts, app: app}
}

func (c *apiClient) req(method, path string, body any) (int, []byte) {
	c.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.ts.URL+path, rdr)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Vane-Token", c.app.APIToken())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func (c *apiClient) mustOK(method, path string, body any, out any) {
	c.t.Helper()
	code, data := c.req(method, path, body)
	if code < 200 || code >= 300 {
		c.t.Fatalf("%s %s -> %d: %s", method, path, code, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			c.t.Fatalf("%s %s decode: %v (%s)", method, path, err, data)
		}
	}
}

func TestHTTPAPIPipelineWithoutKernel(t *testing.T) {
	fp := newFakePlatform()
	app := newTestApp(t, fp)
	c := newAPIClient(t, app)

	// health & status
	var health map[string]any
	c.mustOK("GET", "/api/health", nil, &health)
	if health["ok"] != true {
		t.Errorf("health: %+v", health)
	}
	var st Status
	c.mustOK("GET", "/api/status", nil, &st)
	if st.Version == "" || st.Kernel.Running || st.Takeover != store.TakeoverPortOnly {
		t.Errorf("unexpected status: %+v", st)
	}
	if !st.SmartRouter.Listening || st.SmartRouter.Addr == "" {
		t.Errorf("smart router should be listening: %+v", st.SmartRouter)
	}

	// script test: normal + dead loop timeout
	var res map[string]any
	start := time.Now()
	c.mustOK("POST", "/api/script/test", map[string]any{
		"source": `function onRoute(ctx){ if (ctx.host.endsWith("amazon.com")) return "PROXY"; return "AUTO"; }`,
		"host":   "www.amazon.com", "port": 443,
	}, &res)
	if res["decision"] != "PROXY" || res["degraded"] == true {
		t.Errorf("script test normal: %+v", res)
	}
	start = time.Now()
	c.mustOK("POST", "/api/script/test", map[string]any{
		"source": `function onRoute(ctx){ while(true){} }`, "host": "loop.example.com",
	}, &res)
	if res["decision"] != "AUTO" || res["timedOut"] != true {
		t.Errorf("script dead loop should degrade: %+v", res)
	}
	if d := time.Since(start); d > 600*time.Millisecond {
		t.Errorf("dead loop API call blocked: %v", d)
	}

	// save script, invalid script still saved with compile error
	var saveResp map[string]any
	c.mustOK("PUT", "/api/script", map[string]any{"source": `function onRoute(ctx){ return "DIRECT"; }`}, &saveResp)
	if saveResp["saved"] != true || saveResp["compileError"] != "" {
		t.Errorf("save script: %+v", saveResp)
	}
	c.mustOK("PUT", "/api/script", map[string]any{"source": `function onRoute(ctx){ broken`}, &saveResp)
	if saveResp["saved"] != true || saveResp["compileError"] == "" {
		t.Errorf("invalid script should save with compileError: %+v", saveResp)
	}
	var scriptResp map[string]any
	c.mustOK("GET", "/api/script", nil, &scriptResp)
	if !strings.Contains(scriptResp["source"].(string), "broken") {
		t.Errorf("script source not persisted: %+v", scriptResp)
	}
	// restore a valid template
	c.mustOK("PUT", "/api/script", map[string]any{"source": `function onRoute(ctx){ return "AUTO"; }`}, nil)

	// subscription paste
	content := strings.Join([]string{
		"vless://11111111-1111-1111-1111-111111111111@us.example.com:443?security=tls&sni=us.example.com#US 洛杉矶 01",
		"trojan://pw@hk.example.com:443?sni=hk.example.com#香港 IPLC 01",
	}, "\n")
	var subRec store.Subscription
	c.mustOK("POST", "/api/subscriptions", map[string]any{"name": "test-sub", "content": content, "kind": "paste"}, &subRec)
	if subRec.ID == "" || len(subRec.Nodes) != 2 {
		t.Fatalf("subscription not created: %+v", subRec)
	}
	var nodes []NodeView
	c.mustOK("GET", "/api/nodes", nil, &nodes)
	if len(nodes) != 2 {
		t.Errorf("nodes: %+v", nodes)
	}

	// custom guard process
	var gv GuardView
	c.mustOK("POST", "/api/guard/custom", map[string]any{
		"processName": "my-custom-tunnel.exe", "fakeIpBypassDomains": []string{"+.custom.test"},
		"excludeCIDRs": []string{"203.0.113.0/24"},
	}, &gv)
	if len(gv.Customs) != 1 || gv.Customs[0].ProcessName != "my-custom-tunnel.exe" {
		t.Errorf("custom guard not added: %+v", gv.Customs)
	}
	if !slices.Contains(gv.FakeIPFilter, "+.custom.test") || !slices.Contains(gv.RouteExclude, "203.0.113.0/24") {
		t.Errorf("custom guard merge missing: filter=%v exclude=%v", gv.FakeIPFilter, gv.RouteExclude)
	}
	// toggle preset off/on
	c.mustOK("PUT", "/api/guard/presets/cloudflare-tunnel", map[string]any{"enabled": false}, &gv)
	foundDisabled := false
	for _, p := range gv.Presets {
		if p.ID == "cloudflare-tunnel" && !p.Enabled {
			foundDisabled = true
		}
	}
	if !foundDisabled {
		t.Errorf("cloudflare preset should be disabled")
	}

	// override lock with PROXY:US (US region group auto-detected)
	var ov store.Override
	c.mustOK("POST", "/api/overrides", map[string]any{"host": "Amazon.com", "target": "PROXY:us"}, &ov)
	if ov.Host != "amazon.com" || ov.Target != "PROXY:US" {
		t.Errorf("override normalized wrong: %+v", ov)
	}
	var ovs []store.Override
	c.mustOK("GET", "/api/overrides", nil, &ovs)
	if len(ovs) != 1 {
		t.Errorf("overrides: %+v", ovs)
	}

	// runtime.yaml reflects nodes, guard, override
	cfgBytes, err := os.ReadFile(app.runtimePath)
	if err != nil {
		t.Fatalf("runtime.yaml not written: %v", err)
	}
	cfg := string(cfgBytes)
	for _, want := range []string{
		"mode: rule",
		"DOMAIN-SUFFIX,amazon.com,US",
		"PROCESS-NAME," + winProcOrLin("my-custom-tunnel.exe", "my-custom-tunnel") + ",DIRECT",
		"+.custom.test",
		"US 洛杉矶 01",
		"香港 IPLC 01",
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("runtime.yaml missing %q", want)
		}
	}
	if strings.Contains(cfg, "PROCESS-NAME,cloudflared") {
		t.Errorf("disabled cloudflared preset should not appear in rules")
	}

	// settings: stagger + fallback + mixed port
	var newSettings store.Settings
	c.mustOK("PUT", "/api/settings", map[string]any{"staggerMs": 220, "smartFallbackProxy": true, "mixedPort": 7899}, &newSettings)
	if newSettings.StaggerMs != 220 || !newSettings.SmartFallbackProxy || newSettings.MixedPort != 7899 {
		t.Errorf("settings not applied: %+v", newSettings)
	}
	cfgBytes, _ = os.ReadFile(app.runtimePath)
	if !strings.Contains(string(cfgBytes), "mixed-port: 7899") {
		t.Errorf("mixed port change not reflected in runtime.yaml")
	}

	// processes endpoint
	var procs []platform.ProcessInfo
	c.mustOK("GET", "/api/processes?q=", nil, &procs)
	if len(procs) == 0 {
		t.Errorf("expected at least one running process")
	}
	// logs + export
	c.mustOK("GET", "/api/logs?limit=10", nil, &[]LogEntry{})
	code, data := c.req("GET", "/api/logs/export", nil)
	if code != 200 || !strings.Contains(string(data), "[vane]") {
		t.Errorf("logs export: code=%d len=%d", code, len(data))
	}

	// delete override & subscription
	c.mustOK("DELETE", "/api/overrides?host=amazon.com", nil, nil)
	c.mustOK("GET", "/api/overrides", nil, &ovs)
	if len(ovs) != 0 {
		t.Errorf("override not deleted")
	}
	code, _ = c.req("DELETE", "/api/subscriptions/"+subRec.ID, nil)
	if code != http.StatusNoContent {
		t.Errorf("delete subscription code=%d", code)
	}
	c.mustOK("GET", "/api/nodes", nil, &nodes)
	if len(nodes) != 0 {
		t.Errorf("nodes should be empty after deleting subscription")
	}

	// free-form learning stream endpoint
	var learning []map[string]any
	c.mustOK("GET", "/api/learning?limit=10", nil, &learning)
}

func TestTakeoverSystemProxyAndDirtyRecovery(t *testing.T) {
	dir := t.TempDir()
	// Simulate a previous forced kill that left the system proxy dirty.
	st, err := store.Open(filepath.Join(dir, "vane.db"))
	if err != nil {
		t.Fatal(err)
	}
	orig := platform.SystemProxyState{Backend: "fake", Raw: map[string]string{"ProxyEnable": "1", "ProxyServer": "127.0.0.1:7890"}}
	if err := st.SetDirtyFlag(store.DirtyFlag{State: orig, Addr: "127.0.0.1:7890"}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	fp := newFakePlatform() // tun ready, kernel missing
	app, err := NewApp(Options{DataDir: dir, MihomoPath: filepath.Join(dir, "no-mihomo"), Platform: fp})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Start must have restored the stale state and cleared the dirty flag.
	fp.mu.Lock()
	if fp.restoreCount != 1 || fp.restored == nil || fp.restored.Raw["ProxyServer"] != "127.0.0.1:7890" {
		t.Errorf("stale system proxy not restored on start: count=%d restored=%+v", fp.restoreCount, fp.restored)
	}
	fp.mu.Unlock()
	if df, _ := app.store.GetDirtyFlag(); df != nil {
		t.Errorf("dirty flag should be cleared after recovery")
	}

	// system proxy takeover must fail while kernel is not running and leave no dirty flag.
	if err := app.SetTakeover(context.Background(), store.TakeoverSystemProxy); err == nil {
		t.Errorf("expected takeover system_proxy to fail without kernel")
	}
	fp.mu.Lock()
	if fp.setCalled != 0 {
		t.Errorf("system proxy should not be modified when kernel is down")
	}
	fp.mu.Unlock()
	if df, _ := app.store.GetDirtyFlag(); df != nil {
		t.Errorf("dirty flag should not remain after failed takeover")
	}

	// Simulate a successful system proxy enable, then Shutdown must restore it.
	if err := app.enableSystemProxy(7890); err != nil {
		t.Fatal(err)
	}
	fp.mu.Lock()
	setAddr := fp.setAddr
	fp.mu.Unlock()
	if setAddr != "127.0.0.1:7890" || fp.setCalled != 1 {
		t.Errorf("SetSystemProxy not called correctly: %q %d", setAddr, fp.setCalled)
	}
	if err := app.enableSystemProxy(7890); err != nil { // dirty flag already owned; re-enabling would overwrite original, ensure it keeps original
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := app.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	fp.mu.Lock()
	defer fp.mu.Unlock()
	if fp.restoreCount != 2 {
		t.Errorf("expected Shutdown to restore system proxy exactly once more, count=%d", fp.restoreCount)
	}
	if fp.restored == nil || fp.restored.Raw["ProxyEnable"] != "0" {
		t.Errorf("Shutdown restored wrong state: %+v", fp.restored)
	}
}

func TestSubscriptionAutoUpdateAndScheduler(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	current := "vless://11111111-1111-1111-1111-111111111111@a.example.com:443?security=tls&sni=a.example.com#Auto-1"
	var uiHeader string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		body := current
		ui := uiHeader
		mu.Unlock()
		if ui != "" {
			w.Header().Set("Subscription-Userinfo", ui)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer ts.Close()

	app := newTestApp(t, newFakePlatform())
	c := newAPIClient(t, app)
	ctx := context.Background()

	// Initial add with auto-update enabled.
	sub, err := app.AddSubscription(ctx, SubscriptionRequest{Name: "auto-sub", URL: ts.URL, AutoUpdate: true})
	if err != nil {
		t.Fatalf("AddSubscription: %v", err)
	}
	if len(sub.Nodes) != 1 || sub.Nodes[0].Name() != "Auto-1" || !sub.AutoUpdate {
		t.Fatalf("unexpected subscription: %+v", sub)
	}

	// Not due yet -> no fetch.
	app.refreshDueSubscriptions(ctx, time.Now().Add(time.Hour), subscriptionAutoUpdateInterval)
	mu.Lock()
	h1 := hits
	mu.Unlock()
	if h1 != 1 {
		t.Errorf("not due subscription should not be refreshed, hits=%d", h1)
	}

	// Disable auto-update via API; even after 24h it must not refresh.
	var rec store.Subscription
	c.mustOK("PUT", "/api/subscriptions/"+sub.ID+"/auto-update", map[string]any{"autoUpdate": false}, &rec)
	if rec.AutoUpdate {
		t.Errorf("autoUpdate should be false")
	}
	mu.Lock()
	current = "vless://22222222-2222-2222-2222-222222222222@b.example.com:443?security=tls&sni=b.example.com#Auto-2"
	uiHeader = "upload=10; download=20; total=1000; expire=1900000000"
	mu.Unlock()
	app.refreshDueSubscriptions(ctx, time.Now().Add(48*time.Hour), subscriptionAutoUpdateInterval)
	mu.Lock()
	h2 := hits
	mu.Unlock()
	if h2 != 1 {
		t.Errorf("disabled auto-update should not refresh, hits=%d", h2)
	}

	// Re-enable and make it due -> fetch new content and userinfo.
	c.mustOK("PUT", "/api/subscriptions/"+sub.ID+"/auto-update", map[string]any{"autoUpdate": true}, &rec)
	if !rec.AutoUpdate {
		t.Errorf("autoUpdate should be true")
	}
	app.refreshDueSubscriptions(ctx, time.Now().Add(48*time.Hour), subscriptionAutoUpdateInterval)
	mu.Lock()
	h3 := hits
	mu.Unlock()
	if h3 != 2 {
		t.Fatalf("due subscription should refresh once, hits=%d", h3)
	}
	got, err := app.store.GetSubscription(sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Nodes) != 1 || got.Nodes[0].Name() != "Auto-2" {
		t.Errorf("refreshed nodes wrong: %+v", got.Nodes)
	}
	if got.UserInfo == nil || got.UserInfo.Total != 1000 || got.UserInfo.Download != 20 {
		t.Errorf("userinfo not refreshed: %+v", got.UserInfo)
	}
	// Runtime config must contain the refreshed node.
	cfgBytes, err := os.ReadFile(app.runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfgBytes), "Auto-2") || strings.Contains(string(cfgBytes), "Auto-1") {
		t.Errorf("runtime.yaml not regenerated after scheduled refresh")
	}

	// Non-URL subscription cannot enable auto-update.
	paste, err := app.AddSubscription(ctx, SubscriptionRequest{Name: "paste", Content: "trojan://pw@c.example.com:443#Paste-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.SetSubscriptionAutoUpdate(paste.ID, true); err == nil {
		t.Errorf("expected error enabling auto-update on paste subscription")
	}
}

func TestGuardPresetsHotUpdateAPI(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	c := newAPIClient(t, app)
	winProc, linProc := "hot-x.exe", "hot-x"
	if runtime.GOOS != "windows" {
		winProc, linProc = "hot-x.exe", "hot-x"
	}
	presets := []map[string]any{
		{
			"id": "hot-x", "name": "Hot X", "category": "tunnel", "enabledByDefault": true,
			"processes":           map[string]any{"windows": []string{winProc}, "linux": []string{linProc}},
			"fakeIpBypassDomains": []string{"+.hotx.test"},
			"excludeCIDRs":        []string{"198.51.100.0/24"},
		},
	}
	// Raw array payload.
	var gv GuardView
	c.mustOK("PUT", "/api/guard/presets", presets, &gv)
	if len(gv.Presets) != 1 || gv.Presets[0].ID != "hot-x" || !gv.Presets[0].Enabled {
		t.Fatalf("presets not replaced: %+v", gv.Presets)
	}
	if !slices.Contains(gv.FakeIPFilter, "+.hotx.test") || !slices.Contains(gv.Processes, winProcOrLin(winProc, linProc)) {
		t.Errorf("hot preset not merged: processes=%v filter=%v", gv.Processes, gv.FakeIPFilter)
	}
	cfgBytes, _ := os.ReadFile(app.runtimePath)
	cfg := string(cfgBytes)
	if !strings.Contains(cfg, "+.hotx.test") || !strings.Contains(cfg, "PROCESS-NAME,"+winProcOrLin(winProc, linProc)+",DIRECT") {
		t.Errorf("runtime.yaml missing hot-updated preset rules")
	}
	if strings.Contains(cfg, "cloudflared") {
		t.Errorf("old presets should be replaced after hot update")
	}

	// {"presets": [...]} wrapper payload.
	wrapped := map[string]any{"presets": []map[string]any{
		{
			"id": "wrapped-y", "name": "Wrapped Y", "category": "mesh", "enabledByDefault": false,
			"processes":           map[string]any{"windows": []string{"wy.exe"}, "linux": []string{"wy"}},
			"fakeIpBypassDomains": []string{"+.wy.test"},
			"excludeCIDRs":        []string{},
		},
	}}
	c.mustOK("PUT", "/api/guard/presets", wrapped, &gv)
	if len(gv.Presets) != 1 || gv.Presets[0].ID != "wrapped-y" || gv.Presets[0].Enabled {
		t.Errorf("wrapped preset update failed: %+v", gv.Presets)
	}
	if slices.Contains(gv.FakeIPFilter, "+.wy.test") {
		t.Errorf("disabled-by-default hot preset should not be in filter")
	}

	// Invalid payload rejected and previous presets kept.
	code, _ := c.req("PUT", "/api/guard/presets", []map[string]any{{"id": ""}})
	if code < 400 {
		t.Errorf("invalid preset payload should be rejected, got %d", code)
	}
	var guardNow GuardView
	c.mustOK("GET", "/api/guard", nil, &guardNow)
	if len(guardNow.Presets) != 1 || guardNow.Presets[0].ID != "wrapped-y" {
		t.Errorf("previous presets should survive rejected update: %+v", guardNow.Presets)
	}
}

func winProcOrLin(winProc, linProc string) string {
	if runtime.GOOS == "windows" {
		return winProc
	}
	return linProc
}

func TestAPISecurityCORSOriginAndToken(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	token := app.APIToken()
	if len(token) < 32 {
		t.Fatalf("expected a strong random API token, got len=%d", len(token))
	}
	srv := NewServer(app, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	client := &http.Client{}

	do := func(method, path, origin, tok string, preflight bool) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if tok != "" {
			req.Header.Set("X-Vane-Token", tok)
		}
		if preflight {
			req.Header.Set("Access-Control-Request-Method", "PUT")
			req.Header.Set("Access-Control-Request-Headers", "content-type,x-vane-token")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(body)
	}

	// 1. Allowed preflight from Wails WebView origin (no token required for OPTIONS).
	for _, origin := range []string{"http://wails.localhost", "https://wails.localhost", "wails://wails", "http://127.0.0.1:5173", "http://localhost:17890"} {
		resp, body := do("OPTIONS", "/api/mode", origin, "", true)
		if resp.StatusCode != http.StatusNoContent {
			t.Errorf("preflight from %s: status=%d body=%s", origin, resp.StatusCode, body)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != origin {
			t.Errorf("preflight from %s: ACAO=%q", origin, got)
		}
		if !strings.Contains(strings.ToLower(resp.Header.Get("Access-Control-Allow-Headers")), "x-vane-token") {
			t.Errorf("preflight from %s: ACAH missing X-Vane-Token: %q", origin, resp.Header.Get("Access-Control-Allow-Headers"))
		}
		if !strings.Contains(resp.Header.Get("Access-Control-Allow-Methods"), "PUT") {
			t.Errorf("preflight from %s: ACAM missing PUT", origin)
		}
	}

	// 2. Malicious public origins are rejected and never get CORS headers.
	for _, origin := range []string{"https://evil.example", "http://evil.example:7890", "null", "file://"} {
		resp, _ := do("OPTIONS", "/api/mode", origin, "", true)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("evil preflight %s: status=%d want 403", origin, resp.StatusCode)
		}
		if resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("evil origin %s must not receive ACAO", origin)
		}
		resp, _ = do("GET", "/api/status", origin, token, false)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("evil GET %s with token should still be 403, got %d", origin, resp.StatusCode)
		}
	}

	// 3. Missing / wrong token -> 401, even from allowed origins.
	for _, tok := range []string{"", "wrong-token"} {
		resp, _ := do("GET", "/api/status", "http://127.0.0.1:17890", tok, false)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("token %q: status=%d want 401", tok, resp.StatusCode)
		}
		resp, _ = do("PUT", "/api/mode", "http://wails.localhost", tok, false)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("PUT with token %q should be 401, got %d", tok, resp.StatusCode)
		}
	}

	// 4. Valid token + allowed origin -> 200 with echoed ACAO.
	resp, _ := do("GET", "/api/status", "http://wails.localhost", token, false)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "http://wails.localhost" {
		t.Errorf("authorized cross-origin request failed: status=%d ACAO=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}

	// 5. Server.Start() must mount the secured Handler (not the bare mux).
	live := NewServer(app, nil)
	if err := live.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = live.Shutdown(ctx)
	}()
	req, _ := http.NewRequest("OPTIONS", "http://"+live.Addr()+"/api/mode", nil)
	req.Header.Set("Origin", "http://wails.localhost")
	req.Header.Set("Access-Control-Request-Method", "PUT")
	liveResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	liveResp.Body.Close()
	if liveResp.StatusCode != http.StatusNoContent || liveResp.Header.Get("Access-Control-Allow-Origin") != "http://wails.localhost" {
		t.Errorf("Start() is not serving Handler middleware: status=%d ACAO=%q", liveResp.StatusCode, liveResp.Header.Get("Access-Control-Allow-Origin"))
	}
	// And unauthenticated request to the live server is 401.
	liveResp, err = client.Get("http://" + live.Addr() + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	liveResp.Body.Close()
	if liveResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("live server should require token, got %d", liveResp.StatusCode)
	}
}

func TestElevationGracefulShutdownAndHooks(t *testing.T) {
	fp := newFakePlatform()
	exitCh := make(chan int, 1)
	app, err := NewApp(Options{
		DataDir:    t.TempDir(),
		MihomoPath: filepath.Join(t.TempDir(), "missing-mihomo"),
		Platform:   fp,
		ExitFunc:   func(code int) { exitCh <- code },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	hookCalled := make(chan struct{}, 1)
	app.AddShutdownHook(func(ctx context.Context) {
		select {
		case hookCalled <- struct{}{}:
		default:
		}
	})
	if err := app.RequestElevation(); err != nil {
		t.Fatalf("RequestElevation: %v", err)
	}
	if fp.elevateCalls != 1 {
		t.Errorf("elevation not requested from platform")
	}
	select {
	case code := <-exitCh:
		if code != 0 {
			t.Errorf("exit code=%d want 0", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("old instance did not exit after elevation")
	}
	select {
	case <-hookCalled:
	default:
		t.Errorf("shutdown hook was not invoked before exit")
	}
	// Store / kernel must be released: a new App must be able to acquire the
	// same data directory immediately (simulating the elevated instance).
	app2, err := NewApp(Options{DataDir: app.DataDir(), MihomoPath: filepath.Join(t.TempDir(), "missing-mihomo"), Platform: newFakePlatform()})
	if err != nil {
		t.Fatalf("new elevated instance could not open store after old shutdown: %v", err)
	}
	_ = app2.store.Close()
}

func TestTakeoverTunRequiresPrivilege(t *testing.T) {
	fp := newFakePlatform()
	fp.tunReady = false
	app := newTestApp(t, fp)
	ctx := context.Background()
	err := app.SetTakeover(ctx, store.TakeoverTun)
	if err == nil || !strings.Contains(err.Error(), "fake-tun-not-ready") {
		t.Fatalf("expected privilege error, got %v", err)
	}
	st := app.Status(ctx)
	if st.Takeover != store.TakeoverPortOnly {
		t.Errorf("takeover should remain port_only, got %s", st.Takeover)
	}
	cfgBytes, err := os.ReadFile(app.runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfgBytes), "\ntun:\n") {
		t.Errorf("tun section must not be enabled without privilege")
	}
}

func TestSystemProxyPortChangeRefreshesSystemProxy(t *testing.T) {
	fp := newFakePlatform()
	app := newTestApp(t, fp)
	ctx := context.Background()

	// Simulate an active system-proxy takeover on port 7890.
	if err := app.enableSystemProxy(7890); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.settings.Takeover = store.TakeoverSystemProxy
	current := app.settings
	app.mu.Unlock()
	if err := app.store.SaveSettings(current); err != nil {
		t.Fatal(err)
	}

	newPort := 7891
	updated, err := app.UpdateSettings(ctx, SettingsPatch{MixedPort: &newPort})
	if err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if updated.MixedPort != 7891 {
		t.Errorf("mixedPort=%d want 7891", updated.MixedPort)
	}
	fp.mu.Lock()
	addr := fp.setAddr
	calls := fp.setCalled
	fp.mu.Unlock()
	if addr != "127.0.0.1:7891" {
		t.Errorf("system proxy not refreshed to new port: addr=%q", addr)
	}
	if calls != 2 {
		t.Errorf("expected SetSystemProxy called twice (init + port change), got %d", calls)
	}
	df, err := app.store.GetDirtyFlag()
	if err != nil || df == nil {
		t.Fatalf("dirty flag missing: %v", err)
	}
	if df.Addr != "127.0.0.1:7891" {
		t.Errorf("dirty flag Addr=%q want 127.0.0.1:7891", df.Addr)
	}
	// The original pre-takeover state must remain intact for later restore.
	if df.State.Raw["ProxyEnable"] != "0" {
		t.Errorf("original proxy state was overwritten: %+v", df.State.Raw)
	}
}

func makeQRDataURL(t *testing.T, content string) (dataURL string, rawBase64 string) {
	t.Helper()
	bm, err := qrcode.NewQRCodeWriter().Encode(content, gozxing.BarcodeFormat_QR_CODE, 320, 320, nil)
	if err != nil {
		t.Fatalf("encode QR: %v", err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, bm); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	raw := base64.StdEncoding.EncodeToString(buf.Bytes())
	return "data:image/png;base64," + raw, raw
}

func TestDecodeQRImageAPI(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	c := newAPIClient(t, app)

	const payload = "https://example.com/subscribe?token=qr123"
	dataURL, rawB64 := makeQRDataURL(t, payload)
	var resp struct {
		Text string `json:"text"`
	}
	// Data URL upload
	c.mustOK("POST", "/api/qr/decode", map[string]any{"image": dataURL}, &resp)
	if resp.Text != payload {
		t.Errorf("decoded text = %q, want %q", resp.Text, payload)
	}
	// Raw base64 upload (no data: prefix)
	resp.Text = ""
	c.mustOK("POST", "/api/qr/decode", map[string]any{"image": rawB64}, &resp)
	if resp.Text != payload {
		t.Errorf("raw base64 decoded text = %q, want %q", resp.Text, payload)
	}
	// A share-link payload works as well
	share := "trojan://pw@qr.example.com:443?sni=qr.example.com#QR-Node"
	shareURL, _ := makeQRDataURL(t, share)
	c.mustOK("POST", "/api/qr/decode", map[string]any{"image": shareURL}, &resp)
	if resp.Text != share {
		t.Errorf("share link decoded text = %q, want %q", resp.Text, share)
	}

	// Invalid base64 -> 400
	if code, _ := c.req("POST", "/api/qr/decode", map[string]any{"image": "not-base64!!!"}); code != http.StatusBadRequest {
		t.Errorf("invalid base64 status=%d want 400", code)
	}
	// Valid PNG without any QR code -> 400 with friendly message
	white := image.NewNRGBA(image.Rect(0, 0, 48, 48))
	for i := range white.Pix {
		white.Pix[i] = 255
	}
	white.SetNRGBA(0, 0, color.NRGBA{255, 255, 255, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, white); err != nil {
		t.Fatal(err)
	}
	code, body := c.req("POST", "/api/qr/decode", map[string]any{"image": "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())})
	if code != http.StatusBadRequest || !strings.Contains(string(body), "二维码识别失败") {
		t.Errorf("blank image: status=%d body=%s", code, body)
	}
	// Missing token -> 401 (middleware applies to the new endpoint too)
	srv := NewServer(app, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/api/qr/decode", strings.NewReader(`{"image":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	noAuth, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	noAuth.Body.Close()
	if noAuth.StatusCode != http.StatusUnauthorized {
		t.Errorf("qr decode without token status=%d want 401", noAuth.StatusCode)
	}
}

func TestWebSocketBroadcast(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	srv := NewServer(app, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	// Missing token must be rejected before the WebSocket upgrade.
	if _, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/api/ws", nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("websocket without token should return 401, resp=%v err=%v", resp, err)
	}
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/ws?token=" + app.APIToken()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close()
	// wait for subscription registration
	deadline := time.Now().Add(2 * time.Second)
	for app.events.ClientCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	app.Logs().Infof("ws-hello-message")
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	got := false
	for i := 0; i < 5; i++ {
		_, data, err := conn.ReadMessage()
		if err != nil {
			break
		}
		var ev Event
		if json.Unmarshal(data, &ev) == nil && ev.Type == "log" {
			if strings.Contains(string(data), "ws-hello-message") {
				got = true
				break
			}
		}
	}
	if !got {
		t.Errorf("did not receive log event over websocket")
	}
}

func TestStaticSPAFallback(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	static := fstest.MapFS{
		"index.html":  &fstest.MapFile{Data: []byte("<html>vane-ui</html>")},
		"assets/a.js": &fstest.MapFile{Data: []byte("console.log(1)")},
	}
	srv := NewServer(app, static)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/some/client/route")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "vane-ui") {
		t.Errorf("SPA fallback failed: %s", b)
	}
	// index.html must carry the per-process API token for the same-origin UI.
	if !strings.Contains(string(b), "__VANE_TOKEN__") || !strings.Contains(string(b), app.APIToken()) {
		t.Errorf("index.html does not inject API token")
	}
	resp, _ = http.Get(ts.URL + "/assets/a.js")
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "console.log(1)" {
		t.Errorf("static asset not served: %q", b)
	}
}

func testReleaseAssetName() string {
	switch runtime.GOOS {
	case "windows":
		return "vane-windows-" + runtime.GOARCH + ".zip"
	case "linux":
		if strings.HasPrefix(runtime.GOARCH, "arm") || runtime.GOARCH == "aarch64" {
			return "vane-linux-" + runtime.GOARCH + ".deb"
		}
		return "vane-linux-" + runtime.GOARCH + ".AppImage"
	default:
		return "vane-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz"
	}
}

func TestPickFileAPI(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	c := newAPIClient(t, app)

	// Without a desktop picker hook the frontend falls back to <input type=file>.
	if code, _ := c.req("POST", "/api/file/pick", map[string]string{"kind": "image"}); code != http.StatusNotImplemented {
		t.Fatalf("expected 501 without picker, got %d", code)
	}

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "qr.png")
	imgData := []byte("\x89PNG\r\n\x1a\nfake-png-data")
	if err := os.WriteFile(imgPath, imgData, 0o600); err != nil {
		t.Fatal(err)
	}
	textPath := filepath.Join(dir, "sub.txt")
	if err := os.WriteFile(textPath, []byte("vless://example"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.SetFilePicker(func(_ context.Context, kind string) (string, error) {
		switch kind {
		case "image":
			return imgPath, nil
		case "text":
			return textPath, nil
		default:
			return "", errors.New("unsupported kind")
		}
	})

	var picked PickedFile
	c.mustOK("POST", "/api/file/pick", map[string]string{"kind": "image"}, &picked)
	if picked.Name != "qr.png" || picked.Canceled || !strings.HasPrefix(picked.DataURL, "data:image/png;base64,") {
		t.Fatalf("unexpected image pick: %+v", picked)
	}
	c.mustOK("POST", "/api/file/pick", map[string]string{"kind": "text"}, &picked)
	if picked.Name != "sub.txt" || picked.Text != "vless://example" {
		t.Fatalf("unexpected text pick: %+v", picked)
	}

	app.SetFilePicker(func(_ context.Context, _ string) (string, error) { return "", nil })
	var canceled PickedFile
	c.mustOK("POST", "/api/file/pick", map[string]string{"kind": "image"}, &canceled)
	if !canceled.Canceled || canceled.Name != "" || canceled.DataURL != "" {
		t.Fatalf("unexpected canceled result: %+v", canceled)
	}
	if code, _ := c.req("POST", "/api/file/pick", map[string]string{"kind": "binary"}); code != http.StatusBadRequest {
		t.Errorf("invalid kind should return 400, got %d", code)
	}
}

func TestUpdateCheckAPI(t *testing.T) {
	payload := []byte("vane-update-package")
	assetName := testReleaseAssetName()
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/Vane/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v9.9.9",
				"name":         "Vane v9.9.9",
				"body":         "测试更新内容",
				"html_url":     "https://example.com/releases/tag/v9.9.9",
				"published_at": "2027-01-02T00:00:00Z",
				"assets": []map[string]any{
					{"name": assetName, "size": len(payload), "browser_download_url": ts.URL + "/download/" + assetName},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	t.Setenv("VANE_UPDATE_API_BASE", ts.URL)
	t.Setenv("VANE_UPDATE_REPO", "acme/Vane")
	fp := newFakePlatform()
	app := newTestApp(t, fp)
	c := newAPIClient(t, app)

	var info update.Info
	c.mustOK("GET", "/api/update", nil, &info)
	if info.Checked || info.CurrentVersion != app.Version() {
		t.Fatalf("unexpected initial update info: %+v", info)
	}
	c.mustOK("POST", "/api/update/check", nil, &info)
	if !info.Checked || !info.HasUpdate || info.LatestVersion != "v9.9.9" {
		t.Fatalf("unexpected check result: %+v", info)
	}
	if info.RecommendedAsset != assetName || len(info.Assets) != 1 {
		t.Fatalf("unexpected assets: %+v", info)
	}
	var st Status
	c.mustOK("GET", "/api/status", nil, &st)
	if !st.UpdateAvailable || st.LatestVersion != "v9.9.9" {
		t.Fatalf("status should advertise update: %+v", st)
	}
	if code, _ := c.req("POST", "/api/update/open", map[string]string{"url": "https://evil.example/"}); code != http.StatusBadRequest {
		t.Errorf("unexpected URL should be rejected, got %d", code)
	}
	var dl struct {
		Path  string `json:"path"`
		Asset string `json:"asset"`
	}
	c.mustOK("POST", "/api/update/download", map[string]string{"asset": assetName}, &dl)
	if dl.Asset != assetName || !strings.HasPrefix(dl.Path, filepath.Join(app.dataDir, "updates")) {
		t.Fatalf("unexpected download result: %+v", dl)
	}
	data, err := os.ReadFile(dl.Path)
	if err != nil || string(data) != string(payload) {
		t.Fatalf("downloaded file mismatch: err=%v data=%q", err, data)
	}
	if code, _ := c.req("POST", "/api/update/download", map[string]string{"asset": "../evil"}); code != http.StatusBadGateway && code != http.StatusBadRequest {
		t.Errorf("unknown asset should fail, got %d", code)
	}
}

func TestPowerMasterSwitch(t *testing.T) {
	plat := newFakePlatform()
	plat.tunReady = false
	app := newTestApp(t, plat)

	// Without a running kernel, enabling power must fail cleanly.
	c := newAPIClient(t, app)
	code, _ := c.req("PUT", "/api/power", map[string]bool{"enabled": true})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 when kernel is not running, got %d", code)
	}

	// Simulate active system proxy takeover, then turn master switch OFF:
	// it must restore the system proxy, switch to port_only + direct and remember LastTakeover.
	app.mu.Lock()
	app.settings.Takeover = store.TakeoverSystemProxy
	app.settings.Mode = string(mode.Global)
	app.mu.Unlock()
	_ = app.store.SaveSettings(app.settingsSnapshot())
	_ = app.enableSystemProxy(7890)

	var offRes PowerResult
	c.mustOK("PUT", "/api/power", map[string]bool{"enabled": false}, &offRes)
	if offRes.Powered || offRes.Takeover != store.TakeoverPortOnly || offRes.Mode != mode.Direct {
		t.Fatalf("power off unexpected result: %+v", offRes)
	}
	st := app.settingsSnapshot()
	if st.LastTakeover != store.TakeoverSystemProxy {
		t.Errorf("expected LastTakeover=system_proxy, got %q", st.LastTakeover)
	}
}

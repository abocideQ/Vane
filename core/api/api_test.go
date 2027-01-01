package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorilla/websocket"

	"vane/core/platform"
	"vane/core/store"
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
func (f *fakePlatform) RequestElevation() error            { return nil }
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
		"PROCESS-NAME,my-custom-tunnel.exe,DIRECT",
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

func TestWebSocketBroadcast(t *testing.T) {
	app := newTestApp(t, newFakePlatform())
	srv := NewServer(app, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/ws"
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
	resp, _ = http.Get(ts.URL + "/assets/a.js")
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "console.log(1)" {
		t.Errorf("static asset not served: %q", b)
	}
}

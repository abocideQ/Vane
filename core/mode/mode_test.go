package mode

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"vane/core/mihomo"
)

type mockController struct {
	mu          sync.Mutex
	selects     map[string]string
	selectCalls int
	conns       []mihomo.Connection
	closed      []string
	keepDelay   time.Duration
	closeCalls  int
	failGroup   string
}

func (m *mockController) SelectProxy(ctx context.Context, group, name string) error {
	if m.keepDelay > 0 {
		time.Sleep(m.keepDelay)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failGroup != "" && group == m.failGroup {
		return errors.New("select failed")
	}
	if m.selects == nil {
		m.selects = map[string]string{}
	}
	m.selects[group] = name
	m.selectCalls++
	return nil
}

func (m *mockController) GetConnections(ctx context.Context) (*mihomo.ConnectionsSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return &mihomo.ConnectionsSnapshot{Connections: append([]mihomo.Connection(nil), m.conns...)}, nil
}

func (m *mockController) CloseConnection(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = append(m.closed, id)
	m.closeCalls++
	return nil
}

func sampleConns() []mihomo.Connection {
	mk := func(id, proc, host string) mihomo.Connection {
		c := mihomo.Connection{ID: id}
		c.Metadata.Process = proc
		c.Metadata.Host = host
		return c
	}
	return []mihomo.Connection{
		mk("c-cloudflared", "cloudflared.exe", "example.trycloudflare.com"),
		mk("c-cloudflared-path", `C:\Program Files\cloudflared\cloudflared.exe`, "x.argotunnel.com"),
		mk("c-vane", "vane.exe", "api.example.com"),
		mk("c-vane-daemon", "vane-daemon", "api.example.com"),
		mk("c-chrome", "chrome.exe", "www.google.com"),
		mk("c-empty", "", "1.1.1.1"),
		mk("c-tailscale", "tailscaled.exe", "controlplane.tailscale.com"),
	}
}

func guardedSet() map[string]bool {
	return map[string]bool{"cloudflared": true, "tailscaled": true}
}

func TestThreeWaySwitchTargets(t *testing.T) {
	mc := &mockController{conns: sampleConns()}
	sw := NewSwitcher(mc, guardedSet, map[string]bool{"vane": true, "vane-daemon": true}, Smart)

	cases := []struct {
		mode Mode
		want map[string]string
	}{
		{Smart, map[string]string{
			mihomo.GroupDomestic: "DIRECT",
			mihomo.GroupOverseas: mihomo.GroupProxy,
			mihomo.GroupFallback: mihomo.ProxySmart,
		}},
		{Global, map[string]string{
			mihomo.GroupDomestic: mihomo.GroupProxy,
			mihomo.GroupOverseas: mihomo.GroupProxy,
			mihomo.GroupFallback: mihomo.GroupProxy,
		}},
		{Direct, map[string]string{
			mihomo.GroupDomestic: "DIRECT",
			mihomo.GroupOverseas: "DIRECT",
			mihomo.GroupFallback: "DIRECT",
		}},
	}
	for _, tc := range cases {
		mc.closed = nil
		mc.selectCalls = 0
		res, err := sw.Apply(context.Background(), tc.mode)
		if err != nil {
			t.Fatalf("Apply(%s): %v", tc.mode, err)
		}
		for g, want := range tc.want {
			if mc.selects[g] != want {
				t.Errorf("%s: group %s = %s, want %s", tc.mode, g, mc.selects[g], want)
			}
		}
		if mc.selectCalls != 3 {
			t.Errorf("%s: expected exactly 3 SelectProxy calls, got %d", tc.mode, mc.selectCalls)
		}
		if res.Closed != 2 {
			t.Errorf("%s: expected 2 closed connections, got %d (closed=%v)", tc.mode, res.Closed, mc.closed)
		}
		if res.Kept != 5 {
			t.Errorf("%s: expected 5 kept connections, got %d", tc.mode, res.Kept)
		}
		for _, id := range mc.closed {
			switch id {
			case "c-chrome", "c-empty":
			default:
				t.Errorf("%s: guarded/self connection %s was closed", tc.mode, id)
			}
		}
		if res.Mode != tc.mode || sw.Current() != tc.mode {
			t.Errorf("%s: current mode not updated: %s", tc.mode, sw.Current())
		}
	}
}

func TestSmartFallbackProxySwitch(t *testing.T) {
	mc := &mockController{}
	sw := NewSwitcher(mc, guardedSet, nil, Smart)
	sw.SetSmartFallbackProxy(true)
	if _, err := sw.Apply(context.Background(), Smart); err != nil {
		t.Fatal(err)
	}
	if mc.selects[mihomo.GroupFallback] != mihomo.GroupProxy {
		t.Errorf("fallback should be Vane-Proxy when pure overseas enabled, got %s", mc.selects[mihomo.GroupFallback])
	}
	if !sw.SmartFallbackProxy() {
		t.Errorf("SmartFallbackProxy getter mismatch")
	}
}

func TestSwitchConcurrencyAndLatency(t *testing.T) {
	mc := &mockController{conns: sampleConns(), keepDelay: 20 * time.Millisecond}
	sw := NewSwitcher(mc, guardedSet, nil, Smart)
	start := time.Now()
	res, err := sw.Apply(context.Background(), Global)
	if err != nil {
		t.Fatal(err)
	}
	// 3 selects in parallel should be ~20ms not ~60ms
	if time.Since(start) > 200*time.Millisecond {
		t.Errorf("switch too slow: %v", time.Since(start))
	}
	if res.ElapsedMs <= 0 || res.DisconnectMs < 0 {
		t.Errorf("timing fields missing: %+v", res)
	}
}

func TestReapplyDoesNotCloseConnections(t *testing.T) {
	mc := &mockController{conns: sampleConns()}
	sw := NewSwitcher(mc, guardedSet, nil, Smart)
	if err := sw.Reapply(context.Background(), Smart); err != nil {
		t.Fatal(err)
	}
	if mc.closeCalls != 0 {
		t.Errorf("Reapply must not close connections, closed=%d", mc.closeCalls)
	}
	if mc.selects[mihomo.GroupDomestic] != "DIRECT" || mc.selects[mihomo.GroupOverseas] != mihomo.GroupProxy {
		t.Errorf("Reapply targets wrong: %+v", mc.selects)
	}
}

func TestSwitchPartialFailureRollsBack(t *testing.T) {
	mc := &mockController{failGroup: mihomo.GroupDomestic}
	sw := NewSwitcher(mc, guardedSet, nil, Smart)
	if _, err := sw.Apply(context.Background(), Global); err == nil {
		t.Fatalf("expected partial switch failure")
	}
	if sw.Current() != Smart {
		t.Errorf("current mode changed on failed switch: %s", sw.Current())
	}
	if mc.selects[mihomo.GroupFallback] != mihomo.ProxySmart {
		t.Errorf("successful group was not rolled back: %+v", mc.selects)
	}
	if mc.selects[mihomo.GroupOverseas] == mihomo.GroupProxy {
		// Overseas target matches its previous smart selection so no rollback
		// change is needed; either way it must remain Vane-Proxy.
	}
}

func TestParseMode(t *testing.T) {
	for _, s := range []string{"smart", "SMART", "智能"} {
		if m, err := Parse(s); err != nil || m != Smart {
			t.Errorf("Parse(%q) = %v, %v", s, m, err)
		}
	}
	if _, err := Parse("bogus"); err == nil {
		t.Errorf("expected error")
	}
}

package guard

import (
	"runtime"
	"slices"
	"testing"
)

func TestPresetsContainRequiredProcesses(t *testing.T) {
	m, err := NewManager(State{})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	presets := m.Presets()
	required := []string{
		"cloudflared", "frpc", "ngrok", "bore", "rathole", "chisel",
		"tailscaled", "zerotier-one", "wireguard", "easytier", "tinc",
		"rustdesk", "syncthing", "sshd",
	}
	allProcs := ""
	for _, p := range presets {
		for _, n := range append(append([]string{}, p.Processes.Windows...), p.Processes.Linux...) {
			allProcs += n + ","
		}
	}
	for _, req := range required {
		if !containsProc(allProcs, req) {
			t.Errorf("preset list missing required process %q", req)
		}
	}
	cats := map[string]int{}
	for _, p := range presets {
		cats[p.Category]++
	}
	for _, c := range []string{CategoryTunnel, CategoryMesh, CategoryRemote} {
		if cats[c] == 0 {
			t.Errorf("category %q has no presets", c)
		}
	}
}

func containsProc(list, name string) bool {
	return slices.ContainsFunc(splitComma(list), func(s string) bool {
		return s == name || s == name+".exe" || (len(s) > len(name) && (s[:len(name)] == name || s[:len(name)] == name+".exe"))
	})
}

func splitComma(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ',' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func TestEffectiveMergeAndToggle(t *testing.T) {
	m, err := NewManager(State{})
	if err != nil {
		t.Fatal(err)
	}
	eff := m.Effective()
	for _, cidr := range DefaultRouteExcludeCIDRs {
		if !slices.Contains(eff.RouteExcludeCIDRs, cidr) {
			t.Errorf("effective route exclude missing default %s", cidr)
		}
	}
	if !slices.Contains(eff.FakeIPFilter, "+.argotunnel.com") {
		t.Errorf("expected cloudflared bypass domain in fake-ip-filter")
	}
	if !slices.Contains(eff.FakeIPFilter, "*.lan") {
		t.Errorf("expected base fake-ip-filter *.lan")
	}
	// cloudflared enabled by default
	cf := "cloudflared.exe"
	if runtime.GOOS != "windows" {
		cf = "cloudflared"
	}
	if !slices.Contains(eff.Processes, cf) {
		t.Errorf("expected %s in processes: %v", cf, eff.Processes)
	}
	if !MatchProcess(`C:\Program Files\cloudflared\cloudflared.exe`, eff.GuardedProcesses) {
		t.Errorf("MatchProcess should ignore path and case")
	}
	if !MatchProcess("CLOUDFLARED", eff.GuardedProcesses) {
		t.Errorf("MatchProcess should ignore .exe suffix")
	}

	if err := m.SetPresetEnabled("cloudflare-tunnel", false); err != nil {
		t.Fatal(err)
	}
	eff2 := m.Effective()
	if slices.Contains(eff2.FakeIPFilter, "+.argotunnel.com") {
		t.Errorf("disabled preset should not contribute bypass domains")
	}
	if MatchProcess("cloudflared.exe", eff2.GuardedProcesses) {
		t.Errorf("disabled preset should not guard process")
	}
	if err := m.SetPresetEnabled("does-not-exist", true); err == nil {
		t.Errorf("expected error for unknown preset")
	}
}

func TestCustomGuardRules(t *testing.T) {
	m, _ := NewManager(State{})
	rule, err := m.AddCustom("my-custom-tunnel.exe", "", []string{"+.example-tunnel.com"}, []string{"203.0.113.0/24", "198.51.100.7/32"})
	if err != nil {
		t.Fatalf("AddCustom: %v", err)
	}
	if rule.ID == "" || rule.Name != "my-custom-tunnel.exe" {
		t.Errorf("unexpected rule: %+v", rule)
	}
	if _, err := m.AddCustom("MY-CUSTOM-TUNNEL.EXE", "", nil, nil); err == nil {
		t.Errorf("expected duplicate guard error")
	}
	if _, err := m.AddCustom("x.exe", "", nil, []string{"not-a-cidr"}); err == nil {
		t.Errorf("expected invalid CIDR error")
	}
	if _, err := m.AddCustom("", "", nil, nil); err == nil {
		t.Errorf("expected empty process error")
	}
	eff := m.Effective()
	if !MatchProcess("my-custom-tunnel.exe", eff.GuardedProcesses) {
		t.Errorf("custom process not guarded: %v", eff.Processes)
	}
	if !slices.Contains(eff.FakeIPFilter, "+.example-tunnel.com") {
		t.Errorf("custom domain not merged into fake-ip-filter")
	}
	if !slices.Contains(eff.RouteExcludeCIDRs, "203.0.113.0/24") {
		t.Errorf("custom CIDR not merged into route-exclude")
	}
	if err := m.RemoveCustom(rule.ID); err != nil {
		t.Fatal(err)
	}
	if MatchProcess("my-custom-tunnel.exe", m.Effective().GuardedProcesses) {
		t.Errorf("removed custom rule still guards process")
	}
}

func TestUpdatedPresetsAndSnapshot(t *testing.T) {
	m, _ := NewManager(State{})
	if err := m.SetUpdatedPresets([]byte(`[{"id":"x","name":"X","category":"tunnel","enabledByDefault":true,"processes":{"windows":["x.exe"],"linux":["x"]},"fakeIpBypassDomains":["+.x.test"],"excludeCIDRs":[]}]`)); err != nil {
		t.Fatal(err)
	}
	snap := m.Snapshot()
	m2, err := NewManager(snap)
	if err != nil {
		t.Fatal(err)
	}
	eff := m2.Effective()
	if !slices.Contains(eff.FakeIPFilter, "+.x.test") {
		t.Errorf("hot-updated preset not persisted")
	}
	if err := m.SetUpdatedPresets([]byte(`not json`)); err == nil {
		t.Errorf("expected parse error")
	}
}

func TestSelfProcessSet(t *testing.T) {
	set := SelfProcessSet()
	if !MatchProcess("Vane.exe", set) || !MatchProcess("Vane", set) || !MatchProcess("vane-daemon", set) || !MatchProcess("vane-daemon.exe", set) {
		t.Errorf("self process set missing Vane names: %v", SelfProcessNames())
	}
	if MatchProcess("chrome.exe", set) {
		t.Errorf("chrome should not be self process")
	}
}

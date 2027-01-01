package mihomo

import (
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"vane/core/sub"
)

func generateSample(t *testing.T, mutate func(*ConfigOptions)) ([]byte, map[string]any) {
	t.Helper()
	proxies := []sub.Proxy{
		{"name": "🇭🇰 香港 IPLC 01", "type": "ss", "server": "hk.example.com", "port": 8388, "cipher": "aes-128-gcm", "password": "p"},
		{"name": "US 洛杉矶 01", "type": "vless", "server": "us.example.com", "port": 443, "uuid": "u", "network": "ws", "tls": true},
		{"name": "Japan Tokyo 01", "type": "trojan", "server": "jp.example.com", "port": 443, "password": "p"},
	}
	opts := ConfigOptions{
		ControllerAddr:     "127.0.0.1",
		ControllerPort:     9090,
		Secret:             "test-secret",
		MixedPort:          7890,
		AllowLAN:           false,
		TunEnabled:         true,
		SmartRouterPort:    17890,
		RelayPort:          17891,
		Proxies:            proxies,
		SelectedNode:       "US 洛杉矶 01",
		GuardProcesses:     []string{"cloudflared.exe", "tailscaled.exe"},
		SelfProcesses:      []string{"Vane.exe", "vane-daemon.exe"},
		FakeIPFilter:       []string{"*.lan", "+.argotunnel.com", "+.tailscale.com"},
		RouteExclude:       []string{"10.0.0.0/8", "100.64.0.0/10", "192.168.50.0/24"},
		SmartFallbackProxy: false,
		RegionGroups:       DetectRegionGroups(proxies),
		RegionRelayPorts:   map[string]int{"US": 17892, "HK": 17893, "JP": 17894},
		LockedRules: []LockedRule{
			{Host: "amazon.com", Target: "PROXY:US"},
			{Host: "intranet.example.com", Target: "DIRECT", Type: "domain"},
			{Host: "1.2.3.4", Target: "REJECT"},
			{Host: "10.99.0.0/16", Target: "DIRECT"},
			{Host: "blocked.example.com", Target: "REJECT"},
		},
	}
	if mutate != nil {
		mutate(&opts)
	}
	out, err := GenerateConfig(opts)
	if err != nil {
		t.Fatalf("GenerateConfig: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("generated yaml invalid: %v\n%s", err, out)
	}
	return out, doc
}

func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func TestConfigCoreInvariants(t *testing.T) {
	_, doc := generateSample(t, nil)
	if doc["mode"] != "rule" {
		t.Errorf("mode must always be rule, got %v", doc["mode"])
	}
	if doc["external-controller"] != "127.0.0.1:9090" || doc["secret"] != "test-secret" {
		t.Errorf("controller/secret mismatch: %v %v", doc["external-controller"], doc["secret"])
	}
	if doc["find-process-mode"] != "always" {
		t.Errorf("find-process-mode must be always for PROCESS-NAME rules")
	}
	rulesAny := asSlice(doc["rules"])
	rules := make([]string, len(rulesAny))
	for i, r := range rulesAny {
		rules[i], _ = r.(string)
	}
	if len(rules) < 10 {
		t.Fatalf("too few rules: %v", rules)
	}
	for i, r := range rules {
		low := strings.ToLower(r)
		if strings.Contains(low, "udp") && strings.Contains(low, "443") && strings.Contains(low, "reject") {
			t.Errorf("forbidden UDP 443 REJECT rule generated: %s", r)
		}
		if strings.Contains(low, "and,((") {
			t.Errorf("forbidden compound rule generated: %s", r)
		}
		if i < 2 && !strings.HasPrefix(r, "PROCESS-NAME,") {
			t.Errorf("rules[%d] should be PROCESS-NAME: %s", i, r)
		}
	}
	// process rules contain self and guards
	joined := strings.Join(rules, "\n")
	for _, want := range []string{"PROCESS-NAME,Vane.exe,DIRECT", "PROCESS-NAME,cloudflared.exe,DIRECT", "PROCESS-NAME,tailscaled.exe,DIRECT"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing rule %q", want)
		}
	}
	// layer ordering
	idx := func(substr string) int {
		for i, r := range rules {
			if strings.Contains(r, substr) {
				return i
			}
		}
		return -1
	}
	iGuard := idx("PROCESS-NAME,cloudflared.exe")
	iLan := idx("IP-CIDR,192.168.0.0/16")
	iLocked := idx("DOMAIN-SUFFIX,amazon.com,US")
	iGeo := idx("GEOSITE,cn,Vane-Domestic")
	iMatch := idx("MATCH,Vane-Fallback")
	if !(iGuard >= 0 && iGuard < iLan && iLan < iLocked && iLocked < iGeo && iGeo < iMatch) {
		t.Errorf("rule layer ordering wrong: guard=%d lan=%d locked=%d geo=%d match=%d\n%s", iGuard, iLan, iLocked, iGeo, iMatch, joined)
	}
	if rules[len(rules)-1] != "MATCH,Vane-Fallback" {
		t.Errorf("last rule must be MATCH,Vane-Fallback: %s", rules[len(rules)-1])
	}
	for _, want := range []string{"DOMAIN,localhost,DIRECT", "DOMAIN-SUFFIX,local,DIRECT", "IP-CIDR6,::1/128,DIRECT,no-resolve"} {
		if !slices.Contains(rules, want) {
			t.Errorf("layer-1 loopback/local rule missing: %s", want)
		}
	}
	// localhost/local rules must sit in layer 1, before user locked rules and business rules.
	if idx("DOMAIN,localhost,DIRECT") >= idx("DOMAIN-SUFFIX,amazon.com,US") {
		t.Errorf("localhost rule must be before user locked rules")
	}
	if !slices.Contains(rules, "GEOSITE,cn,Vane-Domestic") ||
		!slices.Contains(rules, "GEOIP,CN,Vane-Domestic,no-resolve") ||
		!slices.Contains(rules, "GEOSITE,geolocation-!cn,Vane-Overseas") {
		t.Errorf("business rules missing: %v", rules)
	}
	// locked rules rendered
	if !slices.Contains(rules, "DOMAIN-SUFFIX,amazon.com,US") {
		t.Errorf("amazon PROXY:US should resolve to region group US")
	}
	if !slices.Contains(rules, "DOMAIN,intranet.example.com,DIRECT") {
		t.Errorf("exact domain rule missing")
	}
	if !slices.Contains(rules, "IP-CIDR,1.2.3.4/32,REJECT,no-resolve") {
		t.Errorf("ip reject rule missing")
	}
	if !slices.Contains(rules, "IP-CIDR,10.99.0.0/16,DIRECT,no-resolve") {
		t.Errorf("cidr rule missing")
	}
}

func TestConfigTunAndDNS(t *testing.T) {
	_, doc := generateSample(t, nil)
	tun, ok := doc["tun"].(map[string]any)
	if !ok {
		t.Fatalf("tun section missing")
	}
	for _, k := range []string{"auto-route", "auto-detect-interface", "strict-route"} {
		if tun[k] != true {
			t.Errorf("tun.%s must be true, got %v", k, tun[k])
		}
	}
	excl := toStrings(tun["route-exclude-address"])
	for _, cidr := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "224.0.0.0/4", "fc00::/7", "fe80::/10", "192.168.50.0/24"} {
		if !slices.Contains(excl, cidr) {
			t.Errorf("tun route-exclude-address missing %s: %v", cidr, excl)
		}
	}
	dns, ok := doc["dns"].(map[string]any)
	if !ok {
		t.Fatalf("dns section missing")
	}
	if dns["enhanced-mode"] != "fake-ip" {
		t.Errorf("dns.enhanced-mode must be fake-ip, got %v", dns["enhanced-mode"])
	}
	filter := toStrings(dns["fake-ip-filter"])
	for _, want := range []string{"*.lan", "*.local", "localhost.ptlogin2.qq.com", "+.argotunnel.com", "+.tailscale.com"} {
		if !slices.Contains(filter, want) {
			t.Errorf("fake-ip-filter missing %s: %v", want, filter)
		}
	}
	fallback := toStrings(dns["fallback"])
	if len(fallback) == 0 {
		t.Errorf("dns.fallback encrypted DNS list missing")
	}
	for _, f := range fallback {
		if !strings.HasPrefix(f, "https://") && !strings.HasPrefix(f, "tls://") && !strings.HasPrefix(f, "quic://") {
			t.Errorf("dns.fallback must be encrypted (DoH/DoT/DoQ), got %q", f)
		}
	}
	ff, ok := dns["fallback-filter"].(map[string]any)
	if !ok {
		t.Fatalf("dns.fallback-filter missing: %v", dns["fallback-filter"])
	}
	if ff["geoip"] != true || ff["geoip-code"] != "CN" {
		t.Errorf("dns.fallback-filter must be geoip:true, geoip-code:CN, got %+v", ff)
	}

	// tun disabled -> section omitted
	_, doc2 := generateSample(t, func(o *ConfigOptions) { o.TunEnabled = false })
	if _, exists := doc2["tun"]; exists {
		t.Errorf("tun section should be absent when disabled")
	}
}

func TestConfigProxiesGroupsListeners(t *testing.T) {
	_, doc := generateSample(t, nil)
	proxies := asSlice(doc["proxies"])
	foundSmart := false
	for _, p := range proxies {
		m := p.(map[string]any)
		if m["name"] == ProxySmart {
			foundSmart = true
			if m["type"] != "socks5" || m["server"] != "127.0.0.1" || m["port"] != 17890 {
				t.Errorf("Vane-SmartRouter proxy wrong: %+v", m)
			}
		}
	}
	if !foundSmart {
		t.Errorf("Vane-SmartRouter outbound missing")
	}
	groups := map[string]map[string]any{}
	for _, g := range asSlice(doc["proxy-groups"]) {
		m := g.(map[string]any)
		groups[m["name"].(string)] = m
	}
	for _, name := range []string{GroupProxy, GroupDomestic, GroupOverseas, GroupFallback, "US", "HK", "JP"} {
		if groups[name] == nil {
			t.Errorf("proxy group %q missing", name)
		}
	}
	if got := toStrings(groups[GroupFallback]["proxies"])[0]; got != ProxySmart {
		t.Errorf("smart fallback default should be SmartRouter, got %s", got)
	}
	if got := toStrings(groups[GroupDomestic]["proxies"])[0]; got != "DIRECT" {
		t.Errorf("smart domestic default should be DIRECT, got %s", got)
	}
	if got := toStrings(groups[GroupOverseas]["proxies"])[0]; got != GroupProxy {
		t.Errorf("smart overseas default should be Vane-Proxy, got %s", got)
	}
	if members := toStrings(groups["US"]["proxies"]); len(members) != 1 || members[0] != "US 洛杉矶 01" {
		t.Errorf("US group members wrong: %v", members)
	}
	// SelectedNode must be the first member so hot reloads keep the selection.
	if members := toStrings(groups[GroupProxy]["proxies"]); len(members) != 3 || members[0] != "US 洛杉矶 01" {
		t.Errorf("Vane-Proxy should list selected node first, got %v", members)
	}

	listeners := map[string]map[string]any{}
	for _, l := range asSlice(doc["listeners"]) {
		m := l.(map[string]any)
		listeners[m["name"].(string)] = m
	}
	relay := listeners[ListenerRelay]
	if relay == nil || relay["type"] != "socks" || relay["port"] != 17891 || relay["listen"] != "127.0.0.1" || relay["proxy"] != GroupProxy {
		t.Errorf("relay listener wrong: %+v", relay)
	}
	if l := listeners["vane-relay-us"]; l == nil || l["port"] != 17892 || l["proxy"] != "US" {
		t.Errorf("US relay listener wrong: %+v", l)
	}
}

func TestConfigInitialModes(t *testing.T) {
	_, doc := generateSample(t, func(o *ConfigOptions) { o.SmartFallbackProxy = true })
	groups := map[string][]string{}
	for _, g := range asSlice(doc["proxy-groups"]) {
		m := g.(map[string]any)
		groups[m["name"].(string)] = toStrings(m["proxies"])
	}
	if groups[GroupFallback][0] != GroupProxy {
		t.Errorf("smart fallback proxy should default to Vane-Proxy, got %v", groups[GroupFallback])
	}
	_, doc = generateSample(t, func(o *ConfigOptions) { o.InitialMode = "global" })
	for _, g := range asSlice(doc["proxy-groups"]) {
		m := g.(map[string]any)
		name := m["name"].(string)
		if name == GroupDomestic || name == GroupOverseas || name == GroupFallback {
			if toStrings(m["proxies"])[0] != GroupProxy {
				t.Errorf("%s default should be Vane-Proxy in global: %v", name, m["proxies"])
			}
		}
	}
	_, doc = generateSample(t, func(o *ConfigOptions) { o.InitialMode = "direct" })
	for _, g := range asSlice(doc["proxy-groups"]) {
		m := g.(map[string]any)
		name := m["name"].(string)
		if name == GroupDomestic || name == GroupOverseas || name == GroupFallback {
			if toStrings(m["proxies"])[0] != "DIRECT" {
				t.Errorf("%s default should be DIRECT in direct: %v", name, m["proxies"])
			}
		}
	}
}

func TestReservedProxyNamesSkipped(t *testing.T) {
	_, doc := generateSample(t, func(o *ConfigOptions) {
		o.Proxies = append(o.Proxies, sub.Proxy{"name": "Vane-Proxy", "type": "ss", "server": "x", "port": 1})
		o.Proxies = append(o.Proxies, sub.Proxy{"name": "DIRECT", "type": "ss", "server": "x", "port": 1})
	})
	for _, p := range asSlice(doc["proxies"]) {
		m := p.(map[string]any)
		name := m["name"].(string)
		if name == "Vane-Proxy" || name == "DIRECT" {
			t.Errorf("reserved proxy name leaked into proxies: %s", name)
		}
	}
}

func TestLockedRuleOrdering(t *testing.T) {
	_, doc := generateSample(t, func(o *ConfigOptions) {
		o.LockedRules = []LockedRule{
			{Host: "parent.test", Target: "DIRECT"},
			{Host: "www.parent.test", Target: "REJECT", Type: "domain"},
			{Host: "a.parent.test", Target: "REJECT", Type: "domain"},
		}
	})
	rules := toStrings(doc["rules"])
	idx := func(rule string) int {
		for i, r := range rules {
			if r == rule {
				return i
			}
		}
		return -1
	}
	iExactA := idx("DOMAIN,a.parent.test,REJECT")
	iExactWWW := idx("DOMAIN,www.parent.test,REJECT")
	iSuffix := idx("DOMAIN-SUFFIX,parent.test,DIRECT")
	if iExactA < 0 || iExactWWW < 0 || iSuffix < 0 {
		t.Fatalf("rules missing: %v", rules)
	}
	if !(iExactA < iSuffix && iExactWWW < iSuffix) {
		t.Errorf("exact rules must precede suffix rule: a=%d www=%d suffix=%d", iExactA, iExactWWW, iSuffix)
	}
}

func TestRegionCodeFollowedByDigits(t *testing.T) {
	proxies := []sub.Proxy{
		{"name": "JP01"}, {"name": "HK03"}, {"name": "US02"},
		{"name": "US-02"}, {"name": "NotUSED"},
	}
	groups := DetectRegionGroups(proxies)
	if len(groups["JP"]) != 1 || len(groups["HK"]) != 1 || len(groups["US"]) != 2 {
		t.Errorf("unexpected groups: %+v", groups)
	}
	for _, m := range groups["US"] {
		if m == "NotUSED" {
			t.Errorf("NotUSED should not be grouped as US: %+v", groups)
		}
	}
}

func TestDetectRegionGroups(t *testing.T) {
	proxies := []sub.Proxy{
		{"name": "🇭🇰 香港 IPLC 01"}, {"name": "US 洛杉矶 01"}, {"name": "Japan Tokyo 01"},
		{"name": "新加坡 01"}, {"name": "台湾 台北"}, {"name": "英国 伦敦"}, {"name": "My Node"},
		{"name": "Vmess-US-2"}, {"name": "美国 圣何塞"},
	}
	groups := DetectRegionGroups(proxies)
	if len(groups["HK"]) != 1 || len(groups["US"]) != 3 || len(groups["JP"]) != 1 ||
		len(groups["SG"]) != 1 || len(groups["TW"]) != 1 || len(groups["UK"]) != 1 {
		t.Errorf("unexpected region grouping: %+v", groups)
	}
	if len(groups["DE"]) != 0 {
		t.Errorf("unexpected DE group: %+v", groups["DE"])
	}
}

func TestResolveTarget(t *testing.T) {
	regions := map[string]bool{"US": true, "JP": true}
	cases := map[string]string{
		"DIRECT": "DIRECT", "direct": "DIRECT", "REJECT": "REJECT",
		"PROXY": GroupProxy, "PROXY:US": "US", "PROXY:us": "US", "PROXY:XX": GroupProxy,
		"PROXY:DIRECT": "DIRECT", "US": "US", "": "",
	}
	for in, want := range cases {
		if got := ResolveTarget(in, regions); got != want {
			t.Errorf("ResolveTarget(%q)=%q want %q", in, got, want)
		}
	}
}

func TestRoutingMarkAndValidation(t *testing.T) {
	out, _ := generateSample(t, func(o *ConfigOptions) { o.RoutingMark = 6666 })
	if !strings.Contains(string(out), "routing-mark: 6666") {
		t.Errorf("routing-mark missing from yaml")
	}
	if err := ValidateConfigOptions(ConfigOptions{MixedPort: 7890, ControllerPort: 7890}); err == nil {
		t.Errorf("expected port conflict error")
	}
}

func TestGenerateConfigSecretGenerated(t *testing.T) {
	out1, _ := generateSample(t, func(o *ConfigOptions) { o.Secret = "" })
	out2, _ := generateSample(t, func(o *ConfigOptions) { o.Secret = "" })
	if strings.Contains(string(out1), "secret: \"\"") || strings.Contains(string(out1), "secret: ''") {
		t.Errorf("secret should be generated")
	}
	if string(out1) == string(out2) {
		t.Errorf("random secrets should differ")
	}
}

func toStrings(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			out = append(out, x.(string))
		}
		return out
	}
	return nil
}

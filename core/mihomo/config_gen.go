// Package mihomo manages the official mihomo sidecar process, its RESTful API
// and generation of the clean runtime.yaml configuration.
package mihomo

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"vane/core/guard"
	"vane/core/sub"
)

// Core strategy groups used by the three-way mode hot switch.
const (
	GroupProxy    = "Vane-Proxy"
	GroupDomestic = "Vane-Domestic"
	GroupOverseas = "Vane-Overseas"
	GroupFallback = "Vane-Fallback"
	ProxySmart    = "Vane-SmartRouter"
	ListenerEntry = "Vane-Entry"
	ListenerRelay = "vane-proxy-relay"
)

// ReservedProxyNames must never be used by subscription nodes.
var ReservedProxyNames = []string{
	GroupProxy, GroupDomestic, GroupOverseas, GroupFallback, ProxySmart, ListenerEntry,
	"DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL",
}

// LockedRule is a layer-2 permanent user override.
type LockedRule struct {
	Host   string `json:"host" yaml:"host"`
	Target string `json:"target" yaml:"target"`                 // DIRECT / PROXY / PROXY:<Group> / REJECT / group name
	Type   string `json:"type,omitempty" yaml:"type,omitempty"` // "domain" for exact match; default suffix
}

// TunOptions controls the TUN section.
type TunOptions struct {
	Enable       bool
	Device       string
	Stack        string
	RouteExclude []string
	AutoRoute    bool
	AutoDetect   bool
	StrictRoute  bool
	DNSHijack    []string
	MTU          int
}

// ConfigOptions is the complete, clean input for runtime.yaml generation.
type ConfigOptions struct {
	ControllerAddr string
	ControllerPort int
	Secret         string

	MixedPort   int
	AllowLAN    bool
	BindAddress string

	TunEnabled   bool
	TunDevice    string
	TunStack     string
	RouteExclude []string

	LogLevel         string
	RoutingMark      int // Linux: shared with Smart Router SO_MARK; 0 on Windows
	Proxies          []sub.Proxy
	SelectedNode     string
	RegionGroups     map[string][]string
	RegionRelayPorts map[string]int
	SmartRouterPort  int
	RelayPort        int

	GuardProcesses     []string
	SelfProcesses      []string
	FakeIPFilter       []string
	LockedRules        []LockedRule
	SmartFallbackProxy bool
	InitialMode        string // smart | global | direct (defaults only; live switching uses API)
}

type runtimeConfig struct {
	MixedPort          int              `yaml:"mixed-port"`
	AllowLAN           bool             `yaml:"allow-lan"`
	BindAddress        string           `yaml:"bind-address,omitempty"`
	Mode               string           `yaml:"mode"`
	LogLevel           string           `yaml:"log-level"`
	IPv6               bool             `yaml:"ipv6"`
	ExternalController string           `yaml:"external-controller"`
	Secret             string           `yaml:"secret"`
	UnifiedDelay       bool             `yaml:"unified-delay"`
	TCPConcurrent      bool             `yaml:"tcp-concurrent"`
	FindProcessMode    string           `yaml:"find-process-mode"`
	RoutingMark        int              `yaml:"routing-mark,omitempty"`
	Profile            profileConfig    `yaml:"profile"`
	Tun                *tunConfig       `yaml:"tun,omitempty"`
	DNS                dnsConfig        `yaml:"dns"`
	Proxies            []map[string]any `yaml:"proxies"`
	ProxyGroups        []map[string]any `yaml:"proxy-groups"`
	Listeners          []map[string]any `yaml:"listeners,omitempty"`
	Rules              []string         `yaml:"rules"`
}

type profileConfig struct {
	StoreSelected bool `yaml:"store-selected"`
	StoreFakeIP   bool `yaml:"store-fake-ip"`
}

type tunConfig struct {
	Enable              bool     `yaml:"enable"`
	Stack               string   `yaml:"stack"`
	Device              string   `yaml:"device,omitempty"`
	AutoRoute           bool     `yaml:"auto-route"`
	AutoDetectInterface bool     `yaml:"auto-detect-interface"`
	StrictRoute         bool     `yaml:"strict-route"`
	MTU                 int      `yaml:"mtu,omitempty"`
	DNSHijack           []string `yaml:"dns-hijack,omitempty"`
	RouteExcludeAddress []string `yaml:"route-exclude-address,omitempty"`
}

type dnsConfig struct {
	Enable                bool              `yaml:"enable"`
	IPv6                  bool              `yaml:"ipv6"`
	EnhancedMode          string            `yaml:"enhanced-mode"`
	FakeIPRange           string            `yaml:"fake-ip-range"`
	FakeIPFilter          []string          `yaml:"fake-ip-filter"`
	DefaultNameserver     []string          `yaml:"default-nameserver"`
	Nameserver            []string          `yaml:"nameserver"`
	ProxyServerNameserver []string          `yaml:"proxy-server-nameserver"`
	Fallback              []string          `yaml:"fallback"`
	FallbackFilter        dnsFallbackFilter `yaml:"fallback-filter"`
}

type dnsFallbackFilter struct {
	GeoIP     bool   `yaml:"geoip"`
	GeoIPCode string `yaml:"geoip-code"`
}

var defaultSelfProcesses = []string{"Vane.exe", "Vane", "vane-daemon.exe", "vane-daemon"}

// GenerateConfig renders a clean runtime.yaml. It never copies airport dns /
// tun / rules; mode is always "rule".
func GenerateConfig(opts ConfigOptions) ([]byte, error) {
	if opts.MixedPort <= 0 || opts.MixedPort > 65535 {
		opts.MixedPort = 7890
	}
	if opts.ControllerAddr == "" {
		opts.ControllerAddr = "127.0.0.1"
	}
	if opts.ControllerPort <= 0 || opts.ControllerPort > 65535 {
		opts.ControllerPort = 9090
	}
	if opts.SmartRouterPort <= 0 || opts.SmartRouterPort > 65535 {
		opts.SmartRouterPort = 17890
	}
	if opts.RelayPort <= 0 || opts.RelayPort > 65535 {
		opts.RelayPort = 17891
	}
	if opts.Secret == "" {
		opts.Secret = randomSecret()
	}
	if opts.LogLevel == "" {
		opts.LogLevel = "info"
	}
	if opts.BindAddress == "" {
		opts.BindAddress = "127.0.0.1"
	}
	if opts.TunStack == "" {
		opts.TunStack = "mixed"
	}
	if opts.TunDevice == "" {
		opts.TunDevice = "Vane"
	}

	self := cleanNames(opts.SelfProcesses)
	if len(self) == 0 {
		self = append(self, defaultSelfProcesses...)
	}

	// ---- proxies ----
	proxies := make([]map[string]any, 0, len(opts.Proxies)+1)
	nodeNames := make([]string, 0, len(opts.Proxies))
	seenNames := map[string]bool{}
	for _, p := range opts.Proxies {
		if p == nil {
			continue
		}
		c := map[string]any(p.Clone())
		name := strings.TrimSpace(fmt.Sprint(c["name"]))
		if name == "" || name == "<nil>" {
			continue
		}
		if isReserved(name) || seenNames[strings.ToLower(name)] {
			continue
		}
		if t, _ := c["type"].(string); strings.TrimSpace(t) == "" {
			continue
		}
		seenNames[strings.ToLower(name)] = true
		nodeNames = append(nodeNames, name)
		proxies = append(proxies, c)
	}
	proxies = append(proxies, map[string]any{
		"name":   ProxySmart,
		"type":   "socks5",
		"server": "127.0.0.1",
		"port":   opts.SmartRouterPort,
		"udp":    true,
	})

	// ---- proxy groups ----
	proxyGroupMembers := append([]string{}, nodeNames...)
	if len(proxyGroupMembers) == 0 {
		proxyGroupMembers = []string{"DIRECT"}
	}
	selected := ""
	for _, n := range proxyGroupMembers {
		if n == opts.SelectedNode {
			selected = n
			break
		}
	}
	if selected == "" {
		selected = proxyGroupMembers[0]
	}

	groups := []map[string]any{
		{
			"name":    GroupProxy,
			"type":    "select",
			"proxies": proxyGroupMembers,
		},
	}
	// mihomo selects the first group member by default: keep the user's
	// selected node first so hot reloads preserve the active node.
	if selected != "" {
		reorderFirst(groups, GroupProxy, selected)
	}

	regionNames := make([]string, 0, len(opts.RegionGroups))
	for name := range opts.RegionGroups {
		regionNames = append(regionNames, name)
	}
	sort.Strings(regionNames)
	for _, name := range regionNames {
		members := cleanRegionMembers(opts.RegionGroups[name], seenNames, regionNames)
		if len(members) == 0 {
			continue
		}
		groups = append(groups, map[string]any{
			"name":    name,
			"type":    "select",
			"proxies": members,
		})
	}

	domesticDefault := "DIRECT"
	overseasDefault := GroupProxy
	fallbackDefault := ProxySmart
	if opts.SmartFallbackProxy {
		fallbackDefault = GroupProxy
	}
	switch strings.ToLower(opts.InitialMode) {
	case "global":
		domesticDefault, overseasDefault, fallbackDefault = GroupProxy, GroupProxy, GroupProxy
	case "direct":
		domesticDefault, overseasDefault, fallbackDefault = "DIRECT", "DIRECT", "DIRECT"
	}
	groups = append(groups,
		map[string]any{
			"name":    GroupDomestic,
			"type":    "select",
			"proxies": []string{"DIRECT", GroupProxy},
		},
		map[string]any{
			"name":    GroupOverseas,
			"type":    "select",
			"proxies": []string{GroupProxy, "DIRECT"},
		},
		map[string]any{
			"name":    GroupFallback,
			"type":    "select",
			"proxies": []string{ProxySmart, GroupProxy, "DIRECT"},
		},
	)
	// Record desired initial defaults via mihomo's group order: mihomo selects
	// the first member by default, so we reorder to put the desired default first.
	reorderFirst(groups, GroupDomestic, domesticDefault)
	reorderFirst(groups, GroupOverseas, overseasDefault)
	reorderFirst(groups, GroupFallback, fallbackDefault)

	// ---- listeners ----
	listeners := []map[string]any{
		{
			"name":   ListenerRelay,
			"type":   "socks",
			"port":   opts.RelayPort,
			"listen": "127.0.0.1",
			"proxy":  GroupProxy,
		},
	}
	for _, name := range regionNames {
		members := cleanRegionMembers(opts.RegionGroups[name], seenNames, regionNames)
		if len(members) == 0 {
			continue
		}
		port := opts.RegionRelayPorts[name]
		if port <= 0 || port == opts.RelayPort {
			continue
		}
		listeners = append(listeners, map[string]any{
			"name":   "vane-relay-" + strings.ToLower(name),
			"type":   "socks",
			"port":   port,
			"listen": "127.0.0.1",
			"proxy":  name,
		})
	}

	// ---- rules (strict three layers) ----
	rules := make([]string, 0, 64)
	addedProc := map[string]bool{}
	for _, p := range self {
		key := strings.ToLower(p)
		if addedProc[key] {
			continue
		}
		addedProc[key] = true
		rules = append(rules, fmt.Sprintf("PROCESS-NAME,%s,DIRECT", p))
	}
	for _, p := range cleanNames(opts.GuardProcesses) {
		key := strings.ToLower(p)
		if addedProc[key] {
			continue
		}
		addedProc[key] = true
		rules = append(rules, fmt.Sprintf("PROCESS-NAME,%s,DIRECT", p))
	}
	// Layer 1 local names and IPv6 loopback are always DIRECT.
	rules = append(rules,
		"DOMAIN,localhost,DIRECT",
		"DOMAIN-SUFFIX,local,DIRECT",
		"IP-CIDR6,::1/128,DIRECT,no-resolve",
	)
	// Layer 1 LAN / reserved CIDR direct (never affected by mode).
	for _, cidr := range []string{
		"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10",
		"169.254.0.0/16", "224.0.0.0/4", "fc00::/7", "fe80::/10",
	} {
		rules = append(rules, fmt.Sprintf("%s,%s,DIRECT,no-resolve", cidrRuleKind(cidr), cidr))
	}

	// Layer 2: user permanent locked rules (exact first, then longer suffix).
	regionSet := map[string]bool{}
	for _, n := range regionNames {
		regionSet[strings.ToUpper(n)] = true
	}
	locked := append([]LockedRule(nil), opts.LockedRules...)
	sort.SliceStable(locked, func(i, j int) bool {
		ai, aj := lockedRuleOrder(locked[i]), lockedRuleOrder(locked[j])
		if ai.kind != aj.kind {
			return ai.kind < aj.kind
		}
		if ai.kind == 1 && ai.length != aj.length {
			return ai.length > aj.length
		}
		return ai.host < aj.host
	})
	for _, lr := range locked {
		line := lockedRuleLine(lr, regionSet)
		if line != "" {
			rules = append(rules, line)
		}
	}

	// Layer 3: business rules controlled by the three-way switch.
	rules = append(rules,
		fmt.Sprintf("GEOSITE,cn,%s", GroupDomestic),
		fmt.Sprintf("GEOIP,CN,%s,no-resolve", GroupDomestic),
		"GEOSITE,geolocation-!cn,"+GroupOverseas,
		"MATCH,"+GroupFallback,
	)

	// ---- tun ----
	var tunSection *tunConfig
	if opts.TunEnabled {
		// Default exclusions always apply; guard/custom CIDRs are merged on top.
		excludes := append([]string{}, guard.DefaultRouteExcludeCIDRs...)
		excludes = append(excludes, opts.RouteExclude...)
		excludes = cleanNames(excludes)
		hijack := opts.TunDNSHijackOr()
		tunSection = &tunConfig{
			Enable:              true,
			Stack:               opts.TunStack,
			Device:              opts.TunDevice,
			AutoRoute:           true,
			AutoDetectInterface: true,
			StrictRoute:         true,
			DNSHijack:           hijack,
			RouteExcludeAddress: excludes,
		}
	}

	// Base fake-ip-filter entries always apply; guard domains are merged on top.
	filters := append([]string{}, guard.BaseFakeIPFilters...)
	filters = append(filters, opts.FakeIPFilter...)
	filters = cleanNames(filters)

	cfg := runtimeConfig{
		MixedPort:          opts.MixedPort,
		AllowLAN:           opts.AllowLAN,
		BindAddress:        opts.BindAddress,
		Mode:               "rule",
		LogLevel:           opts.LogLevel,
		IPv6:               false,
		ExternalController: net.JoinHostPort(opts.ControllerAddr, fmt.Sprint(opts.ControllerPort)),
		Secret:             opts.Secret,
		UnifiedDelay:       true,
		TCPConcurrent:      true,
		FindProcessMode:    "always",
		RoutingMark:        opts.RoutingMark,
		Profile:            profileConfig{StoreSelected: false, StoreFakeIP: true},
		Tun:                tunSection,
		DNS: dnsConfig{
			Enable:                true,
			IPv6:                  false,
			EnhancedMode:          "fake-ip",
			FakeIPRange:           "198.18.0.1/16",
			FakeIPFilter:          filters,
			DefaultNameserver:     []string{"223.5.5.5", "119.29.29.29"},
			Nameserver:            []string{"223.5.5.5", "119.29.29.29"},
			ProxyServerNameserver: []string{"223.5.5.5", "119.29.29.29"},
			// Encrypted fallback DNS: only used when the domestic answer is
			// filtered out as non-CN (fallback-filter geoip: CN).
			Fallback: []string{
				"https://cloudflare-dns.com/dns-query",
				"https://dns.google/dns-query",
			},
			FallbackFilter: dnsFallbackFilter{GeoIP: true, GeoIPCode: "CN"},
		},
		Proxies:     proxies,
		ProxyGroups: groups,
		Listeners:   listeners,
		Rules:       rules,
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&cfg); err != nil {
		return nil, fmt.Errorf("encode runtime config: %w", err)
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

func (o ConfigOptions) TunDNSHijackOr() []string {
	return []string{"any:53", "tcp://any:53"}
}

func isReserved(name string) bool {
	for _, r := range ReservedProxyNames {
		if strings.EqualFold(name, r) {
			return true
		}
	}
	return false
}

func cleanNames(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		k := strings.ToLower(s)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, s)
	}
	return out
}

func cleanRegionMembers(in []string, valid map[string]bool, reservedRegions []string) []string {
	reserved := map[string]bool{}
	for _, r := range reservedRegions {
		reserved[strings.ToLower(r)] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, n := range in {
		n = strings.TrimSpace(n)
		lower := strings.ToLower(n)
		if n == "" || !valid[lower] || seen[lower] || reserved[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, n)
	}
	return out
}

func reorderFirst(groups []map[string]any, name, first string) {
	for _, g := range groups {
		if g["name"] != name {
			continue
		}
		switch members := g["proxies"].(type) {
		case []string:
			reordered := make([]string, 0, len(members))
			for _, m := range members {
				if m == first {
					reordered = append(reordered, m)
				}
			}
			for _, m := range members {
				if m != first {
					reordered = append(reordered, m)
				}
			}
			g["proxies"] = reordered
		}
	}
}

func cidrRuleKind(cidr string) string {
	if strings.Contains(cidr, ":") {
		return "IP-CIDR6"
	}
	return "IP-CIDR"
}

type ruleOrder struct {
	kind   int // 0 = exact (domain/IP/CIDR), 1 = suffix
	length int
	host   string
}

func lockedRuleOrder(lr LockedRule) ruleOrder {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(lr.Host), "."))
	exact := strings.EqualFold(lr.Type, "domain") || strings.Contains(host, "/") || net.ParseIP(strings.Trim(host, "[]")) != nil
	if exact {
		return ruleOrder{kind: 0, host: host}
	}
	return ruleOrder{kind: 1, length: len(host), host: host}
}

// ValidDomain reports whether host is a plausible domain name for a rule.
func ValidDomain(host string) bool {
	return isPlausibleDomain(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), ".")))
}

// lockedRuleLine renders one layer-2 override into a mihomo rule.
func lockedRuleLine(lr LockedRule, regionSet map[string]bool) string {
	host := strings.TrimSpace(lr.Host)
	if host == "" || strings.ContainsAny(host, " \t\r\n,") {
		return ""
	}
	target := ResolveTarget(lr.Target, regionSet)
	if target == "" {
		return ""
	}
	lower := strings.ToLower(host)
	if strings.Contains(host, "/") {
		if _, _, err := net.ParseCIDR(host); err == nil {
			return fmt.Sprintf("%s,%s,%s,no-resolve", cidrRuleKind(host), host, target)
		}
		return ""
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		if ip.To4() != nil {
			return fmt.Sprintf("IP-CIDR,%s/32,%s,no-resolve", ip.String(), target)
		}
		return fmt.Sprintf("IP-CIDR6,%s/128,%s,no-resolve", ip.String(), target)
	}
	if !isPlausibleDomain(lower) {
		return ""
	}
	if strings.EqualFold(lr.Type, "domain") {
		return fmt.Sprintf("DOMAIN,%s,%s", lower, target)
	}
	return fmt.Sprintf("DOMAIN-SUFFIX,%s,%s", lower, target)
}

func isPlausibleDomain(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 || strings.ContainsAny(host, "/\\") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, r := range label {
			if !(r == '-' || r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
				return false
			}
		}
	}
	return true
}

// ResolveTarget normalizes a user/script target to a concrete mihomo outbound
// or group name. PROXY:<Group> resolves to <Group> when that region group
// exists, otherwise to Vane-Proxy.
func ResolveTarget(target string, regionSet map[string]bool) string {
	t := strings.TrimSpace(target)
	if t == "" {
		return ""
	}
	upper := strings.ToUpper(t)
	switch upper {
	case "DIRECT":
		return "DIRECT"
	case "REJECT", "REJECT-DROP":
		return "REJECT"
	case "PROXY", "VANE-PROXY":
		return GroupProxy
	}
	if strings.HasPrefix(upper, "PROXY:") {
		rest := strings.TrimSpace(t[len("PROXY:"):])
		if rest == "" {
			return GroupProxy
		}
		ru := strings.ToUpper(rest)
		if ru == "DIRECT" {
			return "DIRECT"
		}
		if ru == "REJECT" {
			return "REJECT"
		}
		if regionSet[ru] {
			return ru
		}
		if ru == "PROXY" || ru == "VANE-PROXY" {
			return GroupProxy
		}
		return GroupProxy
	}
	switch upper {
	case "VANE-DOMESTIC", "VANE-OVERSEAS", "VANE-FALLBACK", ProxySmart:
		return t
	}
	if regionSet[upper] {
		return upper
	}
	return GroupProxy
}

func randomSecret() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "vane-secret-fallback"
	}
	return hex.EncodeToString(b)
}

// RandomSecret returns a fresh 128-bit hex secret for the controller API.
func RandomSecret() string { return randomSecret() }

// ValidateConfigOptions performs sanity checks before writing runtime.yaml.
func ValidateConfigOptions(opts ConfigOptions) error {
	if opts.ControllerPort == opts.MixedPort {
		return errors.New("controller port conflicts with mixed port")
	}
	if opts.SmartRouterPort == opts.MixedPort || opts.RelayPort == opts.MixedPort {
		return errors.New("internal port conflicts with mixed port")
	}
	return nil
}

// region definitions for automatic PROXY:<Region> strategy groups.
type regionDef struct {
	Code  string
	Words []string
	Tags  []string // exact token matches (case-insensitive)
}

var regionDefs = []regionDef{
	{Code: "HK", Words: []string{"香港", "港"}, Tags: []string{"hk", "hkg", "hongkong"}},
	{Code: "TW", Words: []string{"台湾", "台北", "台中", "高雄"}, Tags: []string{"tw", "twn", "taiwan", "taipei"}},
	{Code: "JP", Words: []string{"日本", "东京", "大阪", "埼玉", "名古屋"}, Tags: []string{"jp", "jpn", "japan", "tokyo", "osaka"}},
	{Code: "KR", Words: []string{"韩国", "首尔"}, Tags: []string{"kr", "kor", "korea", "seoul"}},
	{Code: "SG", Words: []string{"新加坡", "狮城"}, Tags: []string{"sg", "sgp", "singapore"}},
	{Code: "US", Words: []string{"美国", "美区", "洛杉矶", "硅谷", "圣何塞", "西雅图", "纽约", "芝加哥", "达拉斯", "凤凰城", "亚特兰大", "迈阿密"}, Tags: []string{"us", "usa", "unitedstates", "america", "losangeles", "sanjose", "seattle", "newyork", "chicago", "dallas", "siliconvalley"}},
	{Code: "UK", Words: []string{"英国", "伦敦"}, Tags: []string{"uk", "gb", "gbr", "britain", "london"}},
	{Code: "DE", Words: []string{"德国", "法兰克福"}, Tags: []string{"de", "deu", "germany", "frankfurt"}},
	{Code: "FR", Words: []string{"法国", "巴黎"}, Tags: []string{"fr", "fra", "france", "paris"}},
	{Code: "CA", Words: []string{"加拿大", "多伦多", "温哥华"}, Tags: []string{"ca", "can", "canada", "toronto", "vancouver"}},
	{Code: "AU", Words: []string{"澳大利亚", "澳洲", "悉尼"}, Tags: []string{"au", "aus", "australia", "sydney"}},
	{Code: "IN", Words: []string{"印度", "孟买"}, Tags: []string{"in", "ind", "india", "mumbai"}},
	{Code: "RU", Words: []string{"俄罗斯", "莫斯科"}, Tags: []string{"ru", "rus", "russia", "moscow"}},
}

// RegionGroupCodes returns all strategy group codes that may be auto-generated.
func RegionGroupCodes() []string {
	out := make([]string, 0, len(regionDefs))
	for _, d := range regionDefs {
		out = append(out, d.Code)
	}
	return out
}

// DetectRegionGroups inspects node names and groups them into region strategy
// groups (e.g. "US", "JP", "HK") so scripts can return "PROXY:US".
func DetectRegionGroups(proxies []sub.Proxy) map[string][]string {
	groups := map[string][]string{}
	for _, p := range proxies {
		name := p.Name()
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		tokens := splitNameTokens(lower)
		for _, def := range regionDefs {
			if matchRegion(def, lower, tokens) {
				groups[def.Code] = append(groups[def.Code], name)
				break
			}
		}
	}
	return groups
}

func splitNameTokens(lower string) map[string]bool {
	tokens := map[string]bool{}
	cur := strings.Builder{}
	flush := func() {
		if cur.Len() > 0 {
			tokens[cur.String()] = true
			cur.Reset()
		}
	}
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func matchRegion(def regionDef, lower string, tokens map[string]bool) bool {
	for _, w := range def.Words {
		if strings.Contains(lower, strings.ToLower(w)) {
			return true
		}
	}
	for _, t := range def.Tags {
		if tokens[t] {
			return true
		}
	}
	// Region code directly followed by digits, e.g. JP01 / HK03 / US02.
	for tok := range tokens {
		for _, t := range def.Tags {
			if !strings.HasPrefix(tok, t) || len(tok) == len(t) {
				continue
			}
			rest := tok[len(t):]
			allDigits := true
			for _, r := range rest {
				if r < '0' || r > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				return true
			}
		}
	}
	return false
}

// MergeRegionGroups combines auto-detected and user supplied region groups.
func MergeRegionGroups(auto, custom map[string][]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range auto {
		out[strings.ToUpper(k)] = append([]string(nil), v...)
	}
	for k, v := range custom {
		key := strings.ToUpper(strings.TrimSpace(k))
		if key == "" {
			continue
		}
		if _, ok := out[key]; ok {
			out[key] = append(out[key], v...)
		} else {
			out[key] = append([]string(nil), v...)
		}
	}
	return out
}

// Package sub implements Vane's 100% local subscription converter.
//
// It converts Clash/mihomo YAML, Base64 subscription payloads, share links,
// sing-box JSON and WireGuard .conf files into mihomo proxy maps. Airport
// supplied dns / tun / rules / rule-providers / script sections are never
// returned: only nodes (proxies) leave this package.
package sub

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Proxy is a single mihomo proxy entry (at least "name" and "type").
type Proxy map[string]any

// Name returns the proxy name.
func (p Proxy) Name() string {
	if v, ok := p["name"].(string); ok {
		return v
	}
	return ""
}

// Type returns the normalized mihomo proxy type.
func (p Proxy) Type() string {
	if v, ok := p["type"].(string); ok {
		return strings.ToLower(v)
	}
	return ""
}

// Clone returns a deep copy of the proxy entry.
func (p Proxy) Clone() Proxy {
	out := make(Proxy, len(p))
	for k, v := range p {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, vv := range t {
			m[k] = cloneValue(vv)
		}
		return m
	case map[any]any:
		m := make(map[string]any, len(t))
		for k, vv := range t {
			m[fmt.Sprint(k)] = cloneValue(vv)
		}
		return m
	case []any:
		s := make([]any, len(t))
		for i, vv := range t {
			s[i] = cloneValue(vv)
		}
		return s
	case []string:
		return append([]string(nil), t...)
	case Proxy:
		return t.Clone()
	default:
		return v
	}
}

// UserInfo is parsed from the Subscription-Userinfo response header.
type UserInfo struct {
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
	Total    int64 `json:"total"`
	Expire   int64 `json:"expire"`
}

// Used returns upload + download.
func (u *UserInfo) Used() int64 {
	if u == nil {
		return 0
	}
	return u.Upload + u.Download
}

// ParseUserInfo parses "upload=1; download=2; total=3; expire=4".
func ParseUserInfo(header string) *UserInfo {
	header = strings.TrimSpace(header)
	if header == "" {
		return nil
	}
	ui := &UserInfo{}
	found := false
	for _, part := range strings.Split(header, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val, err := strconv.ParseInt(strings.TrimSpace(kv[1]), 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "upload":
			ui.Upload = val
			found = true
		case "download":
			ui.Download = val
			found = true
		case "total":
			ui.Total = val
			found = true
		case "expire":
			ui.Expire = val
			found = true
		}
	}
	if !found {
		return nil
	}
	return ui
}

// DedupeNames gives every proxy a unique non-empty name. Existing names (from
// prior subscriptions) are respected; conflicting names get a " 2", " 3" suffix.
func DedupeNames(proxies []Proxy, existing map[string]bool) []Proxy {
	if existing == nil {
		existing = map[string]bool{}
	}
	out := make([]Proxy, 0, len(proxies))
	for i, p := range proxies {
		c := p.Clone()
		name := strings.TrimSpace(c.Name())
		if name == "" {
			name = fmt.Sprintf("node-%d", i+1)
		}
		base := name
		for n := 2; existing[strings.ToLower(name)]; n++ {
			name = fmt.Sprintf("%s %d", base, n)
		}
		existing[strings.ToLower(name)] = true
		c["name"] = name
		c["type"] = strings.ToLower(c.Type())
		out = append(out, c)
	}
	return out
}

// Names returns a sorted list of proxy names.
func Names(proxies []Proxy) []string {
	names := make([]string, 0, len(proxies))
	for _, p := range proxies {
		names = append(names, p.Name())
	}
	sort.Strings(names)
	return names
}

// Known mihomo proxy types accepted from airport configs. Anything outside
// this set is ignored so that garbage or unsupported entries never reach runtime.yaml.
var allowedTypes = map[string]bool{
	"ss": true, "ssr": true, "vmess": true, "vless": true, "trojan": true,
	"hysteria": true, "hysteria2": true, "tuic": true, "wireguard": true,
	"socks5": true, "http": true, "snell": true, "ssh": true, "mieru": true,
	"sudoku": true, "anytls": true, "masque": true,
}

// NormalizeType maps share-link / sing-box protocol aliases to mihomo types.
func NormalizeType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "hy2", "hysteria2":
		return "hysteria2"
	case "socks", "socks5":
		return "socks5"
	case "shadowsocks", "ss":
		return "ss"
	case "shadowtls":
		return "shadowtls"
	default:
		return strings.ToLower(strings.TrimSpace(t))
	}
}

func toInt(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int64:
		return int(t), true
	case float64:
		return int(t), t == float64(int(t))
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		return n, err == nil
	case uint16:
		return int(t), true
	case uint32:
		return int(t), true
	case uint64:
		return int(t), true
	case jsonNumber:
		n, err := t.Int64()
		return int(n), err == nil
	}
	return 0, false
}

// jsonNumber mirrors the subset of encoding/json.Number used for generic values.
type jsonNumber interface {
	Int64() (int64, error)
}

func toString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	default:
		return fmt.Sprint(t)
	}
}

func toBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		return s == "1" || s == "true" || s == "yes" || s == "on"
	case float64:
		return t != 0
	case int:
		return t != 0
	}
	return false
}

// splitHostPortLoose parses "host:port" including bracketed IPv6.
func splitHostPortLoose(addr string) (string, int, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", 0, fmt.Errorf("empty address")
	}
	if strings.HasPrefix(addr, "[") {
		end := strings.Index(addr, "]")
		if end < 0 {
			return "", 0, fmt.Errorf("invalid IPv6 address %q", addr)
		}
		host := addr[1:end]
		rest := strings.TrimPrefix(addr[end+1:], ":")
		port, err := strconv.Atoi(rest)
		if err != nil || port <= 0 || port > 65535 {
			return "", 0, fmt.Errorf("invalid port in %q", addr)
		}
		return host, port, nil
	}
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return "", 0, fmt.Errorf("missing port in %q", addr)
	}
	host := addr[:i]
	port, err := strconv.Atoi(addr[i+1:])
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, fmt.Errorf("invalid port in %q", addr)
	}
	if host == "" {
		return "", 0, fmt.Errorf("missing host in %q", addr)
	}
	return host, port, nil
}

// splitList splits comma-separated query values.
func splitList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

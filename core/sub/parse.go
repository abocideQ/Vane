package sub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	clashProxiesRe = regexp.MustCompile(`(?m)^\s*proxies\s*:`)
	schemeRe       = regexp.MustCompile(`(?i)^(vless|vmess|trojan|ss|ssr|hysteria2|hy2|hysteria|tuic|socks5?|https?)://`)
)

// Parse converts a subscription payload into mihomo proxies. hint is an
// optional name (for example a subscription name or file name) used when the
// payload itself carries no node names.
func Parse(data []byte, hint string) ([]Proxy, error) {
	s := strings.TrimSpace(string(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})))
	if s == "" {
		return nil, errors.New("empty subscription content")
	}

	// JSON documents: sing-box JSON (outbounds) or Clash JSON (proxies).
	if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
		var probe map[string]json.RawMessage
		if err := json.Unmarshal([]byte(s), &probe); err == nil {
			if _, ok := probe["outbounds"]; ok {
				proxies, err := ParseSingBox([]byte(s))
				if err != nil {
					return nil, err
				}
				return applyHint(proxies, hint), nil
			}
			if _, ok := probe["proxies"]; ok {
				proxies, err := ParseClashYAML([]byte(s))
				if err != nil {
					return nil, err
				}
				return applyHint(proxies, hint), nil
			}
		}
		// A JSON array may be a sing-box outbounds array.
		var arr []map[string]any
		if err := json.Unmarshal([]byte(s), &arr); err == nil && len(arr) > 0 {
			if _, ok := arr[0]["type"]; ok {
				proxies, err := parseSingBoxOutbounds(arr)
				if err != nil {
					return nil, err
				}
				return applyHint(proxies, hint), nil
			}
		}
	}

	// WireGuard .conf
	if strings.Contains(s, "[Interface]") && strings.Contains(s, "[Peer]") {
		proxies, err := ParseWireGuardConf([]byte(s), hint)
		if err != nil {
			return nil, err
		}
		return proxies, nil
	}

	// Clash / mihomo YAML
	if clashProxiesRe.MatchString(s) {
		proxies, err := ParseClashYAML([]byte(s))
		if err != nil {
			return nil, err
		}
		return applyHint(proxies, hint), nil
	}

	// Plain share links (one or more per line)
	if schemeRe.MatchString(firstNonEmptyLine(s)) {
		proxies, err := ParseLinks(s)
		if err != nil {
			return nil, err
		}
		return applyHint(proxies, hint), nil
	}

	// Base64 payload (V2RayN / Shadowrocket style)
	if decoded, ok := decodeBase64Loose(s); ok {
		dec := strings.TrimSpace(string(decoded))
		if dec != "" && dec != s {
			return Parse([]byte(dec), hint)
		}
	}

	return nil, errors.New("unrecognized subscription format")
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "#") {
			return l
		}
	}
	return ""
}

func applyHint(proxies []Proxy, hint string) []Proxy {
	hint = strings.TrimSpace(hint)
	if hint == "" {
		return proxies
	}
	for i, p := range proxies {
		if strings.TrimSpace(p.Name()) == "" {
			p["name"] = fmt.Sprintf("%s-%d", hint, i+1)
		}
	}
	return proxies
}

// decodeBase64Loose decodes standard/raw/url base64 after stripping whitespace.
func decodeBase64Loose(s string) ([]byte, bool) {
	clean := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		}
		return r
	}, s)
	if clean == "" {
		return nil, false
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	}
	for _, enc := range encodings {
		if b, err := enc.DecodeString(clean); err == nil && len(b) > 0 && mostlyPrintable(b) {
			return b, true
		}
	}
	return nil, false
}

func mostlyPrintable(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	bad := 0
	limit := len(b)
	if limit > 512 {
		limit = 512
	}
	for _, c := range b[:limit] {
		if c < 0x09 || (c > 0x0d && c < 0x20) {
			bad++
		}
	}
	return bad*20 < limit
}

// ParseClashYAML extracts ONLY the proxies array from a Clash/mihomo document.
// dns, tun, rules, rule-providers, script and every other airport section are discarded.
func ParseClashYAML(data []byte) ([]Proxy, error) {
	var doc struct {
		Proxies []Proxy `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse clash yaml: %w", err)
	}
	if len(doc.Proxies) == 0 {
		return nil, errors.New("clash yaml contains no proxies")
	}
	return sanitizeProxies(doc.Proxies), nil
}

func sanitizeProxies(in []Proxy) []Proxy {
	out := make([]Proxy, 0, len(in))
	for i, p := range in {
		if p == nil {
			continue
		}
		c := p.Clone()
		t := NormalizeType(c.Type())
		if !allowedTypes[t] {
			continue
		}
		c["type"] = t
		if strings.TrimSpace(c.Name()) == "" {
			c["name"] = fmt.Sprintf("node-%d", i+1)
		}
		if srv, ok := c["server"].(string); ok {
			c["server"] = strings.TrimSpace(srv)
		}
		if port, ok := toInt(c["port"]); ok {
			c["port"] = port
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ParseLinks parses one or more share links (one per line).
// Unparseable lines are skipped; an error is returned only when nothing parses.
func ParseLinks(text string) ([]Proxy, error) {
	var out []Proxy
	var firstErr error
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p, err := ParseLink(line)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, errors.New("no share links found")
	}
	return out, nil
}

// ParseLink parses a single share link into a mihomo proxy.
func ParseLink(line string) (Proxy, error) {
	line = strings.TrimSpace(line)
	lower := strings.ToLower(line)
	switch {
	case strings.HasPrefix(lower, "vmess://"):
		return parseVMessLink(line)
	case strings.HasPrefix(lower, "vless://"):
		return parseVLESSUrl(line)
	case strings.HasPrefix(lower, "trojan://"):
		return parseTrojanLink(line)
	case strings.HasPrefix(lower, "ss://"):
		return parseSSLink(line)
	case strings.HasPrefix(lower, "hysteria2://"), strings.HasPrefix(lower, "hy2://"):
		return parseHysteria2Link(line)
	case strings.HasPrefix(lower, "tuic://"):
		return parseTUICLink(line)
	case strings.HasPrefix(lower, "socks://"), strings.HasPrefix(lower, "socks5://"):
		return parseSocksLink(line)
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		return parseHTTPLink(line)
	default:
		return nil, fmt.Errorf("unsupported share link scheme: %s", truncate(line, 24))
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

package sub

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ParseSingBox converts a sing-box JSON document (its outbounds array) into
// mihomo proxies. Group outbounds (selector/urltest) and direct/block/dns
// outbounds are skipped.
func ParseSingBox(data []byte) ([]Proxy, error) {
	var doc struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse sing-box json: %w", err)
	}
	if len(doc.Outbounds) == 0 {
		return nil, errors.New("sing-box json contains no outbounds")
	}
	return parseSingBoxOutbounds(doc.Outbounds)
}

func parseSingBoxOutbounds(outbounds []map[string]any) ([]Proxy, error) {
	var out []Proxy
	for _, ob := range outbounds {
		p, ok := convertSingBoxOutbound(ob)
		if ok {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("sing-box json contains no supported proxy outbounds")
	}
	return out, nil
}

func convertSingBoxOutbound(ob map[string]any) (Proxy, bool) {
	if ob == nil {
		return nil, false
	}
	typ := strings.ToLower(strings.TrimSpace(toString(ob["type"])))
	server := strings.TrimSpace(toString(ob["server"]))
	port, portOK := toInt(ob["server_port"])
	if !portOK || port <= 0 || port > 65535 {
		port, portOK = toInt(ob["server_port"])
	}
	tag := strings.TrimSpace(toString(ob["tag"]))
	switch typ {
	case "direct", "block", "dns", "selector", "urltest":
		return nil, false
	}
	if server == "" || !portOK || port <= 0 || port > 65535 {
		return nil, false
	}
	if tag == "" {
		tag = fmt.Sprintf("%s-%s:%d", typ, server, port)
	}
	base := Proxy{
		"name":   tag,
		"server": server,
		"port":   port,
	}

	switch typ {
	case "vless":
		p := cloneProxy(base)
		p["type"] = "vless"
		p["uuid"] = toString(ob["uuid"])
		p["udp"] = true
		if flow := toString(ob["flow"]); flow != "" {
			p["flow"] = flow
		}
		sbApplyTLS(p, ob, "servername")
		sbApplyTransport(p, ob)
		return p, true
	case "vmess":
		p := cloneProxy(base)
		p["type"] = "vmess"
		p["uuid"] = toString(ob["uuid"])
		p["alterId"], _ = toInt(ob["alter_id"])
		cipher := toString(ob["security"])
		if cipher == "" {
			cipher = "auto"
		}
		p["cipher"] = cipher
		p["udp"] = true
		sbApplyTLS(p, ob, "servername")
		sbApplyTransport(p, ob)
		return p, true
	case "trojan":
		p := cloneProxy(base)
		p["type"] = "trojan"
		p["password"] = toString(ob["password"])
		p["udp"] = true
		sbApplyTLS(p, ob, "sni")
		sbApplyTransport(p, ob)
		return p, true
	case "shadowsocks":
		p := cloneProxy(base)
		p["type"] = "ss"
		p["cipher"] = toString(ob["method"])
		p["password"] = toString(ob["password"])
		p["udp"] = true
		if plugin := toString(ob["plugin"]); plugin != "" {
			combined := plugin
			if opts := toString(ob["plugin_opts"]); opts != "" {
				combined += ";" + opts
			}
			pname, popts := pluginToMihomo(combined)
			if pname != "" {
				p["plugin"] = pname
				if len(popts) > 0 {
					p["plugin-opts"] = popts
				}
			}
		}
		return p, true
	case "hysteria2":
		p := cloneProxy(base)
		p["type"] = "hysteria2"
		p["password"] = toString(ob["password"])
		if obfs, ok := ob["obfs"].(map[string]any); ok {
			if t := toString(obfs["type"]); t != "" && t != "none" {
				p["obfs"] = t
				if pw := toString(obfs["password"]); pw != "" {
					p["obfs-password"] = pw
				}
			}
		}
		if up, ok := toInt(ob["up_mbps"]); ok && up > 0 {
			p["up"] = strconv.Itoa(up) + " Mbps"
		}
		if down, ok := toInt(ob["down_mbps"]); ok && down > 0 {
			p["down"] = strconv.Itoa(down) + " Mbps"
		}
		sbApplyTLS(p, ob, "sni")
		return p, true
	case "tuic":
		p := cloneProxy(base)
		p["type"] = "tuic"
		p["uuid"] = toString(ob["uuid"])
		if pw := toString(ob["password"]); pw != "" {
			p["password"] = pw
		}
		if cc := toString(ob["congestion_control"]); cc != "" {
			p["congestion-controller"] = cc
		}
		if mode := toString(ob["udp_relay_mode"]); mode != "" {
			p["udp-relay-mode"] = mode
		}
		sbApplyTLS(p, ob, "sni")
		return p, true
	case "socks":
		p := cloneProxy(base)
		p["type"] = "socks5"
		if u := toString(ob["username"]); u != "" {
			p["username"] = u
		}
		if pw := toString(ob["password"]); pw != "" {
			p["password"] = pw
		}
		p["udp"] = true
		if tls, ok := ob["tls"].(map[string]any); ok && toBool(tls["enabled"]) {
			p["tls"] = true
			if sni := toString(tls["server_name"]); sni != "" {
				p["sni"] = sni
			}
			if toBool(tls["insecure"]) {
				p["skip-cert-verify"] = true
			}
		}
		return p, true
	case "http":
		p := cloneProxy(base)
		p["type"] = "http"
		if u := toString(ob["username"]); u != "" {
			p["username"] = u
		}
		if pw := toString(ob["password"]); pw != "" {
			p["password"] = pw
		}
		if tls, ok := ob["tls"].(map[string]any); ok && toBool(tls["enabled"]) {
			p["tls"] = true
			if sni := toString(tls["server_name"]); sni != "" {
				p["sni"] = sni
			}
			if toBool(tls["insecure"]) {
				p["skip-cert-verify"] = true
			}
		}
		return p, true
	case "anytls":
		p := cloneProxy(base)
		p["type"] = "anytls"
		p["password"] = toString(ob["password"])
		p["udp"] = true
		sbApplyTLS(p, ob, "sni")
		return p, true
	default:
		return nil, false
	}
}

func cloneProxy(p Proxy) Proxy {
	out := make(Proxy, len(p))
	for k, v := range p {
		out[k] = v
	}
	return out
}

// sbApplyTLS maps sing-box tls object to mihomo fields. serverNameField is
// "sni" or "servername" depending on the protocol.
func sbApplyTLS(p Proxy, ob map[string]any, serverNameField string) {
	tlsMap, _ := ob["tls"].(map[string]any)
	if tlsMap == nil {
		return
	}
	enabled := toBool(tlsMap["enabled"])
	if !enabled {
		return
	}
	p["tls"] = true
	if sni := toString(tlsMap["server_name"]); sni != "" {
		p[serverNameField] = sni
	}
	if toBool(tlsMap["insecure"]) {
		p["skip-cert-verify"] = true
	}
	if alpn := stringSlice(tlsMap["alpn"]); len(alpn) > 0 {
		p["alpn"] = alpn
	}
	if utls, ok := tlsMap["utls"].(map[string]any); ok && toBool(utls["enabled"]) {
		if fp := toString(utls["fingerprint"]); fp != "" && fp != "none" {
			p["client-fingerprint"] = fp
		}
	}
	if reality, ok := tlsMap["reality"].(map[string]any); ok && toBool(reality["enabled"]) {
		pbk := toString(reality["public_key"])
		if pbk != "" {
			ro := map[string]any{"public-key": pbk}
			if sid := toString(reality["short_id"]); sid != "" {
				ro["short-id"] = sid
			}
			p["reality-opts"] = ro
		}
		if _, ok := p["client-fingerprint"]; !ok {
			p["client-fingerprint"] = "chrome"
		}
	}
}

func sbApplyTransport(p Proxy, ob map[string]any) {
	tr, _ := ob["transport"].(map[string]any)
	if tr == nil {
		p["network"] = "tcp"
		return
	}
	switch strings.ToLower(toString(tr["type"])) {
	case "ws":
		p["network"] = "ws"
		path := toString(tr["path"])
		if path == "" {
			path = "/"
		}
		ws := map[string]any{"path": path}
		if headers, ok := tr["headers"].(map[string]any); ok && len(headers) > 0 {
			hm := map[string]any{}
			for k, v := range headers {
				if s := toString(v); s != "" {
					hm[k] = s
				} else if list := stringSlice(v); len(list) > 0 {
					hm[k] = list[0]
				}
			}
			if len(hm) > 0 {
				ws["headers"] = hm
			}
		}
		if ed := toString(tr["max_early_data"]); ed != "" && ed != "0" {
			if n, err := strconv.Atoi(ed); err == nil && n > 0 {
				ws["max-early-data"] = n
				if h := toString(tr["early_data_header_name"]); h != "" {
					ws["early-data-header-name"] = h
				}
			}
		}
		p["ws-opts"] = ws
	case "grpc":
		p["network"] = "grpc"
		if name := toString(tr["service_name"]); name != "" {
			p["grpc-opts"] = map[string]any{"grpc-service-name": name}
		}
	case "http":
		p["network"] = "h2"
		path := toString(tr["path"])
		if path == "" {
			path = "/"
		}
		h2 := map[string]any{"path": path}
		if hosts := stringSlice(tr["host"]); len(hosts) > 0 {
			h2["host"] = hosts
		}
		p["h2-opts"] = h2
	default:
		p["network"] = "tcp"
	}
}

func stringSlice(v any) []string {
	switch t := v.(type) {
	case []string:
		return append([]string(nil), t...)
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s := toString(x); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	}
	return nil
}

package sub

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

func portFromURL(u *url.URL) (int, error) {
	p, err := strconv.Atoi(u.Port())
	if err != nil || p <= 0 || p > 65535 {
		return 0, fmt.Errorf("invalid port %q", u.Port())
	}
	return p, nil
}

func linkName(u *url.URL, fallback string) string {
	name := strings.TrimSpace(u.Fragment)
	if name == "" {
		name = fallback
	}
	return name
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func queryBool(q url.Values, keys ...string) bool {
	for _, k := range keys {
		if v := strings.ToLower(strings.TrimSpace(q.Get(k))); v == "1" || v == "true" || v == "yes" {
			return true
		}
	}
	return false
}

func applyTransport(p Proxy, network string, q url.Values, host, path, serviceName string) {
	network = strings.ToLower(strings.TrimSpace(network))
	if network == "" {
		network = "tcp"
	}
	switch network {
	case "ws", "websocket":
		p["network"] = "ws"
		if path == "" {
			path = "/"
		}
		ws := map[string]any{"path": path}
		if host != "" {
			ws["headers"] = map[string]any{"Host": host}
		}
		if ed := q.Get("ed"); ed != "" {
			if n, err := strconv.Atoi(ed); err == nil && n > 0 {
				ws["max-early-data"] = n
				ws["early-data-header-name"] = "Sec-WebSocket-Protocol"
			}
		}
		p["ws-opts"] = ws
	case "grpc":
		p["network"] = "grpc"
		name := serviceName
		if name == "" {
			name = q.Get("serviceName")
		}
		if name != "" {
			p["grpc-opts"] = map[string]any{"grpc-service-name": name}
		}
	case "httpupgrade":
		p["network"] = "httpupgrade"
		if path == "" {
			path = "/"
		}
		ho := map[string]any{"path": path}
		if host != "" {
			ho["headers"] = map[string]any{"Host": host}
		}
		p["http-opts"] = ho
	case "h2", "http":
		p["network"] = "h2"
		if path == "" {
			path = "/"
		}
		h2 := map[string]any{"path": path}
		if host != "" {
			h2["host"] = splitList(host)
		}
		p["h2-opts"] = h2
	default:
		p["network"] = network
	}
}

func parseVLESSUrl(line string) (Proxy, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, fmt.Errorf("invalid vless link: %w", err)
	}
	host := u.Hostname()
	port, err := portFromURL(u)
	if err != nil {
		return nil, err
	}
	uuid := ""
	if u.User != nil {
		uuid = u.User.Username()
	}
	if host == "" || uuid == "" {
		return nil, fmt.Errorf("vless link missing host or uuid")
	}
	q := u.Query()
	p := Proxy{
		"name":   linkName(u, host+":"+strconv.Itoa(port)),
		"type":   "vless",
		"server": host,
		"port":   port,
		"uuid":   uuid,
		"udp":    true,
	}
	if enc := q.Get("encryption"); enc != "" && enc != "none" {
		p["encryption"] = enc
	}
	if flow := q.Get("flow"); flow != "" {
		p["flow"] = flow
	}
	security := strings.ToLower(q.Get("security"))
	if security == "tls" || security == "reality" || security == "xtls" {
		p["tls"] = true
	}
	if sni := firstNonEmpty(q.Get("sni"), q.Get("peer"), q.Get("servername")); sni != "" {
		p["servername"] = sni
	}
	if fp := q.Get("fp"); fp != "" {
		p["client-fingerprint"] = fp
	}
	if alpn := splitList(q.Get("alpn")); len(alpn) > 0 {
		p["alpn"] = alpn
	}
	if queryBool(q, "allowInsecure", "insecure") {
		p["skip-cert-verify"] = true
	}
	if security == "reality" {
		pbk := q.Get("pbk")
		if pbk != "" {
			ro := map[string]any{"public-key": pbk}
			if sid := q.Get("sid"); sid != "" {
				ro["short-id"] = sid
			}
			p["reality-opts"] = ro
		}
		if fp := q.Get("fp"); fp != "" {
			p["client-fingerprint"] = fp
		} else {
			p["client-fingerprint"] = "chrome"
		}
	}
	applyTransport(p, q.Get("type"), q, q.Get("host"), q.Get("path"), q.Get("serviceName"))
	return p, nil
}

func parseVMessLink(line string) (Proxy, error) {
	payload := strings.TrimSpace(line[len("vmess://"):])
	dec, ok := decodeBase64Loose(payload)
	if !ok {
		return nil, fmt.Errorf("invalid vmess base64 payload")
	}
	var m map[string]any
	if err := json.Unmarshal(dec, &m); err != nil {
		return nil, fmt.Errorf("invalid vmess json: %w", err)
	}
	host := strings.TrimSpace(toString(m["add"]))
	port, ok := toInt(m["port"])
	if host == "" || !ok || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("vmess link missing server or port")
	}
	uuid := strings.TrimSpace(toString(m["id"]))
	if uuid == "" {
		return nil, fmt.Errorf("vmess link missing id")
	}
	name := strings.TrimSpace(toString(m["ps"]))
	if name == "" {
		name = host + ":" + strconv.Itoa(port)
	}
	aid, _ := toInt(m["aid"])
	cipher := strings.TrimSpace(toString(m["scy"]))
	if cipher == "" {
		cipher = strings.TrimSpace(toString(m["security"]))
	}
	if cipher == "" {
		cipher = "auto"
	}
	p := Proxy{
		"name":    name,
		"type":    "vmess",
		"server":  host,
		"port":    port,
		"uuid":    uuid,
		"alterId": aid,
		"cipher":  cipher,
		"udp":     true,
	}
	tlsField := strings.ToLower(strings.TrimSpace(toString(m["tls"])))
	if tlsField == "tls" || tlsField == "true" || tlsField == "1" {
		p["tls"] = true
	}
	if sni := firstNonEmpty(toString(m["sni"]), toString(m["servername"])); sni != "" {
		p["servername"] = sni
	} else if p["tls"] == true && toString(m["host"]) != "" {
		p["servername"] = toString(m["host"])
	}
	if fp := toString(m["fp"]); fp != "" {
		p["client-fingerprint"] = fp
	}
	if queryBoolFromMap(m, "allowInsecure", "skip-cert-verify") {
		p["skip-cert-verify"] = true
	}
	if alpn := toString(m["alpn"]); alpn != "" {
		p["alpn"] = splitList(alpn)
	}

	net := strings.ToLower(strings.TrimSpace(toString(m["net"])))
	headerType := strings.ToLower(strings.TrimSpace(toString(m["type"])))
	path := toString(m["path"])
	hostHdr := toString(m["host"])
	switch net {
	case "ws":
		applyTransport(p, "ws", nil, hostHdr, path, "")
	case "grpc":
		applyTransport(p, "grpc", nil, hostHdr, path, path)
	case "h2":
		applyTransport(p, "h2", nil, hostHdr, path, "")
	case "tcp", "":
		if headerType == "http" {
			applyTransport(p, "h2", nil, hostHdr, path, "")
		} else {
			p["network"] = "tcp"
		}
	default:
		applyTransport(p, net, nil, hostHdr, path, path)
	}
	return p, nil
}

func queryBoolFromMap(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if toBool(m[k]) {
			return true
		}
	}
	return false
}

func parseTrojanLink(line string) (Proxy, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, fmt.Errorf("invalid trojan link: %w", err)
	}
	host := u.Hostname()
	port, err := portFromURL(u)
	if err != nil {
		return nil, err
	}
	password := ""
	if u.User != nil {
		password = u.User.Username()
	}
	if host == "" || password == "" {
		return nil, fmt.Errorf("trojan link missing host or password")
	}
	q := u.Query()
	p := Proxy{
		"name":     linkName(u, host+":"+strconv.Itoa(port)),
		"type":     "trojan",
		"server":   host,
		"port":     port,
		"password": password,
		"udp":      true,
	}
	if sni := firstNonEmpty(q.Get("sni"), q.Get("peer")); sni != "" {
		p["sni"] = sni
	}
	if queryBool(q, "allowInsecure", "insecure") {
		p["skip-cert-verify"] = true
	}
	if alpn := splitList(q.Get("alpn")); len(alpn) > 0 {
		p["alpn"] = alpn
	}
	if fp := q.Get("fp"); fp != "" {
		p["client-fingerprint"] = fp
	}
	if strings.ToLower(q.Get("security")) == "reality" {
		if pbk := q.Get("pbk"); pbk != "" {
			ro := map[string]any{"public-key": pbk}
			if sid := q.Get("sid"); sid != "" {
				ro["short-id"] = sid
			}
			p["reality-opts"] = ro
		}
		if p["client-fingerprint"] == nil {
			p["client-fingerprint"] = "chrome"
		}
	}
	if network := q.Get("type"); network != "" && strings.ToLower(network) != "tcp" {
		applyTransport(p, network, q, q.Get("host"), q.Get("path"), q.Get("serviceName"))
	}
	return p, nil
}

func parseSSLink(line string) (Proxy, error) {
	raw := strings.TrimSpace(line[len("ss://"):])
	name := ""
	if i := strings.Index(raw, "#"); i >= 0 {
		name = decodeFragment(raw[i+1:])
		raw = raw[:i]
	}
	query := ""
	if i := strings.Index(raw, "?"); i >= 0 {
		query = raw[i+1:]
		raw = raw[:i]
	}
	var method, password, hostport string
	if at := strings.LastIndex(raw, "@"); at >= 0 {
		userinfo := raw[:at]
		hostport = raw[at+1:]
		if !strings.Contains(userinfo, ":") {
			if dec, ok := decodeBase64Loose(userinfo); ok {
				userinfo = string(dec)
			}
		} else if dec, err := url.PathUnescape(userinfo); err == nil {
			userinfo = dec
		}
		parts := strings.SplitN(userinfo, ":", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid ss userinfo")
		}
		method, password = parts[0], parts[1]
	} else {
		dec, ok := decodeBase64Loose(raw)
		if !ok {
			return nil, fmt.Errorf("invalid ss payload")
		}
		s := strings.TrimSpace(string(dec))
		at := strings.LastIndex(s, "@")
		if at < 0 {
			return nil, fmt.Errorf("invalid ss payload")
		}
		userinfo := s[:at]
		hostport = s[at+1:]
		parts := strings.SplitN(userinfo, ":", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid ss userinfo")
		}
		method, password = parts[0], parts[1]
	}
	host, port, err := splitHostPortLoose(hostport)
	if err != nil {
		return nil, fmt.Errorf("invalid ss server: %w", err)
	}
	if name == "" {
		name = host + ":" + strconv.Itoa(port)
	}
	p := Proxy{
		"name":     name,
		"type":     "ss",
		"server":   host,
		"port":     port,
		"cipher":   strings.TrimSpace(method),
		"password": password,
		"udp":      true,
	}
	if query != "" {
		q, err := url.ParseQuery(query)
		if err == nil {
			if plugin := q.Get("plugin"); plugin != "" {
				pname, opts := pluginToMihomo(plugin)
				if pname != "" {
					p["plugin"] = pname
					if len(opts) > 0 {
						p["plugin-opts"] = opts
					}
				}
			}
		}
	}
	return p, nil
}

func decodeFragment(s string) string {
	if v, err := url.PathUnescape(s); err == nil {
		return v
	}
	if v, err := url.QueryUnescape(s); err == nil {
		return v
	}
	return s
}

// pluginToMihomo converts SIP003 plugin strings like
// "obfs-local;obfs=http;obfs-host=bing.com" to mihomo plugin + plugin-opts.
func pluginToMihomo(plugin string) (string, map[string]any) {
	parts := strings.Split(plugin, ";")
	if len(parts) == 0 {
		return "", nil
	}
	name := strings.ToLower(strings.TrimSpace(parts[0]))
	kv := map[string]string{}
	flags := map[string]bool{}
	for _, p := range parts[1:] {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if k, v, ok := strings.Cut(p, "="); ok {
			kv[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		} else {
			flags[strings.ToLower(p)] = true
		}
	}
	opts := map[string]any{}
	switch name {
	case "obfs-local", "simple-obfs", "obfs":
		mode := firstNonEmpty(kv["obfs"], kv["mode"], "http")
		opts["mode"] = mode
		if h := firstNonEmpty(kv["obfs-host"], kv["host"]); h != "" {
			opts["host"] = h
		}
		return "obfs", opts
	case "v2ray-plugin":
		opts["mode"] = firstNonEmpty(kv["mode"], "websocket")
		if flags["tls"] || kv["tls"] == "true" {
			opts["tls"] = true
		}
		if h := kv["host"]; h != "" {
			opts["host"] = h
		}
		if path := kv["path"]; path != "" {
			opts["path"] = path
		}
		if flags["mux"] || kv["mux"] == "true" {
			opts["mux"] = true
		}
		return "v2ray-plugin", opts
	case "":
		return "", nil
	default:
		for k, v := range kv {
			opts[k] = v
		}
		for k := range flags {
			opts[k] = true
		}
		return name, opts
	}
}

func parseHysteria2Link(line string) (Proxy, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, fmt.Errorf("invalid hysteria2 link: %w", err)
	}
	host := u.Hostname()
	port, err := portFromURL(u)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	password := ""
	if u.User != nil {
		password = u.User.Username()
		if pw, ok := u.User.Password(); ok && pw != "" {
			password = password + ":" + pw
		}
	}
	if password == "" {
		password = firstNonEmpty(q.Get("auth"), q.Get("password"))
	}
	if host == "" || password == "" {
		return nil, fmt.Errorf("hysteria2 link missing host or password")
	}
	p := Proxy{
		"name":     linkName(u, host+":"+strconv.Itoa(port)),
		"type":     "hysteria2",
		"server":   host,
		"port":     port,
		"password": password,
	}
	if sni := firstNonEmpty(q.Get("sni"), q.Get("peer")); sni != "" {
		p["sni"] = sni
	}
	if queryBool(q, "insecure", "allowInsecure") {
		p["skip-cert-verify"] = true
	}
	if obfs := q.Get("obfs"); obfs != "" && strings.ToLower(obfs) != "none" {
		p["obfs"] = obfs
		if pw := q.Get("obfs-password"); pw != "" {
			p["obfs-password"] = pw
		}
	}
	if fp := firstNonEmpty(q.Get("pinSHA256"), q.Get("fingerprint")); fp != "" {
		p["fingerprint"] = fp
	}
	if alpn := splitList(q.Get("alpn")); len(alpn) > 0 {
		p["alpn"] = alpn
	}
	if up := q.Get("up"); up != "" {
		p["up"] = formatBandwidth(up)
	}
	if down := q.Get("down"); down != "" {
		p["down"] = formatBandwidth(down)
	}
	return p, nil
}

func formatBandwidth(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if _, err := strconv.Atoi(v); err == nil {
		return v + " Mbps"
	}
	return v
}

func parseTUICLink(line string) (Proxy, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, fmt.Errorf("invalid tuic link: %w", err)
	}
	host := u.Hostname()
	port, err := portFromURL(u)
	if err != nil {
		return nil, err
	}
	uuid, password := "", ""
	if u.User != nil {
		uuid = u.User.Username()
		password, _ = u.User.Password()
	}
	if host == "" || uuid == "" {
		return nil, fmt.Errorf("tuic link missing host or uuid")
	}
	q := u.Query()
	p := Proxy{
		"name":   linkName(u, host+":"+strconv.Itoa(port)),
		"type":   "tuic",
		"server": host,
		"port":   port,
		"uuid":   uuid,
	}
	if password != "" {
		p["password"] = password
	}
	if sni := firstNonEmpty(q.Get("sni"), q.Get("peer")); sni != "" {
		p["sni"] = sni
	}
	if alpn := splitList(q.Get("alpn")); len(alpn) > 0 {
		p["alpn"] = alpn
	}
	if cc := firstNonEmpty(q.Get("congestion_control"), q.Get("congestion-controller")); cc != "" {
		p["congestion-controller"] = cc
	}
	if mode := firstNonEmpty(q.Get("udp_relay_mode"), q.Get("udp-relay-mode")); mode != "" {
		p["udp-relay-mode"] = mode
	}
	if queryBool(q, "allow_insecure", "insecure", "allowInsecure") {
		p["skip-cert-verify"] = true
	}
	if queryBool(q, "disable_sni") {
		p["disable-sni"] = true
	}
	if queryBool(q, "reduce_rtt") {
		p["reduce-rtt"] = true
	}
	return p, nil
}

func parseSocksLink(line string) (Proxy, error) {
	// schemes "socks://" and "socks5://"
	schemeEnd := strings.Index(line, "://")
	if schemeEnd < 0 {
		return nil, fmt.Errorf("invalid socks link")
	}
	scheme := strings.ToLower(line[:schemeEnd])
	raw := strings.TrimSpace(line[schemeEnd+3:])
	name := ""
	if i := strings.Index(raw, "#"); i >= 0 {
		name = decodeFragment(raw[i+1:])
		raw = raw[:i]
	}
	if i := strings.Index(raw, "?"); i >= 0 {
		raw = raw[:i]
	}
	username, password := "", ""
	if at := strings.LastIndex(raw, "@"); at >= 0 {
		userinfo := raw[:at]
		raw = raw[at+1:]
		if dec, ok := decodeBase64Loose(userinfo); ok && strings.Contains(string(dec), ":") {
			userinfo = string(dec)
		} else if un, err := url.PathUnescape(userinfo); err == nil {
			userinfo = un
		}
		parts := strings.SplitN(userinfo, ":", 2)
		username = parts[0]
		if len(parts) == 2 {
			password = parts[1]
		}
	}
	host, port, err := splitHostPortLoose(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid socks server: %w", err)
	}
	if name == "" {
		name = host + ":" + strconv.Itoa(port)
	}
	p := Proxy{
		"name":   name,
		"type":   "socks5",
		"server": host,
		"port":   port,
		"udp":    true,
	}
	if username != "" {
		p["username"] = username
	}
	if password != "" {
		p["password"] = password
	}
	if scheme == "socks5+tls" || scheme == "socks" {
		// plain socks:// is unencrypted; keep socks5
	}
	if queryBoolFromValues(strings.ToLower(line), "tls=true") {
		p["tls"] = true
	}
	return p, nil
}

func queryBoolFromValues(s, needle string) bool {
	return strings.Contains(s, "?"+needle) || strings.Contains(s, "&"+needle)
}

func parseHTTPLink(line string) (Proxy, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, fmt.Errorf("invalid http link: %w", err)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("http link missing host")
	}
	port := 80
	isTLS := strings.EqualFold(u.Scheme, "https")
	if isTLS {
		port = 443
	}
	if ps := u.Port(); ps != "" {
		p, err := strconv.Atoi(ps)
		if err != nil || p <= 0 || p > 65535 {
			return nil, fmt.Errorf("invalid port %q", ps)
		}
		port = p
	}
	p := Proxy{
		"name":   linkName(u, host+":"+strconv.Itoa(port)),
		"type":   "http",
		"server": host,
		"port":   port,
	}
	if u.User != nil {
		p["username"] = u.User.Username()
		if pw, ok := u.User.Password(); ok {
			p["password"] = pw
		}
	}
	if isTLS {
		p["tls"] = true
	}
	if queryBool(u.Query(), "allowInsecure", "insecure", "skip-cert-verify") {
		p["skip-cert-verify"] = true
	}
	return p, nil
}

package sub

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestParseClashYAMLDropsDirtySections(t *testing.T) {
	raw := `
mixed-port: 7890
mode: global
dns:
  enable: true
  nameserver: ["8.8.8.8"]
tun:
  enable: true
rules:
  - AND,((NETWORK,UDP),(DST-PORT,443)),REJECT
  - MATCH,DIRECT
script:
  code: malicious
proxies:
  - name: "🇭🇰 香港 01"
    type: vmess
    server: hk.example.com
    port: 443
    uuid: 11111111-1111-1111-1111-111111111111
    alterId: 0
    cipher: auto
    tls: true
  - name: "US 01"
    type: vless
    server: us.example.com
    port: 8443
    uuid: 22222222-2222-2222-2222-222222222222
    network: ws
    tls: true
    servername: us.example.com
    ws-opts:
      path: /ws
  - name: "bad type"
    type: not-a-real-protocol
    server: x.example.com
    port: 1
`
	proxies, err := Parse([]byte(raw), "")
	if err != nil {
		t.Fatalf("Parse clash: %v", err)
	}
	if len(proxies) != 2 {
		t.Fatalf("expected 2 valid proxies, got %d", len(proxies))
	}
	if proxies[0].Type() != "vmess" || proxies[0].Name() != "🇭🇰 香港 01" {
		t.Errorf("unexpected proxy[0]: %+v", proxies[0])
	}
	if proxies[1].Type() != "vless" || proxies[1]["network"] != "ws" {
		t.Errorf("unexpected proxy[1]: %+v", proxies[1])
	}
	blob, _ := json.Marshal(proxies)
	for _, dirty := range []string{"UDP", "REJECT", "malicious", "8.8.8.8", "mixed-port"} {
		if strings.Contains(string(blob), dirty) {
			t.Errorf("parsed proxies leaked dirty content %q", dirty)
		}
	}
}

func TestParseBase64Subscription(t *testing.T) {
	links := strings.Join([]string{
		"vless://33333333-3333-3333-3333-333333333333@v.example.com:443?security=reality&sni=www.microsoft.com&fp=chrome&pbk=PUBKEY&sid=abcd&flow=xtls-rprx-vision&type=tcp#vless-reality",
		"trojan://pass%40word@t.example.com:443?sni=t.example.com&allowInsecure=1#trojan-node",
		"ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:secret")) + "@s.example.com:8388#ss-node",
	}, "\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(links))
	proxies, err := Parse([]byte(encoded), "")
	if err != nil {
		t.Fatalf("Parse base64: %v", err)
	}
	if len(proxies) != 3 {
		t.Fatalf("expected 3 proxies, got %d", len(proxies))
	}
	if proxies[0].Type() != "vless" || proxies[0]["name"] != "vless-reality" || proxies[0]["flow"] != "xtls-rprx-vision" {
		t.Errorf("vless mismatch: %+v", proxies[0])
	}
	ro, ok := proxies[0]["reality-opts"].(map[string]any)
	if !ok || ro["public-key"] != "PUBKEY" || ro["short-id"] != "abcd" {
		t.Errorf("reality opts mismatch: %+v", proxies[0]["reality-opts"])
	}
	if proxies[1].Type() != "trojan" || proxies[1]["password"] != "pass@word" || proxies[1]["skip-cert-verify"] != true {
		t.Errorf("trojan mismatch: %+v", proxies[1])
	}
	if proxies[2].Type() != "ss" || proxies[2]["cipher"] != "aes-256-gcm" || proxies[2]["password"] != "secret" {
		t.Errorf("ss mismatch: %+v", proxies[2])
	}
}

func TestParseShareLinks(t *testing.T) {
	cases := []struct {
		link string
		typ  string
		name string
	}{
		{"vless://44444444-4444-4444-4444-444444444444@g.example.com:443?security=tls&sni=g.example.com&type=grpc&serviceName=grpcsvc#grpc-vless", "vless", "grpc-vless"},
		{"vless://55555555-5555-5555-5555-555555555555@ws.example.com:443?security=tls&type=ws&path=%2Fchat&host=cdn.example.com#ws-vless", "vless", "ws-vless"},
		{"hysteria2://hy2pass@h.example.com:8443?sni=h.example.com&insecure=1&obfs=salamander&obfs-password=op#hy2-node", "hysteria2", "hy2-node"},
		{"hy2://hy2pass2@h2.example.com:8443?sni=h2.example.com#hy2-short", "hysteria2", "hy2-short"},
		{"tuic://66666666-6666-6666-6666-666666666666:tuicpass@tu.example.com:443?sni=tu.example.com&alpn=h3&congestion_control=bbr&udp_relay_mode=native#tuic-node", "tuic", "tuic-node"},
		{"socks://" + base64.StdEncoding.EncodeToString([]byte("user:pass")) + "@so.example.com:1080#socks-node", "socks5", "socks-node"},
		{"socks5://user2:pass2@so2.example.com:1080#socks5-plain", "socks5", "socks5-plain"},
		{"http://user:pass@hp.example.com:8080#http-node", "http", "http-node"},
		{"https://user:pass@hps.example.com:8443?allowInsecure=1#https-node", "http", "https-node"},
		{"ss://" + base64.StdEncoding.EncodeToString([]byte("chacha20-ietf-poly1305:pw@legacy.example.com:8388")) + "#ss-legacy", "ss", "ss-legacy"},
		{"ss://" + base64.RawURLEncoding.EncodeToString([]byte("2022-blake3-aes-128-gcm:pw2")) + "@s2.example.com:8388?plugin=obfs-local%3Bobfs%3Dhttp%3Bobfs-host%3Dbing.com#ss-obfs", "ss", "ss-obfs"},
	}
	for _, tc := range cases {
		p, err := ParseLink(tc.link)
		if err != nil {
			t.Errorf("ParseLink(%s): %v", tc.name, err)
			continue
		}
		if p.Type() != tc.typ || p.Name() != tc.name {
			t.Errorf("ParseLink(%s): got type=%s name=%s", tc.name, p.Type(), p.Name())
		}
	}

	// Detailed checks
	p, _ := ParseLink(cases[0].link)
	if p["network"] != "grpc" || p["tls"] != true {
		t.Errorf("grpc vless fields: %+v", p)
	}
	if g, _ := p["grpc-opts"].(map[string]any); g["grpc-service-name"] != "grpcsvc" {
		t.Errorf("grpc opts: %+v", p["grpc-opts"])
	}
	p, _ = ParseLink(cases[1].link)
	ws, _ := p["ws-opts"].(map[string]any)
	if ws["path"] != "/chat" {
		t.Errorf("ws path: %+v", ws)
	}
	if h, _ := ws["headers"].(map[string]any); h["Host"] != "cdn.example.com" {
		t.Errorf("ws host header: %+v", ws)
	}
	p, _ = ParseLink(cases[2].link)
	if p["obfs"] != "salamander" || p["obfs-password"] != "op" || p["skip-cert-verify"] != true {
		t.Errorf("hy2 fields: %+v", p)
	}
	p, _ = ParseLink(cases[4].link)
	if p["uuid"] != "66666666-6666-6666-6666-666666666666" || p["password"] != "tuicpass" || p["congestion-controller"] != "bbr" {
		t.Errorf("tuic fields: %+v", p)
	}
	p, _ = ParseLink(cases[5].link)
	if p["username"] != "user" || p["password"] != "pass" {
		t.Errorf("socks base64 userinfo: %+v", p)
	}
	p, _ = ParseLink(cases[9].link)
	if p["server"] != "legacy.example.com" || p["port"] != 8388 {
		t.Errorf("ss legacy: %+v", p)
	}
	p, _ = ParseLink(cases[10].link)
	if p["plugin"] != "obfs" {
		t.Errorf("ss plugin: %+v", p)
	}
	if po, _ := p["plugin-opts"].(map[string]any); po["mode"] != "http" || po["host"] != "bing.com" {
		t.Errorf("ss plugin opts: %+v", p["plugin-opts"])
	}
}

func TestParseVMessLink(t *testing.T) {
	payload := map[string]any{
		"v": "2", "ps": "vmess-ws", "add": "vm.example.com", "port": "443", "id": "77777777-7777-7777-7777-777777777777",
		"aid": "0", "scy": "auto", "net": "ws", "type": "none", "host": "cdn.example.com", "path": "/vm", "tls": "tls", "sni": "vm.example.com",
	}
	b, _ := json.Marshal(payload)
	p, err := ParseLink("vmess://" + base64.StdEncoding.EncodeToString(b))
	if err != nil {
		t.Fatalf("ParseLink vmess: %v", err)
	}
	if p.Type() != "vmess" || p.Name() != "vmess-ws" || p["tls"] != true || p["network"] != "ws" {
		t.Errorf("vmess fields: %+v", p)
	}
	if ws, _ := p["ws-opts"].(map[string]any); ws["path"] != "/vm" {
		t.Errorf("vmess ws opts: %+v", p["ws-opts"])
	}
}

func TestParseSingBoxJSON(t *testing.T) {
	doc := map[string]any{
		"outbounds": []any{
			map[string]any{"type": "selector", "tag": "proxy", "outbounds": []string{"a"}},
			map[string]any{"type": "direct", "tag": "direct"},
			map[string]any{
				"type": "vless", "tag": "sb-vless", "server": "sb.example.com", "server_port": 443,
				"uuid": "88888888-8888-8888-8888-888888888888", "flow": "xtls-rprx-vision",
				"tls": map[string]any{
					"enabled": true, "server_name": "sb.example.com", "insecure": false,
					"utls":    map[string]any{"enabled": true, "fingerprint": "chrome"},
					"reality": map[string]any{"enabled": true, "public_key": "SBPBK", "short_id": "1234"},
				},
			},
			map[string]any{
				"type": "trojan", "tag": "sb-trojan", "server": "st.example.com", "server_port": 443, "password": "tpw",
				"tls":       map[string]any{"enabled": true, "server_name": "st.example.com", "insecure": true},
				"transport": map[string]any{"type": "ws", "path": "/sbt", "headers": map[string]any{"Host": "cdn.sb.example.com"}},
			},
			map[string]any{
				"type": "shadowsocks", "tag": "sb-ss", "server": "ss.example.com", "server_port": 8388,
				"method": "aes-128-gcm", "password": "sspw", "plugin": "obfs-local", "plugin_opts": "obfs=http;obfs-host=example.org",
			},
			map[string]any{
				"type": "hysteria2", "tag": "sb-hy2", "server": "hy.example.com", "server_port": 8443, "password": "hypw",
				"obfs": map[string]any{"type": "salamander", "password": "opw"},
				"tls":  map[string]any{"enabled": true, "server_name": "hy.example.com"},
			},
			map[string]any{
				"type": "socks", "tag": "sb-socks", "server": "so.example.com", "server_port": 1080, "version": "5",
				"username": "u", "password": "p",
			},
			map[string]any{
				"type": "http", "tag": "sb-http", "server": "ht.example.com", "server_port": 443,
				"tls": map[string]any{"enabled": true, "server_name": "ht.example.com"},
			},
		},
	}
	b, _ := json.Marshal(doc)
	proxies, err := Parse(b, "")
	if err != nil {
		t.Fatalf("Parse sing-box: %v", err)
	}
	if len(proxies) != 6 {
		t.Fatalf("expected 6 proxy outbounds, got %d: %v", len(proxies), Names(proxies))
	}
	byName := map[string]Proxy{}
	for _, p := range proxies {
		byName[p.Name()] = p
	}
	v := byName["sb-vless"]
	if v["type"] != "vless" || v["servername"] != "sb.example.com" || v["tls"] != true || v["flow"] != "xtls-rprx-vision" {
		t.Errorf("sb vless: %+v", v)
	}
	if ro, _ := v["reality-opts"].(map[string]any); ro["public-key"] != "SBPBK" || ro["short-id"] != "1234" {
		t.Errorf("sb vless reality: %+v", v["reality-opts"])
	}
	tr := byName["sb-trojan"]
	if tr["type"] != "trojan" || tr["skip-cert-verify"] != true || tr["network"] != "ws" {
		t.Errorf("sb trojan: %+v", tr)
	}
	ss := byName["sb-ss"]
	if ss["type"] != "ss" || ss["cipher"] != "aes-128-gcm" || ss["plugin"] != "obfs" {
		t.Errorf("sb ss: %+v", ss)
	}
	hy := byName["sb-hy2"]
	if hy["type"] != "hysteria2" || hy["obfs"] != "salamander" || hy["obfs-password"] != "opw" {
		t.Errorf("sb hy2: %+v", hy)
	}
	so := byName["sb-socks"]
	if so["type"] != "socks5" || so["username"] != "u" {
		t.Errorf("sb socks: %+v", so)
	}
	ht := byName["sb-http"]
	if ht["type"] != "http" || ht["tls"] != true {
		t.Errorf("sb http: %+v", ht)
	}
}

func TestParseWireGuardConf(t *testing.T) {
	conf := `
[Interface]
PrivateKey = eCtXsJZ27+4PbhDkHnB923tkUn2Gj59wZw5wFA75MnU=
Address = 172.16.0.2/32, fd01:5ca1:ab1e:80fa:ab85:6eea:213f:f4a5/128
DNS = 1.1.1.1, 8.8.8.8
MTU = 1408

[Peer]
PublicKey = Cr8hWlKvtDt7nrvf+f0brNQQzabAqrjfBvas9pmowjo=
PresharedKey = PSKPSKPSKPSKPSKPSKPSKPSKPSKPSKPSKPSK0=
Endpoint = engage.cloudflareclient.com:2408
AllowedIPs = 0.0.0.0/0, ::/0
PersistentKeepalive = 25

[Peer]
PublicKey = BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=
Endpoint = [2606:4700:d0::a29f:c001]:500
`
	proxies, err := Parse([]byte(conf), "wg-test")
	if err != nil {
		t.Fatalf("Parse wireguard: %v", err)
	}
	if len(proxies) != 2 {
		t.Fatalf("expected 2 peers, got %d", len(proxies))
	}
	p := proxies[0]
	if p.Type() != "wireguard" || p.Name() != "wg-test-1" || p["server"] != "engage.cloudflareclient.com" || p["port"] != 2408 {
		t.Errorf("wg peer0: %+v", p)
	}
	if p["ip"] != "172.16.0.2" || p["ipv6"] != "fd01:5ca1:ab1e:80fa:ab85:6eea:213f:f4a5" || p["mtu"] != 1408 {
		t.Errorf("wg interface fields: %+v", p)
	}
	if p["persistent-keepalive"] != 25 || p["pre-shared-key"] != "PSKPSKPSKPSKPSKPSKPSKPSKPSKPSKPSKPSK0=" {
		t.Errorf("wg peer fields: %+v", p)
	}
	if p2 := proxies[1]; p2["server"] != "2606:4700:d0::a29f:c001" || p2["port"] != 500 {
		t.Errorf("wg ipv6 endpoint: %+v", p2)
	}
}

func TestParseUserInfo(t *testing.T) {
	ui := ParseUserInfo("upload=1048576; download=2097152; total=10737418240; expire=1800000000")
	if ui == nil {
		t.Fatal("expected userinfo")
	}
	if ui.Upload != 1048576 || ui.Download != 2097152 || ui.Total != 10737418240 || ui.Expire != 1800000000 {
		t.Errorf("userinfo mismatch: %+v", ui)
	}
	if ui.Used() != 3145728 {
		t.Errorf("used mismatch: %d", ui.Used())
	}
	if ParseUserInfo("") != nil || ParseUserInfo("garbage") != nil {
		t.Errorf("expected nil for invalid header")
	}
}

func TestDedupeNames(t *testing.T) {
	existing := map[string]bool{"vane-proxy": true}
	in := []Proxy{
		{"name": "Node", "type": "ss"},
		{"name": "node", "type": "ss"},
		{"name": "", "type": "ss"},
		{"name": "Vane-Proxy", "type": "ss"},
	}
	out := DedupeNames(in, existing)
	if out[0].Name() != "Node" || out[1].Name() != "node 2" || out[2].Name() != "node-3" || out[3].Name() != "Vane-Proxy 2" {
		t.Errorf("dedupe names: %q %q %q %q", out[0].Name(), out[1].Name(), out[2].Name(), out[3].Name())
	}
	// original maps must not be mutated
	if in[1].Name() != "node" {
		t.Errorf("DedupeNames mutated input")
	}
}

func TestParseUnrecognized(t *testing.T) {
	if _, err := Parse([]byte("hello world this is not a subscription"), ""); err == nil {
		t.Errorf("expected error for unrecognized format")
	}
}

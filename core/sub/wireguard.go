package sub

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ParseWireGuardConf parses a WireGuard .conf ([Interface] + one or more [Peer]
// sections) into mihomo wireguard proxy entries.
func ParseWireGuardConf(data []byte, hint string) ([]Proxy, error) {
	sections, err := parseINISections(data)
	if err != nil {
		return nil, err
	}
	iface := sections["interface"]
	if len(iface) == 0 {
		return nil, errors.New("wireguard config missing [Interface]")
	}
	privateKey := firstNonEmpty(iface["privatekey"], iface["private-key"])
	if privateKey == "" {
		return nil, errors.New("wireguard config missing PrivateKey")
	}
	ipv4, ipv6 := splitWireGuardAddresses(iface["address"])
	mtu, _ := strconv.Atoi(strings.TrimSpace(iface["mtu"]))
	dns := splitList(iface["dns"])

	if len(sections["peer"]) == 0 {
		return nil, errors.New("wireguard config missing [Peer]")
	}
	// parseINISections stores duplicate sections as "peer", "peer#2", "peer#3", ...
	var peers []map[string]string
	for i := 1; ; i++ {
		key := "peer"
		if i > 1 {
			key = fmt.Sprintf("peer#%d", i)
		}
		p, ok := sections[key]
		if !ok || len(p) == 0 {
			break
		}
		peers = append(peers, p)
	}
	if len(peers) == 0 {
		return nil, errors.New("wireguard config missing [Peer]")
	}

	var out []Proxy
	for idx, peer := range peers {
		publicKey := firstNonEmpty(peer["publickey"], peer["public-key"])
		endpoint := firstNonEmpty(peer["endpoint"])
		if publicKey == "" || endpoint == "" {
			continue
		}
		host, port, err := splitHostPortLoose(endpoint)
		if err != nil {
			return nil, fmt.Errorf("invalid wireguard endpoint %q: %w", endpoint, err)
		}
		name := strings.TrimSpace(hint)
		if name == "" {
			name = "wireguard"
		}
		if len(peers) > 1 {
			name = fmt.Sprintf("%s-%d", name, idx+1)
		} else if strings.TrimSpace(hint) == "" {
			name = fmt.Sprintf("%s-%s", name, host)
		}
		p := Proxy{
			"name":        name,
			"type":        "wireguard",
			"server":      host,
			"port":        port,
			"private-key": privateKey,
			"public-key":  publicKey,
			"udp":         true,
		}
		if psk := firstNonEmpty(peer["presharedkey"], peer["pre-shared-key"]); psk != "" {
			p["pre-shared-key"] = psk
		}
		if ipv4 != "" {
			p["ip"] = ipv4
		}
		if ipv6 != "" {
			p["ipv6"] = ipv6
		}
		if mtu > 0 {
			p["mtu"] = mtu
		}
		if len(dns) > 0 {
			p["remote-dns-resolve"] = true
			p["dns"] = dns
		}
		if ka, err := strconv.Atoi(strings.TrimSpace(peer["persistentkeepalive"])); err == nil && ka > 0 {
			p["persistent-keepalive"] = ka
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, errors.New("wireguard config contains no usable peer")
	}
	return out, nil
}

func splitWireGuardAddresses(address string) (ipv4, ipv6 string) {
	for _, part := range splitList(address) {
		ip, _, err := net.ParseCIDR(part)
		if err != nil {
			ip = net.ParseIP(part)
		}
		if ip == nil {
			continue
		}
		if v4 := ip.To4(); v4 != nil {
			if ipv4 == "" {
				ipv4 = v4.String()
			}
		} else if ipv6 == "" {
			ipv6 = ip.String()
		}
	}
	return
}

// parseINISections parses a simple INI file. Duplicate sections receive keys
// "name#2", "name#3", ...; keys are lower-cased with spaces removed.
func parseINISections(data []byte) (map[string]map[string]string, error) {
	sections := map[string]map[string]string{}
	counts := map[string]int{}
	current := ""
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			counts[name]++
			if counts[name] == 1 {
				current = name
			} else {
				current = fmt.Sprintf("%s#%d", name, counts[name])
			}
			if _, ok := sections[current]; !ok {
				sections[current] = map[string]string{}
			}
			continue
		}
		if current == "" {
			continue
		}
		if i := strings.IndexAny(line, "=:"); i > 0 {
			key := strings.ToLower(strings.TrimSpace(line[:i]))
			key = strings.ReplaceAll(key, " ", "")
			val := strings.TrimSpace(line[i+1:])
			// strip trailing inline comments (WireGuard values never contain # or ;)
			if j := strings.IndexAny(val, "#;"); j >= 0 {
				val = strings.TrimSpace(val[:j])
			}
			sections[current][key] = val
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return sections, nil
}

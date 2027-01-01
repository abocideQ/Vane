package api

import (
	"fmt"
	"net"
	"strings"

	"vane/core/platform"
)

// updateProxyURLs returns local proxy candidates tried after a direct
// connection to GitHub fails. Vane's own mixed-port proxy comes first, then
// the system proxy (if manually configured by the user / another client).
func (a *App) updateProxyURLs() []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		raw = strings.TrimSpace(strings.Trim(raw, `"'`))
		if raw == "" {
			return
		}
		if !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		key := strings.ToLower(raw)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, raw)
	}

	a.mu.RLock()
	mixedPort := a.settings.MixedPort
	relayPort := a.relayPort
	a.mu.RUnlock()
	if mixedPort > 0 {
		add(fmt.Sprintf("http://127.0.0.1:%d", mixedPort))
	}
	// The relay listener always forwards through Vane-Proxy (the selected
	// node), independent of the current smart/global/direct mode.
	if relayPort > 0 && relayPort != mixedPort {
		add(fmt.Sprintf("socks5://127.0.0.1:%d", relayPort))
	}
	if a.plat != nil {
		if st, err := a.plat.GetSystemProxy(); err == nil {
			for _, u := range systemProxyCandidates(st) {
				add(u)
			}
		}
	}
	return out
}

func systemProxyCandidates(st platform.SystemProxyState) []string {
	var addAddr func(string) string
	addAddr = func(raw string) string {
		raw = strings.TrimSpace(strings.Trim(raw, `"'`))
		if raw == "" || raw == platform.AbsentMarker {
			return ""
		}
		if strings.Contains(raw, "://") {
			return raw
		}
		if strings.ContainsAny(raw, "=;") {
			for _, want := range []string{"https=", "http="} {
				for _, part := range strings.Split(raw, ";") {
					part = strings.TrimSpace(part)
					if strings.HasPrefix(strings.ToLower(part), want) {
						if u := addAddr(part[len(want):]); u != "" {
							return u
						}
					}
				}
			}
			return ""
		}
		if !strings.Contains(raw, ":") {
			return ""
		}
		return "http://" + raw
	}
	switch strings.ToLower(st.Backend) {
	case "windows":
		if strings.TrimSpace(st.Raw["ProxyEnable"]) != "1" {
			return nil
		}
		if u := addAddr(st.Raw["ProxyServer"]); u != "" {
			return []string{u}
		}
	case "gnome":
		mode := strings.Trim(strings.TrimSpace(st.Raw["org.gnome.system.proxy|mode"]), "'")
		if mode != "manual" {
			return nil
		}
		host := strings.Trim(strings.TrimSpace(st.Raw["org.gnome.system.proxy.http|host"]), "'")
		port := strings.Trim(strings.TrimSpace(st.Raw["org.gnome.system.proxy.http|port"]), "'")
		if host != "" && port != "" {
			return []string{"http://" + net.JoinHostPort(host, port)}
		}
	case "kde":
		if strings.TrimSpace(st.Raw["ProxyType"]) != "1" {
			return nil
		}
		if u := addAddr(st.Raw["httpProxy"]); u != "" {
			return []string{u}
		}
	}
	return nil
}

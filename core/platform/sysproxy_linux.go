//go:build linux

package platform

import (
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strings"
)

// Linux system proxy support: GNOME gsettings and KDE kwriteconfig5/6.

type gnomeKey struct {
	schema string
	key    string
}

var gnomeKeys = []gnomeKey{
	{"org.gnome.system.proxy", "mode"},
	{"org.gnome.system.proxy", "autoconfig-url"},
	{"org.gnome.system.proxy.http", "host"},
	{"org.gnome.system.proxy.http", "port"},
	{"org.gnome.system.proxy.https", "host"},
	{"org.gnome.system.proxy.https", "port"},
	{"org.gnome.system.proxy.socks", "host"},
	{"org.gnome.system.proxy.socks", "port"},
}

func (linuxPlatform) gnomeAvailable() bool {
	if _, err := exec.LookPath("gsettings"); err != nil {
		return false
	}
	return exec.Command("gsettings", "get", "org.gnome.system.proxy", "mode").Run() == nil
}

func (linuxPlatform) kdeTool() (kwrite, kread string, ok bool) {
	for _, pair := range [][2]string{{"kwriteconfig6", "kreadconfig6"}, {"kwriteconfig5", "kreadconfig5"}} {
		if _, err := exec.LookPath(pair[0]); err == nil {
			if _, err := exec.LookPath(pair[1]); err == nil {
				return pair[0], pair[1], true
			}
		}
	}
	return "", "", false
}

func gsettingsGet(schema, key string) (string, error) {
	out, err := exec.Command("gsettings", "get", schema, key).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func gsettingsSet(schema, key, value string) error {
	out, err := exec.Command("gsettings", "set", schema, key, value).CombinedOutput()
	if err != nil {
		return fmt.Errorf("gsettings set %s %s: %v: %s", schema, key, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (p linuxPlatform) kdeRead(tool, key string) string {
	out, _ := exec.Command(tool, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", key).Output()
	return strings.TrimSpace(string(out))
}

func kdeWrite(tool, key, value string) error {
	out, err := exec.Command(tool, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", key, value).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", tool, key, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (p linuxPlatform) GetSystemProxy() (SystemProxyState, error) {
	if p.gnomeAvailable() {
		raw := map[string]string{}
		for _, gk := range gnomeKeys {
			v, err := gsettingsGet(gk.schema, gk.key)
			if err != nil {
				v = AbsentMarker
			}
			raw[gk.schema+"|"+gk.key] = v
		}
		return SystemProxyState{Backend: "gnome", Raw: raw}, nil
	}
	if _, kread, ok := p.kdeTool(); ok {
		raw := map[string]string{}
		for _, key := range []string{"ProxyType", "httpProxy", "httpsProxy", "socksProxy", "NoProxyFor"} {
			v := p.kdeRead(kread, key)
			if v == "" {
				v = AbsentMarker
			}
			raw[key] = v
		}
		return SystemProxyState{Backend: "kde", Raw: raw}, nil
	}
	return SystemProxyState{Backend: "none", Raw: map[string]string{}}, nil
}

func (p linuxPlatform) SetSystemProxy(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		host = "127.0.0.1"
		port = "7890"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	if p.gnomeAvailable() {
		q := "'" + host + "'"
		if err := gsettingsSet("org.gnome.system.proxy", "mode", "'manual'"); err != nil {
			return err
		}
		for _, proto := range []string{"http", "https", "socks"} {
			if err := gsettingsSet("org.gnome.system.proxy."+proto, "host", q); err != nil {
				return err
			}
			if err := gsettingsSet("org.gnome.system.proxy."+proto, "port", port); err != nil {
				return err
			}
		}
		return nil
	}
	if kwrite, _, ok := p.kdeTool(); ok {
		if err := kdeWrite(kwrite, "ProxyType", "1"); err != nil {
			return err
		}
		if err := kdeWrite(kwrite, "httpProxy", "http://"+addr); err != nil {
			return err
		}
		if err := kdeWrite(kwrite, "httpsProxy", "http://"+addr); err != nil {
			return err
		}
		return kdeWrite(kwrite, "socksProxy", "socks://"+addr)
	}
	return errors.New("no supported desktop environment (gsettings / kwriteconfig) found")
}

func (p linuxPlatform) RestoreSystemProxy(state SystemProxyState) error {
	switch state.Backend {
	case "gnome":
		var firstErr error
		for _, gk := range gnomeKeys {
			raw, ok := state.Raw[gk.schema+"|"+gk.key]
			if !ok || raw == AbsentMarker {
				continue
			}
			if err := gsettingsSet(gk.schema, gk.key, raw); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	case "kde":
		kwrite, _, ok := p.kdeTool()
		if !ok {
			return errors.New("kwriteconfig not found")
		}
		var firstErr error
		for key, raw := range state.Raw {
			if raw == AbsentMarker {
				continue
			}
			if err := kdeWrite(kwrite, key, raw); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	case "", "none":
		return nil
	default:
		return fmt.Errorf("unknown proxy backend %q", state.Backend)
	}
}

func (p linuxPlatform) ClearSystemProxy() error {
	if p.gnomeAvailable() {
		return gsettingsSet("org.gnome.system.proxy", "mode", "'none'")
	}
	if kwrite, _, ok := p.kdeTool(); ok {
		return kdeWrite(kwrite, "ProxyType", "0")
	}
	return nil
}

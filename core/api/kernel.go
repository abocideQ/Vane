package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"vane/core/mihomo"
	"vane/core/mode"
	"vane/core/platform"
	"vane/core/store"
)

type subRefreshEntry struct {
	cancel context.CancelFunc
}

func (a *App) registerSubRefresh(id string, cancel context.CancelFunc) *subRefreshEntry {
	entry := &subRefreshEntry{cancel: cancel}
	a.subRefreshMu.Lock()
	if a.subRefreshCancels == nil {
		a.subRefreshCancels = map[string]*subRefreshEntry{}
	}
	if prev := a.subRefreshCancels[id]; prev != nil {
		prev.cancel()
	}
	a.subRefreshCancels[id] = entry
	a.subRefreshMu.Unlock()
	return entry
}

func (a *App) unregisterSubRefresh(id string, entry *subRefreshEntry) {
	a.subRefreshMu.Lock()
	if a.subRefreshCancels[id] == entry {
		delete(a.subRefreshCancels, id)
	}
	a.subRefreshMu.Unlock()
	entry.cancel()
}

func (a *App) cancelSubRefresh(id string) {
	a.subRefreshMu.Lock()
	entry := a.subRefreshCancels[id]
	delete(a.subRefreshCancels, id)
	a.subRefreshMu.Unlock()
	if entry != nil {
		entry.cancel()
	}
}

func (a *App) newKernelManager(bin string) *mihomo.Manager {
	mgr := mihomo.NewManager(bin, a.workDir, a.runtimePath, fmt.Sprintf("127.0.0.1:%d", a.controllerPort), a.secret)
	mgr.SetLogger(func(line string) { a.logs.AddKernel(line) })
	mgr.SetOnExit(func() { a.handleKernelUnexpectedExit(mgr) })
	return mgr
}

func (a *App) hasProxyNodes() bool {
	return len(a.aggregateProxies()) > 0
}

func (a *App) availableRegionGroups() []string {
	proxies := a.aggregateProxies()
	auto := mihomo.DetectRegionGroups(proxies)
	a.mu.RLock()
	custom := a.settings.CustomRegionGroups
	a.mu.RUnlock()
	groups := mihomo.MergeRegionGroups(auto, custom)
	out := make([]string, 0, len(groups))
	for code, members := range groups {
		if strings.TrimSpace(code) != "" && len(members) > 0 {
			out = append(out, code)
		}
	}
	sort.Strings(out)
	return out
}

// fallbackGlobalWithoutNodes explicitly exits global mode when the last node
// disappears, instead of silently sending global traffic DIRECT.
func (a *App) fallbackGlobalWithoutNodes(ctx context.Context, reason string) {
	if a.modeSw.Current() != mode.Global || a.hasProxyNodes() {
		return
	}
	a.logs.Warnf("[vane] %s：没有可用节点，全局代理已切换为智能模式", reason)
	msg := "当前没有可用节点，全局代理已切换为智能模式"
	if a.kernelHealthy(ctx) {
		if _, err := a.SetMode(ctx, mode.Smart); err == nil {
			a.events.Publish("notice", map[string]string{"message": msg})
			return
		}
	}
	a.modeSw.SetCurrent(mode.Smart)
	a.mu.Lock()
	a.settings.Mode = string(mode.Smart)
	a.settings.LastMode = string(mode.Smart)
	st := a.settings
	a.mu.Unlock()
	_ = a.store.SaveSettings(st)
	a.events.Publish("mode", map[string]any{"mode": mode.Smart})
	a.events.Publish("notice", map[string]string{"message": msg})
}

// ensureKernelRunning restarts a stopped/crashed sidecar using the current
// config so the user can retry enabling the proxy without restarting Vane.
func (a *App) ensureKernelRunning(ctx context.Context) error {
	a.mu.RLock()
	mgr := a.mihomoMgr
	started := a.started
	a.mu.RUnlock()
	if !started || mgr == nil {
		return errors.New("mihomo 内核未运行")
	}
	if mgr.IsRunning() && a.kernelHealthy(ctx) {
		return nil
	}
	if mgr.IsRunning() {
		_ = mgr.Stop()
	}
	rctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if err := mgr.Start(rctx); err != nil {
		return fmt.Errorf("mihomo 内核未运行，重启失败: %w", err)
	}
	if _, err := a.modeSw.Apply(rctx, parseModeOr(a.settingsSnapshot().Mode, mode.Smart)); err != nil {
		a.logs.Warnf("[vane] 重启内核后应用模式失败: %v", err)
	}
	a.events.Publish("status", map[string]any{})
	return nil
}

// handleKernelUnexpectedExit releases any system proxy takeover left behind by
// a crashed kernel so the OS network is never stranded pointing at a dead port.
func (a *App) handleKernelUnexpectedExit(mgr *mihomo.Manager) {
	a.mu.RLock()
	current := a.mihomoMgr
	started := a.started
	a.mu.RUnlock()
	if !started || current != mgr {
		return
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	current = a.mihomoMgr
	started = a.started
	takeover := a.settings.Takeover
	a.mu.RUnlock()
	if !started || current != mgr {
		return
	}
	a.logs.Errorf("[vane] mihomo 内核意外退出，正在恢复网络接管")

	if takeover == store.TakeoverSystemProxy || takeover == store.TakeoverTun {
		a.mu.Lock()
		a.settings.LastTakeover = takeover
		a.settings.Takeover = store.TakeoverPortOnly
		st := a.settings
		a.mu.Unlock()
		_ = a.store.SaveSettings(st)
		a.events.Publish("takeover", map[string]string{"takeover": store.TakeoverPortOnly})
	}

	if df, err := a.store.GetDirtyFlag(); err == nil && df != nil {
		cur, gerr := a.plat.GetSystemProxy()
		if gerr == nil && systemProxyManagedBy(cur, df.Addr) {
			if rerr := a.disableSystemProxy(); rerr != nil {
				a.logs.Errorf("[vane] 内核退出后恢复系统代理失败: %v", rerr)
			}
		} else if gerr == nil {
			// The user (or another client) has already changed the system
			// proxy away from Vane; don't overwrite their new setting.
			_ = a.store.ClearDirtyFlag()
		}
	}

	a.events.Publish("power", PowerResult{Powered: false, Mode: a.modeSw.Current(), Takeover: store.TakeoverPortOnly})
	a.events.Publish("status", map[string]any{})
	a.events.Publish("notice", map[string]string{"message": "内核意外退出，已恢复系统代理，可重新开启代理重试"})
}

func systemProxyManagedBy(st platform.SystemProxyState, addr string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return false
	}
	switch strings.ToLower(st.Backend) {
	case "fake":
		return true
	case "windows":
		if strings.TrimSpace(st.Raw["ProxyEnable"]) != "1" {
			return false
		}
		return normalizeProxyAddr(st.Raw["ProxyServer"]) == normalizeProxyAddr(addr)
	case "gnome":
		modeVal := strings.Trim(strings.TrimSpace(st.Raw["org.gnome.system.proxy|mode"]), "'")
		if modeVal != "manual" {
			return false
		}
		host := strings.Trim(strings.TrimSpace(st.Raw["org.gnome.system.proxy.http|host"]), "'")
		port := strings.Trim(strings.TrimSpace(st.Raw["org.gnome.system.proxy.http|port"]), "'")
		if host == "" || port == "" {
			return false
		}
		return normalizeProxyAddr(net.JoinHostPort(host, port)) == normalizeProxyAddr(addr)
	case "kde":
		if strings.TrimSpace(st.Raw["ProxyType"]) != "1" {
			return false
		}
		return normalizeProxyAddr(st.Raw["httpProxy"]) == normalizeProxyAddr(addr)
	default:
		return true
	}
}

func portAvailable(port int, allowLAN bool) bool {
	host := "127.0.0.1"
	if allowLAN {
		host = "0.0.0.0"
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", host, port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func waitProxyListen(ctx context.Context, port int, timeout time.Duration) error {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		d := net.Dialer{Timeout: 300 * time.Millisecond}
		c, err := d.DialContext(ctx, "tcp", addr)
		if err == nil {
			_ = c.Close()
			return nil
		}
		lastErr = err
		if ctx.Err() != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = errors.New("timeout")
	}
	return lastErr
}

func normalizeProxyAddr(raw string) string {
	s := strings.TrimSpace(strings.Trim(raw, `"'`))
	if s == "" || s == platform.AbsentMarker {
		return ""
	}
	if strings.Contains(s, "=") || strings.Contains(s, ";") {
		for _, want := range []string{"https=", "http="} {
			for _, part := range strings.Split(s, ";") {
				part = strings.TrimSpace(part)
				if strings.HasPrefix(strings.ToLower(part), want) {
					return normalizeProxyAddr(part[len(want):])
				}
			}
		}
		return ""
	}
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	return strings.TrimRight(strings.ToLower(s), "/")
}

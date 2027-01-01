// Package api implements Vane's unified control layer: the App controller that
// orchestrates mihomo, Smart Router, guards, subscriptions, script and
// persistence, plus the local HTTP / WebSocket API shared by the desktop shell
// and the headless daemon.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vane/core/guard"
	"vane/core/mihomo"
	"vane/core/mode"
	"vane/core/platform"
	"vane/core/router"
	"vane/core/script"
	"vane/core/store"
	"vane/core/sub"
	"vane/core/update"
)

// Version is the Vane release version (overridable via -ldflags).
var Version = "0.1.0"

// Options configures NewApp.
type Options struct {
	DataDir    string
	MihomoPath string
	Platform   platform.Platform
	// ExitFunc is called after graceful shutdown when the running instance must
	// terminate itself (e.g. after UAC elevation spawned the new instance).
	// Defaults to os.Exit; tests inject a channel-backed stub.
	ExitFunc func(int)
}

// App is Vane's central controller.
type App struct {
	version string
	dataDir string
	opts    Options

	runtimePath string
	workDir     string
	mihomoPath  string
	secret      string
	apiToken    string
	geoIP       *router.GeoIPResolver
	exitFn      func(int)

	controllerPort   int
	relayPort        int
	smartPort        int
	regionRelayPorts map[string]int
	regionRelays     map[string]string

	store    *store.Store
	plat     platform.Platform
	logs     *LogBuffer
	events   *EventHub
	guardMgr *guard.Manager
	script   *script.Engine

	mihomoMgr     *mihomo.Manager
	mihomoClient  *mihomo.Client
	modeSw        *mode.Switcher
	routerSrv     *router.Server
	updateChecker *update.Checker
	updateCheckMu sync.Mutex
	updateMu      sync.Mutex
	updateInfo    *update.Info
	filePicker    FilePickerFunc

	mu       sync.RWMutex
	settings store.Settings
	started  bool
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup

	opMu          sync.Mutex // serializes takeover / settings / kernel reconfiguration
	reloadMu      sync.Mutex // serializes runtime.yaml regeneration + reload
	shutdownHooks []func(context.Context)

	subRefreshMu      sync.Mutex
	subRefreshCancels map[string]*subRefreshEntry

	trafficUp   atomic.Int64
	trafficDown atomic.Int64
}

// NewApp initializes persistence, guard manager, script engine and the API
// client, without starting mihomo or the Smart Router yet.
func NewApp(opts Options) (*App, error) {
	if strings.TrimSpace(opts.DataDir) == "" {
		if env := strings.TrimSpace(os.Getenv("VANE_DATA_DIR")); env != "" {
			opts.DataDir = env
		} else if dir, err := os.UserConfigDir(); err == nil {
			opts.DataDir = filepath.Join(dir, "Vane")
		} else {
			opts.DataDir = filepath.Join(".", "vane-data")
		}
	}
	abs, err := filepath.Abs(opts.DataDir)
	if err == nil {
		opts.DataDir = abs
	}
	if err := os.MkdirAll(opts.DataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(opts.DataDir, "mihomo"), 0o755); err != nil {
		return nil, fmt.Errorf("create mihomo work dir: %w", err)
	}
	st, err := store.Open(filepath.Join(opts.DataDir, "vane.db"))
	if err != nil {
		return nil, err
	}
	settings, err := st.GetSettings()
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("load settings: %w", err)
	}
	gState, err := st.GetGuardState()
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("load guard state: %w", err)
	}
	guardMgr, err := guard.NewManager(gState)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	src, err := st.GetScript()
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	if strings.TrimSpace(src) == "" {
		src = script.DefaultScript
	}
	eng := script.NewEngine(src)
	pl := opts.Platform
	if pl == nil {
		pl = platform.New()
	}

	a := &App{
		version: Version,
		dataDir: opts.DataDir,
		opts:    opts,
		// runtime.yaml lives inside mihomo's home dir (-d workDir) so the
		// controller's PUT /configs reload passes mihomo's SAFE_PATHS check.
		runtimePath:      filepath.Join(opts.DataDir, "mihomo", "runtime.yaml"),
		workDir:          filepath.Join(opts.DataDir, "mihomo"),
		store:            st,
		plat:             pl,
		events:           NewEventHub(),
		guardMgr:         guardMgr,
		script:           eng,
		settings:         settings,
		regionRelayPorts: map[string]int{},
		regionRelays:     map[string]string{},
	}
	a.logs = NewLogBuffer(1000, func(e LogEntry) { a.events.Publish("log", e) })
	eng.SetWarnLogger(func(msg string) { a.logs.Warnf("[script] %s", msg) })

	// Local API token: every /api request and WebSocket must present it.
	// VANE_API_TOKEN is an explicit opt-in for development / scripts; by default
	// a fresh 192-bit random token is generated for each process.
	a.apiToken = strings.TrimSpace(os.Getenv("VANE_API_TOKEN"))
	if a.apiToken == "" {
		a.apiToken = randomHex(24)
	}
	if opts.ExitFunc != nil {
		a.exitFn = opts.ExitFunc
	} else {
		a.exitFn = os.Exit
	}

	a.mihomoPath = a.resolveMihomoPath()
	a.secret = randomHex(16)
	cp, err := freeTCPPort()
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	rp, err := freeTCPPort()
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	a.controllerPort = cp
	a.relayPort = rp
	a.mihomoClient = mihomo.NewClient(fmt.Sprintf("127.0.0.1:%d", cp), a.secret)
	a.modeSw = mode.NewSwitcher(a.mihomoClient,
		func() map[string]bool { return a.guardMgr.Effective().GuardedProcesses },
		guard.SelfProcessSet(),
		parseModeOr(settings.Mode, mode.Smart))
	a.modeSw.SetSmartFallbackProxy(settings.SmartFallbackProxy)
	a.updateChecker = update.NewChecker(a.version)
	return a, nil
}

func parseModeOr(s string, fallback mode.Mode) mode.Mode {
	if m, err := mode.Parse(s); err == nil {
		return m
	}
	return fallback
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func freeTCPPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("unexpected listener address")
	}
	return addr.Port, nil
}

func (a *App) resolveMihomoPath() string {
	a.mu.RLock()
	setting := a.settings.MihomoPath
	a.mu.RUnlock()
	return a.resolveMihomoPathValue(setting)
}

func (a *App) resolveMihomoPathValue(setting string) string {
	if env := strings.TrimSpace(os.Getenv("VANE_MIHOMO_PATH")); env != "" {
		return env
	}
	if p := strings.TrimSpace(setting); p != "" {
		return p
	}
	if p := strings.TrimSpace(a.opts.MihomoPath); p != "" {
		return p
	}
	name := "mihomo"
	if runtime.GOOS == "windows" {
		name = "mihomo.exe"
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, name),
			filepath.Join(dir, "bin", name),
			filepath.Join(dir, "mihomo", name),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(cwd, name),
			filepath.Join(cwd, "bin", name),
		)
	}
	candidates = append(candidates, filepath.Join(a.dataDir, "bin", name))
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	if p, err := exec.LookPath("mihomo"); err == nil {
		return p
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return name
}

// APIToken returns the per-process secret required by X-Vane-Token (or the
// token query parameter for WebSocket upgrades).
func (a *App) APIToken() string { return a.apiToken }

// AddShutdownHook registers a callback invoked during graceful shutdown (for
// example closing the HTTP server so a freshly elevated instance can bind the
// same port). Hooks run before the store is closed.
func (a *App) AddShutdownHook(fn func(context.Context)) {
	if fn == nil {
		return
	}
	a.mu.Lock()
	a.shutdownHooks = append(a.shutdownHooks, fn)
	a.mu.Unlock()
}

// Logs returns the application log buffer.
func (a *App) Logs() *LogBuffer { return a.logs }

// Events returns the event hub.
func (a *App) Events() *EventHub { return a.events }

// DataDir returns the data directory.
func (a *App) DataDir() string { return a.dataDir }

// Version returns the app version.
func (a *App) Version() string { return a.version }

// ---------------------------------------------------------------------------
// Lifecycle
// ---------------------------------------------------------------------------

// Start recovers stale system proxy state, starts the Smart Router, generates
// runtime.yaml, launches mihomo and applies the persisted mode/takeover.
func (a *App) Start(ctx context.Context) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.Lock()
	if a.started {
		a.mu.Unlock()
		return nil
	}
	a.started = true
	a.ctx, a.cancel = context.WithCancel(context.Background())
	a.mu.Unlock()

	// Recover from a previous crash / forced kill that left the system proxy on.
	if df, err := a.store.GetDirtyFlag(); err == nil && df != nil {
		if err := a.plat.RestoreSystemProxy(df.State); err != nil {
			a.logs.Errorf("[vane] 恢复上次异常退出遗留的系统代理失败: %v", err)
		} else {
			_ = a.store.ClearDirtyFlag()
			a.logs.Warnf("[vane] 检测到系统代理脏标记，已恢复为原始设置")
		}
	}

	// Copy bundled geo databases (release packages include geo/) into mihomo's
	// home before starting the router so GeoIP lookups work from the first call.
	a.seedGeoData()
	geoResolver := router.OpenGeoIP(filepath.Join(a.workDir, "Country.mmdb"))
	if geoResolver == nil {
		a.logs.Warnf("[vane] 未找到 Country.mmdb，脚本 ctx.geoip 将不可用")
	}
	a.mu.Lock()
	a.geoIP = geoResolver
	a.mu.Unlock()
	var geoLookup func(string) string
	if geoResolver != nil {
		geoLookup = geoResolver.LookupString
	}

	settings := a.settingsSnapshot()
	if settings.Mode == string(mode.Global) && !a.hasProxyNodes() {
		settings.Mode = string(mode.Smart)
		a.mu.Lock()
		a.settings.Mode = settings.Mode
		a.settings.LastMode = settings.Mode
		a.mu.Unlock()
		a.modeSw.SetCurrent(mode.Smart)
		_ = a.store.SaveSettings(settings)
		a.logs.Warnf("[vane] 当前没有可用节点，已从全局代理回退为智能模式")
	}
	direct := platform.NewDirectDialFunc(platform.DefaultRoutingMark())
	relayAddr := fmt.Sprintf("127.0.0.1:%d", a.relayPort)
	dohClient := router.NewDoHClient(relayAddr)
	resolver := router.NewSmartResolver(direct, dohClient)

	rs := router.NewServer(router.Config{
		ListenAddr:   "127.0.0.1:0",
		RelayAddr:    relayAddr,
		RegionRelays: a.regionRelaysCopy(),
		Stagger:      time.Duration(settings.StaggerMs) * time.Millisecond,
		DirectDial:   direct,
		Resolver:     resolver,
		GeoIPLookup:  geoLookup,
		Cache:        a.store,
		Overrides:    a.routeOverrides,
		Script:       a.script,
		Logf:         func(format string, args ...any) { a.logs.Infof(format, args...) },
		OnLearning:   func(e router.Entry) { a.events.Publish("learning", e) },
	})
	if err := rs.Start(); err != nil {
		return err
	}
	a.mu.Lock()
	a.routerSrv = rs
	a.smartPort = rs.Port()
	a.mu.Unlock()
	a.logs.Infof("[vane] Smart Router 监听 127.0.0.1:%d，中继端口 %d，控制器端口 %d", a.smartPort, a.relayPort, a.controllerPort)

	// Generate clean runtime.yaml.
	a.mu.Lock()
	opts, err := a.snapshotConfigLocked()
	a.mu.Unlock()
	if err != nil {
		return err
	}
	data, err := mihomo.GenerateConfig(opts)
	if err != nil {
		return err
	}
	if err := os.WriteFile(a.runtimePath, data, 0o600); err != nil {
		return fmt.Errorf("write runtime.yaml: %w", err)
	}

	// Start mihomo sidecar.
	mgr := a.newKernelManager(a.mihomoPath)
	a.mu.Lock()
	a.mihomoMgr = mgr
	a.mu.Unlock()

	// First run without bundled geo data may need to download GeoSite/GeoIP/MMDB.
	kctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	startErr := mgr.Start(kctx)
	cancel()
	if startErr != nil {
		a.logs.Errorf("[vane] mihomo 内核启动失败: %v（界面与 API 仍可使用，请检查内核路径: %s）", startErr, a.mihomoPath)
	} else {
		m := parseModeOr(settings.Mode, mode.Smart)
		sctx, scancel := context.WithTimeout(ctx, 5*time.Second)
		res, err := a.modeSw.Apply(sctx, m)
		scancel()
		if err != nil {
			a.logs.Warnf("[vane] 启动时应用模式 %s 失败: %v", m, err)
		} else {
			a.logs.Infof("[vane] 已应用模式 %s (%.1fms)", m, res.ElapsedMs)
		}
	}

	// Traffic watcher (reconnects automatically).
	watchCtx := a.ctx
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.mihomoClient.WatchTraffic(watchCtx, func(t mihomo.Traffic) {
			a.trafficUp.Store(t.Up)
			a.trafficDown.Store(t.Down)
			a.events.Publish("traffic", map[string]int64{"up": t.Up, "down": t.Down})
		})
	}()

	// Scheduled subscription refresh (every 6h for subscriptions with AutoUpdate).
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.subscriptionRefreshLoop(watchCtx)
	}()

	// Background update check shortly after startup (public GitHub Releases).
	if os.Getenv("VANE_DISABLE_UPDATE_CHECK") != "1" {
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			select {
			case <-time.After(3 * time.Second):
				_, _ = a.CheckUpdate(watchCtx, false)
			case <-watchCtx.Done():
			}
		}()
	}

	// Apply persisted takeover state.
	switch settings.Takeover {
	case store.TakeoverSystemProxy:
		if !a.kernelRunning() {
			a.logs.Errorf("[vane] 内核未运行，无法恢复系统代理接管")
		} else if err := a.enableSystemProxy(settings.MixedPort); err != nil {
			a.logs.Errorf("[vane] 启动时启用系统代理失败: %v", err)
		}
	case store.TakeoverTun:
		if ok, detail := a.plat.CheckTunPrivilege(a.mihomoPath); !ok {
			a.logs.Warnf("[vane] TUN 权限不足: %s", detail)
		}
	}
	a.logs.Infof("[vane] Vane %s 已启动 (platform=%s, data=%s)", a.version, a.plat.Name(), a.dataDir)
	return nil
}

// Shutdown restores the system proxy, stops mihomo and Smart Router, and
// closes the store. It must be called on SIGINT/SIGTERM/tray exit.
func (a *App) Shutdown(ctx context.Context) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.Lock()
	if !a.started {
		a.mu.Unlock()
		return nil
	}
	a.started = false
	cancel := a.cancel
	mgr := a.mihomoMgr
	rs := a.routerSrv
	geo := a.geoIP
	a.geoIP = nil
	hooks := append([]func(context.Context){}, a.shutdownHooks...)
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	// Always restore original system proxy state on exit.
	if df, err := a.store.GetDirtyFlag(); err == nil && df != nil {
		if err := a.plat.RestoreSystemProxy(df.State); err != nil {
			a.logs.Errorf("[vane] 退出时恢复系统代理失败: %v", err)
		} else {
			_ = a.store.ClearDirtyFlag()
			a.logs.Infof("[vane] 已恢复系统代理原始设置")
		}
	}
	if mgr != nil {
		_ = mgr.Stop()
	}
	if rs != nil {
		_ = rs.Close()
	}
	if geo != nil {
		_ = geo.Close()
	}
	// Close other served resources (e.g. the local HTTP API) before releasing
	// the store lock so a freshly elevated instance can take over immediately.
	for _, hook := range hooks {
		hook(ctx)
	}
	// Wait briefly for the traffic watcher, but never hang shutdown.
	done := make(chan struct{})
	go func() { a.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
	}
	if err := a.store.Close(); err != nil {
		return err
	}
	a.logs.Infof("[vane] 已安全退出")
	return nil
}

// seedGeoData copies geosite / geoip / mmdb databases bundled next to the
// executable (exeDir/geo or exeDir) into mihomo's home directory if missing.
func (a *App) seedGeoData() {
	type target struct {
		dest    string
		sources []string
	}
	targets := []target{
		{"GeoSite.dat", []string{"geosite.dat", "GeoSite.dat"}},
		{"GeoIP.dat", []string{"geoip.dat", "GeoIP.dat"}},
		{"Country.mmdb", []string{"country.mmdb", "Country.mmdb"}},
	}
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		dirs = append(dirs, filepath.Join(d, "geo"), d)
	}
	if cwd, err := os.Getwd(); err == nil {
		dirs = append(dirs, filepath.Join(cwd, "geo"), cwd)
	}
	if bin := strings.TrimSpace(a.mihomoPath); bin != "" {
		bd := filepath.Dir(bin)
		dirs = append(dirs, filepath.Join(bd, "geo"), bd)
	}
	dirs = append(dirs, filepath.Join(a.dataDir, "geo"), a.dataDir)
	for _, t := range targets {
		destPath := filepath.Join(a.workDir, t.dest)
		if st, err := os.Stat(destPath); err == nil && st.Size() > 0 {
			continue
		}
		for _, dir := range dirs {
			copied := false
			for _, src := range t.sources {
				sp := filepath.Join(dir, src)
				st, err := os.Stat(sp)
				if err != nil || st.IsDir() || st.Size() == 0 {
					continue
				}
				if err := copyFile(sp, destPath); err != nil {
					a.logs.Warnf("[vane] 复制内置地理数据库 %s 失败: %v", sp, err)
					continue
				}
				a.logs.Infof("[vane] 已载入内置地理数据库 %s -> %s", filepath.Base(sp), destPath)
				copied = true
				break
			}
			if copied {
				break
			}
		}
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (a *App) settingsSnapshot() store.Settings {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.settings
}

func (a *App) regionRelaysCopy() map[string]string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make(map[string]string, len(a.regionRelays))
	for k, v := range a.regionRelays {
		out[k] = v
	}
	return out
}

func (a *App) routeOverrides() []store.Override {
	list, err := a.store.ListOverrides()
	if err != nil {
		return nil
	}
	return list
}

func (a *App) aggregateProxies() []sub.Proxy {
	subs, err := a.store.ListSubscriptions()
	if err != nil {
		return nil
	}
	var out []sub.Proxy
	for _, s := range subs {
		for _, n := range s.Nodes {
			out = append(out, n.Clone())
		}
	}
	return out
}

// snapshotConfigLocked builds ConfigOptions; caller must hold a.mu (write).
func (a *App) snapshotConfigLocked() (mihomo.ConfigOptions, error) {
	proxies := a.aggregateProxies()
	auto := mihomo.DetectRegionGroups(proxies)
	groups := mihomo.MergeRegionGroups(auto, a.settings.CustomRegionGroups)
	regionPorts := map[string]int{}
	relays := map[string]string{}
	for name := range groups {
		port, ok := a.regionRelayPorts[name]
		if !ok || port <= 0 {
			p, err := freeTCPPort()
			if err != nil {
				return mihomo.ConfigOptions{}, fmt.Errorf("allocate relay port for region %s: %w", name, err)
			}
			port = p
			a.regionRelayPorts[name] = port
		}
		regionPorts[name] = port
		relays[name] = fmt.Sprintf("127.0.0.1:%d", port)
	}
	a.regionRelays = relays
	if a.routerSrv != nil {
		a.routerSrv.SetRegionRelays(relays)
	}
	overrides, _ := a.store.ListOverrides()
	locked := make([]mihomo.LockedRule, 0, len(overrides))
	for _, o := range overrides {
		locked = append(locked, mihomo.LockedRule{Host: o.Host, Target: o.Target, Type: o.Type})
	}
	geff := a.guardMgr.Effective()
	bind := "127.0.0.1"
	if a.settings.AllowLAN {
		bind = "0.0.0.0"
	}
	return mihomo.ConfigOptions{
		ControllerAddr:     "127.0.0.1",
		ControllerPort:     a.controllerPort,
		Secret:             a.secret,
		MixedPort:          a.settings.MixedPort,
		AllowLAN:           a.settings.AllowLAN,
		BindAddress:        bind,
		TunEnabled:         a.settings.Takeover == store.TakeoverTun,
		LogLevel:           a.settings.LogLevel,
		RoutingMark:        platform.DefaultRoutingMark(),
		Proxies:            proxies,
		SelectedNode:       a.settings.SelectedNode,
		RegionGroups:       groups,
		RegionRelayPorts:   regionPorts,
		SmartRouterPort:    a.smartPort,
		RelayPort:          a.relayPort,
		GuardProcesses:     geff.Processes,
		SelfProcesses:      guard.SelfProcessNames(),
		FakeIPFilter:       geff.FakeIPFilter,
		RouteExclude:       geff.RouteExcludeCIDRs,
		LockedRules:        locked,
		SmartFallbackProxy: a.settings.SmartFallbackProxy,
		InitialMode:        a.settings.Mode,
	}, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		if werr := os.WriteFile(path, data, 0o600); werr != nil {
			return werr
		}
	}
	return nil
}

// reloadRuntime regenerates runtime.yaml, validates it with a temporary file,
// and only then hot-reloads mihomo. A rejected config leaves the old config,
// kernel process and database untouched. It never closes user connections.
func (a *App) reloadRuntime(ctx context.Context) error {
	a.reloadMu.Lock()
	defer a.reloadMu.Unlock()

	a.mu.Lock()
	if !a.started {
		a.mu.Unlock()
		return nil
	}
	opts, err := a.snapshotConfigLocked()
	a.mu.Unlock()
	if err != nil {
		return err
	}
	if err := mihomo.ValidateConfigOptions(opts); err != nil {
		return err
	}
	data, err := mihomo.GenerateConfig(opts)
	if err != nil {
		return err
	}

	a.mu.RLock()
	mgr := a.mihomoMgr
	settings := a.settings
	a.mu.RUnlock()

	bin := ""
	if mgr != nil {
		bin = mgr.BinPath()
		if _, statErr := os.Stat(bin); statErr == nil {
			f, ferr := os.CreateTemp(a.workDir, ".runtime-check-*.yaml")
			if ferr != nil {
				return fmt.Errorf("create config validation file: %w", ferr)
			}
			tmpName := f.Name()
			_, werr := f.Write(data)
			cerr := f.Close()
			if werr != nil {
				_ = os.Remove(tmpName)
				return fmt.Errorf("write config validation file: %w", werr)
			}
			if cerr != nil {
				_ = os.Remove(tmpName)
				return fmt.Errorf("write config validation file: %w", cerr)
			}
			verr := mgr.CheckConfig(ctx, tmpName)
			_ = os.Remove(tmpName)
			if verr != nil {
				a.logs.Warnf("[vane] 新配置校验失败，已保留原配置与旧内核: %v", verr)
				return verr
			}
		}
	}

	oldData, oldErr := os.ReadFile(a.runtimePath)
	oldExists := oldErr == nil
	restoreOld := func() {
		if oldExists {
			_ = writeFileAtomic(a.runtimePath, oldData)
		} else {
			_ = os.Remove(a.runtimePath)
		}
	}
	if err := writeFileAtomic(a.runtimePath, data); err != nil {
		return fmt.Errorf("write runtime.yaml: %w", err)
	}
	if mgr == nil {
		return nil
	}
	rctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if mgr.IsRunning() {
		if err := mgr.Reload(rctx); err != nil {
			restoreOld()
			a.logs.Warnf("[vane] mihomo 热重载失败，已保留旧配置与旧内核: %v", err)
			return fmt.Errorf("reload kernel: %w", err)
		}
		if err := a.modeSw.Reapply(rctx, parseModeOr(settings.Mode, mode.Smart)); err != nil {
			a.logs.Warnf("[vane] 重载后恢复模式分组失败: %v", err)
		}
		return nil
	}
	// Kernel currently not running: try to start it with the fresh config.
	if err := mgr.Start(rctx); err != nil {
		if _, statErr := os.Stat(bin); statErr == nil {
			restoreOld()
			a.logs.Warnf("[vane] 新配置启动 mihomo 失败，已恢复旧配置: %v", err)
			return fmt.Errorf("start kernel: %w", err)
		}
		a.logs.Warnf("[vane] 配置已更新，但 mihomo 内核未启动: %v", err)
		return nil
	}
	if err := a.modeSw.Reapply(rctx, parseModeOr(settings.Mode, mode.Smart)); err != nil {
		a.logs.Warnf("[vane] 重新应用模式失败: %v", err)
	}
	return nil
}

func (a *App) kernelRunning() bool {
	a.mu.RLock()
	mgr := a.mihomoMgr
	a.mu.RUnlock()
	return mgr != nil && mgr.IsRunning()
}

func (a *App) kernelHealthy(ctx context.Context) bool {
	a.mu.RLock()
	mgr := a.mihomoMgr
	a.mu.RUnlock()
	if mgr == nil || !mgr.IsRunning() {
		return false
	}
	hctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	return mgr.Client().Healthy(hctx)
}

// ---------------------------------------------------------------------------
// Mode, node, takeover
// ---------------------------------------------------------------------------

// SetMode performs a three-way hot switch (no config reload, no kernel restart).
func (a *App) SetMode(ctx context.Context, m mode.Mode) (mode.SwitchResult, error) {
	if m == mode.Global && !a.hasProxyNodes() {
		return mode.SwitchResult{Mode: m, Targets: mode.Targets(m, a.modeSw.SmartFallbackProxy())}, errors.New("当前没有可用节点，无法开启全局代理，请先添加订阅")
	}
	res, err := a.modeSw.Apply(ctx, m)
	if err != nil {
		a.logs.Warnf("[vane] 模式切换 %s 失败: %v", m, err)
		return res, err
	}
	a.mu.Lock()
	a.settings.Mode = string(m)
	if m == mode.Smart || m == mode.Global {
		a.settings.LastMode = string(m)
	}
	st := a.settings
	a.mu.Unlock()
	if err := a.store.SaveSettings(st); err != nil {
		a.logs.Warnf("[vane] 保存模式失败: %v", err)
	}
	a.logs.Infof("[vane] 模式切换为 %s (%.1fms, 踢断 %d, 保留 %d)", m, res.ElapsedMs, res.Closed, res.Kept)
	a.events.Publish("mode", map[string]any{"mode": m, "result": res})
	return res, nil
}

// SelectNode picks a node inside the Vane-Proxy group and remembers it.
func (a *App) SelectNode(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("node name is required")
	}
	found := false
	for _, p := range a.aggregateProxies() {
		if p.Name() == name {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("node %q not found", name)
	}
	if a.kernelRunning() {
		if err := a.mihomoClient.SelectProxy(ctx, mihomo.GroupProxy, name); err != nil {
			return fmt.Errorf("select node: %w", err)
		}
	}
	a.mu.Lock()
	a.settings.SelectedNode = name
	st := a.settings
	a.mu.Unlock()
	_ = a.store.SaveSettings(st)
	a.logs.Infof("[vane] 当前节点切换为 %s", name)
	a.events.Publish("node", map[string]string{"name": name})
	return nil
}

// SetTakeover switches between port_only / system_proxy / tun (mutually exclusive).
func (a *App) SetTakeover(ctx context.Context, takeover string) error {
	switch takeover {
	case store.TakeoverPortOnly, store.TakeoverSystemProxy, store.TakeoverTun:
	default:
		return fmt.Errorf("invalid takeover mode %q", takeover)
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.RLock()
	old := a.settings.Takeover
	port := a.settings.MixedPort
	a.mu.RUnlock()
	if takeover == old {
		return nil
	}

	rollback := func(reason error) error {
		a.mu.Lock()
		a.settings.Takeover = old
		st := a.settings
		a.mu.Unlock()
		_ = a.store.SaveSettings(st)
		_ = a.reloadRuntime(context.Background())
		if old == store.TakeoverSystemProxy && a.kernelRunning() {
			_ = a.enableSystemProxy(port)
		}
		return reason
	}

	if takeover == store.TakeoverTun {
		if ok, detail := a.plat.CheckTunPrivilege(a.mihomoPath); !ok {
			return errors.New(detail)
		}
	}
	// Leaving system proxy always restores the original state first.
	if old == store.TakeoverSystemProxy {
		if err := a.disableSystemProxy(); err != nil {
			return fmt.Errorf("恢复系统代理失败: %w", err)
		}
	}
	if takeover == store.TakeoverSystemProxy && !a.kernelHealthy(ctx) {
		if old == store.TakeoverSystemProxy {
			_ = a.enableSystemProxy(port)
		}
		return errors.New("mihomo 内核未运行，无法开启系统代理")
	}

	a.mu.Lock()
	a.settings.Takeover = takeover
	if takeover == store.TakeoverSystemProxy || takeover == store.TakeoverTun {
		a.settings.LastTakeover = takeover
	}
	st := a.settings
	a.mu.Unlock()
	if err := a.store.SaveSettings(st); err != nil {
		return rollback(err)
	}
	if err := a.reloadRuntime(ctx); err != nil {
		return rollback(err)
	}
	if takeover == store.TakeoverTun && !a.kernelHealthy(ctx) {
		return rollback(errors.New("TUN 启用失败：mihomo 内核未运行或权限不足"))
	}
	if takeover == store.TakeoverSystemProxy {
		if err := a.enableSystemProxy(port); err != nil {
			return rollback(fmt.Errorf("设置系统代理失败: %w", err))
		}
	}
	a.logs.Infof("[vane] 接管模式切换为 %s", takeover)
	a.events.Publish("takeover", map[string]string{"takeover": takeover})
	return nil
}

// PowerResult is returned by PUT /api/power.
type PowerResult struct {
	Powered  bool      `json:"powered"`
	Mode     mode.Mode `json:"mode"`
	Takeover string    `json:"takeover"`
	Note     string    `json:"note,omitempty"`
}

// SetPower is the master proxy switch. Turning it ON restores the last active
// takeover (default system_proxy, falling back from tun when unprivileged) and
// routing mode (default smart). Turning it OFF remembers the active choices,
// releases system/TUN takeover back to port_only and switches mode to direct.
func (a *App) SetPower(ctx context.Context, enabled bool) (PowerResult, error) {
	s := a.settingsSnapshot()
	curMode := a.modeSw.Current()

	if enabled {
		if !a.kernelHealthy(ctx) {
			if err := a.ensureKernelRunning(ctx); err != nil {
				return PowerResult{Powered: false, Mode: curMode, Takeover: s.Takeover}, err
			}
			curMode = a.modeSw.Current()
		}
		if !a.hasProxyNodes() {
			return PowerResult{Powered: false, Mode: curMode, Takeover: s.Takeover}, errors.New("当前没有可用节点，请先添加订阅后再开启代理")
		}
		targetMode := curMode
		if targetMode == mode.Direct {
			targetMode = parseModeOr(s.LastMode, mode.Smart)
			if targetMode == mode.Direct {
				targetMode = mode.Smart
			}
		}
		if targetMode == mode.Global && !a.hasProxyNodes() {
			return PowerResult{Powered: false, Mode: curMode, Takeover: s.Takeover}, errors.New("当前没有可用节点，无法开启全局代理，请先添加订阅")
		}
		targetTakeover := s.Takeover
		note := ""
		if targetTakeover == store.TakeoverPortOnly {
			targetTakeover = s.LastTakeover
			if targetTakeover != store.TakeoverSystemProxy && targetTakeover != store.TakeoverTun {
				targetTakeover = store.TakeoverSystemProxy
			}
			if targetTakeover == store.TakeoverTun {
				if ok, _ := a.plat.CheckTunPrivilege(a.mihomoPath); !ok {
					targetTakeover = store.TakeoverSystemProxy
					note = "全局网卡权限未就绪，已自动改用系统代理"
				}
			}
		}
		if targetMode != curMode {
			if _, err := a.SetMode(ctx, targetMode); err != nil {
				return PowerResult{Powered: false, Mode: curMode, Takeover: s.Takeover}, err
			}
		}
		if targetTakeover != s.Takeover {
			if err := a.SetTakeover(ctx, targetTakeover); err != nil {
				return PowerResult{Powered: false, Mode: targetMode, Takeover: s.Takeover}, err
			}
		}
		res := PowerResult{Powered: true, Mode: targetMode, Takeover: targetTakeover, Note: note}
		a.logs.Infof("[vane] 总开关已开启 (mode=%s, takeover=%s)", targetMode, targetTakeover)
		a.events.Publish("power", res)
		return res, nil
	}

	// Turning OFF: persist the last active takeover/mode before releasing.
	a.mu.Lock()
	changed := false
	if a.settings.Takeover == store.TakeoverSystemProxy || a.settings.Takeover == store.TakeoverTun {
		a.settings.LastTakeover = a.settings.Takeover
		changed = true
	}
	if curMode == mode.Smart || curMode == mode.Global {
		a.settings.LastMode = string(curMode)
		changed = true
	}
	saved := a.settings
	a.mu.Unlock()
	if changed {
		_ = a.store.SaveSettings(saved)
	}

	if saved.Takeover != store.TakeoverPortOnly {
		if err := a.SetTakeover(ctx, store.TakeoverPortOnly); err != nil {
			return PowerResult{Powered: true, Mode: curMode, Takeover: saved.Takeover}, err
		}
	}
	if a.kernelHealthy(ctx) && curMode != mode.Direct {
		if _, err := a.SetMode(ctx, mode.Direct); err != nil {
			return PowerResult{Powered: false, Mode: curMode, Takeover: store.TakeoverPortOnly}, err
		}
	}
	res := PowerResult{Powered: false, Mode: mode.Direct, Takeover: store.TakeoverPortOnly}
	a.logs.Infof("[vane] 总开关已关闭 (已恢复系统网络并切为直连)")
	a.events.Publish("power", res)
	return res, nil
}

// enableSystemProxy captures the original proxy state as a dirty flag, then
// points the system proxy at 127.0.0.1:<port>.
func (a *App) enableSystemProxy(port int) error {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	state, err := a.plat.GetSystemProxy()
	if err != nil {
		return fmt.Errorf("read system proxy: %w", err)
	}
	if err := a.store.SetDirtyFlag(store.DirtyFlag{State: state, Addr: addr}); err != nil {
		return fmt.Errorf("save dirty flag: %w", err)
	}
	if err := a.plat.SetSystemProxy(addr); err != nil {
		_ = a.store.ClearDirtyFlag()
		return err
	}
	a.logs.Infof("[vane] 系统代理已指向 %s", addr)
	return nil
}

// disableSystemProxy restores the original state recorded in the dirty flag.
func (a *App) disableSystemProxy() error {
	df, err := a.store.GetDirtyFlag()
	if err != nil {
		return err
	}
	if df == nil {
		return nil
	}
	if err := a.plat.RestoreSystemProxy(df.State); err != nil {
		return err
	}
	if err := a.store.ClearDirtyFlag(); err != nil {
		return err
	}
	a.logs.Infof("[vane] 系统代理已恢复原始设置")
	return nil
}

// RequestElevation asks the OS to relaunch Vane with elevated privileges. Once
// the elevated process has been launched, the current instance performs a
// graceful shutdown (releasing the bbolt lock, mihomo and ports) and exits so
// the new instance can take over without lock or port conflicts.
func (a *App) RequestElevation() error {
	if err := a.plat.RequestElevation(); err != nil {
		return err
	}
	a.logs.Infof("[vane] 已请求管理员权限，当前实例即将优雅退出并由新实例接管")
	go func() {
		// Give the HTTP response a moment to reach the UI, then release locks.
		time.Sleep(300 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_ = a.Shutdown(ctx)
		cancel()
		a.mu.RLock()
		exit := a.exitFn
		a.mu.RUnlock()
		if exit != nil {
			exit(0)
		}
	}()
	return nil
}

// GrantTun grants TUN capabilities to the mihomo binary (pkexec setcap on
// Linux; returns an elevation hint on Windows).
func (a *App) GrantTun(ctx context.Context) error {
	a.mu.RLock()
	bin := a.mihomoPath
	a.mu.RUnlock()
	if err := a.plat.GrantTunPrivilege(bin); err != nil {
		return err
	}
	if ok, detail := a.plat.CheckTunPrivilege(bin); !ok {
		return fmt.Errorf("授权后检查未通过: %s", detail)
	}
	a.logs.Infof("[vane] 已授予 mihomo TUN 能力: %s", bin)
	return nil
}

// ---------------------------------------------------------------------------
// Settings
// ---------------------------------------------------------------------------

// SettingsPatch is a partial settings update; nil fields are unchanged.
type SettingsPatch struct {
	MixedPort          *int                 `json:"mixedPort"`
	AllowLAN           *bool                `json:"allowLan"`
	StaggerMs          *int                 `json:"staggerMs"`
	SmartFallbackProxy *bool                `json:"smartFallbackProxy"`
	LogLevel           *string              `json:"logLevel"`
	CustomRegionGroups *map[string][]string `json:"customRegionGroups"`
	AutoStart          *bool                `json:"autoStart"`
	MihomoPath         *string              `json:"mihomoPath"`
}

// UpdateSettings applies a partial settings update and performs the required
// hot actions (stagger update, mode fallback re-apply, runtime reload).
func (a *App) UpdateSettings(ctx context.Context, patch SettingsPatch) (store.Settings, error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()

	a.mu.Lock()
	old := a.settings
	s := old
	if patch.MixedPort != nil {
		s.MixedPort = *patch.MixedPort
	}
	if patch.AllowLAN != nil {
		s.AllowLAN = *patch.AllowLAN
	}
	if patch.StaggerMs != nil {
		s.StaggerMs = *patch.StaggerMs
	}
	if patch.SmartFallbackProxy != nil {
		s.SmartFallbackProxy = *patch.SmartFallbackProxy
	}
	if patch.LogLevel != nil {
		s.LogLevel = *patch.LogLevel
	}
	if patch.CustomRegionGroups != nil {
		s.CustomRegionGroups = *patch.CustomRegionGroups
	}
	if patch.AutoStart != nil {
		s.AutoStart = *patch.AutoStart
	}
	if patch.MihomoPath != nil {
		s.MihomoPath = strings.TrimSpace(*patch.MihomoPath)
	}
	s.Normalize()
	if s.MixedPort != old.MixedPort && (s.MixedPort < 1 || s.MixedPort > 65535) {
		a.mu.Unlock()
		return old, errors.New("invalid port")
	}
	if s.MixedPort == a.controllerPort || s.MixedPort == a.relayPort || s.MixedPort == a.smartPort {
		a.mu.Unlock()
		return old, errors.New("port conflicts with Vane internal port")
	}
	if s.MixedPort != old.MixedPort && !portAvailable(s.MixedPort, s.AllowLAN) {
		a.mu.Unlock()
		return old, fmt.Errorf("端口 %d 已被占用", s.MixedPort)
	}
	pathChanged := s.MihomoPath != old.MihomoPath
	newBin := ""
	if pathChanged {
		newBin = a.resolveMihomoPathValue(s.MihomoPath)
	}
	a.mu.Unlock()

	if pathChanged {
		if err := mihomo.CheckBinary(ctx, newBin); err != nil {
			return old, fmt.Errorf("内核路径无效: %w", err)
		}
	}

	autoStartChanged := s.AutoStart != old.AutoStart
	exePath := ""
	if autoStartChanged {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			return old, err
		}
		if err := a.plat.SetAutoStart(s.AutoStart, exePath); err != nil {
			return old, fmt.Errorf("设置开机自启失败: %w", err)
		}
	}

	rollback := func(reason error) (store.Settings, error) {
		a.mu.Lock()
		a.settings = old
		a.mu.Unlock()
		_ = a.store.SaveSettings(old)
		if autoStartChanged && exePath != "" {
			_ = a.plat.SetAutoStart(old.AutoStart, exePath)
		}
		a.mu.RLock()
		rs := a.routerSrv
		a.mu.RUnlock()
		if rs != nil {
			rs.SetStagger(time.Duration(old.StaggerMs) * time.Millisecond)
		}
		a.modeSw.SetSmartFallbackProxy(old.SmartFallbackProxy)
		return old, reason
	}

	a.mu.Lock()
	a.settings = s
	a.mu.Unlock()
	if err := a.store.SaveSettings(s); err != nil {
		if autoStartChanged && exePath != "" {
			_ = a.plat.SetAutoStart(old.AutoStart, exePath)
		}
		a.mu.Lock()
		a.settings = old
		a.mu.Unlock()
		return old, err
	}

	// Stagger threshold and smart fallback can be updated live.
	if s.StaggerMs != old.StaggerMs || s.SmartFallbackProxy != old.SmartFallbackProxy {
		a.mu.RLock()
		rs := a.routerSrv
		a.mu.RUnlock()
		if rs != nil {
			rs.SetStagger(time.Duration(s.StaggerMs) * time.Millisecond)
		}
		a.modeSw.SetSmartFallbackProxy(s.SmartFallbackProxy)
		if s.SmartFallbackProxy != old.SmartFallbackProxy {
			cur := a.modeSw.Current()
			if cur == mode.Smart && a.kernelHealthy(ctx) {
				if _, err := a.modeSw.Apply(ctx, mode.Smart); err != nil {
					a.logs.Warnf("[vane] 应用智能模式兜底子开关失败: %v", err)
				}
			}
		}
	}
	if autoStartChanged {
		a.logs.Infof("[vane] 开机自启: %v", s.AutoStart)
	}

	kernelSwitched := false
	if pathChanged {
		if err := a.switchKernel(ctx, newBin); err != nil {
			a.logs.Warnf("[vane] 切换内核路径后重启失败: %v", err)
			return rollback(err)
		}
		kernelSwitched = true
	}

	needReload := s.MixedPort != old.MixedPort || s.AllowLAN != old.AllowLAN ||
		s.LogLevel != old.LogLevel || !stringSlicesMapEqual(s.CustomRegionGroups, old.CustomRegionGroups)
	if needReload {
		if err := a.reloadRuntime(ctx); err != nil {
			if kernelSwitched {
				_ = a.switchKernel(ctx, a.resolveMihomoPathValue(old.MihomoPath))
			}
			return rollback(err)
		}
	}

	if s.MixedPort != old.MixedPort && a.kernelRunning() {
		if err := waitProxyListen(ctx, s.MixedPort, 3*time.Second); err != nil {
			reason := fmt.Errorf("代理端口 %d 启动失败: %w", s.MixedPort, err)
			_, _ = rollback(reason)
			_ = a.reloadRuntime(ctx)
			return old, reason
		}
	}

	// In system-proxy takeover mode, changing the mixed port must immediately
	// re-point the OS proxy and the persisted dirty flag to the new port.
	if s.Takeover == store.TakeoverSystemProxy && s.MixedPort != old.MixedPort {
		newAddr := fmt.Sprintf("127.0.0.1:%d", s.MixedPort)
		if err := a.plat.SetSystemProxy(newAddr); err != nil {
			reason := fmt.Errorf("更新系统代理端口失败: %w", err)
			_, _ = rollback(reason)
			_ = a.reloadRuntime(ctx)
			_ = a.plat.SetSystemProxy(fmt.Sprintf("127.0.0.1:%d", old.MixedPort))
			return old, reason
		}
		if df, err := a.store.GetDirtyFlag(); err == nil && df != nil {
			df.Addr = newAddr
			if err := a.store.SetDirtyFlag(*df); err != nil {
				a.logs.Warnf("[vane] 更新系统代理脏标记端口失败: %v", err)
			}
		}
		a.logs.Infof("[vane] 系统代理已同步到新端口 %s", newAddr)
	}
	a.events.Publish("settings", s)
	return s, nil
}

func (a *App) resolveMihomoPathLocked() string {
	return a.resolveMihomoPathValue(a.settings.MihomoPath)
}

// switchKernel stops the old sidecar and starts a validated replacement. If
// the new binary fails to start, the previous kernel is restored.
func (a *App) switchKernel(ctx context.Context, newBin string) error {
	a.mu.RLock()
	oldMgr := a.mihomoMgr
	oldBin := a.mihomoPath
	oldRunning := oldMgr != nil && oldMgr.IsRunning()
	a.mu.RUnlock()
	if oldMgr != nil {
		if err := oldMgr.Stop(); err != nil {
			return err
		}
	}
	newMgr := a.newKernelManager(newBin)
	a.mu.Lock()
	a.mihomoMgr = newMgr
	a.mihomoPath = newBin
	a.mu.Unlock()
	if !a.kernelDesired() {
		return nil
	}
	rctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if err := newMgr.Start(rctx); err != nil {
		restore := a.newKernelManager(oldBin)
		a.mu.Lock()
		a.mihomoMgr = restore
		a.mihomoPath = oldBin
		a.mu.Unlock()
		if oldRunning {
			if rerr := restore.Start(rctx); rerr != nil {
				a.logs.Errorf("[vane] 恢复旧内核失败: %v", rerr)
			}
		}
		return fmt.Errorf("启动新内核失败，已恢复旧内核: %w", err)
	}
	m := parseModeOr(a.settingsSnapshot().Mode, mode.Smart)
	if err := a.modeSw.Reapply(rctx, m); err != nil {
		a.logs.Warnf("[vane] 切换内核后应用模式失败: %v", err)
	}
	return nil
}

func (a *App) kernelDesired() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.started
}

func stringSlicesMapEqual(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || len(va) != len(vb) {
			return false
		}
		for i := range va {
			if va[i] != vb[i] {
				return false
			}
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Guard
// ---------------------------------------------------------------------------

// GuardPresetView is a preset with its enabled state.
type GuardPresetView = guard.PresetWithState

// GuardView is the /api/guard payload.
type GuardView struct {
	Presets      []guard.PresetWithState `json:"presets"`
	Customs      []guard.CustomRule      `json:"customs"`
	Processes    []string                `json:"processes"`
	FakeIPFilter []string                `json:"fakeIpFilter"`
	RouteExclude []string                `json:"routeExcludeCIDRs"`
}

// Guard returns presets, custom rules and the effective merge summary.
func (a *App) Guard() GuardView {
	eff := a.guardMgr.Effective()
	return GuardView{
		Presets:      a.guardMgr.Presets(),
		Customs:      a.guardMgr.Customs(),
		Processes:    eff.Processes,
		FakeIPFilter: eff.FakeIPFilter,
		RouteExclude: eff.RouteExcludeCIDRs,
	}
}

func (a *App) SetGuardPreset(ctx context.Context, id string, enabled bool) error {
	if err := a.guardMgr.SetPresetEnabled(id, enabled); err != nil {
		return err
	}
	if err := a.store.SaveGuardState(a.guardMgr.Snapshot()); err != nil {
		return err
	}
	a.logs.Infof("[vane] 守护预设 %s -> %v", id, enabled)
	return a.reloadRuntime(ctx)
}

// AddCustomGuard adds a user-selected running process as a layer-1 guard rule.
func (a *App) AddCustomGuard(ctx context.Context, processName, name string, domains, cidrs []string) (guard.CustomRule, error) {
	rule, err := a.guardMgr.AddCustom(processName, name, domains, cidrs)
	if err != nil {
		return guard.CustomRule{}, err
	}
	if err := a.store.SaveGuardState(a.guardMgr.Snapshot()); err != nil {
		return guard.CustomRule{}, err
	}
	a.logs.Infof("[vane] 添加自定义守护进程 %s", rule.ProcessName)
	if err := a.reloadRuntime(ctx); err != nil {
		return rule, err
	}
	return rule, nil
}

// UpdateGuardPresets hot-updates the built-in preset definitions from a JSON
// array (same schema as assets/presets/tunnel_guard.json), persists them and
// regenerates runtime.yaml.
func (a *App) UpdateGuardPresets(ctx context.Context, data []byte) error {
	if err := a.guardMgr.SetUpdatedPresets(data); err != nil {
		return err
	}
	if err := a.store.SaveGuardState(a.guardMgr.Snapshot()); err != nil {
		return err
	}
	a.logs.Infof("[vane] 已热更新隧道守护预设，共 %d 项", len(a.guardMgr.Presets()))
	return a.reloadRuntime(ctx)
}

// RemoveCustomGuard removes a user guard rule.
func (a *App) RemoveCustomGuard(ctx context.Context, id string) error {
	if err := a.guardMgr.RemoveCustom(id); err != nil {
		return err
	}
	if err := a.store.SaveGuardState(a.guardMgr.Snapshot()); err != nil {
		return err
	}
	return a.reloadRuntime(ctx)
}

// Processes lists running processes deduplicated by name with IsGuarded marks.
func (a *App) Processes(query string) ([]platform.ProcessInfo, error) {
	list, err := platform.ListProcesses(a.guardMgr.Effective().GuardedProcesses)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return list, nil
	}
	out := make([]platform.ProcessInfo, 0, len(list))
	for _, p := range list {
		if strings.Contains(strings.ToLower(p.Name), q) || strings.Contains(strings.ToLower(p.ExePath), q) {
			out = append(out, p)
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Subscriptions & nodes
// ---------------------------------------------------------------------------

// SubscriptionRequest is the /api/subscriptions POST body.
type SubscriptionRequest struct {
	Name       string `json:"name"`
	URL        string `json:"url"`
	Content    string `json:"content"`
	Kind       string `json:"kind"`
	AutoUpdate bool   `json:"autoUpdate"`
}

const maxSubscriptionBytes = 8 << 20

func (a *App) existingNodeNames(exceptSubID string) map[string]bool {
	set := map[string]bool{}
	for _, r := range mihomo.ReservedProxyNames {
		set[strings.ToLower(r)] = true
	}
	for _, code := range mihomo.RegionGroupCodes() {
		set[strings.ToLower(code)] = true
	}
	subs, _ := a.store.ListSubscriptions()
	for _, s := range subs {
		if s.ID == exceptSubID {
			continue
		}
		for _, n := range s.Nodes {
			set[strings.ToLower(n.Name())] = true
		}
	}
	return set
}

func fetchSubscription(ctx context.Context, url string) ([]byte, *sub.UserInfo, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "Vane/"+Version+" (clash.meta)")
	client := &http.Client{Timeout: 25 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("subscription server returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > maxSubscriptionBytes {
		return nil, nil, errors.New("subscription payload too large")
	}
	ui := sub.ParseUserInfo(resp.Header.Get("Subscription-Userinfo"))
	return data, ui, nil
}

// AddSubscription fetches/parses and stores a subscription, then reloads config.
func (a *App) AddSubscription(ctx context.Context, req SubscriptionRequest) (store.Subscription, error) {
	req.URL = strings.TrimSpace(req.URL)
	name := strings.TrimSpace(req.Name)
	var data []byte
	var userInfo *sub.UserInfo
	kind := strings.TrimSpace(req.Kind)
	if req.URL != "" {
		b, ui, err := fetchSubscription(ctx, req.URL)
		if err != nil {
			return store.Subscription{}, fmt.Errorf("拉取订阅失败: %w", err)
		}
		data, userInfo, kind = b, ui, "url"
		if name == "" {
			if u, err := parseURLHost(req.URL); err == nil {
				name = u
			} else {
				name = "订阅"
			}
		}
	} else {
		if strings.TrimSpace(req.Content) == "" {
			return store.Subscription{}, errors.New("订阅链接或内容不能为空")
		}
		data = []byte(req.Content)
		if kind == "" {
			kind = "paste"
		}
		if name == "" {
			name = "本地订阅"
		}
	}
	proxies, err := sub.Parse(data, name)
	if err != nil {
		return store.Subscription{}, fmt.Errorf("解析订阅失败: %w", err)
	}
	existing := a.existingNodeNames("")
	nodes := sub.DedupeNames(proxies, existing)
	if len(nodes) == 0 {
		return store.Subscription{}, errors.New("订阅中没有可用节点")
	}
	rec := store.Subscription{
		ID:         randomHex(8),
		Name:       name,
		URL:        req.URL,
		Kind:       kind,
		Nodes:      nodes,
		UserInfo:   userInfo,
		UpdatedAt:  time.Now(),
		AutoUpdate: req.AutoUpdate,
	}
	if err := a.store.SaveSubscription(rec); err != nil {
		return store.Subscription{}, err
	}
	a.logs.Infof("[vane] 添加订阅「%s」：%d 个节点", rec.Name, len(nodes))
	if err := a.reloadRuntime(ctx); err != nil {
		// Invalid subscriptions must not be left behind when the kernel
		// rejects the generated configuration.
		_ = a.store.DeleteSubscription(rec.ID)
		return rec, err
	}
	return rec, nil
}

func parseURLHost(raw string) (string, error) {
	// lightweight host extraction without net/url import noise
	s := raw
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	if i := strings.LastIndex(s, ":"); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return "", errors.New("empty host")
	}
	return s, nil
}

// RefreshSubscription re-fetches a URL subscription and updates its nodes.
func (a *App) RefreshSubscription(ctx context.Context, id string) (store.Subscription, error) {
	rec, err := a.store.GetSubscription(id)
	if err != nil {
		return store.Subscription{}, err
	}
	if rec.URL == "" {
		return *rec, errors.New("该订阅不是 URL 订阅，无法刷新")
	}
	old := *rec
	expected := rec.UpdatedAt

	rctx, cancel := context.WithCancel(ctx)
	entry := a.registerSubRefresh(id, cancel)
	defer a.unregisterSubRefresh(id, entry)

	saveErr := func(rec *store.Subscription, cause error) (store.Subscription, error) {
		rec.LastError = cause.Error()
		if serr := a.store.SaveSubscriptionIfCurrent(*rec, expected); serr != nil {
			if errors.Is(serr, store.ErrSubscriptionConflict) {
				return old, errors.New("订阅已被删除或已更新，刷新已取消")
			}
			return *rec, serr
		}
		return *rec, cause
	}

	data, ui, err := fetchSubscription(rctx, rec.URL)
	if err != nil {
		if rctx.Err() != nil && ctx.Err() == nil {
			return old, errors.New("订阅刷新已取消")
		}
		return saveErr(rec, fmt.Errorf("刷新订阅失败: %w", err))
	}
	proxies, err := sub.Parse(data, rec.Name)
	if err != nil {
		return saveErr(rec, fmt.Errorf("解析订阅失败: %w", err))
	}
	existing := a.existingNodeNames(rec.ID)
	nodes := sub.DedupeNames(proxies, existing)
	if len(nodes) == 0 {
		return saveErr(rec, errors.New("订阅中没有可用节点"))
	}
	rec.Nodes = nodes
	rec.UserInfo = ui
	rec.UpdatedAt = time.Now()
	rec.LastError = ""
	if err := a.store.SaveSubscriptionIfCurrent(*rec, expected); err != nil {
		if errors.Is(err, store.ErrSubscriptionConflict) {
			return old, errors.New("订阅已被删除或已更新，刷新已取消")
		}
		return old, err
	}
	if err := a.reloadRuntime(rctx); err != nil {
		rollback := old
		rollback.LastError = err.Error()
		_ = a.store.SaveSubscriptionIfCurrent(rollback, rec.UpdatedAt)
		return rollback, err
	}
	a.fallbackGlobalWithoutNodes(rctx, "刷新订阅后没有可用节点")
	return *rec, nil
}

// SetSubscriptionAutoUpdate toggles scheduled refresh for one subscription.
func (a *App) SetSubscriptionAutoUpdate(id string, autoUpdate bool) (store.Subscription, error) {
	rec, err := a.store.GetSubscription(id)
	if err != nil {
		return store.Subscription{}, err
	}
	if autoUpdate && rec.URL == "" {
		return *rec, errors.New("只有 URL 订阅支持自动刷新")
	}
	rec.AutoUpdate = autoUpdate
	if err := a.store.SaveSubscription(*rec); err != nil {
		return *rec, err
	}
	return *rec, nil
}

const subscriptionAutoUpdateInterval = 6 * time.Hour

// subscriptionRefreshLoop periodically refreshes due URL subscriptions.
func (a *App) subscriptionRefreshLoop(ctx context.Context) {
	// Check shortly after startup for subscriptions that became due while
	// Vane was not running, then hourly.
	first := time.NewTimer(time.Minute)
	defer first.Stop()
	select {
	case <-ctx.Done():
		return
	case <-first.C:
		a.refreshDueSubscriptions(ctx, time.Now(), subscriptionAutoUpdateInterval)
	}
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.refreshDueSubscriptions(ctx, time.Now(), subscriptionAutoUpdateInterval)
		}
	}
}

// refreshDueSubscriptions refreshes URL subscriptions with AutoUpdate enabled
// whose last successful update is older than minAge.
func (a *App) refreshDueSubscriptions(ctx context.Context, now time.Time, minAge time.Duration) {
	subs, err := a.store.ListSubscriptions()
	if err != nil {
		return
	}
	for _, s := range subs {
		if s.URL == "" || !s.AutoUpdate {
			continue
		}
		if now.Sub(s.UpdatedAt) < minAge {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		rec, err := a.RefreshSubscription(rctx, s.ID)
		cancel()
		if err != nil {
			a.logs.Warnf("[vane] 定时刷新订阅「%s」失败: %v", s.Name, err)
			continue
		}
		a.logs.Infof("[vane] 定时刷新订阅「%s」成功，共 %d 个节点", rec.Name, len(rec.Nodes))
	}
}

// DeleteSubscription removes a subscription and reloads config.
func (a *App) DeleteSubscription(ctx context.Context, id string) error {
	rec, err := a.store.GetSubscription(id)
	if err != nil {
		return err
	}
	a.cancelSubRefresh(id)
	if err := a.store.DeleteSubscription(id); err != nil {
		return err
	}
	a.logs.Infof("[vane] 删除订阅「%s」", rec.Name)
	reloadErr := a.reloadRuntime(ctx)
	a.fallbackGlobalWithoutNodes(ctx, "已删除订阅")
	return reloadErr
}

// Subscriptions lists all stored subscriptions.
func (a *App) Subscriptions() ([]store.Subscription, error) {
	return a.store.ListSubscriptions()
}

// NodeView is one flattened node for the UI.
type NodeView struct {
	Name             string `json:"name"`
	Type             string `json:"type"`
	Server           string `json:"server"`
	Port             int    `json:"port"`
	SubscriptionID   string `json:"subscriptionId"`
	SubscriptionName string `json:"subscriptionName"`
}

// Nodes lists all nodes across subscriptions.
func (a *App) Nodes() ([]NodeView, error) {
	subs, err := a.store.ListSubscriptions()
	if err != nil {
		return nil, err
	}
	out := []NodeView{}
	for _, s := range subs {
		for _, n := range s.Nodes {
			out = append(out, NodeView{
				Name:             n.Name(),
				Type:             n.Type(),
				Server:           stringField(n, "server"),
				Port:             intField(n, "port"),
				SubscriptionID:   s.ID,
				SubscriptionName: s.Name,
			})
		}
	}
	return out, nil
}

func stringField(p sub.Proxy, key string) string {
	if v, ok := p[key].(string); ok {
		return v
	}
	return ""
}

func intField(p sub.Proxy, key string) int {
	switch v := p[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// TestNodeDelay measures latency through mihomo for one node/group.
func (a *App) TestNodeDelay(ctx context.Context, name string) (int, error) {
	if strings.TrimSpace(name) == "" {
		return 0, errors.New("node name is required")
	}
	if !a.kernelHealthy(ctx) {
		return 0, errors.New("mihomo 内核未运行")
	}
	tctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return a.mihomoClient.ProxyDelay(tctx, name, "https://www.gstatic.com/generate_204", 5000)
}

// ---------------------------------------------------------------------------
// Overrides
// ---------------------------------------------------------------------------

func normalizeOverrideTarget(t string) (string, error) {
	raw := strings.TrimSpace(t)
	upper := strings.ToUpper(raw)
	switch upper {
	case "DIRECT", "PROXY", "REJECT":
		return upper, nil
	}
	if strings.HasPrefix(upper, "PROXY:") {
		group := strings.TrimSpace(raw[len("PROXY:"):])
		if group == "" {
			return "", errors.New("PROXY 目标缺少分组名")
		}
		group = strings.ToUpper(group)
		for _, r := range group {
			if !(r == '_' || r == '-' || r == '.' || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
				return "", fmt.Errorf("非法分组名 %q", group)
			}
		}
		return "PROXY:" + group, nil
	}
	// Bare group code such as US / JP.
	for _, r := range upper {
		if !(r == '_' || r == '-' || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			return "", fmt.Errorf("非法锁定目标 %q", t)
		}
	}
	if upper == "" || len(upper) > 24 {
		return "", errors.New("非法锁定目标")
	}
	return "PROXY:" + upper, nil
}

func normalizeOverrideHost(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("请输入域名")
	}
	if strings.Contains(s, "://") {
		return "", errors.New("请输入域名而不是完整网址（不要包含 http:// 或 https://）")
	}
	if strings.ContainsAny(s, "/\\?#@ \t\r\n,") {
		return "", errors.New("请输入纯域名或 IP，不要包含路径、端口或空格")
	}
	s = strings.ToLower(strings.TrimSuffix(s, "."))
	if s == "" {
		return "", errors.New("请输入域名")
	}
	if _, _, err := net.ParseCIDR(s); err == nil {
		return s, nil
	}
	if ip := net.ParseIP(strings.Trim(s, "[]")); ip != nil {
		return ip.String(), nil
	}
	if !mihomo.ValidDomain(s) {
		return "", errors.New("无效的域名格式")
	}
	return s, nil
}

// AddOverride writes a permanent layer-2 override, reloads rules and kicks matching connections.
func (a *App) AddOverride(ctx context.Context, host, target, typ string) (store.Override, error) {
	host, err := normalizeOverrideHost(host)
	if err != nil {
		return store.Override{}, err
	}
	nt, err := normalizeOverrideTarget(target)
	if err != nil {
		return store.Override{}, err
	}
	if strings.HasPrefix(nt, "PROXY:") {
		code := strings.TrimPrefix(nt, "PROXY:")
		switch code {
		case "DIRECT", "REJECT", "PROXY", "VANE-PROXY":
		default:
			available := a.availableRegionGroups()
			found := false
			for _, g := range available {
				if g == code {
					found = true
					break
				}
			}
			if !found {
				list := "无"
				if len(available) > 0 {
					list = strings.Join(available, ", ")
				}
				return store.Override{}, fmt.Errorf("地区分组 %s 不存在（当前可用分组: %s）", code, list)
			}
		}
	}
	if typ != "" && typ != "domain" {
		return store.Override{}, errors.New("invalid override type")
	}
	ov := store.Override{Host: host, Target: nt, Type: typ, CreatedAt: time.Now(), Source: "ui"}
	if err := a.store.UpsertOverride(ov); err != nil {
		return store.Override{}, err
	}
	_ = a.store.CacheDelete(host)
	if err := a.reloadRuntime(ctx); err != nil {
		return ov, err
	}
	a.disconnectHost(ctx, host, strings.EqualFold(typ, "domain"))
	a.logs.Infof("[vane] 永久锁定 %s -> %s", host, nt)
	a.events.Publish("override", ov)
	return ov, nil
}

// DeleteOverride removes a permanent override and reloads rules.
func (a *App) DeleteOverride(ctx context.Context, host string) error {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return errors.New("host is required")
	}
	exact := false
	if list, err := a.store.ListOverrides(); err == nil {
		for _, o := range list {
			if strings.EqualFold(o.Host, host) {
				exact = strings.EqualFold(o.Type, "domain")
				break
			}
		}
	}
	if err := a.store.DeleteOverride(host); err != nil {
		return err
	}
	if err := a.reloadRuntime(ctx); err != nil {
		return err
	}
	a.disconnectHost(ctx, host, exact)
	return nil
}

// ListOverrides returns all permanent overrides.
func (a *App) ListOverrides() ([]store.Override, error) {
	return a.store.ListOverrides()
}

func (a *App) disconnectHost(ctx context.Context, host string, exact bool) {
	if !a.kernelHealthy(ctx) {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	snap, err := a.mihomoClient.GetConnections(cctx)
	if err != nil {
		return
	}
	norm := strings.ToLower(strings.TrimSuffix(host, "."))
	kicked := 0
	for _, c := range snap.Connections {
		h := strings.ToLower(strings.TrimSuffix(c.Metadata.Host, "."))
		if h == "" {
			h = strings.ToLower(c.Metadata.DestinationIP)
		}
		matched := h == norm
		if !exact {
			matched = matched || strings.HasSuffix(h, "."+norm)
		}
		if matched {
			if err := a.mihomoClient.CloseConnection(cctx, c.ID); err == nil {
				kicked++
			}
		}
	}
	if kicked > 0 {
		a.logs.Infof("[vane] 已踢断 %s 的 %d 条旧连接", host, kicked)
	}
}

// ---------------------------------------------------------------------------
// Script
// ---------------------------------------------------------------------------

// SaveScript stores the source and swaps it into the live engine. Syntax errors
// are reported but the source is still saved and will degrade to AUTO at runtime.
func (a *App) SaveScript(src string) (compileErrMsg string, err error) {
	if err := a.store.SetScript(src); err != nil {
		return "", err
	}
	cerr := a.script.SetScript(src)
	if cerr != nil {
		compileErrMsg = cerr.Error()
		a.logs.Warnf("[vane] 脚本已保存但存在语法错误（运行时将降级为 AUTO）: %v", cerr)
	} else {
		a.logs.Infof("[vane] 脚本已保存 (%d bytes)", len(src))
	}
	return compileErrMsg, nil
}

// Script returns the current script source.
func (a *App) Script() string { return a.script.Script() }

// TestScript evaluates src (or the saved script when src is nil) for one context.
// When an IP is supplied without geoip, the country code is looked up from the
// bundled Country.mmdb so the try-run panel reflects production behavior.
func (a *App) TestScript(src *string, input script.RouteContext) script.Result {
	if input.GeoIP == "" && input.IP != "" {
		a.mu.RLock()
		geo := a.geoIP
		a.mu.RUnlock()
		if geo != nil {
			input.GeoIP = geo.LookupString(input.IP)
		}
	}
	if src != nil {
		return a.script.EvalSource(*src, input)
	}
	return a.script.Eval(input)
}

// Learning returns recent Smart Router learning entries.
func (a *App) Learning(limit int) []router.Entry {
	a.mu.RLock()
	rs := a.routerSrv
	a.mu.RUnlock()
	if rs == nil {
		return []router.Entry{}
	}
	return rs.Learning(limit)
}

// ---------------------------------------------------------------------------
// Status
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Update checking / download
// ---------------------------------------------------------------------------

const updateCacheTTL = 30 * time.Minute

// UpdateInfo returns the cached update check result. When no check has been
// performed yet, Checked is false and CurrentVersion is still populated.
func (a *App) UpdateInfo() update.Info {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	if a.updateInfo == nil {
		return update.Info{CurrentVersion: a.version, Checked: false, Assets: []update.Asset{}}
	}
	return *a.updateInfo
}

// CheckUpdate queries GitHub Releases for the newest version. When force is
// false, a cached result younger than 30 minutes is returned without a request.
func (a *App) CheckUpdate(ctx context.Context, force bool) (update.Info, error) {
	if !force {
		a.updateMu.Lock()
		if a.updateInfo != nil && time.Since(a.updateInfo.CheckedAt) < updateCacheTTL {
			info := *a.updateInfo
			a.updateMu.Unlock()
			return info, nil
		}
		a.updateMu.Unlock()
	}
	a.updateCheckMu.Lock()
	defer a.updateCheckMu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	checker := *a.updateChecker
	checker.ProxyURLs = a.updateProxyURLs()
	info, err := checker.Check(cctx)
	if err != nil {
		if force {
			a.logs.Warnf("[vane] 检查更新失败: %v", err)
		}
		return update.Info{CurrentVersion: a.version, Checked: false, Assets: []update.Asset{}}, err
	}
	a.updateMu.Lock()
	a.updateInfo = &info
	a.updateMu.Unlock()
	if info.HasUpdate {
		a.logs.Infof("[vane] 发现新版本 %s（当前 %s）", info.LatestVersion, a.version)
	} else {
		a.logs.Infof("[vane] 已是最新版本 %s", a.version)
	}
	a.events.Publish("update", info)
	return info, nil
}

// DownloadUpdate downloads the named release asset from the last checked
// release into <dataDir>/updates and returns the local path.
func (a *App) DownloadUpdate(ctx context.Context, assetName string) (string, error) {
	info := a.UpdateInfo()
	if !info.Checked {
		return "", errors.New("请先检查更新")
	}
	assetName = strings.TrimSpace(assetName)
	var chosen *update.Asset
	for i := range info.Assets {
		if info.Assets[i].Name == assetName {
			chosen = &info.Assets[i]
			break
		}
	}
	if chosen == nil {
		return "", fmt.Errorf("更新包 %q 不存在于当前发布中", assetName)
	}
	destDir := filepath.Join(a.dataDir, "updates")
	path, err := update.DownloadAssetVia(ctx, *chosen, destDir, a.updateProxyURLs())
	if err != nil {
		a.logs.Warnf("[vane] 下载更新包 %s 失败: %v", assetName, err)
		return "", err
	}
	a.logs.Infof("[vane] 更新包已下载: %s", path)
	return path, nil
}

// OpenUpdateURL opens the release page or one of its asset URLs in the system
// browser. Only URLs advertised by the cached release are accepted.
func (a *App) OpenUpdateURL(rawURL string) error {
	info := a.UpdateInfo()
	if !info.Checked {
		return errors.New("请先检查更新")
	}
	rawURL = strings.TrimSpace(rawURL)
	allowed := rawURL != "" && info.HTMLURL != "" && rawURL == info.HTMLURL
	if !allowed {
		for _, asset := range info.Assets {
			if rawURL != "" && rawURL == asset.DownloadURL {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		return errors.New("不允许打开该链接")
	}
	return platform.OpenURL(rawURL)
}

// RevealDownloadedFile reveals a previously downloaded update package in the
// system file manager. Only files inside <dataDir>/updates are allowed.
func (a *App) RevealDownloadedFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("路径不能为空")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	updatesDir, err := filepath.Abs(filepath.Join(a.dataDir, "updates"))
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(updatesDir, absPath)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return errors.New("只能打开更新目录中的文件")
	}
	if _, err := os.Stat(absPath); err != nil {
		return err
	}
	return platform.RevealPath(absPath)
}

// Status is the /api/status payload.
type Status struct {
	Version         string            `json:"version"`
	Platform        string            `json:"platform"`
	Powered         bool              `json:"powered"`
	Mode            string            `json:"mode"`
	Takeover        string            `json:"takeover"`
	Settings        store.Settings    `json:"settings"`
	Kernel          mihomo.Status     `json:"kernel"`
	SmartRouter     SmartRouterStatus `json:"smartRouter"`
	Traffic         TrafficStatus     `json:"traffic"`
	SelectedNode    string            `json:"selectedNode"`
	Guard           GuardStatus       `json:"guard"`
	Tun             TunStatus         `json:"tun"`
	SystemProxy     SystemProxyStatus `json:"systemProxy"`
	AutoStart       bool              `json:"autoStart"`
	RelayPort       int               `json:"relayPort"`
	DataDir         string            `json:"dataDir"`
	RegionGroups    []string          `json:"regionGroups"`
	UpdateAvailable bool              `json:"updateAvailable"`
	LatestVersion   string            `json:"latestVersion,omitempty"`
}

// SmartRouterStatus summarizes the local fallback gateway.
type SmartRouterStatus struct {
	Addr          string `json:"addr"`
	Listening     bool   `json:"listening"`
	LearningCount int    `json:"learningCount"`
}

// TrafficStatus is the latest traffic sample in bytes/sec.
type TrafficStatus struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

// GuardStatus summarizes enabled guard entries.
type GuardStatus struct {
	EnabledPresets int      `json:"enabledPresets"`
	TotalPresets   int      `json:"totalPresets"`
	Customs        int      `json:"customs"`
	Processes      []string `json:"processes"`
}

// TunStatus reports TUN privilege readiness.
type TunStatus struct {
	Ready   bool   `json:"ready"`
	Detail  string `json:"detail"`
	BinPath string `json:"binPath"`
}

// SystemProxyStatus reports system proxy takeover state.
type SystemProxyStatus struct {
	Enabled bool   `json:"enabled"`
	Dirty   bool   `json:"dirty"`
	Addr    string `json:"addr,omitempty"`
}

// Status collects the current runtime status snapshot.
func (a *App) Status(ctx context.Context) Status {
	s := a.settingsSnapshot()
	st := Status{
		Version:      a.version,
		Platform:     a.plat.Name(),
		Mode:         string(a.modeSw.Current()),
		Takeover:     s.Takeover,
		Settings:     s,
		Traffic:      TrafficStatus{Up: a.trafficUp.Load(), Down: a.trafficDown.Load()},
		AutoStart:    a.plat.IsAutoStart(selfExePath()),
		RelayPort:    a.relayPort,
		DataDir:      a.dataDir,
		RegionGroups: a.availableRegionGroups(),
	}

	a.mu.RLock()
	mgr := a.mihomoMgr
	rs := a.routerSrv
	path := a.mihomoPath
	a.mu.RUnlock()
	if mgr != nil {
		st.Kernel = mgr.Status(ctx)
	} else {
		st.Kernel = mihomo.Status{BinPath: path}
	}
	st.Powered = st.Kernel.Running && st.Kernel.Healthy && st.Takeover != store.TakeoverPortOnly && st.Mode != string(mode.Direct)
	if rs != nil {
		st.SmartRouter = SmartRouterStatus{Addr: rs.Addr(), Listening: rs.Addr() != "", LearningCount: len(rs.Learning(0))}
	}
	st.SelectedNode = s.SelectedNode
	if a.kernelHealthy(ctx) {
		gctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		if info, err := a.mihomoClient.GetProxy(gctx, mihomo.GroupProxy); err == nil && info.Now != "" {
			st.SelectedNode = info.Now
		}
		cancel()
	}

	presets := a.guardMgr.Presets()
	enabled := 0
	for _, p := range presets {
		if p.Enabled {
			enabled++
		}
	}
	eff := a.guardMgr.Effective()
	st.Guard = GuardStatus{
		EnabledPresets: enabled,
		TotalPresets:   len(presets),
		Customs:        len(a.guardMgr.Customs()),
		Processes:      eff.Processes,
	}
	ok, detail := a.plat.CheckTunPrivilege(path)
	st.Tun = TunStatus{Ready: ok, Detail: detail, BinPath: path}
	df, _ := a.store.GetDirtyFlag()
	st.SystemProxy = SystemProxyStatus{Enabled: s.Takeover == store.TakeoverSystemProxy, Dirty: df != nil}
	if df != nil {
		st.SystemProxy.Addr = df.Addr
	}
	if ui := a.UpdateInfo(); ui.Checked && ui.HasUpdate {
		st.UpdateAvailable = true
		st.LatestVersion = ui.LatestVersion
	}
	return st
}

func selfExePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}

// SortedKeys returns map keys sorted (helper for deterministic responses/tests).
func SortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

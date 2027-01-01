// Command vane-desktop is Vane's Wails desktop shell.
//
// It runs the same Go core and local HTTP/WS API as vane-daemon, embeds the
// same React UI, keeps a system tray icon, and destroys the WebView window on
// close so that only the Go core + tray remain in memory. Clicking the tray
// icon recreates the window on demand.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"vane/assets"
	"vane/core/api"
	"vane/core/mode"
	"vane/core/platform"
	"vane/frontend"
)

var version = "0.1.0"

type desktop struct {
	app       *application.App
	core      *api.App
	apiServer *api.Server
	apiAddr   string

	mu       sync.Mutex
	win      *application.WebviewWindow
	tray     *application.SystemTray
	shutdown sync.Once
}

func main() {
	var (
		dataDir = flag.String("data-dir", "", "data directory (default: OS config dir / Vane)")
		mihomo  = flag.String("mihomo", "", "path to the official mihomo binary")
		showVer = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()
	if *showVer {
		fmt.Println("vane-desktop", version)
		return
	}
	api.Version = version
	logger := log.New(os.Stderr, "[vane] ", log.LstdFlags)

	core, err := api.NewApp(api.Options{DataDir: *dataDir, MihomoPath: *mihomo})
	if err != nil {
		logger.Fatalf("init vane: %v", err)
	}
	ctx := context.Background()
	if err := core.Start(ctx); err != nil {
		logger.Fatalf("start vane: %v", err)
	}

	// Local loopback API for the WebView (supports HTTP + WebSocket + CORS).
	apiServer := api.NewServer(core, nil)
	if err := apiServer.Start("127.0.0.1:0"); err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = core.Shutdown(shutdownCtx)
		cancel()
		logger.Fatalf("start local API: %v", err)
	}
	apiAddr := apiServer.Addr()
	core.AddShutdownHook(func(ctx context.Context) {
		_ = apiServer.Shutdown(ctx)
	})

	d := &desktop{core: core, apiServer: apiServer, apiAddr: apiAddr}

	winOptions := application.WindowsOptions{
		// Closing the main window destroys its WebView but keeps the tray
		// resident. The app only exits from the tray "退出 Vane" menu item.
		DisableQuitOnLastWindowClosed: true,
	}
	// Optional WebView2 remote debugging hook for real-desktop E2E verification:
	//   VANE_WEBVIEW_DEBUG_PORT=9333 vane-desktop.exe
	if port := strings.TrimSpace(os.Getenv("VANE_WEBVIEW_DEBUG_PORT")); port != "" {
		winOptions.AdditionalBrowserArgs = []string{"--remote-debugging-port=" + port}
	}
	d.app = application.New(application.Options{
		Name:        "Vane",
		Description: "极简 · 智能 · 零打断代理客户端",
		Icon:        assets.IconPNG,
		Windows:     winOptions,
		Assets: application.AssetOptions{
			Handler: desktopAssetHandler(apiAddr, core.APIToken()),
		},
		OnShutdown: func() {
			d.cleanup()
		},
	})

	d.setupTray()
	d.showWindow()

	// Test hook: reopen the window after N ms (used to verify close->recreate
	// on demand without simulating a tray click).
	if v := os.Getenv("VANE_DESKTOP_REOPEN_MS"); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms > 0 {
			go func() {
				time.Sleep(time.Duration(ms) * time.Millisecond)
				d.showWindow()
			}()
		}
	}

	// Graceful shutdown on Ctrl+C / SIGTERM (restores the system proxy via cleanup).
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		d.quit()
	}()

	if err := d.app.Run(); err != nil {
		logger.Printf("wails run: %v", err)
	}
	d.cleanup()
}

// desktopAssetHandler serves the embedded frontend and injects the loopback API
// base URL into index.html so the same UI code works in desktop and daemon.
func desktopAssetHandler(apiAddr, apiToken string) http.Handler {
	dist := frontend.DistFS()
	fileServer := http.FileServer(http.FS(dist))
	inject := []byte("<script>window.__VANE_API_BASE__=" + strconv.Quote("http://"+apiAddr) + ";</script>")

	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		data, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		// Inject the per-process API token and the loopback API base URL.
		data = api.InjectTokenIntoHTML(data, apiToken)
		if bytes.Contains(data, []byte("<head>")) {
			data = bytes.Replace(data, []byte("<head>"), append([]byte("<head>"), inject...), 1)
		} else {
			data = append(inject, data...)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(data)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if p == "" || p == "index.html" {
			serveIndex(w, r)
			return
		}
		if st, err := fs.Stat(dist, p); err != nil || st.IsDir() {
			// SPA fallback for client side routes.
			serveIndex(w, r)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

func (d *desktop) setupTray() {
	tray := d.app.SystemTray.New()
	tray.SetIcon(assets.IconPNG)
	tray.SetTooltip("Vane · 极简智能代理")
	menu := d.app.NewMenu()
	menu.Add("显示主窗口").OnClick(func(*application.Context) { d.showWindow() })
	menu.AddSeparator()
	menu.Add("开启代理").OnClick(func(*application.Context) { d.setPower(true) })
	menu.Add("关闭代理").OnClick(func(*application.Context) { d.setPower(false) })
	menu.AddSeparator()
	menu.Add("智能模式").OnClick(func(*application.Context) { d.switchMode(mode.Smart) })
	menu.Add("全局代理").OnClick(func(*application.Context) { d.switchMode(mode.Global) })
	menu.Add("全局直连").OnClick(func(*application.Context) { d.switchMode(mode.Direct) })
	menu.AddSeparator()
	menu.Add("退出 Vane").OnClick(func(*application.Context) { d.quit() })
	tray.SetMenu(menu)
	tray.OnClick(func() { d.showWindow() })
	tray.OnDoubleClick(func() { d.showWindow() })
	d.mu.Lock()
	d.tray = tray
	d.mu.Unlock()
}

// showWindow recreates the WebView window if it was destroyed on close,
// otherwise brings the existing window to the front.
func (d *desktop) showWindow() {
	d.mu.Lock()
	w := d.win
	d.mu.Unlock()
	if w != nil {
		w.Show()
		w.Focus()
		return
	}
	d.createWindow()
}

func (d *desktop) createWindow() {
	width, height := 960, 620
	minWidth, minHeight := 760, 480
	if d.app.Screen != nil {
		if primary := d.app.Screen.GetPrimary(); primary != nil && primary.WorkArea.Width > 0 && primary.WorkArea.Height > 0 {
			if maxW := primary.WorkArea.Width - 48; maxW > 320 && width > maxW {
				width = maxW
			}
			if maxH := primary.WorkArea.Height - 48; maxH > 240 && height > maxH {
				height = maxH
			}
		}
	}
	if minWidth > width {
		minWidth = width
	}
	if minHeight > height {
		minHeight = height
	}

	titleBarBlack := uint32(0x00000000)     // 0x00BBGGRR = #000000
	borderDark := uint32(0x001A1A1A)        // subtle dark window border
	titleTextActive := uint32(0x00EBEBEB)   // active title text
	titleTextInactive := uint32(0x00787878) // inactive title text

	w := d.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "Vane",
		Width:            width,
		Height:           height,
		MinWidth:         minWidth,
		MinHeight:        minHeight,
		URL:              "/",
		BackgroundColour: application.NewRGB(0, 0, 0),
		Windows: application.WindowsWindow{
			Theme: application.Dark,
			CustomTheme: application.ThemeSettings{
				DarkModeActive: &application.WindowTheme{
					TitleBarColour:  &titleBarBlack,
					TitleTextColour: &titleTextActive,
					BorderColour:    &borderDark,
				},
				DarkModeInactive: &application.WindowTheme{
					TitleBarColour:  &titleBarBlack,
					TitleTextColour: &titleTextInactive,
					BorderColour:    &borderDark,
				},
			},
		},
		Linux: application.LinuxWindow{
			Icon: assets.IconPNG,
		},
	})
	w.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
		// Do not cancel: the native window is destroyed and WebView memory freed.
		d.mu.Lock()
		if d.win == w {
			d.win = nil
		}
		d.mu.Unlock()
		// Give Chromium a moment to exit, then release Go heap pages to the OS.
		go func() {
			time.Sleep(600 * time.Millisecond)
			runtime.GC()
			debug.FreeOSMemory()
			platform.TrimWorkingSet()
		}()
	})
	w.Center()
	d.mu.Lock()
	d.win = w
	d.mu.Unlock()
}

func (d *desktop) setPower(enabled bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := d.core.SetPower(ctx, enabled)
	if err != nil {
		d.core.Logs().Warnf("[vane] 托盘切换总开关(%v)失败: %v", enabled, err)
		return
	}
	d.mu.Lock()
	tray := d.tray
	d.mu.Unlock()
	if tray != nil {
		if res.Powered {
			tray.SetTooltip(fmt.Sprintf("Vane · 已开启 (%s)", modeLabel(res.Mode)))
		} else {
			tray.SetTooltip("Vane · 未开启")
		}
	}
}

func (d *desktop) switchMode(m mode.Mode) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := d.core.SetMode(ctx, m)
	if err != nil {
		d.core.Logs().Warnf("[vane] 托盘切换模式 %s 失败: %v", m, err)
		return
	}
	d.mu.Lock()
	tray := d.tray
	d.mu.Unlock()
	if tray != nil {
		tray.SetTooltip(fmt.Sprintf("Vane · %s", modeLabel(m)))
	}
	d.core.Logs().Infof("[vane] 托盘切换为 %s (%.1fms, 踢断 %d)", m, res.ElapsedMs, res.Closed)
}

func modeLabel(m mode.Mode) string {
	switch m {
	case mode.Global:
		return "全局代理"
	case mode.Direct:
		return "全局直连"
	default:
		return "智能模式"
	}
}

func (d *desktop) quit() {
	d.app.Quit()
}

func (d *desktop) cleanup() {
	d.shutdown.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if d.apiServer != nil {
			_ = d.apiServer.Shutdown(ctx)
		}
		if d.core != nil {
			if err := d.core.Shutdown(ctx); err != nil {
				log.Printf("[vane] shutdown: %v", err)
			}
		}
	})
}

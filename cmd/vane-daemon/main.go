// Command vane-daemon is Vane's pure-Go headless daemon. It embeds the compiled
// React UI, serves the unified HTTP/WebSocket API, manages the official mihomo
// sidecar and the Smart Router, and restores the system proxy on exit.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"vane/core/api"
	"vane/frontend"
)

// version is overridden via -ldflags "-X main.version=x.y.z".
var version = "0.1.0"

func main() {
	var (
		dataDir = flag.String("data-dir", "", "data directory (default: OS config dir / Vane, or $VANE_DATA_DIR)")
		listen  = flag.String("listen", "127.0.0.1:17890", "HTTP API + Web UI listen address")
		mihomo  = flag.String("mihomo", "", "path to the official mihomo binary (default: auto-detect)")
		showVer = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()
	if *showVer {
		fmt.Println("vane-daemon", version)
		return
	}
	api.Version = version
	logger := log.New(os.Stdout, "", log.LstdFlags)

	app, err := api.NewApp(api.Options{DataDir: *dataDir, MihomoPath: *mihomo})
	if err != nil {
		logger.Fatalf("init vane: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Start(ctx); err != nil {
		logger.Fatalf("start vane: %v", err)
	}

	srv := api.NewServer(app, frontend.DistFS())
	app.AddShutdownHook(func(hctx context.Context) {
		_ = srv.Shutdown(hctx)
	})
	if err := srv.Start(*listen); err != nil {
		logger.Printf("start API server: %v", err)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_ = app.Shutdown(shutdownCtx)
		cancel()
		os.Exit(1)
	}
	logger.Printf("Vane daemon %s running", version)
	logger.Printf("Web UI / API : http://%s", srv.Addr())
	logger.Printf("Data dir     : %s", app.DataDir())
	logger.Printf("Smart Router : %s", app.Status(ctx).SmartRouter.Addr)
	logger.Printf("Press Ctrl+C to stop (system proxy will be restored automatically)")

	<-ctx.Done()
	logger.Printf("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	if err := app.Shutdown(shutdownCtx); err != nil {
		logger.Printf("shutdown: %v", err)
	}
}

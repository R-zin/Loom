// Command loom runs the Loom API router.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/R-zin/Loom/internal/compiler"
	"github.com/R-zin/Loom/internal/config"
	"github.com/R-zin/Loom/internal/httpapi"
	"github.com/R-zin/Loom/internal/proxy"
	"github.com/R-zin/Loom/internal/redact"
	"github.com/R-zin/Loom/internal/registry"
	"github.com/R-zin/Loom/internal/storage"
	"github.com/R-zin/Loom/internal/telemetry"
	"github.com/R-zin/Loom/internal/vault"
)

// compilerCacheBytes bounds the source size of cached operation descriptors.
const compilerCacheBytes = 16 << 20

func main() {
	if len(os.Args) > 1 {
		if len(os.Args) == 2 && os.Args[1] == "keygen" {
			fmt.Printf("k%s:%s\n", time.Now().UTC().Format("20060102"), vault.GenerateKey())
			return
		}
		fmt.Fprintln(os.Stderr, "usage: loom [keygen]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "loom:", redact.Text(err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg)
	slog.SetDefault(log)

	keyring, err := vault.ParseKeyring(cfg.MasterKeys.Reveal())
	if err != nil {
		return err
	}
	repo, err := storage.Open(ctx, cfg.DatabaseURL.Reveal())
	if err != nil {
		return err
	}
	defer func() { _ = repo.Close() }()

	stopTracing, err := telemetry.SetupTracing(ctx)
	if err != nil {
		return err
	}
	defer func() {
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = stopTracing(fctx) // lost spans are no reason to fail
	}()

	comp := compiler.New(compilerCacheBytes)
	reg := registry.New(repo, vault.New(keyring), comp)
	metrics := telemetry.NewMetrics()
	api, err := httpapi.New(httpapi.Config{
		Registry: reg, Engine: proxy.NewEngine(reg, comp, proxy.NewTransport(), log, metrics), Metrics: metrics, Log: log,
		AdminToken: cfg.AdminToken, MaxBodyBytes: cfg.MaxBodyBytes, BodyTimeout: time.Minute,
	})
	if err != nil {
		return err
	}
	ops := http.NewServeMux()
	ops.Handle("GET /metrics", metrics.Handler())
	return serve(ctx, cfg, log, api.Handler(), ops)
}

func newLogger(cfg config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	var h slog.Handler = slog.NewJSONHandler(os.Stdout, opts)
	if cfg.LogFormat == "text" {
		h = slog.NewTextHandler(os.Stdout, opts)
	}
	return slog.New(telemetry.LogHandler{Handler: redact.NewHandler(h)})
}

// serve runs the public and the ops listener until ctx ends, then lets requests
// in flight finish. The ops listener stops last, so the final scrape sees them.
func serve(ctx context.Context, cfg config.Config, log *slog.Logger, api, ops http.Handler) error {
	errc := make(chan error, 2)
	start := func(name, addr string, h http.Handler) (*http.Server, error) {
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		srv := &http.Server{ // no ReadTimeout: it would cut off long streams
			Handler:           h,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    64 << 10,
			ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		}
		go func() { errc <- srv.Serve(ln) }()
		log.Info("listening", "listener", name, "addr", ln.Addr().String())
		return srv, nil
	}
	opsSrv, err := start("ops", cfg.OpsAddr, ops)
	if err != nil {
		return err
	}
	defer func() { _ = opsSrv.Close() }()
	apiSrv, err := start("api", cfg.Addr, api)
	if err != nil {
		return err
	}

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down", "timeout", cfg.ShutdownTimeout.String())
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
	defer cancel()
	if err := apiSrv.Shutdown(sctx); err != nil {
		_ = apiSrv.Close() // cancels whatever is still running
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

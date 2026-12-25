// Package app assembles Loom's components and runs them.
package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/R-zin/Loom/internal/auth"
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

// compilerCacheBytes is the memory for compiled operations. A small one takes up
// about 40 KiB, times the number of cores while it is in heavy use.
const compilerCacheBytes = 128 << 20

// Run serves until ctx ends and then shuts down gracefully. Once both listeners
// are open it reports their addresses to ready, if that is set.
func Run(ctx context.Context, cfg config.Config, logOut io.Writer, ready func(api, ops net.Addr)) error {
	log := newLogger(cfg, logOut)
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

	if cfg.AdminToken.Empty() {
		log.Info("LOOM_ADMIN_TOKEN is not set; only registered callers can sign in")
	}
	comp := compiler.New(compilerCacheBytes)
	reg := registry.New(repo, vault.New(keyring), comp)
	reg.CheckURL = cfg.Egress.CheckURL
	metrics := telemetry.NewMetrics()
	transport := cfg.Egress.Transport()
	defer transport.CloseIdleConnections()
	api := httpapi.New(httpapi.Config{
		Auth: auth.New(repo, log, cfg.AdminToken), Registry: reg, Engine: proxy.NewEngine(reg, comp, transport, log, metrics),
		Metrics: metrics, Log: log, MaxBodyBytes: cfg.MaxBodyBytes, BodyTimeout: time.Minute, Console: cfg.Console,
	})
	return serve(ctx, cfg, log, api, metrics, ready)
}

func newLogger(cfg config.Config, w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	var h slog.Handler = slog.NewJSONHandler(w, opts)
	if cfg.LogFormat == "text" {
		h = slog.NewTextHandler(w, opts)
	}
	return slog.New(telemetry.LogHandler{Handler: redact.NewHandler(h)})
}

// serve runs the public and the ops listener. When ctx ends it first reports
// itself unready while still serving, which gives load balancers time to notice;
// then it stops accepting and waits for the requests in flight; whatever still
// runs after the timeout is cancelled. The ops listener stops last, so the
// final scrape sees everything.
func serve(ctx context.Context, cfg config.Config, log *slog.Logger, api *httpapi.Server, metrics *telemetry.Metrics, ready func(api, ops net.Addr)) error {
	errc := make(chan error, 2)
	start := func(name, addr string, h http.Handler) (*http.Server, net.Addr, error) {
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		if err != nil {
			return nil, nil, err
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
		return srv, ln.Addr(), nil
	}
	ops := http.NewServeMux()
	ops.Handle("GET /metrics", metrics.Handler())
	opsSrv, opsAddr, err := start("ops", cfg.OpsAddr, ops)
	if err != nil {
		return err
	}
	defer func() { _ = opsSrv.Close() }()
	apiSrv, apiAddr, err := start("api", cfg.Addr, api.Handler())
	if err != nil {
		return err
	}
	if ready != nil {
		ready(apiAddr, opsAddr)
	}

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down", "drain", cfg.ShutdownDrain.String(), "timeout", cfg.ShutdownTimeout.String())
	api.Drain()
	apiSrv.SetKeepAlivesEnabled(false) // move persistent clients elsewhere
	select {
	case err := <-errc:
		return err
	case <-time.After(cfg.ShutdownDrain):
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
	defer cancel()
	if err := apiSrv.Shutdown(sctx); err != nil {
		_ = apiSrv.Close() // closes connections, which cancels their requests
		return fmt.Errorf("shutdown: requests were still running after %s: %w", cfg.ShutdownTimeout, err)
	}
	log.Info("stopped")
	return nil
}

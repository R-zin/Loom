// Command loom runs the Loom API router.
package main

import (
	"context"
	"errors"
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
	"github.com/R-zin/Loom/internal/redact"
	"github.com/R-zin/Loom/internal/registry"
	"github.com/R-zin/Loom/internal/storage"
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

	api, err := httpapi.New(registry.New(repo, vault.New(keyring), compiler.New(compilerCacheBytes)), log, cfg.AdminToken)
	if err != nil {
		return err
	}
	return serve(ctx, cfg, log, api.Handler())
}

func newLogger(cfg config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	var h slog.Handler = slog.NewJSONHandler(os.Stdout, opts)
	if cfg.LogFormat == "text" {
		h = slog.NewTextHandler(os.Stdout, opts)
	}
	return slog.New(redact.NewHandler(h))
}

func serve(ctx context.Context, cfg config.Config, log *slog.Logger, h http.Handler) error {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	log.Info("listening", "addr", ln.Addr().String())

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down", "timeout", cfg.ShutdownTimeout)
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

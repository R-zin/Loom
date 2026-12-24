// Command loom runs the Loom API router.
package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/R-zin/Loom/internal/app"
	"github.com/R-zin/Loom/internal/config"
	"github.com/R-zin/Loom/internal/redact"
	"github.com/R-zin/Loom/internal/vault"
)

func main() {
	var err error
	switch {
	case len(os.Args) == 1:
		err = run()
	case len(os.Args) == 2 && os.Args[1] == "keygen":
		fmt.Printf("k%s:%s\n", time.Now().UTC().Format("20060102"), vault.GenerateKey())
	case len(os.Args) == 2 && os.Args[1] == "healthcheck":
		err = healthcheck()
	default:
		fmt.Fprintln(os.Stderr, "usage: loom [keygen | healthcheck]")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "loom:", redact.Text(err.Error()))
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop) // a second signal kills the process at once
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	return app.Run(ctx, cfg, os.Stdout, nil)
}

// healthcheck asks the local instance whether it is ready. Container images
// without a shell have nothing else to ask with.
func healthcheck() error {
	addr := os.Getenv("LOOM_ADDR")
	if addr == "" {
		addr = config.DefaultAddr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/readyz", nil) //nolint:gosec // the operator chooses LOOM_ADDR
	if err != nil {
		return err
	}
	resp, err := (&http.Transport{}).RoundTrip(req) // no proxy, unlike the default client
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("not ready: %s", resp.Status)
	}
	return nil
}

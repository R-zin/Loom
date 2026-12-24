// Package config reads settings from the environment.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/R-zin/Loom/internal/secret"
)

const minTokenLen = 24

// Config is Loom's process configuration.
type Config struct {
	Addr            string
	OpsAddr         string        // metrics; keep it off public networks
	DatabaseURL     secret.String // may embed a password
	MasterKeys      secret.String
	AdminToken      secret.String
	LogLevel        slog.Level
	LogFormat       string
	ShutdownTimeout time.Duration
	MaxBodyBytes    int64
}

// Load reads the configuration. Any variable can instead be given as NAME_FILE,
// the path of a file holding the value, which suits container secrets.
func Load() (Config, error) {
	var errs []error
	get := func(name, fallback string) string {
		if path := os.Getenv(name + "_FILE"); path != "" {
			b, err := os.ReadFile(path) //nolint:gosec // the operator chooses the path
			if err != nil {
				errs = append(errs, fmt.Errorf("%s_FILE: %w", name, err))
			}
			return strings.TrimSpace(string(b))
		}
		if v := os.Getenv(name); v != "" {
			return v
		}
		return fallback
	}
	c := Config{
		Addr:        get("LOOM_ADDR", ":8080"),
		OpsAddr:     get("LOOM_OPS_ADDR", "127.0.0.1:9090"),
		DatabaseURL: secret.New(get("LOOM_DATABASE_URL", "sqlite:loom.db")),
		MasterKeys:  secret.New(get("LOOM_MASTER_KEYS", "")),
		AdminToken:  secret.New(get("LOOM_ADMIN_TOKEN", "")),
		LogFormat:   get("LOOM_LOG_FORMAT", "json"),
	}
	if c.MasterKeys.Empty() {
		errs = append(errs, errors.New("LOOM_MASTER_KEYS is required; run `loom keygen` to create one"))
	}
	if len(c.AdminToken.Reveal()) < minTokenLen {
		errs = append(errs, fmt.Errorf("LOOM_ADMIN_TOKEN must have at least %d characters", minTokenLen))
	}
	if err := c.LogLevel.UnmarshalText([]byte(get("LOOM_LOG_LEVEL", "info"))); err != nil {
		errs = append(errs, errors.New("LOOM_LOG_LEVEL must be debug, info, warn or error"))
	}
	if c.LogFormat != "json" && c.LogFormat != "text" {
		errs = append(errs, errors.New("LOOM_LOG_FORMAT must be json or text"))
	}
	var err error
	if c.ShutdownTimeout, err = time.ParseDuration(get("LOOM_SHUTDOWN_TIMEOUT", "25s")); err != nil {
		errs = append(errs, errors.New("LOOM_SHUTDOWN_TIMEOUT must be a duration such as 25s"))
	}
	if c.MaxBodyBytes, err = strconv.ParseInt(get("LOOM_MAX_BODY_BYTES", "33554432"), 10, 64); err != nil || c.MaxBodyBytes < 1024 {
		errs = append(errs, errors.New("LOOM_MAX_BODY_BYTES must be a number of at least 1024"))
	}
	return c, errors.Join(errs...)
}

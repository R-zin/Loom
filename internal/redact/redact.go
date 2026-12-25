// Package redact keeps credentials out of logs. It is a safety net: code should
// carry secrets in secret.String and never log them in the first place.
package redact

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/R-zin/Loom/internal/secret"
)

var patterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{6,}`), "$1 " + secret.Redacted},
	{regexp.MustCompile(`(?i)([?&](?:[a-z0-9_.-]*(?:key|token|secret|signature|password)|sig|auth)=)[^&\s"']+`), "${1}" + secret.Redacted},
	{regexp.MustCompile(`\b(?:sk|pk|rk|ghp|gho|ghs|github_pat|glpat|xox[abeprs]|loom)[-_][A-Za-z0-9_-]{12,}`), secret.Redacted},
	{regexp.MustCompile(`\b(?:AKIA|ASIA|AIza)[A-Za-z0-9_-]{12,}`), secret.Redacted},
	{regexp.MustCompile(`(://[^/\s:@]*:)[^/\s@]+@`), "${1}" + secret.Redacted + "@"},
}

// Text removes anything in s that looks like a credential.
func Text(s string) string {
	for _, p := range patterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

var sensitive = map[string]bool{
	"authorization": true, "proxy_authorization": true, "cookie": true, "set_cookie": true,
	"secret": true, "password": true, "token": true, "api_key": true, "apikey": true,
	"credential": true, "credentials": true, "master_key": true, "dsn": true, "database_url": true,
}

// SensitiveKey reports whether a field with this name must never be logged.
func SensitiveKey(k string) bool {
	k = strings.ReplaceAll(strings.ToLower(k), "-", "_")
	if sensitive[k] {
		return true
	}
	for _, suffix := range []string{"_secret", "_token", "_password", "_api_key", "_apikey"} {
		if strings.HasSuffix(k, suffix) {
			return true
		}
	}
	return false
}

// Handler wraps a slog.Handler and redacts messages and attributes.
type Handler struct{ next slog.Handler }

// NewHandler returns a redacting handler in front of next.
func NewHandler(next slog.Handler) *Handler { return &Handler{next: next} }

// Enabled implements slog.Handler.
func (h *Handler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

// Handle implements slog.Handler.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, Text(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(attr(a))
		return true
	})
	return h.next.Handle(ctx, out)
}

// WithAttrs implements slog.Handler.
func (h *Handler) WithAttrs(as []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, len(as))
	for i, a := range as {
		clean[i] = attr(a)
	}
	return &Handler{next: h.next.WithAttrs(clean)}
}

// WithGroup implements slog.Handler.
func (h *Handler) WithGroup(name string) slog.Handler { return &Handler{next: h.next.WithGroup(name)} }

func attr(a slog.Attr) slog.Attr {
	if SensitiveKey(a.Key) {
		return slog.String(a.Key, secret.Redacted)
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, Text(v.String()))
	case slog.KindGroup:
		group := v.Group()
		clean := make([]slog.Attr, len(group))
		for i, g := range group {
			clean[i] = attr(g)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(clean...)}
	case slog.KindAny:
		if v.Any() == nil {
			return slog.Attr{Key: a.Key, Value: v}
		}
		// Arbitrary values are flattened so that nothing inside them escapes.
		return slog.String(a.Key, Text(fmt.Sprintf("%+v", v.Any())))
	default:
		return slog.Attr{Key: a.Key, Value: v}
	}
}

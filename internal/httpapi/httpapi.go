// Package httpapi exposes Loom over HTTP.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/R-zin/Loom/internal/auth"
	"github.com/R-zin/Loom/internal/console"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/proxy"
	"github.com/R-zin/Loom/internal/registry"
	"github.com/R-zin/Loom/internal/telemetry"
)

const maxAdminBody = 1 << 20

// Server holds the HTTP handlers' dependencies.
type Server struct {
	Config
	draining atomic.Bool
}

// Config lists the Server's dependencies and limits.
type Config struct {
	Auth     *auth.Authority
	Registry *registry.Registry
	Engine   *proxy.Engine
	Metrics  *telemetry.Metrics
	Log      *slog.Logger
	// MaxBodyBytes caps every request body, on top of each service's own limit.
	MaxBodyBytes int64
	// BodyTimeout is how long a client may take to send its request body.
	BodyTimeout time.Duration
	// Console serves the web console at /console/.
	Console bool
}

// New returns a Server.
func New(c Config) *Server { return &Server{Config: c} }

// Drain makes the readiness check fail, so that load balancers stop sending
// traffic. Requests are still served.
func (s *Server) Drain() { s.draining.Store(true) }

// Handler returns the complete handler tree.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", s.ready)
	mux.Handle("/admin/v1/", s.authenticate(s.adminRoutes()))
	mux.Handle("POST /v1/route", s.authenticate(http.HandlerFunc(s.route)))
	mux.Handle("/v1/proxy/{service}/{path...}", s.authenticate(http.HandlerFunc(s.passthrough)))
	agents := s.authenticate(s.agents())
	mux.Handle("/mcp", agents)
	mux.Handle("/mcp/{service}", agents)
	if s.Console {
		mux.Handle("GET /console/", http.StripPrefix("/console/", console.Handler()))
		mux.Handle("GET /{$}", http.RedirectHandler("/console/", http.StatusFound))
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, &apiError{status: http.StatusNotFound, Code: "not_found", Message: "no such endpoint"})
	})
	return s.trace(s.accessLog(s.recover(mux)))
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "draining"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.Registry.Ping(ctx); err != nil {
		s.Log.ErrorContext(ctx, "readiness check failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// apiError is the body of every error response.
type apiError struct {
	status    int
	Code      string              `json:"code"`
	Message   string              `json:"message"`
	Details   []domain.FieldError `json:"details,omitempty"`
	Attempts  []domain.Attempt    `json:"attempts,omitempty"`
	RequestID string              `json:"request_id,omitempty"`

	retryAfter time.Duration
}

func (e *apiError) Error() string { return e.Code + ": " + e.Message }

// retrySeconds rounds up: coming back early would only be refused again.
func (e *apiError) retrySeconds() int64 { return int64((e.retryAfter + time.Second - 1) / time.Second) }

func classify(err error) *apiError {
	if e, ok := errors.AsType[*apiError](err); ok {
		return e
	}
	if e, ok := errors.AsType[*proxy.Error](err); ok {
		return &apiError{status: e.Status, Code: e.Code, Message: e.Message, Attempts: e.Attempts, retryAfter: e.RetryAfter}
	}
	if e, ok := errors.AsType[*domain.ValidationError](err); ok {
		return &apiError{status: http.StatusUnprocessableEntity, Code: "validation_failed", Message: "the request is invalid", Details: e.Fields}
	}
	switch {
	case errors.Is(err, auth.ErrUnauthenticated):
		return &apiError{status: http.StatusUnauthorized, Code: "unauthorized", Message: "missing or invalid token"}
	case errors.Is(err, auth.ErrForbidden):
		return &apiError{status: http.StatusForbidden, Code: "forbidden", Message: "the caller is not permitted to do this"}
	case errors.Is(err, domain.ErrNotFound):
		return &apiError{status: http.StatusNotFound, Code: "not_found", Message: "resource not found"}
	case errors.Is(err, domain.ErrConflict):
		return &apiError{status: http.StatusConflict, Code: "conflict", Message: "resource already exists or was modified concurrently"}
	}
	return &apiError{status: http.StatusInternalServerError, Code: "internal", Message: "internal error"}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	e := *classify(err)
	if e.status >= 500 {
		s.Log.ErrorContext(r.Context(), "request failed", "error", err)
	}
	if e.status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="loom"`)
	}
	if e.retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(e.retrySeconds(), 10))
	}
	e.RequestID = telemetry.RequestID(r.Context())
	writeJSON(w, e.status, map[string]any{"error": e})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the client is gone if this fails
}

// readBody reads a whole request body under a size and time limit. The deadline
// must not outlive the read: net/http cancels a running handler when it passes,
// which is also why the server sets no general ReadTimeout.
func (s *Server) readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(s.BodyTimeout)) // unsupported by test recorders
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err == nil {
		_ = rc.SetReadDeadline(time.Time{})
		return b, nil
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return nil, &apiError{status: http.StatusRequestEntityTooLarge, Code: "body_too_large", Message: "request body is too large"}
	}
	return nil, &apiError{status: http.StatusBadRequest, Code: "invalid_body", Message: "the request body could not be read"}
}

func (s *Server) decode(w http.ResponseWriter, r *http.Request, limit int64, v any) error {
	body, err := s.readBody(w, r, limit)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err = dec.Decode(v); err == nil {
		if _, err = dec.Token(); errors.Is(err, io.EOF) {
			return nil
		} else if err == nil {
			err = errors.New("unexpected data after the JSON document")
		}
	}
	if errors.Is(err, io.EOF) {
		err = errors.New("empty body")
	}
	return &apiError{status: http.StatusBadRequest, Code: "invalid_json", Message: err.Error()}
}

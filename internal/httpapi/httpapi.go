// Package httpapi exposes Loom over HTTP.
package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/registry"
	"github.com/R-zin/Loom/internal/secret"
)

const maxAdminBody = 1 << 20

// Server holds the HTTP handlers' dependencies.
type Server struct {
	reg        *registry.Registry
	log        *slog.Logger
	adminToken [sha256.Size]byte
}

// New returns a Server. adminToken guards the admin API and must not be empty.
func New(reg *registry.Registry, log *slog.Logger, adminToken secret.String) (*Server, error) {
	if adminToken.Empty() {
		return nil, errors.New("httpapi: an admin token is required")
	}
	return &Server{reg: reg, log: log, adminToken: sha256.Sum256([]byte(adminToken.Reveal()))}, nil
}

// Handler returns the complete handler tree.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", s.ready)
	mux.Handle("/admin/v1/", s.requireAdmin(s.adminRoutes()))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, &apiError{status: http.StatusNotFound, Code: "not_found", Message: "no such endpoint"})
	})
	return s.requestID(s.accessLog(s.recover(mux)))
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.reg.Ping(ctx); err != nil {
		s.log.ErrorContext(ctx, "readiness check failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := sha256.Sum256([]byte(bearer(r)))
		if subtle.ConstantTimeCompare(got[:], s.adminToken[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="loom"`)
			s.fail(w, r, &apiError{status: http.StatusUnauthorized, Code: "unauthorized", Message: "missing or invalid token"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearer(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return token
}

// apiError is the body of every error response.
type apiError struct {
	status    int
	Code      string              `json:"code"`
	Message   string              `json:"message"`
	Details   []domain.FieldError `json:"details,omitempty"`
	RequestID string              `json:"request_id,omitempty"`
}

func (e *apiError) Error() string { return e.Code + ": " + e.Message }

func classify(err error) *apiError {
	if e, ok := errors.AsType[*apiError](err); ok {
		return e
	}
	if e, ok := errors.AsType[*domain.ValidationError](err); ok {
		return &apiError{status: http.StatusUnprocessableEntity, Code: "validation_failed", Message: "the request is invalid", Details: e.Fields}
	}
	switch {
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
		s.log.ErrorContext(r.Context(), "request failed", "error", err)
	}
	e.RequestID = RequestID(r.Context())
	writeJSON(w, e.status, map[string]any{"error": e})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the client is gone if this fails
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAdminBody))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if _, err = dec.Token(); errors.Is(err, io.EOF) {
			return nil
		} else if err == nil {
			err = errors.New("unexpected data after the JSON document")
		}
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return &apiError{status: http.StatusRequestEntityTooLarge, Code: "body_too_large", Message: "request body is too large"}
	}
	if errors.Is(err, io.EOF) {
		err = errors.New("empty body")
	}
	return &apiError{status: http.StatusBadRequest, Code: "invalid_json", Message: err.Error()}
}

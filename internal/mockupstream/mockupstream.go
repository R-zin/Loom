// Package mockupstream imitates a third-party API that limits every key
// separately and is strict about Retry-After. It backs the end-to-end tests
// and the Docker Compose demo.
package mockupstream

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Options configures a Server.
type Options struct {
	Keys   []string // accepted credentials
	Limit  int      // requests per key and window; 0 means unlimited
	Window time.Duration
	// Latency delays every response.
	Latency time.Duration
}

// KeyStats counts what one key has seen.
type KeyStats struct {
	OK      int `json:"ok"`
	Limited int `json:"limited"`
	// Violations counts requests sent although a Retry-After told the client to
	// wait. Real providers answer those with longer bans.
	Violations int `json:"violations"`
}

type key struct {
	KeyStats
	windowEnd time.Time
	used      int
	banned    bool // a 429 has been sent in this window
}

// Server is the fake API.
type Server struct {
	opt  Options
	mu   sync.Mutex
	keys map[string]*key
}

// New returns a Server.
func New(o Options) *Server {
	s := &Server{opt: o, keys: map[string]*key{}}
	for _, k := range o.Keys {
		s.keys[k] = &key{}
	}
	return s
}

// Stats returns the counters by key.
func (s *Server) Stats() map[string]KeyStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]KeyStats, len(s.keys))
	for name, k := range s.keys {
		out[name] = k.KeyStats
	}
	return out
}

// take charges one request to a key. It returns how long the client must wait
// if the key is over its limit.
func (s *Server) take(name string) (wait time.Duration, known bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[name]
	if !ok {
		return 0, false
	}
	now := time.Now()
	if !now.Before(k.windowEnd) {
		k.windowEnd, k.used, k.banned = now.Add(s.opt.Window), 0, false
	}
	if k.banned {
		k.Violations++
	}
	if s.opt.Limit > 0 && k.used >= s.opt.Limit {
		k.Limited++
		k.banned = true
		return k.windowEnd.Sub(now), true
	}
	k.used++
	k.OK++
	return 0, true
}

// Handler serves the API below /v1/, where a key is needed, and the counters at
// /stats.
func (s *Server) Handler() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /v1/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]any{"id": r.PathValue("id"), "name": "Item " + r.PathValue("id"), "tags": r.URL.Query()["tag"], "internal_note": "not for clients"})
	})
	api.HandleFunc("POST /v1/messages", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model  string `json:"model"`
			Prompt string `json:"prompt"`
			Stream bool   `json:"stream"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			reply(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}
		if in.Stream {
			stream(w, r, in.Prompt)
			return
		}
		reply(w, http.StatusOK, map[string]any{"model": in.Model, "output": "You said: " + in.Prompt})
	})
	api.HandleFunc("GET /v1/status/{code}", func(w http.ResponseWriter, r *http.Request) {
		code, err := strconv.Atoi(r.PathValue("code"))
		if err != nil || code < 200 || code > 599 {
			code = http.StatusBadRequest
		}
		reply(w, code, map[string]int{"status": code})
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, s.Stats()) })
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, "ok") })
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		wait, known := s.take(credential(r))
		if !known {
			reply(w, http.StatusUnauthorized, map[string]string{"error": "invalid API key"})
			return
		}
		if wait > 0 {
			w.Header().Set("Retry-After", strconv.FormatInt(int64((wait+time.Second-1)/time.Second), 10))
			reply(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
			return
		}
		select {
		case <-time.After(s.opt.Latency):
		case <-r.Context().Done():
			return
		}
		api.ServeHTTP(w, r)
	})
	return mux
}

func credential(r *http.Request) string {
	if k := r.Header.Get("X-Api-Key"); k != "" {
		return k
	}
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// stream sends the prompt back word by word as server-sent events.
func stream(w http.ResponseWriter, r *http.Request, prompt string) {
	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	for word := range strings.FieldsSeq(prompt) {
		b, err := json.Marshal(map[string]string{"delta": word})
		if err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return
		}
		_ = rc.Flush()
		select {
		case <-time.After(50 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

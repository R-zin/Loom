package httpapi

import (
	"cmp"
	"errors"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/proxy"
)

// route handles POST /v1/route. A wrapped result is always a 200 whose body
// carries the upstream's status; any other status means Loom itself failed.
func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	var (
		start  = time.Now()
		labels proxy.Labels
		req    proxy.Request
	)
	if err := s.decode(w, r, s.MaxBodyBytes, &req); err != nil {
		s.finish(w, r, start, labels, err)
		return
	}
	scope := domain.ScopeOperation
	if req.Schema != nil {
		scope = domain.ScopeInline
	}
	if err := who(r).allow(scope, req.Service); err != nil {
		s.finish(w, r, start, labels, err)
		return
	}
	req.IdempotencyKey = cmp.Or(req.IdempotencyKey, r.Header.Get("Idempotency-Key"))
	res, stream, err := s.Engine.Route(r.Context(), tenant(r), who(r).caller.ID, req, &labels)
	switch {
	case err != nil:
		s.finish(w, r, start, labels, err)
	case stream != nil:
		s.relay(w, r, start, labels, stream)
	default:
		w.Header().Set("X-Loom-Upstream-Status", strconv.Itoa(res.Status))
		s.observe(start, labels, http.StatusOK)
		writeJSON(w, http.StatusOK, res)
	}
}

// passthrough handles /v1/proxy/{service}/{path...} and mirrors the upstream.
func (s *Server) passthrough(w http.ResponseWriter, r *http.Request) {
	start, labels := time.Now(), proxy.Labels{}
	if err := who(r).allow(domain.ScopePassthrough, r.PathValue("service")); err != nil {
		s.finish(w, r, start, labels, err)
		return
	}
	body, err := s.readBody(w, r, s.MaxBodyBytes)
	if err != nil {
		s.finish(w, r, start, labels, err)
		return
	}
	// The mux decodes path values, which would hide an encoded slash.
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/v1/proxy/"+r.PathValue("service"))
	stream, err := s.Engine.Passthrough(r.Context(), tenant(r), r.PathValue("service"), path, r, body, &labels)
	if err != nil {
		s.finish(w, r, start, labels, err)
		return
	}
	s.relay(w, r, start, labels, stream)
}

func (s *Server) finish(w http.ResponseWriter, r *http.Request, start time.Time, l proxy.Labels, err error) {
	s.observe(start, l, classify(err).status)
	s.fail(w, r, err)
}

// observe is called once per request, when its status is known.
func (s *Server) observe(start time.Time, l proxy.Labels, status int) {
	service := cmp.Or(l.Service, "unknown")
	s.Metrics.Requests.WithLabelValues(service, cmp.Or(l.Operation, "unknown"), strconv.Itoa(status)).Inc()
	s.Metrics.RequestDuration.WithLabelValues(service).Observe(time.Since(start).Seconds())
}

// relay copies an upstream response and flushes after every read, so that
// server-sent events arrive as they happen.
func (s *Server) relay(w http.ResponseWriter, r *http.Request, start time.Time, l proxy.Labels, st *proxy.Stream) {
	defer func() { _ = st.Body.Close() }()
	h := w.Header()
	if id := st.Header.Get("X-Request-Id"); id != "" {
		h.Set("X-Upstream-Request-Id", id)
		st.Header.Del("X-Request-Id") // ours is already set
	}
	maps.Copy(h, st.Header)
	h.Set("X-Loom-Upstream-Status", strconv.Itoa(st.Status))
	h.Set("X-Loom-Attempts", strconv.Itoa(len(st.Attempts)))
	s.observe(start, l, st.Status)
	w.WriteHeader(st.Status)
	rc := http.NewResponseController(w)
	_ = rc.Flush()

	buf := make([]byte, 32<<10)
	for {
		n, err := st.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return // the client is gone
			}
			_ = rc.Flush()
		}
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			s.Log.WarnContext(r.Context(), "stream interrupted", "service", l.Service, "error", err)
			panic(http.ErrAbortHandler) // a clean end would pass for a complete body
		}
	}
}

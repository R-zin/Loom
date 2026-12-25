package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/balancer"
	"github.com/R-zin/Loom/internal/compiler"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/egress"
	"github.com/R-zin/Loom/internal/registry"
	"github.com/R-zin/Loom/internal/secret"
	"github.com/R-zin/Loom/internal/storage"
	"github.com/R-zin/Loom/internal/telemetry"
	"github.com/R-zin/Loom/internal/vault"
)

const tenant = domain.DefaultTenant

type env struct {
	t       *testing.T
	reg     *registry.Registry
	engine  *Engine
	metrics *telemetry.Metrics
	logs    *syncBuffer
	repo    *flakyRepo
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// flakyRepo can simulate a database outage, or one service that cannot be read.
type flakyRepo struct {
	storage.Repository
	down   atomic.Bool
	broken string
}

var errDown = errors.New("database is down")

func (f *flakyRepo) GetService(ctx context.Context, tenant, name string) (domain.Service, error) {
	if f.down.Load() || name == f.broken {
		return domain.Service{}, errDown
	}
	return f.Repository.GetService(ctx, tenant, name)
}

func (f *flakyRepo) ListServices(ctx context.Context, tenant string) ([]domain.Service, error) {
	if f.down.Load() {
		return nil, errDown
	}
	return f.Repository.ListServices(ctx, tenant)
}

// newEnv registers service "api" at url with the given number of keys, whose
// secrets are secret-key-0, secret-key-1 and so on.
func newEnv(t *testing.T, url string, policy domain.RoutePolicy, keys int) *env {
	t.Helper()
	kr, err := vault.ParseKeyring("k:" + vault.GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	comp, repo, logs := compiler.New(1<<20), &flakyRepo{Repository: storage.NewMemory()}, &syncBuffer{}
	reg, m := registry.New(repo, vault.New(kr), comp), telemetry.NewMetrics()
	local, err := egress.Parse("", "127.0.0.0/8", true)
	if err != nil {
		t.Fatal(err)
	}
	tr := local.Transport()
	t.Cleanup(tr.CloseIdleConnections)
	e := &env{t: t, reg: reg, metrics: m, logs: logs, repo: repo}
	e.engine = NewEngine(reg, comp, tr, slog.New(slog.NewTextHandler(logs, nil)), m)
	if _, err := reg.CreateService(t.Context(), tenant, registry.ServiceInput{Name: "api", BaseURL: url, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	for i := range keys {
		e.addKey(registry.KeyInput{Label: fmt.Sprintf("k%d", i), Secret: secret.New(fmt.Sprintf("secret-key-%d", i))})
	}
	return e
}

func (e *env) addKey(in registry.KeyInput) domain.KeyCredential {
	e.t.Helper()
	k, err := e.reg.CreateKey(e.t.Context(), tenant, "api", in)
	if err != nil {
		e.t.Fatal(err)
	}
	return k
}

func (e *env) route(r Request) (*domain.DispatchResult, error) {
	r.Service = "api"
	res, _, err := e.engine.Route(e.t.Context(), tenant, tenant, r, &Labels{})
	return res, err
}

func (e *env) mustRoute(r Request) *domain.DispatchResult {
	e.t.Helper()
	res, err := e.route(r)
	if err != nil {
		e.t.Fatalf("route: %v", err)
	}
	return res
}

func get(path string) Request {
	return Request{Schema: &domain.SchemaSpec{Method: "GET", Path: path}}
}

func post(body string) Request {
	return Request{
		Schema: &domain.SchemaSpec{Method: "POST", Path: "/x", Request: domain.RequestSchema{Body: json.RawMessage(`{}`)}},
		Params: compiler.Params{Body: json.RawMessage(body)},
	}
}

func wantError(t *testing.T, err error, status int, code string) *Error { //nolint:unparam // not every test needs more
	t.Helper()
	pe, ok := errors.AsType[*Error](err)
	if !ok || pe.Status != status || pe.Code != code {
		t.Fatalf("err = %v, want %d %s", err, status, code)
	}
	return pe
}

// upstream records which key each request used and answers through handler.
type upstream struct {
	*httptest.Server
	mu   sync.Mutex
	hits []string
}

func newUpstream(t *testing.T, handler func(key string, w http.ResponseWriter, r *http.Request)) *upstream {
	t.Helper()
	u := &upstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer secret-key-")
		u.mu.Lock()
		u.hits = append(u.hits, key)
		u.mu.Unlock()
		handler(key, w, r)
	}))
	t.Cleanup(u.Close)
	return u
}

func (u *upstream) count(key string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	n := 0
	for _, h := range u.hits {
		if key == "" || h == key {
			n++
		}
	}
	return n
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func ms(n int) domain.Duration { return domain.Duration(time.Duration(n) * time.Millisecond) }

func TestRouteOperation(t *testing.T) {
	u := newUpstream(t, func(_ string, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "session=upstream")
		_, _ = fmt.Fprintf(w, `{"path":%q,"items":[{"id":1},{"id":2}]}`, r.URL.String())
	})
	e := newEnv(t, u.URL+"/v1", domain.RoutePolicy{}, 1)
	if _, err := e.reg.PutOperation(t.Context(), tenant, "api", "list", domain.SchemaSpec{
		Method: "GET", Path: "/u/{id}",
		Response: domain.ResponseSpec{Projection: map[string]string{"ids": "/items/*/id", "path": "/path"}},
	}); err != nil {
		t.Fatal(err)
	}
	res := e.mustRoute(Request{Operation: "list", Params: compiler.Params{Path: json.RawMessage(`{"id":"a b"}`)}})
	if string(res.Body) != `{"ids":[1,2],"path":"/v1/u/a%20b"}` || res.Status != 200 || len(res.Attempts) != 1 {
		t.Fatalf("result = %+v, body %s", res, res.Body)
	}
	if res.Headers["Set-Cookie"] != nil {
		t.Error("the key's session cookie was handed to the client")
	}
	if _, err := e.route(Request{Operation: "nope"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown operation: %v", err)
	}
	if _, err := e.route(Request{}); err == nil {
		t.Error("neither operation nor schema: accepted")
	}
}

// The central promise: a 429 on one key is invisible to the caller, and the key
// is left alone while it cools down.
func TestRateLimitedKeyIsReplaced(t *testing.T) {
	u := newUpstream(t, func(key string, w http.ResponseWriter, _ *http.Request) {
		if key == "0" {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{}, 3)
	for range 9 {
		if res := e.mustRoute(post(`{}`)); res.Status != 200 { // POST: a 429 is always safe to repeat
			t.Fatalf("status %d", res.Status)
		}
	}
	if n := u.count("0"); n != 1 {
		t.Errorf("the limited key was used %d times, want once", n)
	}
	st, err := e.engine.Status(t.Context(), tenant, "api")
	if err != nil || st[0].State != "rate_limited" || st[1].State != "ready" {
		t.Errorf("status = %+v, %v", st, err)
	}
}

// More limited keys than MaxAttempts: switching keys is not an attempt.
func TestManyLimitedKeysDoNotExhaustAttempts(t *testing.T) {
	u := newUpstream(t, func(key string, w http.ResponseWriter, _ *http.Request) {
		if key != "7" {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{MaxAttempts: 1}, 8)
	if res := e.mustRoute(get("/x")); res.Status != 200 || len(res.Attempts) < 2 {
		t.Fatalf("status %d after %d attempts", res.Status, len(res.Attempts))
	}
}

func TestAllKeysLimited(t *testing.T) {
	u := newUpstream(t, func(_ string, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{}, 2)
	for i := range 2 {
		_, err := e.route(get("/x"))
		pe := wantError(t, err, 429, "rate_limited")
		if pe.RetryAfter < 25*time.Second || pe.RetryAfter > 30*time.Second {
			t.Errorf("call %d: RetryAfter = %s", i, pe.RetryAfter)
		}
	}
	if u.count("") != 2 {
		t.Errorf("%d upstream calls, want one per key", u.count(""))
	}
}

func TestRetryRules(t *testing.T) {
	yes := true
	idem := post(`{}`)
	idem.IdempotencyKey = "abc"
	marked := post(`{}`)
	marked.Schema.Idempotent = &yes
	for name, tc := range map[string]struct {
		req  Request
		want int
	}{
		"GET is retried":                  {get("/x"), 3},
		"POST is not":                     {post(`{}`), 1},
		"POST with an idempotency key is": {idem, 3},
		"POST declared idempotent is":     {marked, 3},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUpstream(t, func(_ string, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, "boom")
			})
			res := newEnv(t, u.URL, domain.RoutePolicy{}, 5).mustRoute(tc.req)
			if res.Status != 500 || string(res.Body) != `"boom"` || u.count("") != tc.want || len(res.Attempts) != tc.want {
				t.Errorf("status %d, body %s, %d calls, want %d", res.Status, res.Body, u.count(""), tc.want)
			}
		})
	}
}

// A refused connection never carried the request, so even a POST may move on.
func TestDialFailureMovesToOtherEndpoint(t *testing.T) {
	dead := httptest.NewServer(nil)
	dead.Close()
	u := newUpstream(t, func(string, http.ResponseWriter, *http.Request) {})
	e := newEnv(t, dead.URL, domain.RoutePolicy{}, 1)
	e.addKey(registry.KeyInput{Label: "other", Secret: secret.New("secret-key-1"), BaseURL: u.URL})
	for range 4 {
		if res := e.mustRoute(post(`{}`)); res.Status != 200 {
			t.Fatalf("status %d", res.Status)
		}
	}
	e = newEnv(t, dead.URL, domain.RoutePolicy{MaxAttempts: 2}, 1)
	_, err := e.route(get("/x"))
	if pe := wantError(t, err, 502, "upstream_unreachable"); len(pe.Attempts) != 2 || strings.Contains(pe.Message, "127.0.0.1") {
		t.Errorf("error = %+v", pe)
	}
}

func TestRejectedCredentials(t *testing.T) {
	u := newUpstream(t, func(key string, w http.ResponseWriter, _ *http.Request) {
		if key != "2" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{}, 3)
	for range 12 {
		if res := e.mustRoute(post(`{}`)); res.Status != 200 {
			t.Fatalf("status %d", res.Status)
		}
	}
	if a, b := u.count("0"), u.count("1"); a != 3 || b != 3 { // then quarantined
		t.Errorf("revoked keys were used %d and %d times, want 3", a, b)
	}
	_, err := newEnv(t, u.URL, domain.RoutePolicy{}, 2).route(get("/x"))
	if pe := wantError(t, err, 502, "credentials_rejected"); len(pe.Attempts) != 2 {
		t.Errorf("%d attempts", len(pe.Attempts))
	}
	_, err = newEnv(t, u.URL, domain.RoutePolicy{}, 0).route(get("/x"))
	_ = wantError(t, err, 503, "no_keys")
}

func TestHedging(t *testing.T) {
	canceled := make(chan struct{}, 1)
	u := newUpstream(t, func(key string, w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // lets the server notice a hang-up
		if key == "0" {
			select {
			case <-r.Context().Done():
				canceled <- struct{}{}
			case <-time.After(5 * time.Second):
			}
		}
		_, _ = io.WriteString(w, key)
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{Hedge: domain.HedgePolicy{Delay: ms(20)}}, 2)
	start := time.Now()
	res := e.mustRoute(get("/x"))
	if string(res.Body) != `"1"` || !res.Attempts[0].Hedged || time.Since(start) > 2*time.Second {
		t.Fatalf("body %s, attempts %+v after %s", res.Body, res.Attempts, time.Since(start))
	}
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Error("the slow request was not cancelled")
	}
	eventually(t, "the loser released its key without a blemish", func() bool {
		st, _ := e.engine.Status(t.Context(), tenant, "api")
		return st[0].InFlight == 0 && st[0].Health == 1
	})

	u.hits = nil
	req := post(`{}`)
	req.Timeout = ms(150)
	for range 2 { // one of the two starts on the slow key
		_, _ = e.route(req)
	}
	if n := u.count(""); n != 2 {
		t.Errorf("%d upstream calls for 2 POSTs: unsafe requests must not be hedged", n)
	}
}

func TestTimeouts(t *testing.T) {
	u := newUpstream(t, func(_ string, _ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	hang := func(policy domain.RoutePolicy, r Request, n int) *env {
		e := newEnv(t, u.URL, policy, 1)
		for range n {
			_, err := e.route(r)
			_ = wantError(t, err, 504, "upstream_timeout")
		}
		return e
	}
	health := func(e *env) (string, float64) {
		var st string
		var h float64
		eventually(t, "attempts have settled", func() bool {
			s, _ := e.engine.Status(t.Context(), tenant, "api")
			st, h = s[0].State, s[0].Health
			return s[0].InFlight == 0
		})
		return st, h
	}
	breaker := domain.BreakerPolicy{KeyFailures: 3}

	// A client in a hurry must not be able to open the circuit for everybody.
	quick := get("/x")
	quick.Timeout = ms(20)
	if st, h := health(hang(domain.RoutePolicy{Breaker: breaker}, quick, 5)); st != "ready" || h != 1 {
		t.Errorf("short client deadlines: state %s, health %v", st, h)
	}
	if st, _ := health(hang(domain.RoutePolicy{Breaker: breaker, Timeout: ms(20)}, get("/x"), 3)); st != "circuit_open" {
		t.Errorf("configured timeouts: state %s", st)
	}
	e := newEnv(t, u.URL, domain.RoutePolicy{AttemptTimeout: ms(20), MaxAttempts: 2}, 2)
	_, err := e.route(get("/x"))
	if pe := wantError(t, err, 504, "upstream_timeout"); len(pe.Attempts) != 2 {
		t.Errorf("attempt timeout should move on: %+v", pe.Attempts)
	}

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	req := get("/x")
	req.Service = "api"
	_, _, err = e.engine.Route(ctx, tenant, tenant, req, &Labels{})
	_ = wantError(t, err, StatusClientClosed, "client_closed_request")
}

func TestBlame(t *testing.T) {
	bg, netErr := t.Context(), errors.New("reset")
	gone, cancel := context.WithCancel(bg)
	cancel()
	late, cancel := context.WithDeadline(bg, time.Now().Add(-time.Second))
	defer cancel()
	watchdog, stop := context.WithCancelCause(bg)
	stop(errTimeout)
	for name, tc := range map[string]struct {
		ctx, client, attempt context.Context
		fair                 bool
		want                 balancer.Outcome
	}{
		"network error":        {bg, bg, bg, true, balancer.Failure},
		"client left":          {gone, gone, gone, true, balancer.Canceled},
		"another attempt won":  {gone, bg, gone, true, balancer.Canceled},
		"attempt timeout":      {bg, bg, watchdog, false, balancer.Failure},
		"overall timeout":      {late, bg, late, true, balancer.Failure},
		"no time left to work": {late, bg, late, false, balancer.Canceled},
	} {
		if got, _ := blame(tc.ctx, tc.client, tc.attempt, tc.fair, netErr); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}

func TestStreaming(t *testing.T) {
	release := make(chan struct{})
	u := newUpstream(t, func(key string, w http.ResponseWriter, _ *http.Request) {
		if key == "0" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: one\n\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "data: two\n\n")
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{Timeout: ms(300)}, 2)
	req := get("/x")
	req.Service, req.Stream = "api", true
	_, s, err := e.engine.Route(t.Context(), tenant, tenant, req, &Labels{})
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 100)
	n, err := s.Body.Read(buf)
	if string(buf[:n]) != "data: one\n\n" || err != nil {
		t.Fatalf("first event = %q, %v", buf[:n], err)
	}
	inFlight := func() int64 {
		st, _ := e.engine.Status(t.Context(), tenant, "api")
		return st[1].InFlight
	}
	if inFlight() != 1 {
		t.Error("an open stream should count as in flight")
	}
	time.Sleep(350 * time.Millisecond) // the timeout ends with the headers
	close(release)
	rest, err := io.ReadAll(s.Body)
	if err != nil || string(rest) != "data: two\n\n" {
		t.Fatalf("rest = %q, %v", rest, err)
	}
	if inFlight() != 0 {
		t.Error("a finished stream should release its key")
	}
	_ = s.Body.Close()
}

func TestStalledStreamIsCut(t *testing.T) {
	u := newUpstream(t, func(_ string, w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "start")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{AttemptTimeout: ms(50)}, 1)
	req := get("/x")
	req.Service, req.Stream = "api", true
	_, s, err := e.engine.Route(t.Context(), tenant, tenant, req, &Labels{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Body.Close() }()
	if b, err := io.ReadAll(s.Body); err == nil || string(b) != "start" {
		t.Fatalf("read %q, %v; want an error", b, err)
	}
	if st, _ := e.engine.Status(t.Context(), tenant, "api"); st[0].Health == 1 {
		t.Error("a stalled stream should count against the key")
	}
}

func TestSizeLimits(t *testing.T) {
	u := newUpstream(t, func(_ string, w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, 2000)) })
	e := newEnv(t, u.URL, domain.RoutePolicy{MaxResponseBytes: 1999, MaxRequestBytes: 10}, 1)
	_, err := e.route(get("/x"))
	_ = wantError(t, err, 502, "response_too_large")
	_, err = e.route(post(`{"long":"enough"}`))
	_ = wantError(t, err, 413, "body_too_large")
	if res := newEnv(t, u.URL, domain.RoutePolicy{MaxResponseBytes: 2000}, 1).mustRoute(get("/x")); res.Status != 200 {
		t.Errorf("exactly at the limit: %+v", res)
	}
}

func TestIdempotency(t *testing.T) {
	var calls atomic.Int64
	gate := make(chan struct{})
	u := newUpstream(t, func(_ string, w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Idempotency-Key") == "" {
			t.Error("the key was not forwarded")
		}
		<-gate
		_, _ = fmt.Fprint(w, calls.Add(1))
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{}, 2)
	req := post(`{"a":1}`)
	req.IdempotencyKey = "order-1"

	var wg sync.WaitGroup
	var replayed atomic.Int64
	for range 8 {
		wg.Go(func() {
			res, err := e.route(req)
			if err != nil || string(res.Body) != `"1"` {
				t.Errorf("result %+v, %v", res, err)
			} else if res.Replayed {
				replayed.Add(1)
			}
		})
	}
	eventually(t, "the leader is upstream", func() bool { return u.count("") > 0 })
	close(gate)
	wg.Wait()
	if u.count("") != 1 || replayed.Load() != 7 {
		t.Errorf("%d upstream calls, %d replays", u.count(""), replayed.Load())
	}
	other := post(`{"a":2}`)
	other.IdempotencyKey = "order-1"
	_, err := e.route(other)
	_ = wantError(t, err, 422, "idempotency_mismatch")
	req.Service = "api"
	if res, _, err := e.engine.Route(t.Context(), tenant, "someone-else", req, &Labels{}); err != nil || res.Replayed {
		t.Errorf("another client's key must not collide: %+v, %v", res, err)
	}
}

func TestIdempotencyForgetsFailures(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	u := newUpstream(t, func(_ string, w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
		}
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{MaxAttempts: 1}, 1)
	req := post(`{}`)
	req.IdempotencyKey = "k"
	if res := e.mustRoute(req); res.Status != 502 {
		t.Fatalf("status %d", res.Status)
	}
	fail.Store(false)
	if res := e.mustRoute(req); res.Status != 200 || res.Replayed {
		t.Fatalf("a failure was replayed: %+v", res)
	}
}

func TestSecretsAreScrubbed(t *testing.T) {
	u := newUpstream(t, func(_ string, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://x.test/?token=secret-key-0")
		w.WriteHeader(http.StatusFound) // must not be followed either
		_, _ = fmt.Fprintf(w, "bad key %s", r.Header.Get("Authorization"))
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{}, 1)
	res := e.mustRoute(get("/x"))
	js, _ := json.Marshal(res)
	if res.Status != 302 || u.count("") != 1 || strings.Contains(string(js), "secret-key-0") || !strings.Contains(string(js), "REDACTED") {
		t.Errorf("result = %s", js)
	}
}

func TestScrubReader(t *testing.T) {
	const needle = "SECRETSECRETX"
	s := scrubber{[]byte(needle)}
	in := "a" + needle + "bSECRETc" + needle + needle + "SECRETSECRET"
	want := strings.ReplaceAll(in, needle, secret.Redacted)
	for size := 1; size <= len(in); size++ {
		got, err := io.ReadAll(s.reader(iotestChunks(in, size)))
		if err != nil || string(got) != want {
			t.Fatalf("chunks of %d: %q, %v", size, got, err)
		}
	}
	// Text that cannot start a credential is passed on without waiting.
	pr, pw := io.Pipe()
	go func() { _, _ = io.WriteString(pw, "data: x\n\n") }()
	buf := make([]byte, 64)
	if n, err := s.reader(pr).Read(buf); err != nil || string(buf[:n]) != "data: x\n\n" {
		t.Fatalf("%q, %v", buf[:n], err)
	}
}

type chunks struct {
	s    string
	size int
}

func iotestChunks(s string, size int) io.Reader { return &chunks{s, size} }

func (c *chunks) Read(p []byte) (int, error) {
	if c.s == "" {
		return 0, io.EOF
	}
	n := copy(p, c.s[:min(c.size, len(c.s))])
	c.s = c.s[n:]
	return n, nil
}

func TestCredentialErrorsNeverLeak(t *testing.T) {
	// Query auth puts the secret in the URL, which net/http likes to quote.
	e := newEnv(t, "http://127.0.0.1:1", domain.RoutePolicy{MaxAttempts: 1}, 0)
	e.addKey(registry.KeyInput{Label: "q", Secret: secret.New("query-secret-value"), Auth: &domain.AuthSpec{Type: domain.AuthQuery, Name: "key"}})
	_, err := e.route(get("/x"))
	_ = wantError(t, err, 502, "upstream_unreachable")
	if strings.Contains(err.Error()+e.logs.String(), "query-secret-value") {
		t.Errorf("leaked: %v\n%s", err, e.logs)
	}
}

func TestEgressPolicyIsEnforced(t *testing.T) {
	e := newEnv(t, "http://192.168.0.1", domain.RoutePolicy{}, 1)
	_, err := e.route(get("/x"))
	_ = wantError(t, err, 502, "egress_blocked")
}

func TestChangesApplyAtOnce(t *testing.T) {
	u := newUpstream(t, func(key string, w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, key) })
	e := newEnv(t, u.URL, domain.RoutePolicy{}, 1)
	e.mustRoute(get("/x"))
	k := e.addKey(registry.KeyInput{Label: "new", Secret: secret.New("secret-key-9")})
	seen := string(e.mustRoute(get("/x")).Body) + string(e.mustRoute(get("/x")).Body)
	if !strings.Contains(seen, "9") {
		t.Errorf("the new key is not used: %s", seen)
	}
	if _, err := e.reg.RotateKey(t.Context(), tenant, "api", k.ID, registry.Rotation{Secret: secret.New("secret-key-8")}); err != nil {
		t.Fatal(err)
	}
	seen = string(e.mustRoute(get("/x")).Body) + string(e.mustRoute(get("/x")).Body)
	if !strings.Contains(seen, "8") || strings.Contains(seen, "9") {
		t.Errorf("rotation is not effective: %s", seen)
	}
	if err := e.reg.DeleteService(t.Context(), tenant, "api"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.route(get("/x")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("deleted service: %v", err)
	}
}

func TestSurvivesDatabaseOutage(t *testing.T) {
	u := newUpstream(t, func(string, http.ResponseWriter, *http.Request) {})
	e := newEnv(t, u.URL, domain.RoutePolicy{}, 1)
	e.mustRoute(get("/x"))
	e.repo.down.Store(true)
	e.engine.catalog.gen.Add(1) // force a refresh
	if res := e.mustRoute(get("/x")); res.Status != 200 {
		t.Errorf("status %d", res.Status)
	}
}

func TestToolsets(t *testing.T) {
	e := newEnv(t, "http://127.0.0.1:1", domain.RoutePolicy{}, 1)
	service := func(name string) {
		t.Helper()
		if _, err := e.reg.CreateService(t.Context(), tenant, registry.ServiceInput{Name: name, BaseURL: "http://127.0.0.1:1"}); err != nil {
			t.Fatal(err)
		}
	}
	put := func(service, name string, tool *domain.Tool) {
		t.Helper()
		if _, err := e.reg.PutOperation(t.Context(), tenant, service, name, domain.SchemaSpec{Method: "GET", Path: "/x", Tool: tool}); err != nil {
			t.Fatal(err)
		}
	}
	published := &domain.Tool{Description: "d"}
	list := func(want string, wantErr error) {
		t.Helper()
		sets, err := e.engine.Toolsets(t.Context(), tenant, func(name string) bool { return name != "hidden" })
		if !errors.Is(err, wantErr) {
			t.Errorf("err = %v, want %v", err, wantErr)
		}
		var got []string
		for _, set := range sets {
			for _, tool := range set.Tools {
				got = append(got, tool.Name)
			}
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("tools = %q, want %q", s, want)
		}
	}
	list("", nil)
	put("api", "b", published)
	put("api", "a", published)
	put("api", "internal", nil)
	for _, name := range []string{"zoo", "hidden", "off"} {
		service(name)
		put(name, "x", published)
	}
	if _, err := e.reg.ReplaceService(t.Context(), tenant, "off", registry.ServiceInput{BaseURL: "http://127.0.0.1:1", Status: domain.StatusDisabled}); err != nil {
		t.Fatal(err)
	}
	list("api__a api__b zoo__x", nil)

	// Bad definitions must not cost agents the rest.
	svc, err := e.reg.GetService(t.Context(), tenant, "zoo")
	if err != nil {
		t.Fatal(err)
	}
	for name, tool := range map[string]*domain.Tool{"old": {}, "old.name": published} {
		op := domain.Operation{ServiceID: svc.ID, Name: name, Spec: domain.SchemaSpec{Method: "GET", Path: "/x", Tool: tool}}
		if err := e.repo.PutOperation(t.Context(), op); err != nil {
			t.Fatal(err)
		}
	}
	e.repo.broken = "unreadable"
	if err := e.repo.CreateService(t.Context(), domain.Service{ID: "svc_x", Tenant: tenant, Name: "unreadable", Status: domain.StatusActive}); err != nil {
		t.Fatal(err)
	}
	e.engine.catalog.gen.Add(1) // these did not go through the registry
	list("api__a api__b zoo__x", nil)
	if logs := e.logs.String(); !strings.Contains(logs, "tool left out") || !strings.Contains(logs, "tools left out") {
		t.Errorf("nobody is told what was left out: %s", logs)
	}

	// Through an outage, the tools that were there before stay, but those of
	// another tenant stay out of it.
	if _, err := e.reg.CreateService(t.Context(), "other", registry.ServiceInput{Name: "theirs", BaseURL: "http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.engine.Service(t.Context(), "other", "theirs"); err != nil {
		t.Fatal(err)
	}
	e.repo.down.Store(true)
	e.engine.catalog.gen.Add(1)
	list("api__a api__b zoo__x", nil)
	if logs := e.logs.String(); !strings.Contains(logs, "stale list of services") || strings.Contains(logs, "theirs") {
		t.Errorf("logs: %s", logs)
	}

	off := newEnv(t, "http://127.0.0.1:1", domain.RoutePolicy{}, 1)
	if _, err := off.reg.ReplaceService(t.Context(), tenant, "api", registry.ServiceInput{BaseURL: "http://127.0.0.1:1", Status: domain.StatusDisabled}); err != nil {
		t.Fatal(err)
	}
	e = off
	list("", nil)

	fresh := newEnv(t, "http://127.0.0.1:1", domain.RoutePolicy{}, 1)
	fresh.repo.down.Store(true)
	e = fresh
	list("", errDown)
	e.repo.down.Store(false)
	e.repo.broken = "api"
	list("", errDown)
}

func TestInlineSchemaIsNoTool(t *testing.T) {
	e := newEnv(t, "http://127.0.0.1:1", domain.RoutePolicy{}, 1)
	r := get("/x")
	r.Schema.Tool = &domain.Tool{Description: "d"}
	_, err := e.route(r)
	if ve, ok := errors.AsType[*domain.ValidationError](err); !ok || ve.Fields[0].Field != "schema.tool" {
		t.Errorf("err = %v", err)
	}
}

func TestPolicySwitches(t *testing.T) {
	u := newUpstream(t, func(string, http.ResponseWriter, *http.Request) {})
	e := newEnv(t, u.URL, domain.RoutePolicy{DisableInline: true}, 1)
	_, err := e.route(get("/x"))
	_ = wantError(t, err, 403, "inline_disabled")
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	_, err = e.engine.Passthrough(t.Context(), tenant, "api", "/x", r, nil, &Labels{})
	_ = wantError(t, err, 403, "passthrough_disabled")
	if _, err := e.reg.ReplaceService(t.Context(), tenant, "api", registry.ServiceInput{BaseURL: u.URL, Status: domain.StatusDisabled}); err != nil {
		t.Fatal(err)
	}
	_, err = e.route(get("/x"))
	_ = wantError(t, err, 403, "service_disabled")
}

// Concurrent first requests must share one pool, or limits would be split.
func TestConcurrentLoadSharesPool(t *testing.T) {
	u := newUpstream(t, func(string, http.ResponseWriter, *http.Request) {})
	e := newEnv(t, u.URL, domain.RoutePolicy{}, 2)
	var pools sync.Map
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			v, err := e.engine.catalog.get(t.Context(), tenant, "api")
			if err != nil {
				t.Error(err)
				return
			}
			pools.Store(v.pool, true)
			e.engine.catalog.gen.Add(1)
		})
	}
	wg.Wait()
	n := 0
	pools.Range(func(any, any) bool { n++; return true })
	if n != 1 {
		t.Errorf("%d pools for one service", n)
	}
}

func TestMetrics(t *testing.T) {
	u := newUpstream(t, func(key string, w http.ResponseWriter, _ *http.Request) {
		if key == "0" {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	})
	e := newEnv(t, u.URL, domain.RoutePolicy{}, 2)
	e.mustRoute(get("/x"))
	w := httptest.NewRecorder()
	e.metrics.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	for _, want := range []string{
		`loom_upstream_attempts_total{outcome="rate_limited",service="default/api"} 1`,
		`loom_upstream_attempts_total{outcome="success",service="default/api"} 1`,
		`loom_cooldowns_total{reason="rate_limited",scope="key",service="default/api"} 1`,
		`loom_keys{service="default/api",state="ready"} 1`,
		`loom_keys{service="default/api",state="rate_limited"} 1`,
		`loom_in_flight{service="default/api"} 0`,
		`loom_upstream_duration_seconds_count{service="default/api"} 2`,
	} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("missing %s", want)
		}
	}
	if !strings.Contains(w.Body.String(), `loom_upstream_rate_limited_total{key_id="key_`) {
		t.Error("429s are not attributed to a key")
	}
}

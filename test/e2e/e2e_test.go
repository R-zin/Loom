// Package e2e runs the whole of Loom, over real sockets and a real database
// file, against an upstream that enforces rate limits per key.
package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/app"
	"github.com/R-zin/Loom/internal/config"
	"github.com/R-zin/Loom/internal/egress"
	"github.com/R-zin/Loom/internal/mockupstream"
	"github.com/R-zin/Loom/internal/secret"
	"github.com/R-zin/Loom/internal/vault"
)

const adminToken = "e2e-bootstrap-admin-token-000"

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

type loom struct {
	t        testing.TB
	url, ops string
	logs     *syncBuffer
	stop     context.CancelFunc
	done     chan error
}

func defaults(t testing.TB) config.Config {
	t.Helper()
	local, err := egress.Parse("", "127.0.0.0/8", true)
	if err != nil {
		t.Fatal(err)
	}
	return config.Config{
		Addr: "127.0.0.1:0", OpsAddr: "127.0.0.1:0", DatabaseURL: secret.New("sqlite:" + filepath.Join(t.TempDir(), "loom.db")),
		MasterKeys: secret.New("k1:" + vault.GenerateKey()), AdminToken: secret.New(adminToken), LogLevel: slog.LevelDebug,
		ShutdownTimeout: 10 * time.Second, MaxBodyBytes: 1 << 20, Egress: local,
	}
}

func start(t testing.TB, cfg config.Config) *loom {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	l := &loom{t: t, logs: &syncBuffer{}, stop: stop, done: make(chan error, 1)}
	up := make(chan struct{})
	go func() {
		l.done <- app.Run(ctx, cfg, l.logs, func(api, ops net.Addr) {
			l.url, l.ops = "http://"+api.String(), "http://"+ops.String()
			close(up)
		})
	}()
	select {
	case <-up:
	case err := <-l.done:
		stop()
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return l
}

func (l *loom) shutdown() {
	l.t.Helper()
	l.stop()
	if err := <-l.done; err != nil {
		l.t.Fatalf("shutdown: %v", err)
	}
}

func (l *loom) call(ctx context.Context, token, method, path, body string) (*http.Response, error) {
	url := l.url + path
	if strings.HasPrefix(path, "http") {
		url = path
	}
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return http.DefaultTransport.RoundTrip(req)
}

// do sends a request, checks the status and returns the headers and body.
func (l *loom) do(token, method, path, body string, status int) (http.Header, string) {
	l.t.Helper()
	resp, err := l.call(l.t.Context(), token, method, path, body)
	if err != nil {
		l.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		l.t.Fatal(err)
	}
	if resp.StatusCode != status {
		l.t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.StatusCode, status, b)
	}
	return resp.Header, string(b)
}

func (l *loom) token(name, role string) string {
	l.t.Helper()
	_, body := l.do(adminToken, "POST", "/admin/v1/callers", fmt.Sprintf(`{"name":%q,"role":%q}`, name, role), 201)
	var v struct{ Token string }
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		l.t.Fatal(err)
	}
	return v.Token
}

var keys = []string{"upstream-secret-1", "upstream-secret-2", "upstream-secret-3"}

// upstream starts the mock and registers it, its keys and two operations, one
// of which is a tool as well.
func upstream(t testing.TB, l *loom, o mockupstream.Options, policy, quota string) *mockupstream.Server {
	t.Helper()
	o.Keys = keys
	m := mockupstream.New(o)
	srv := httptest.NewServer(m.Handler())
	t.Cleanup(srv.Close)
	l.do(adminToken, "POST", "/admin/v1/services", fmt.Sprintf(`{"name":"mock","base_url":%q,"policy":%s}`, srv.URL, policy), 201)
	for i, k := range keys {
		l.do(adminToken, "POST", "/admin/v1/services/mock/keys", fmt.Sprintf(`{"label":"key-%d","secret":%q,"quota":%s}`, i, k, quota), 201)
	}
	l.do(adminToken, "PUT", "/admin/v1/services/mock/operations/get-item", `{
		"method":"GET","path":"/v1/items/{id}",
		"request":{"path":{"properties":{"id":{"type":"string","pattern":"^[0-9]+$","description":"The item's number."}}}},
		"response":{"projection":{"id":"/id","title":"/name"}},
		"tool":{"description":"Looks up an item of the catalog by its number."}}`, 200)
	l.do(adminToken, "PUT", "/admin/v1/services/mock/operations/chat", `{
		"method":"POST","path":"/v1/messages",
		"request":{"body":{"type":"object","required":["prompt"],"additionalProperties":false,
			"properties":{"model":{"type":"string"},"prompt":{"type":"string"},"stream":{"type":"boolean"}}}}}`, 200)
	return m
}

func getItem(id int) string {
	return fmt.Sprintf(`{"service":"mock","operation":"get-item","params":{"path":{"id":"%d"}}}`, id)
}

func total(m *mockupstream.Server) (sum mockupstream.KeyStats) {
	for _, k := range m.Stats() {
		sum.OK += k.OK
		sum.Limited += k.Limited
		sum.Violations += k.Violations
	}
	return sum
}

// Loom is told nothing about the quotas and must learn them from the 429s.
func TestRateLimitsAreHiddenFromCallers(t *testing.T) {
	t.Parallel()
	l := start(t, defaults(t))
	m := upstream(t, l, mockupstream.Options{Limit: 4, Window: 2 * time.Second}, `{}`, `{}`)
	client := l.token("app", "client")

	for i := range 12 { // exactly what three keys can serve in one window
		_, body := l.do(client, "POST", "/v1/route", getItem(i), 200)
		if !strings.Contains(body, fmt.Sprintf(`"body":{"id":"%d","title":"Item %d"}`, i, i)) {
			t.Fatalf("body = %s", body)
		}
	}
	// All keys are spent. Loom says when to come back and leaves the upstream alone.
	h, body := l.do(client, "POST", "/v1/route", getItem(99), 429)
	if ra := h.Get("Retry-After"); ra != "1" && ra != "2" {
		t.Errorf("Retry-After = %q: %s", ra, body)
	}
	for range 20 {
		l.do(client, "POST", "/v1/route", getItem(99), 429)
	}
	if s := total(m); s.OK != 12 || s.Limited != 3 || s.Violations != 0 {
		t.Errorf("upstream saw %+v; want 12 served, one 429 per key and no early retries", s)
	}
	time.Sleep(2100 * time.Millisecond)
	l.do(client, "POST", "/v1/route", getItem(1), 200)
	if _, metrics := l.do("", "GET", l.ops+"/metrics", "", 200); !strings.Contains(metrics, `loom_cooldowns_total{reason="rate_limited",scope="key",service="default/mock"} 3`) {
		t.Error("the cooldowns are missing from the metrics")
	}
}

// One key is worn out by someone else: its 429 must shift traffic, not surface.
func TestFailoverToAnotherKey(t *testing.T) {
	t.Parallel()
	l := start(t, defaults(t))
	m := upstream(t, l, mockupstream.Options{Limit: 3, Window: 30 * time.Second}, `{}`, `{}`)
	client := l.token("app", "client")
	_, body := l.do(adminToken, "GET", "/admin/v1/services/mock", "", 200)
	var svc struct {
		BaseURL string `json:"base_url"`
	}
	if err := json.Unmarshal([]byte(body), &svc); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		l.do(keys[0], "GET", svc.BaseURL+"/v1/items/1", "", 200)
	}
	failovers := 0
	for i := range 6 {
		_, body := l.do(client, "POST", "/v1/route", getItem(i), 200)
		if strings.Contains(body, `"outcome":"rate_limited"`) {
			failovers++
		}
	}
	if s := m.Stats()[keys[0]]; failovers != 1 || s.Limited != 1 || s.Violations != 0 {
		t.Errorf("%d failovers, worn-out key: %+v", failovers, s)
	}
}

// With quotas configured, Loom paces itself and never triggers a 429 at all.
func TestQuotasPreventRateLimiting(t *testing.T) {
	t.Parallel()
	l := start(t, defaults(t))
	// 6 per second with a burst of 2 stays below 10 in any one-second window.
	m := upstream(t, l, mockupstream.Options{Limit: 10, Window: time.Second}, `{"max_wait":"10s"}`, `{"rate_limit":{"requests":6,"per":"1s","burst":2}}`)
	client := l.token("app", "client")
	var failed atomic.Int32
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			resp, err := l.call(t.Context(), client, "POST", "/v1/route", getItem(i))
			if err != nil {
				failed.Add(1)
				return
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != 200 {
				failed.Add(1)
			}
		})
	}
	wg.Wait()
	if s := total(m); failed.Load() != 0 || s.OK != 40 || s.Limited != 0 {
		t.Errorf("%d failed, upstream saw %+v", failed.Load(), s)
	}
}

func TestValidationHappensBeforeTheUpstream(t *testing.T) {
	t.Parallel()
	l := start(t, defaults(t))
	m := upstream(t, l, mockupstream.Options{}, `{}`, `{}`)
	client := l.token("app", "client")
	for _, body := range []string{
		`{"service":"mock","operation":"get-item","params":{"path":{"id":"../../stats"}}}`,
		`{"service":"mock","operation":"get-item"}`,
		`{"service":"mock","operation":"chat","params":{"body":{"prompt":1}}}`,
		`{"service":"mock","operation":"chat","params":{"body":{"prompt":"x","extra":true}}}`,
	} {
		l.do(client, "POST", "/v1/route", body, 422)
	}
	l.do(client, "POST", "/v1/route", `{"service":"mock","schema":{"method":"GET","path":"/v1/items/1"}}`, 403)
	l.do(client, "GET", "/admin/v1/services", "", 403)
	if s := total(m); s.OK != 0 {
		t.Errorf("the upstream was called %d times", s.OK)
	}
	_, body := l.do(client, "POST", "/v1/route", `{"service":"mock","operation":"chat","params":{"body":{"prompt":"hi"}}}`, 200)
	if !strings.Contains(body, `You said: hi`) {
		t.Errorf("body = %s", body)
	}
}

func TestStreamsArriveIncrementally(t *testing.T) {
	t.Parallel()
	l := start(t, defaults(t))
	upstream(t, l, mockupstream.Options{}, `{}`, `{}`)
	client := l.token("app", "client")
	resp, err := l.call(t.Context(), client, "POST", "/v1/route",
		`{"service":"mock","operation":"chat","stream":true,"params":{"body":{"prompt":"a b c d e f g h","stream":true}}}`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var first time.Time
	events := 0
	for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
		if strings.HasPrefix(sc.Text(), "data: ") {
			if events++; events == 1 {
				first = time.Now()
			}
		}
	}
	if spread := time.Since(first); events != 9 || spread < 200*time.Millisecond {
		t.Errorf("%d events within %s: the stream was buffered", events, spread)
	}
}

func TestEgressPolicy(t *testing.T) {
	t.Parallel()
	cfg := defaults(t)
	internal := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("an internal server was reached") }))
	defer internal.Close()
	_, port, err := net.SplitHostPort(internal.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Egress = egress.Policy{AllowHTTP: true}
	l := start(t, cfg)
	for _, u := range []string{internal.URL, "http://169.254.169.254/latest/meta-data", "http://[::1]:80", "http://10.0.0.1", "ftp://api.acme.test"} {
		l.do(adminToken, "POST", "/admin/v1/services", `{"name":"bad","base_url":"`+u+`"}`, 422)
	}
	// A harmless name that resolves to an internal address passes the check at
	// configuration time, as in DNS rebinding, and is stopped at connect time.
	l.do(adminToken, "POST", "/admin/v1/services", `{"name":"rebind","base_url":"http://localhost:`+port+`"}`, 201)
	l.do(adminToken, "POST", "/admin/v1/services/rebind/keys", `{"label":"k","secret":"s3cret-value"}`, 201)
	l.do(adminToken, "POST", "/admin/v1/services/rebind/keys", `{"label":"k2","secret":"s","base_url":"http://127.0.0.1"}`, 422)
	if _, body := l.do(adminToken, "POST", "/v1/route", `{"service":"rebind","schema":{"method":"GET","path":"/x"}}`, 502); !strings.Contains(body, `"code":"egress_blocked"`) {
		t.Errorf("body = %s", body)
	}

	cfg = defaults(t)
	cfg.Egress = egress.Policy{} // the default: https only
	l = start(t, cfg)
	l.do(adminToken, "POST", "/admin/v1/services", `{"name":"plain","base_url":"http://api.acme.test"}`, 422)
	l.do(adminToken, "POST", "/admin/v1/services", `{"name":"tls","base_url":"https://api.acme.test"}`, 201)
}

// Callers and sealed keys outlive the process; secrets appear in no file or log.
func TestRestartAndSecrecy(t *testing.T) {
	t.Parallel()
	cfg := defaults(t)
	l := start(t, cfg)
	upstream(t, l, mockupstream.Options{}, `{}`, `{}`)
	client := l.token("app", "client")
	l.do(client, "POST", "/v1/route", getItem(1), 200)
	l.shutdown()

	cfg.AdminToken = secret.String{} // no longer needed
	l2 := start(t, cfg)
	l2.do(client, "POST", "/v1/route", getItem(2), 200)
	l2.do(adminToken, "GET", "/admin/v1/services", "", 401)
	l2.shutdown()

	seen := l.logs.String() + l2.logs.String()
	files, err := filepath.Glob(strings.TrimPrefix(cfg.DatabaseURL.Reveal(), "sqlite:") + "*")
	if err != nil || len(files) == 0 {
		t.Fatalf("no database files: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		seen += string(b)
	}
	for _, s := range append([]string{client, adminToken, cfg.MasterKeys.Reveal()[3:]}, keys...) {
		if strings.Contains(seen, s) {
			t.Errorf("secret %.8s… leaked", s)
		}
	}
}

func TestGracefulShutdown(t *testing.T) {
	t.Parallel()
	cfg := defaults(t)
	cfg.ShutdownDrain = 300 * time.Millisecond
	l := start(t, cfg)
	upstream(t, l, mockupstream.Options{Latency: 800 * time.Millisecond}, `{}`, `{}`)
	client := l.token("app", "client")

	result := make(chan error, 1)
	go func() {
		resp, err := l.call(context.Background(), client, "POST", "/v1/route", getItem(1))
		if err == nil {
			_, err = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != 200 {
				err = fmt.Errorf("status %d", resp.StatusCode)
			}
		}
		result <- err
	}()
	time.Sleep(100 * time.Millisecond)
	l.stop()
	time.Sleep(100 * time.Millisecond)
	l.do("", "GET", "/readyz", "", 503)                    // load balancers see it leave
	l.do(adminToken, "GET", "/admin/v1/services", "", 200) // while it still serves
	if err := <-result; err != nil {
		t.Errorf("the request in flight failed: %v", err)
	}
	if err := <-l.done; err != nil {
		t.Errorf("Run = %v", err)
	}
	if resp, err := l.call(t.Context(), client, "GET", "/healthz", ""); err == nil {
		_ = resp.Body.Close()
		t.Error("still accepting connections")
	}
}

func TestShutdownTimeoutCancelsStragglers(t *testing.T) {
	t.Parallel()
	cfg := defaults(t)
	cfg.ShutdownTimeout = 200 * time.Millisecond
	l := start(t, cfg)
	upstream(t, l, mockupstream.Options{Latency: 20 * time.Second}, `{}`, `{}`)
	client := l.token("app", "client")
	result := make(chan error, 1)
	go func() {
		resp, err := l.call(context.Background(), client, "POST", "/v1/route", getItem(1))
		if err == nil {
			_ = resp.Body.Close()
		}
		result <- err
	}()
	time.Sleep(100 * time.Millisecond)
	begin := time.Now()
	l.stop()
	if err := <-l.done; err == nil {
		t.Error("a forced shutdown must be reported")
	}
	if err := <-result; err == nil {
		t.Error("the straggler got a response")
	}
	if d := time.Since(begin); d > 3*time.Second {
		t.Errorf("shutdown took %s", d)
	}
}

func BenchmarkRoute(b *testing.B) { benchmark(b, "/v1/route", getItem(1)) }

// benchmark measures full requests, both HTTP hops included, with the client,
// Loom and the upstream sharing one machine.
func benchmark(b *testing.B, path, body string, header ...string) {
	cfg := defaults(b)
	cfg.LogLevel = slog.LevelWarn
	l := start(b, cfg)
	upstream(b, l, mockupstream.Options{}, `{}`, `{}`)
	client := l.token("app", "client")
	tr := &http.Transport{MaxIdleConnsPerHost: 256}
	defer tr.CloseIdleConnections()
	b.ReportAllocs()
	b.SetParallelism(16)
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req, err := http.NewRequestWithContext(b.Context(), "POST", l.url+path, strings.NewReader(body))
			if err != nil {
				b.Error(err)
				return
			}
			req.Header.Set("Authorization", "Bearer "+client)
			for i := 0; i < len(header); i += 2 {
				req.Header.Set(header[i], header[i+1])
			}
			resp, err := tr.RoundTrip(req)
			if err != nil {
				b.Error(err)
				return
			}
			reply, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != 200 || !strings.Contains(string(reply), `"title":"Item 1"`) {
				b.Errorf("status %d: %s", resp.StatusCode, reply)
				return
			}
		}
	})
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
}

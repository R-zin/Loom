package httpapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/auth"
	"github.com/R-zin/Loom/internal/compiler"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/egress"
	"github.com/R-zin/Loom/internal/proxy"
	"github.com/R-zin/Loom/internal/redact"
	"github.com/R-zin/Loom/internal/registry"
	"github.com/R-zin/Loom/internal/secret"
	"github.com/R-zin/Loom/internal/storage"
	"github.com/R-zin/Loom/internal/telemetry"
	"github.com/R-zin/Loom/internal/vault"
)

const adminToken = "test-admin-token-0123456789"

type harness struct {
	t    testing.TB
	srv  *Server
	h    http.Handler
	reg  *registry.Registry
	repo storage.Repository
	logs *bytes.Buffer
}

func newHarness(t testing.TB, dsn, masterKeys string) *harness {
	t.Helper()
	kr, err := vault.ParseKeyring(masterKeys)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := storage.Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	logs := &bytes.Buffer{}
	log := slog.New(telemetry.LogHandler{Handler: redact.NewHandler(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	comp, metrics := compiler.New(1<<20), telemetry.NewMetrics()
	reg := registry.New(repo, vault.New(kr), comp)
	local, err := egress.Parse("", "127.0.0.0/8", true)
	if err != nil {
		t.Fatal(err)
	}
	tr := local.Transport()
	t.Cleanup(tr.CloseIdleConnections)
	srv := New(Config{
		Auth: auth.New(repo, log, secret.New(adminToken)), Registry: reg, Engine: proxy.NewEngine(reg, comp, tr, log, metrics), Metrics: metrics, Log: log,
		MaxBodyBytes: 1 << 20, BodyTimeout: 200 * time.Millisecond, Console: true,
	})
	return &harness{t: t, srv: srv, h: srv.Handler(), reg: reg, repo: repo, logs: logs}
}

func (h *harness) do(token, method, path, body string, header ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	r := httptest.NewRequestWithContext(h.t.Context(), method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	return w
}

// admin sends an authorized request, checks its status and decodes the reply.
func (h *harness) admin(method, path, body string, status int, out any) string {
	h.t.Helper()
	w := h.do(adminToken, method, path, body)
	if w.Code != status {
		h.t.Fatalf("%s %s = %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	if out != nil {
		h.decode(w.Body.String(), out)
	}
	return w.Body.String()
}

func (h *harness) decode(body string, out any) {
	h.t.Helper()
	if err := json.Unmarshal([]byte(body), out); err != nil {
		h.t.Fatal(err)
	}
}

func TestAdminAuth(t *testing.T) {
	h := newHarness(t, "memory", "a:"+vault.GenerateKey())
	for _, token := range []string{"", "wrong", adminToken + "x", adminToken[:10]} {
		if w := h.do(token, "GET", "/admin/v1/services", ""); w.Code != http.StatusUnauthorized {
			t.Errorf("token of length %d: got %d", len(token), w.Code)
		}
	}
	if w := h.do("", "GET", "/readyz", ""); w.Code != http.StatusOK {
		t.Errorf("readyz = %d", w.Code)
	}
	h.srv.Drain()
	if w := h.do("", "GET", "/readyz", ""); w.Code != http.StatusServiceUnavailable {
		t.Errorf("readyz while draining = %d", w.Code)
	}
	if w := h.do(adminToken, "GET", "/admin/v1/services", ""); w.Code != http.StatusOK {
		t.Errorf("requests must still be served while draining, got %d", w.Code)
	}
}

// TestKeyLifecycle covers register, list, update, disable, rotate and delete,
// and proves that no secret ever reaches a response, the log or the disk.
func TestKeyLifecycle(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, "sqlite:"+filepath.Join(dir, "loom.db"), "a:"+vault.GenerateKey())
	const (
		first  = "plain-credential-number-one-AAAA"
		second = "plain-credential-number-two-BBBB"
		org    = "org-header-value-CCCC"
	)
	var out strings.Builder
	admin := func(method, path, body string, status int, v any) {
		t.Helper()
		out.WriteString(h.admin(method, path, body, status, v))
	}

	admin("POST", "/admin/v1/services", `{"name":"acme","base_url":"https://api.acme.test/v1/"}`, 201, nil)
	admin("POST", "/admin/v1/services", `{"name":"acme","base_url":"https://api.acme.test"}`, 409, nil)

	var k domain.KeyCredential
	admin("POST", "/admin/v1/services/acme/keys",
		`{"label":"k1","secret":"`+first+`","headers":{"X-Org":"`+org+`"},"weight":4,"quota":{"rate_limit":{"requests":10,"per":"1m"}}}`, 201, &k)
	if k.Weight != 4 || k.Hint != "…AAAA" || k.SecretVersion != 1 || len(k.HeaderNames) != 1 || k.Quota.RateLimit.Requests != 10 {
		t.Fatalf("created key = %+v", k)
	}
	path := "/admin/v1/services/acme/keys/" + k.ID

	admin("PATCH", path, `{"weight":7}`, 200, &k)
	if k.Weight != 7 || k.Label != "k1" {
		t.Fatalf("patched key = %+v", k)
	}
	admin("POST", path+"/disable", "", 200, &k)
	if k.Status != domain.StatusDisabled {
		t.Fatal("key is not disabled")
	}
	admin("POST", path+"/enable", "", 200, &k)

	admin("POST", path+"/rotate", `{"secret":"`+second+`"}`, 200, &k)
	if k.SecretVersion != 2 || k.Hint != "…BBBB" || k.Weight != 7 {
		t.Fatalf("rotated key = %+v", k)
	}
	stored, err := h.reg.GetKey(t.Context(), domain.DefaultTenant, "acme", k.ID)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := h.reg.OpenKey(stored)
	if err != nil || creds.Secret.Reveal() != second || creds.Headers["X-Org"].Reveal() != org {
		t.Fatalf("rotation must replace the secret and keep the headers (err %v)", err)
	}

	admin("GET", "/admin/v1/services/acme/keys", "", 200, nil)
	haystacks := map[string]string{"responses": out.String(), "logs": h.logs.String()}
	files, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no database files: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		haystacks[f] = string(b)
	}
	for where, content := range haystacks {
		for _, s := range []string{first, second, org} {
			if strings.Contains(content, s) {
				t.Errorf("raw secret found in %s", where)
			}
		}
	}

	admin("DELETE", path, "", 204, nil)
	admin("GET", path, "", 404, nil)
	if !strings.Contains(h.logs.String(), `"audit":true`) {
		t.Error("admin changes must be audited")
	}
}

func TestAdminValidation(t *testing.T) {
	h := newHarness(t, "memory", "a:"+vault.GenerateKey())
	h.admin("POST", "/admin/v1/services", `{"name":"acme","base_url":"https://api.acme.test"}`, 201, nil)
	h.admin("POST", "/admin/v1/services", `{"name":"basic","base_url":"https://b.test","auth":{"type":"basic"}}`, 201, nil)
	const keys = "/admin/v1/services/acme/keys"
	for name, tc := range map[string]struct {
		path, body string
		status     int
	}{
		"unknown field":         {"/admin/v1/services", `{"nam":"x"}`, 400},
		"trailing data":         {"/admin/v1/services", `{} {}`, 400},
		"empty body":            {"/admin/v1/services", ``, 400},
		"too large":             {"/admin/v1/services", `{"name":"` + strings.Repeat("a", maxAdminBody) + `"}`, 413},
		"bad scheme":            {"/admin/v1/services", `{"name":"x","base_url":"file:///etc/passwd"}`, 422},
		"missing secret":        {keys, `{"label":"a"}`, 422},
		"header injection":      {keys, `{"label":"a","secret":"x\r\nHost: evil"}`, 422},
		"zero weight":           {keys, `{"label":"a","secret":"x","weight":0}`, 422},
		"reserved extra header": {keys, `{"label":"a","secret":"x","headers":{"Host":"evil"}}`, 422},
		"extra auth header":     {keys, `{"label":"a","secret":"x","headers":{"authorization":"evil"}}`, 422},
		"basic without colon":   {"/admin/v1/services/basic/keys", `{"label":"a","secret":"x"}`, 422},
		"unknown service":       {"/admin/v1/services/none/keys", `{"label":"a","secret":"x"}`, 404},
	} {
		t.Run(name, func(t *testing.T) {
			h.t = t
			body := h.admin("POST", tc.path, tc.body, tc.status, nil)
			if !strings.Contains(body, `"request_id"`) {
				t.Errorf("error lacks a request ID: %s", body)
			}
		})
	}
}

func TestOperations(t *testing.T) {
	h := newHarness(t, "memory", "a:"+vault.GenerateKey())
	h.admin("POST", "/admin/v1/services", `{"name":"acme","base_url":"https://api.acme.test"}`, 201, nil)
	const op = "/admin/v1/services/acme/operations/get-user"
	h.admin("PUT", op, `{"method":"GET","path":"/users/{id}","request":{"path":{"properties":{"id":{"type":"integer"}}}},"timeout":"5s"}`, 200, nil)
	var got domain.Operation
	h.admin("GET", op, "", 200, &got)
	if got.Name != "get-user" || got.Spec.Path != "/users/{id}" || got.Spec.Timeout.D().Seconds() != 5 {
		t.Fatalf("operation = %+v", got)
	}
	for body, want := range map[string]string{
		`{"method":"GET","path":"/a/../b"}`:                                                       `"field":"path"`,
		`{"method":"POST","path":"/a","request":{"body":{"type":"strnig"}}}`:                      `"field":"request.body"`,
		`{"method":"POST","path":"/a","request":{"body":{"$ref":"file:///etc/passwd"}}}`:          `"field":"request.body"`,
		`{"method":"GET","path":"/a","response":{"projection":{"x":"no-slash"}},"timeout":"-1s"}`: `"field":"timeout"`,
	} {
		if out := h.admin("PUT", op, body, 422, nil); !strings.Contains(out, want) {
			t.Errorf("%s: %s", body, out)
		}
	}
	if out := h.admin("GET", "/admin/v1/services/acme/operations", "", 200, nil); !strings.Contains(out, "get-user") {
		t.Error(out)
	}
	h.admin("DELETE", op, "", 204, nil)
	h.admin("GET", op, "", 404, nil)
}

func TestRewrapMovesEveryKey(t *testing.T) {
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "loom.db")
	oldKey, newKey := "old:"+vault.GenerateKey(), "new:"+vault.GenerateKey()
	h := newHarness(t, dsn, oldKey)
	h.admin("POST", "/admin/v1/services", `{"name":"acme","base_url":"https://api.acme.test"}`, 201, nil)
	h.admin("POST", "/admin/v1/services/acme/keys", `{"label":"a","secret":"s1"}`, 201, nil)
	h.admin("POST", "/admin/v1/services/acme/keys", `{"label":"b","secret":"s2"}`, 201, nil)

	var res registry.RewrapResult
	newHarness(t, dsn, newKey+","+oldKey).admin("POST", "/admin/v1/vault/rewrap", "", 200, &res)
	if res != (registry.RewrapResult{Rewrapped: 2}) {
		t.Fatalf("rewrap = %+v", res)
	}
	h = newHarness(t, dsn, newKey) // the old KEK is gone
	keys, err := h.reg.ListKeys(t.Context(), domain.DefaultTenant, "acme")
	if err != nil {
		t.Fatal(err)
	}
	for i, k := range keys {
		if c, err := h.reg.OpenKey(k); err != nil || c.Secret.Reveal() != []string{"s1", "s2"}[i] {
			t.Fatalf("key %d: %v", i, err)
		}
	}
}

func TestMiddleware(t *testing.T) {
	h := newHarness(t, "memory", "a:"+vault.GenerateKey())
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/nope?api_key=hunter2hunter2", nil)
	r.Header.Set("X-Request-ID", "abc-123")
	w := httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	if w.Code != 404 || w.Header().Get("X-Request-ID") != "abc-123" {
		t.Errorf("got %d, request ID %q", w.Code, w.Header().Get("X-Request-ID"))
	}
	r.Header.Set("X-Request-ID", "bad id\twith junk")
	w = httptest.NewRecorder()
	h.h.ServeHTTP(w, r)
	if !strings.HasPrefix(w.Header().Get("X-Request-ID"), "req_") {
		t.Errorf("malformed request ID was kept: %q", w.Header().Get("X-Request-ID"))
	}
	if strings.Contains(h.logs.String(), "hunter2") {
		t.Error("query string was logged")
	}

	srv := &Server{Config: Config{Log: slog.New(slog.DiscardHandler)}}
	w = httptest.NewRecorder()
	srv.accessLog(srv.recover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))).
		ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	if w.Code != 500 || strings.Contains(w.Body.String(), "boom") {
		t.Errorf("panic reply = %d %s", w.Code, w.Body)
	}
}

func TestConsole(t *testing.T) {
	h := newHarness(t, "memory", "a:"+vault.GenerateKey())
	if w := h.do("", "GET", "/console/", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "app.js") {
		t.Errorf("console = %d %.80s", w.Code, w.Body)
	}
	for _, path := range []string{"/", "/console"} {
		if w := h.do("", "GET", path, ""); w.Code/100 != 3 || w.Header().Get("Location") != "/console/" {
			t.Errorf("%s = %d, location %q", path, w.Code, w.Header().Get("Location"))
		}
	}
	h.srv.Console = false
	h.h = h.srv.Handler()
	for _, path := range []string{"/", "/console/", "/console/app.js"} {
		if w := h.do("", "GET", path, ""); w.Code != 404 {
			t.Errorf("switched off, but %s = %d", path, w.Code)
		}
	}
}

// The console looks at the pools every other second. That must not bury the
// requests that matter, but a refused look does matter.
func TestPollingIsNotLogged(t *testing.T) {
	h, _ := live(t, `{}`, okUpstream)
	level := func(token, path string) string {
		h.logs.Reset()
		h.do(token, "GET", path, "")
		var line struct{ Level string }
		if err := json.Unmarshal(h.logs.Bytes(), &line); err != nil {
			t.Fatalf("%v: %s", err, h.logs)
		}
		return line.Level
	}
	for _, c := range []struct{ token, path, want string }{
		{adminToken, "/admin/v1/services/up/status", "DEBUG"},
		{"", "/admin/v1/services/up/status", "INFO"},
		{adminToken, "/admin/v1/services/up/keys", "INFO"},
		{"", "/console/app.js", "DEBUG"},
	} {
		if got := level(c.token, c.path); got != c.want {
			t.Errorf("%s with token %q logged at %s, want %s", c.path, c.token, got, c.want)
		}
	}
}

package httpapi

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/vault"
)

// live serves h over a real connection with service "up" pointing at upstream.
func live(t *testing.T, policy string, upstream http.HandlerFunc) (*harness, *httptest.Server) {
	t.Helper()
	u := httptest.NewServer(upstream)
	t.Cleanup(u.Close)
	h := newHarness(t, "memory", "a:"+vault.GenerateKey())
	h.admin("POST", "/admin/v1/services", fmt.Sprintf(`{"name":"up","base_url":%q,"policy":%s}`, u.URL+"/base", policy), 201, nil)
	for _, k := range []string{"one", "two"} {
		h.admin("POST", "/admin/v1/services/up/keys", `{"label":"`+k+`","secret":"secret-`+k+`"}`, 201, nil)
	}
	srv := httptest.NewServer(h.h)
	t.Cleanup(srv.Close)
	return h, srv
}

func send(t *testing.T, method, url, body string, header ...string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+adminToken)
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func text(t *testing.T, r *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRouteEndpoint(t *testing.T) {
	h, srv := live(t, `{}`, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/base/limited" {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	resp := send(t, "POST", srv.URL+"/v1/route", `{"service":"up","schema":{"method":"GET","path":"/x"}}`, "X-Request-ID", "corr-1",
		"traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
	var res domain.DispatchResult
	if err := json.Unmarshal([]byte(text(t, resp)), &res); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("X-Loom-Upstream-Status") != "418" || res.Status != 418 || string(res.Body) != `{"ok":true}` || res.RequestID != "corr-1" {
		t.Errorf("%d %v %+v", resp.StatusCode, resp.Header, res)
	}

	resp = send(t, "POST", srv.URL+"/v1/route", `{"service":"up","schema":{"method":"GET","path":"/limited"}}`)
	if body := text(t, resp); resp.StatusCode != 429 || resp.Header.Get("Retry-After") != "7" || !strings.Contains(body, `"attempts":[{`) {
		t.Errorf("%d, Retry-After %q: %s", resp.StatusCode, resp.Header.Get("Retry-After"), body)
	}
	for body, want := range map[string]int{
		`{"service":"nope","schema":{"method":"GET","path":"/x"}}`:        404,
		`{"service":"up","schema":{"method":"GET","path":"/../x"}}`:       422,
		`{"service":"up","schema":{"method":"GET","path":"/x"},"oops":1}`: 400,
		`{"service":"` + strings.Repeat("a", 1<<20) + `"}`:                413,
	} {
		if resp := send(t, "POST", srv.URL+"/v1/route", body); resp.StatusCode != want {
			t.Errorf("%.60s: got %d, want %d", body, resp.StatusCode, want)
		}
	}
	if w := h.do("", "POST", "/v1/route", `{}`); w.Code != 401 {
		t.Errorf("without a token: %d", w.Code)
	}
	if !strings.Contains(h.admin("GET", "/admin/v1/services/up/status", "", 200, nil), `"state":"rate_limited"`) {
		t.Error("status does not show the cooldown")
	}
	srv.Close() // waits for the access log
	if !strings.Contains(h.logs.String(), `"request_id":"corr-1"`) {
		t.Error("logs lack the request ID")
	}
}

func TestPassthroughEndpoint(t *testing.T) {
	_, srv := live(t, `{"allow_passthrough":true}`, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Request-Id", "upstream-id")
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, "%s %s auth=%s cookie=%s custom=%s conn=%s body=%s", r.Method, r.URL, r.Header.Get("Authorization"),
			r.Header.Get("Cookie"), r.Header.Get("X-Custom"), r.Header.Get("X-Hop"), b)
	})
	resp := send(t, "PUT", srv.URL+"/v1/proxy/up/a/b%20c?x=1&x=2", "payload", "Cookie", "c=1", "X-Custom", "v", "X-Hop", "secret-hop", "Connection", "X-Hop")
	got := text(t, resp)
	if want := "PUT /base/a/b%20c?x=1&x=2 auth=Bearer [REDACTED] cookie= custom=v conn= body=payload"; got != want || resp.StatusCode != 201 {
		t.Errorf("%d\n got %s\nwant %s", resp.StatusCode, got, want)
	}
	if resp.Header.Get("X-Upstream-Request-Id") != "upstream-id" || !strings.HasPrefix(resp.Header.Get("X-Request-Id"), "req_") {
		t.Errorf("headers = %v", resp.Header)
	}
	for _, path := range []string{"/a/%2e%2e/%2e%2e/admin", "/a%2f..%2fb", "/..%5cx", "/a/%252e%252e"} {
		if resp := send(t, "GET", srv.URL+"/v1/proxy/up"+path, ""); resp.StatusCode != 422 {
			t.Errorf("%s: got %d", path, resp.StatusCode)
		}
	}
}

// A stream must reach the client event by event and must outlive BodyTimeout,
// which a server-wide ReadTimeout would not allow.
func TestStreamEndpoint(t *testing.T) {
	next := make(chan struct{})
	_, srv := live(t, `{}`, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range 2 {
			_, _ = fmt.Fprintf(w, "event %d\n", i)
			w.(http.Flusher).Flush()
			<-next
		}
	})
	resp := send(t, "POST", srv.URL+"/v1/route", `{"service":"up","stream":true,"schema":{"method":"GET","path":"/x"}}`)
	br := bufio.NewReader(resp.Body)
	if line, err := br.ReadString('\n'); err != nil || line != "event 0\n" {
		t.Fatalf("%q, %v", line, err)
	}
	time.Sleep(300 * time.Millisecond) // longer than BodyTimeout
	close(next)
	if line, err := br.ReadString('\n'); err != nil || line != "event 1\n" {
		t.Fatalf("%q, %v", line, err)
	}
	if resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("X-Loom-Attempts") != "1" {
		t.Errorf("headers = %v", resp.Header)
	}
}

func TestInterruptedStreamIsNotASuccess(t *testing.T) {
	_, srv := live(t, `{}`, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "partial")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	resp := send(t, "POST", srv.URL+"/v1/route", `{"service":"up","stream":true,"schema":{"method":"GET","path":"/x"}}`)
	if b, err := io.ReadAll(resp.Body); err == nil {
		t.Errorf("read %q without an error", b)
	}
}

func TestSlowBodyIsCut(t *testing.T) {
	_, srv := live(t, `{}`, func(http.ResponseWriter, *http.Request) {})
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = fmt.Fprintf(conn, "POST /v1/route HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Length: 100\r\n\r\n{", adminToken)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.Contains(line, "400") {
		t.Errorf("%q, %v", line, err)
	}
}

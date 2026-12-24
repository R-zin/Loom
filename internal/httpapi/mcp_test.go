package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/R-zin/Loom/internal/auth"
	"github.com/R-zin/Loom/internal/vault"
)

const (
	modern = "2026-07-28"
	legacy = "2025-11-25"
)

type rpcReply struct {
	Result struct {
		Tools []struct {
			Name, Description         string
			InputSchema, OutputSchema json.RawMessage
			Annotations               map[string]bool
		}
		Content           []struct{ Type, Text, Data, MIMEType string }
		StructuredContent json.RawMessage
		IsError           bool
		Instructions      string
		TTLMs             int
		CacheScope        string
	}
	Error *struct {
		Code    int
		Message string
	}
}

// text is the content of a result that consists of a single text.
func (r rpcReply) text(t *testing.T) string {
	t.Helper()
	if r.Error != nil || len(r.Result.Content) != 1 || r.Result.Content[0].Type != "text" {
		t.Fatalf("not a text: %+v", r)
	}
	return r.Result.Content[0].Text
}

// message builds a JSON-RPC request and its headers as a client of the given
// protocol version does.
func message(version, method, params string) (body string, header []string) {
	header = []string{"Content-Type", "application/json", "Accept", "application/json, text/event-stream"}
	if version != "" {
		header = append(header, "MCP-Protocol-Version", version)
	}
	if version == modern {
		var p struct{ Name string }
		_ = json.Unmarshal([]byte(params), &p)
		header = append(header, "Mcp-Method", method)
		if p.Name != "" {
			header = append(header, "Mcp-Name", p.Name)
		}
		meta := `{"_meta":{"io.modelcontextprotocol/protocolVersion":"` + version + `","io.modelcontextprotocol/clientCapabilities":{}}`
		if params != "{}" {
			meta += ","
		}
		params = meta + params[1:]
	}
	return `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`, header
}

func (h *harness) rpc(token, path, version, method, params string, header ...string) rpcReply {
	h.t.Helper()
	body, hd := message(version, method, params)
	w := h.do(token, "POST", path, body, append(hd, header...)...)
	var out rpcReply
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		h.t.Fatalf("%s %s = %d: %s", method, path, w.Code, w.Body)
	}
	return out
}

func (h *harness) callTool(token, name, arguments string, header ...string) rpcReply {
	h.t.Helper()
	return h.rpc(token, "/mcp", modern, "tools/call", `{"name":"`+name+`","arguments":`+arguments+`}`, header...)
}

// publish registers an operation of the service "up" as a tool.
func (h *harness) publish(name, spec string) {
	h.t.Helper()
	h.admin("PUT", "/admin/v1/services/up/operations/"+name, `{"tool":{"description":"Does `+name+`."},`+spec+`}`, 200, nil)
}

func (r rpcReply) names() string {
	var out []string
	for _, tool := range r.Result.Tools {
		out = append(out, tool.Name)
	}
	return strings.Join(out, " ")
}

func TestToolList(t *testing.T) {
	h, _ := live(t, `{}`, okUpstream)
	h.publish("get-item", `"method":"GET","path":"/items/{id}","response":{"projection":{"name":"/name"}}`)
	h.publish("add", `"method":"POST","path":"/items","request":{"body":{"type":"object","required":["name"],"properties":{"name":{"type":"string"}}}}`)
	h.admin("PUT", "/admin/v1/services/up/operations/internal", `{"method":"GET","path":"/internal"}`, 200, nil)
	for _, svc := range []string{"other", "off"} {
		h.admin("POST", "/admin/v1/services", `{"name":"`+svc+`","description":"The  \n`+svc+` API.","base_url":"http://127.0.0.1:1"}`, 201, nil)
		h.admin("PUT", "/admin/v1/services/"+svc+"/operations/ping", `{"method":"GET","path":"/","tool":{"description":"Pings."}}`, 200, nil)
	}
	h.admin("PUT", "/admin/v1/services/off", `{"base_url":"http://127.0.0.1:1","status":"disabled"}`, 200, nil)

	all := h.caller(`{"name":"all","role":"client"}`).Token
	limited := h.caller(`{"name":"limited","role":"client","services":["up"]}`).Token
	var foreign auth.Issued
	h.decode(h.as(adminToken, "POST", "/admin/v1/callers", `{"name":"boss","role":"admin"}`, 201, tenantHeader, "globex"), &foreign)

	for _, tc := range []struct{ token, path, names, instructions string }{
		{all, "/mcp", "other__ping up__add up__get-item", "Tools are named service__operation. The services are:\n- other: The other API."},
		{all, "/mcp/up", "up__add up__get-item", ""},
		{all, "/mcp/other", "other__ping", "Tools are named service__operation. The services are:\n- other: The other API."},
		{limited, "/mcp", "up__add up__get-item", ""},
		{foreign.Token, "/mcp", "", ""},
	} {
		for _, version := range []string{legacy, modern} {
			if got := h.rpc(tc.token, tc.path, version, "tools/list", `{}`).names(); got != tc.names {
				t.Errorf("%s: tools = %q, want %q", tc.path, got, tc.names)
			}
		}
		hello := h.rpc(tc.token, tc.path, modern, "server/discover", `{}`).Result
		old := h.rpc(tc.token, tc.path, "", "initialize", `{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"c","version":"1"}}`).Result
		if hello.Instructions != tc.instructions || old.Instructions != tc.instructions || hello.CacheScope != "private" {
			t.Errorf("%s: %+v, %+v", tc.path, hello, old)
		}
	}

	res := h.rpc(all, "/mcp/up", modern, "tools/list", `{}`).Result
	if res.TTLMs != 60_000 || res.CacheScope != "private" {
		t.Errorf("a list that depends on the caller is cacheable as %d, %s", res.TTLMs, res.CacheScope)
	}
	add, get := res.Tools[0], res.Tools[1]
	if add.Description != "Does add." || !add.Annotations["destructiveHint"] || add.Annotations["readOnlyHint"] || add.OutputSchema != nil {
		t.Errorf("add = %+v", add)
	}
	if want := `{"additionalProperties":false,"properties":{"name":{"type":"string"}},"required":["name"],"type":"object"}`; string(add.InputSchema) != want {
		t.Errorf("input = %s", add.InputSchema)
	}
	if !get.Annotations["readOnlyHint"] || !get.Annotations["idempotentHint"] || get.Annotations["destructiveHint"] {
		t.Errorf("get-item = %+v", get)
	}
	if want := `{"additionalProperties":false,"properties":{"name":{}},"required":["name"],"type":"object"}`; string(get.OutputSchema) != want {
		t.Errorf("output = %s", get.OutputSchema)
	}
	if e := h.rpcError(all, "/mcp", "tools/list", `{"cursor":"x"}`); e != -32602 {
		t.Errorf("an unknown cursor gives %d", e)
	}
}

// However many services there are, their introduction must not fill up the
// model's context.
func TestInstructionsAreShort(t *testing.T) {
	h, _ := live(t, `{}`, okUpstream)
	for _, svc := range []string{"a", "b", "c", "d", "e"} {
		h.admin("POST", "/admin/v1/services", `{"name":"`+svc+`","description":"`+strings.Repeat("x", 1000)+`","base_url":"http://127.0.0.1:1"}`, 201, nil)
		h.admin("PUT", "/admin/v1/services/"+svc+"/operations/ping", `{"method":"GET","path":"/","tool":{"description":"Pings."}}`, 200, nil)
	}
	got := h.rpc(h.caller(`{"name":"all","role":"client"}`).Token, "/mcp", modern, "server/discover", `{}`).Result.Instructions
	if len(got) > maxInstructions+30 || !strings.HasSuffix(got, " more bytes]") {
		t.Errorf("%d bytes: %.100s", len(got), got)
	}
}

func TestClipKeepsCharactersWhole(t *testing.T) {
	for limit, want := range map[int]string{7: "aééé", 5: "aéé… [2 more bytes]", 4: "aé… [4 more bytes]", 0: "… [7 more bytes]"} {
		if got := clip("aééé", limit); got != want {
			t.Errorf("%d: %q, want %q", limit, got, want)
		}
	}
}

// rpcError returns the code of the JSON-RPC error that a request leads to.
func (h *harness) rpcError(token, path, method, params string) int {
	h.t.Helper()
	body, hd := message(modern, method, params)
	w := h.do(token, "POST", path, body, hd...)
	var out rpcReply
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Error == nil {
		h.t.Fatalf("%s %s = %d, no error: %s", method, path, w.Code, w.Body)
	}
	return out.Error.Code
}

func TestToolCall(t *testing.T) {
	big := strings.Repeat("0123456789", 6000)
	h, _ := live(t, `{"max_attempts":1}`, func(w http.ResponseWriter, r *http.Request) {
		reply := func(status int, contentType, body string) {
			w.Header().Set("Content-Type", contentType)
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}
		switch strings.TrimPrefix(r.URL.Path, "/base/") {
		case "json":
			reply(200, "application/json", "{\n  \"id\": 9007199254740993,\n  \"html\": \"<b>\"\n}")
		case "array":
			reply(200, "application/json", `[1, 2]`)
		case "string":
			reply(200, "application/json", `"a\nb"`)
		case "text":
			reply(200, "text/plain", "{\"a\": 1}\n")
		case "blank":
			reply(200, "text/plain", " \n")
		case "none":
			w.WriteHeader(204)
		case "png":
			reply(200, "image/png", "\x89PNG")
		case "zip":
			reply(200, "application/zip", "\xff\xfe\x00")
		case "missing":
			reply(404, "application/json", `{"message": "no such item"}`)
		case "failing":
			reply(503, "text/html", "<h1>"+big)
		case "big":
			reply(200, "text/plain", strings.Repeat("é", 30_000))
		case "bigpng":
			reply(200, "image/png", "\x89PNG\xff"+big)
		case "echo":
			b, _ := io.ReadAll(r.Body)
			reply(200, "text/plain", r.Method+" "+r.URL.String()+" "+r.Header.Get("Idempotency-Key")+" "+string(b))
		}
	})
	for _, name := range []string{"json", "array", "string", "text", "blank", "none", "png", "zip", "missing", "failing", "big", "bigpng"} {
		h.publish(name, `"method":"GET","path":"/`+name+`"`)
	}
	h.publish("shaped", `"method":"GET","path":"/json","response":{"projection":{"n":"/id"}}`)
	h.publish("misshaped", `"method":"GET","path":"/array","response":{"schema":{"type":"object"}}`)
	h.publish("echo", `"method":"POST","path":"/echo","request":{"query":{"properties":{"q":{"type":"string"}}},"body":{"type":"object","required":["n"],"properties":{"n":{"type":"integer"}}}}`)
	token := h.caller(`{"name":"bot","role":"client"}`).Token

	for name, want := range map[string]string{
		"json":   `{"id":9007199254740993,"html":"<b>"}`,
		"array":  `[1,2]`,
		"string": "a\nb",
		"text":   "{\"a\": 1}\n",
		"blank":  "The API answered HTTP 200 OK without content.",
		"none":   "The API answered HTTP 204 No Content without content.",
		"zip":    "The API answered HTTP 200 OK with 3 bytes of application/zip, which cannot be shown.",
		"shaped": `{"n":9007199254740993}`,
	} {
		for _, version := range []string{"", "2025-03-26", "2025-06-18", legacy, modern} {
			got := h.rpc(token, "/mcp", version, "tools/call", `{"name":"up__`+name+`","arguments":{}}`)
			if text := got.text(t); text != want || got.Result.IsError {
				t.Errorf("%s, version %q: %+v", name, version, got.Result)
			}
			if structured := string(got.Result.StructuredContent); (name == "shaped" && structured != want) || (name != "shaped" && structured != "") {
				t.Errorf("%s: structured content = %s", name, structured)
			}
		}
	}
	if c := h.callTool(token, "up__png", `{}`).Result.Content; len(c) != 1 || c[0].Type != "image" || c[0].MIMEType != "image/png" || c[0].Data != "iVBORw==" {
		t.Errorf("image = %+v", c)
	}
	for name, want := range map[string][]string{
		"missing":   {"The API answered HTTP 404 Not Found.\n{\"message\":\"no such item\"}"},
		"failing":   {"The API answered HTTP 503 Service Unavailable.\n<h1>0123456789", "… [51859 more bytes]"},
		"big":       {"The call was carried out (HTTP 200 OK), but its result has 60000 bytes", "The result begins:\nééé", "é… [57952 more bytes]"},
		"bigpng":    {"but its result has 60005 bytes", "or a smaller page."},
		"misshaped": {"response_mismatch: the upstream answered, but not in the expected shape", "\nRequest ID: req_"},
	} {
		got := h.callTool(token, "up__"+name, `{}`)
		text := got.text(t)
		for _, part := range want {
			if !strings.Contains(text, part) || !got.Result.IsError || len(text) > 9000 {
				t.Errorf("%s: %.300s…%s", name, text, text[max(0, len(text)-60):])
			}
		}
	}

	if got := h.callTool(token, "up__echo", `{"q":"a b","n":12345678901234567890}`, "Idempotency-Key", "k1").text(t); got != `POST /base/echo?q=a+b k1 {"n":12345678901234567890}` {
		t.Errorf("echo = %s", got)
	}
	if got := h.callTool(token, "up__echo", `{"n":"x"}`).text(t); got != "validation_failed: the request is invalid\n- n: got string, want integer" {
		t.Errorf("invalid argument: %s", got)
	}
	if got := h.callTool(token, "up__echo", `{"n":1,"m":1}`); !got.Result.IsError || !strings.Contains(got.text(t), "- m: is not an argument of this tool") {
		t.Errorf("unknown argument: %+v", got)
	}

	metrics := httptest.NewRecorder()
	h.srv.Metrics.Handler().ServeHTTP(metrics, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	for _, line := range []string{
		`loom_requests_total{code="200",operation="json",service="default/up"} 5`,
		`loom_requests_total{code="200",operation="missing",service="default/up"} 1`,
		`loom_requests_total{code="502",operation="misshaped",service="default/up"} 1`,
		`loom_requests_total{code="422",operation="echo",service="default/up"} 2`,
	} {
		if !strings.Contains(metrics.Body.String(), line) {
			t.Errorf("metrics lack %s", line)
		}
	}
	if logs := h.logs.String(); !strings.Contains(logs, `"msg":"tool call","service":"default/up","operation":"missing","status":200,`) || strings.Contains(logs, "12345678901234567890") {
		t.Error("the log lacks a call or contains arguments")
	}
}

// What a caller may not use must look like what does not exist.
func TestUnknownTool(t *testing.T) {
	h, _ := live(t, `{}`, okUpstream)
	h.publish("op", `"method":"GET","path":"/x"`)
	h.admin("PUT", "/admin/v1/services/up/operations/internal", `{"method":"GET","path":"/x"}`, 200, nil)
	h.admin("POST", "/admin/v1/services", `{"name":"other","base_url":"http://127.0.0.1:1"}`, 201, nil)
	h.admin("PUT", "/admin/v1/services/other/operations/op", `{"method":"GET","path":"/x","tool":{"description":"d"}}`, 200, nil)
	limited := h.caller(`{"name":"limited","role":"client","services":["up"]}`).Token
	var foreign auth.Issued
	h.decode(h.as(adminToken, "POST", "/admin/v1/callers", `{"name":"boss","role":"admin"}`, 201, tenantHeader, "globex"), &foreign)

	if got := h.callTool(limited, "up__op", `{}`).text(t); got != "{}" {
		t.Fatalf("got %s", got)
	}
	for _, tc := range []struct{ token, path, name string }{
		{limited, "/mcp", "other__op"},       // not allowed to use the service
		{limited, "/mcp", "nope__op"},        // no such service
		{limited, "/mcp", "up__nope"},        // no such operation
		{limited, "/mcp", "up__internal"},    // not published
		{limited, "/mcp", "op"},              // not a tool name at all
		{limited, "/mcp", ""},                //
		{adminToken, "/mcp/up", "other__op"}, // not on this endpoint
		{foreign.Token, "/mcp", "up__op"},    // another tenant's
	} {
		body, hd := message(legacy, "tools/call", `{"name":"`+tc.name+`","arguments":{}}`)
		w := h.do(tc.token, "POST", tc.path, body, hd...)
		if want := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"unknown tool \"%s\""}}`, tc.name); w.Body.String() != want {
			t.Errorf("%s: got %d %s", tc.name, w.Code, w.Body)
		}
	}
	h.admin("PUT", "/admin/v1/services/up", `{"base_url":"http://127.0.0.1:1","status":"disabled"}`, 200, nil)
	if got := h.callTool(limited, "up__op", `{}`); !got.Result.IsError || !strings.HasPrefix(got.text(t), "service_disabled: ") {
		t.Errorf("disabled service: %+v", got)
	}
}

func TestToolErrorsSayWhenToRetry(t *testing.T) {
	h, _ := live(t, `{}`, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	h.publish("op", `"method":"GET","path":"/x"`)
	want := "rate_limited: all keys are at their limit or cooling down\nTry again in 7 seconds."
	if got := h.callTool(adminToken, "up__op", `{}`); !got.Result.IsError || got.text(t) != want {
		t.Errorf("got %+v", got)
	}
}

func TestMCPDoor(t *testing.T) {
	h, srv := live(t, `{}`, okUpstream)
	h.publish("op", `"method":"GET","path":"/x"`)
	call, hd := message(legacy, "tools/call", `{"name":"up__op","arguments":{}}`)
	limited := h.caller(`{"name":"limited","role":"client","services":["up"]}`).Token
	post := func(token, path, body string, status int, code string, extra ...string) {
		t.Helper()
		w := h.do(token, "POST", path, body, append(slices.Clone(hd), extra...)...)
		if w.Code != status || !strings.Contains(w.Body.String(), code) {
			t.Errorf("%s %v = %d %s, want %d %s", path, extra, w.Code, w.Body, status, code)
		}
	}
	post(adminToken, "/mcp", call, 200, `"text":"{}"`)
	post(adminToken, "/mcp/up", call, 200, `"text":"{}"`)
	post("", "/mcp", call, 401, "unauthorized")
	post(limited, "/mcp/other", call, 403, "forbidden")
	post(adminToken, "/mcp/other", call, 404, "not_found")
	post(adminToken, "/mcp/up/x", call, 404, "not_found")
	post(adminToken, "/mcp", call, 403, "cross_origin", "Origin", "https://evil.test")
	post(adminToken, "/mcp", call, 200, `"text":"{}"`, "Origin", "https://example.com") // as is the Host
	post(adminToken, "/mcp", " \n["+call+"]", 400, "batch_unsupported")
	post(adminToken, "/mcp", call+strings.Repeat(" ", 1<<20), 413, "body_too_large")
	post(adminToken, "/mcp", "{", 400, "")
	post(adminToken, "/mcp", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202, "")
	post(adminToken, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, 400, "")
	for version, status := range map[string]int{legacy: 200, modern: 404} {
		body, hd := message(version, "prompts/list", `{}`)
		if w := h.do(adminToken, "POST", "/mcp", body, hd...); w.Code != status || !strings.Contains(w.Body.String(), `"code":-32601`) {
			t.Errorf("a feature that is not offered, %s: %d %s", version, w.Code, w.Body)
		}
	}
	for _, method := range []string{"GET", "DELETE", "PUT"} {
		if w := h.do(adminToken, method, "/mcp", "", hd...); w.Code != 405 || w.Header().Get("Allow") != "POST" {
			t.Errorf("%s = %d %v", method, w.Code, w.Header())
		}
	}
	// Behind a reverse proxy on the same machine the Host is a public name.
	req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/mcp", strings.NewReader(call))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "loom.example.com"
	req.Header.Set("Authorization", "Bearer "+adminToken)
	for i := 0; i < len(hd); i += 2 {
		req.Header.Set(hd[i], hd[i+1])
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got := text(t, resp); resp.StatusCode != 200 || !strings.Contains(got, `"text":"{}"`) {
		t.Errorf("behind a proxy: %d %s", resp.StatusCode, got)
	}
}

func TestToolNamesFitModelAPIs(t *testing.T) {
	h := newHarness(t, "memory", "a:"+vault.GenerateKey())
	long := strings.Repeat("s", 40)
	for _, service := range []string{"up", "v1.api", "3scale", "a__b", long} {
		h.admin("POST", "/admin/v1/services", `{"name":"`+service+`","base_url":"https://api.acme.test"}`, 201, nil)
	}
	for _, tc := range []struct {
		service, operation string
		ok                 bool
	}{
		{"up", "get-item", true},
		{"up", "3d_model", true},
		{"a__b", "c", true},
		{long, strings.Repeat("o", 22), true},
		{long, strings.Repeat("o", 23), false},
		{"up", "get.item", false},
		{"up", "a__b", false},
		{"v1.api", "get", false},
		{"3scale", "get", false},
	} {
		path := "/admin/v1/services/" + tc.service + "/operations/" + tc.operation
		if w := h.do(adminToken, "PUT", path, `{"method":"GET","path":"/x"}`); w.Code != 200 {
			t.Errorf("%s, not published: %d %s", path, w.Code, w.Body)
		}
		w := h.do(adminToken, "PUT", path, `{"method":"GET","path":"/x","tool":{"description":"d"}}`)
		if refused := w.Code == 422 && strings.Contains(w.Body.String(), `"field":"tool"`); refused == tc.ok || (tc.ok && w.Code != 200) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

// The SDK runs handlers on goroutines of its own, where an unrecovered panic
// would end the process.
func TestMCPPanicIsContained(t *testing.T) {
	h := newHarness(t, "memory", "a:"+vault.GenerateKey())
	h.srv.Engine = nil
	if code := h.rpcError(adminToken, "/mcp", "tools/list", `{}`); code != -32603 {
		t.Errorf("code = %d", code)
	}
	if !strings.Contains(h.logs.String(), `"msg":"panic"`) {
		t.Error("the panic was not logged")
	}
}

func TestMCPCountsAgainstTheCallersLimit(t *testing.T) {
	h, _ := live(t, `{}`, okUpstream)
	h.publish("op", `"method":"GET","path":"/x"`)
	token := h.caller(`{"name":"bot","role":"client","rate_limit":{"requests":2,"per":"1h","burst":2}}`).Token
	h.rpc(token, "/mcp", modern, "tools/list", `{}`)
	h.callTool(token, "up__op", `{}`)
	body, hd := message(modern, "tools/call", `{"name":"up__op","arguments":{}}`)
	if w := h.do(token, "POST", "/mcp", body, hd...); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Errorf("third request: %d %s", w.Code, w.Body)
	}
}

// No message may bring the process down, whichever goroutine parses it.
func FuzzMCP(f *testing.F) {
	for _, version := range []string{"", legacy, modern} {
		for method, params := range map[string]string{
			"initialize":                `{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"c","version":"1"}}`,
			"server/discover":           `{}`,
			"tools/list":                `{"cursor":""}`,
			"tools/call":                `{"name":"up__op","arguments":{"id":"1"},"inputResponses":{"a":{"action":"accept"}},"requestState":"x"}`,
			"subscriptions/listen":      `{"notifications":{"toolsListChanged":true,"resourceSubscriptions":["a:b"]}}`,
			"resources/subscribe":       `{"uri":"a:b"}`,
			"notifications/progress":    `{"progressToken":1,"progress":0.5}`,
			"notifications/cancelled":   `{"requestId":1}`,
			"notifications/initialized": `{}`,
		} {
			body, _ := message(version, method, params)
			f.Add(version, method, "up__op", body)
		}
	}
	f.Add(modern, "tools/list", "", `{"jsonrpc":"2.0","id":null,"method":"tools/list","params":null}`)
	f.Add(legacy, "", "", `{"jsonrpc":"2.0","id":{},"result":[]}`)

	upstream := httptest.NewServer(http.HandlerFunc(okUpstream))
	f.Cleanup(upstream.Close)
	h := newHarness(f, "memory", "a:"+vault.GenerateKey())
	h.admin("POST", "/admin/v1/services", `{"name":"up","base_url":"`+upstream.URL+`"}`, 201, nil)
	h.admin("POST", "/admin/v1/services/up/keys", `{"label":"k","secret":"s"}`, 201, nil)
	h.publish("op", `"method":"GET","path":"/{id}"`)
	f.Fuzz(func(t *testing.T, version, method, name, body string) {
		h.t = t
		h.logs.Reset()
		w := h.do(adminToken, "POST", "/mcp", body, "Content-Type", "application/json", "Accept", "application/json, text/event-stream",
			"MCP-Protocol-Version", version, "Mcp-Method", method, "Mcp-Name", name)
		if w.Code >= 500 || strings.Contains(h.logs.String(), `"msg":"panic"`) {
			t.Errorf("%d %s\n%s", w.Code, w.Body, h.logs)
		}
	})
}

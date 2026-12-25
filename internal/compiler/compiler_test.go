package compiler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/secret"
)

const anything = `{}`

func raw(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	return json.RawMessage(s)
}

func op(t *testing.T, spec domain.SchemaSpec) *Operation {
	t.Helper()
	o, err := New(1 << 20).Compile(spec)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func build(t *testing.T, o *Operation, p Params, target Target) *http.Request {
	t.Helper()
	call, err := o.Prepare(p)
	if err != nil {
		t.Fatal(err)
	}
	req, err := call.Build(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func bearerTarget(base string) Target {
	return Target{BaseURL: base, Auth: domain.AuthSpec{Type: domain.AuthBearer}, Secret: secret.New("real-secret")}
}

func TestBuild(t *testing.T) {
	o := op(t, domain.SchemaSpec{
		Method: "POST", Path: "/users/{id}/files/{file...}",
		Request: domain.RequestSchema{
			Path:    raw(`{"properties":{"id":{"type":"integer"}}}`),
			Query:   raw(`{"properties":{"tag":{"type":"array"}}}`),
			Headers: raw(anything),
			Body:    raw(`{"type":"object","required":["n"]}`),
		},
	})
	req := build(t, o, Params{
		Path:    raw(`{"id":42,"file":"docs/a b?#.txt"}`),
		Query:   raw(`{"tag":["x","y&z"],"page":2}`),
		Headers: raw(`{"X-Trace":"t1"}`),
		Body:    raw(`{"n":1.10,"html":"<b>"}`),
	}, bearerTarget("https://api.test/v1"))

	if got, want := req.URL.String(), "https://api.test/v1/users/42/files/docs/a%20b%3F%23.txt?page=2&tag=x&tag=y%26z"; got != want {
		t.Errorf("URL\n got %s\nwant %s", got, want)
	}
	body, _ := io.ReadAll(req.Body)
	if string(body) != `{"html":"<b>","n":1.10}` { // number spelling and HTML survive
		t.Errorf("body = %s", body)
	}
	for h, want := range map[string]string{"Authorization": "Bearer real-secret", "X-Trace": "t1", "Content-Type": "application/json"} {
		if got := req.Header.Get(h); got != want {
			t.Errorf("%s = %q, want %q", h, got, want)
		}
	}
}

func TestAuthPlacement(t *testing.T) {
	o := op(t, domain.SchemaSpec{Method: "GET", Path: "/x", Request: domain.RequestSchema{Query: raw(anything), Headers: raw(anything)}})
	params := Params{Query: raw(`{"api_key":"spoofed","API_KEY":"spoofed","q":"1"}`), Headers: raw(`{"X-Api-Key":"spoofed","X-Org":"spoofed"}`)}
	for name, tc := range map[string]struct {
		auth        domain.AuthSpec
		secret      string
		query       string
		header, val string
	}{
		"basic":  {domain.AuthSpec{Type: domain.AuthBasic}, "u:p", "API_KEY=spoofed&api_key=spoofed&q=1", "Authorization", "Basic dTpw"},
		"header": {domain.AuthSpec{Type: domain.AuthHeader, Name: "x-api-key", Prefix: "v1 "}, "s", "API_KEY=spoofed&api_key=spoofed&q=1", "X-Api-Key", "v1 s"},
		"query":  {domain.AuthSpec{Type: domain.AuthQuery, Name: "api_key"}, "s", "api_key=s&q=1", "Authorization", ""},
		"none":   {domain.AuthSpec{Type: domain.AuthNone}, "", "API_KEY=spoofed&api_key=spoofed&q=1", "Authorization", ""},
	} {
		req := build(t, o, params, Target{
			BaseURL: "https://api.test", Auth: tc.auth, Secret: secret.New(tc.secret),
			Headers: map[string]secret.String{"X-Org": secret.New("real-org")},
		})
		if req.URL.RawQuery != tc.query {
			t.Errorf("%s: query = %s", name, req.URL.RawQuery)
		}
		if got := req.Header.Get(tc.header); got != tc.val {
			t.Errorf("%s: %s = %q", name, tc.header, got)
		}
		if got := req.Header.Values("X-Org"); len(got) != 1 || got[0] != "real-org" {
			t.Errorf("%s: a client overrode a key header: %q", name, got)
		}
	}
	call, err := o.Prepare(Params{})
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []Target{
		{BaseURL: "https://api.test", Auth: domain.AuthSpec{Type: domain.AuthBearer}},
		{BaseURL: "https://api.test", Auth: domain.AuthSpec{Type: domain.AuthBearer}, Secret: secret.New("a\r\nb")},
		{BaseURL: "https://api.test", Auth: domain.AuthSpec{Type: domain.AuthBasic}, Secret: secret.New("nocolon")},
		{BaseURL: "file:///etc/passwd", Auth: domain.AuthSpec{Type: domain.AuthNone}},
	} {
		if _, err := call.Build(t.Context(), target); err == nil {
			t.Errorf("built a request for %+v", target)
		}
	}
}

func TestInvalidSpecs(t *testing.T) {
	for name, tc := range map[string]struct {
		spec  domain.SchemaSpec
		field string
	}{
		"method":            {domain.SchemaSpec{Method: "CONNECT", Path: "/x"}, "method"},
		"lowercase method":  {domain.SchemaSpec{Method: "get", Path: "/x"}, "method"},
		"no path":           {domain.SchemaSpec{Method: "GET"}, "path"},
		"absolute URL":      {domain.SchemaSpec{Method: "GET", Path: "https://evil.test/x"}, "path"},
		"other host":        {domain.SchemaSpec{Method: "GET", Path: "//evil.test/x"}, "path"},
		"backslash host":    {domain.SchemaSpec{Method: "GET", Path: `/\evil.test/x`}, "path"},
		"traversal":         {domain.SchemaSpec{Method: "GET", Path: "/a/../../b"}, "path"},
		"encoded traversal": {domain.SchemaSpec{Method: "GET", Path: "/a/%2e%2e/b"}, "path"},
		"matrix traversal":  {domain.SchemaSpec{Method: "GET", Path: "/a/..;/b"}, "path"},
		"query in path":     {domain.SchemaSpec{Method: "GET", Path: "/a?admin=1"}, "path"},
		"fragment in path":  {domain.SchemaSpec{Method: "GET", Path: "/a#b"}, "path"},
		"CRLF in path":      {domain.SchemaSpec{Method: "GET", Path: "/a\r\nHost: evil"}, "path"},
		"unclosed param":    {domain.SchemaSpec{Method: "GET", Path: "/{a"}, "path"},
		"stray brace":       {domain.SchemaSpec{Method: "GET", Path: "/a}"}, "path"},
		"repeated param":    {domain.SchemaSpec{Method: "GET", Path: "/{a}/{a}"}, "path"},
		"early wildcard":    {domain.SchemaSpec{Method: "GET", Path: "/{a...}/b"}, "path"},
		"bad schema":        {domain.SchemaSpec{Method: "POST", Path: "/x", Request: domain.RequestSchema{Body: raw(`{"type":7}`)}}, "request.body"},
		"body on GET":       {domain.SchemaSpec{Method: "GET", Path: "/x", Request: domain.RequestSchema{Body: raw(anything)}}, "request.body"},
		"content type":      {domain.SchemaSpec{Method: "POST", Path: "/x", Request: domain.RequestSchema{ContentType: "text/xml"}}, "request.content_type"},
		"projection":        {domain.SchemaSpec{Method: "GET", Path: "/x", Response: domain.ResponseSpec{Projection: map[string]string{"a": "b"}}}, "response.projection.a"},
	} {
		_, err := New(1 << 20).Compile(tc.spec)
		ve, ok := errors.AsType[*domain.ValidationError](err)
		if !ok || ve.Fields[0].Field != tc.field {
			t.Errorf("%s: got %v, want a problem with %s", name, err, tc.field)
		}
	}
}

func TestInvalidParams(t *testing.T) {
	full := domain.SchemaSpec{
		Method: "POST", Path: "/users/{id}",
		Request: domain.RequestSchema{
			Query: raw(`{"required":["q"],"additionalProperties":false,"properties":{"q":{"type":"string"},"o":{}}}`), Headers: raw(anything),
			Body: raw(`{"type":"object","required":["name"],"properties":{"role":{"const":"user"}}}`),
		},
	}
	bare := domain.SchemaSpec{Method: "POST", Path: "/x"}
	ok := Params{Path: raw(`{"id":"1"}`), Query: raw(`{"q":"a"}`), Body: raw(`{"name":"n"}`)}
	with := func(mutate func(*Params)) Params { p := ok; mutate(&p); return p }
	header := func(h string) Params { return with(func(p *Params) { p.Headers = raw(h) }) }

	if _, err := op(t, full).Prepare(ok); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		spec   domain.SchemaSpec
		params Params
		field  string
	}{
		"missing path param":    {full, with(func(p *Params) { p.Path = nil }), "path/id"},
		"extra path param":      {full, with(func(p *Params) { p.Path = raw(`{"id":"1","z":1}`) }), "path/z"},
		"null path param":       {full, with(func(p *Params) { p.Path = raw(`{"id":null}`) }), "path/id"},
		"object path param":     {full, with(func(p *Params) { p.Path = raw(`{"id":{"a":1}}`) }), "path/id"},
		"path not an object":    {full, with(func(p *Params) { p.Path = raw(`[]`) }), "path"},
		"missing query field":   {full, with(func(p *Params) { p.Query = nil }), "query"},
		"unknown query field":   {full, with(func(p *Params) { p.Query = raw(`{"q":"a","x":1}`) }), "query"},
		"nested query":          {full, with(func(p *Params) { p.Query = raw(`{"q":"a","o":{"a":1}}`) }), "query/o"},
		"missing body":          {full, with(func(p *Params) { p.Body = nil }), "body"},
		"missing body field":    {full, with(func(p *Params) { p.Body = raw(`{}`) }), "body"},
		"broken body":           {full, with(func(p *Params) { p.Body = raw(`{"name":`) }), "body"},
		"two bodies":            {full, with(func(p *Params) { p.Body = raw(`{"name":"n"}{"name":"m"}`) }), "body"},
		"undeclared query":      {bare, Params{Query: raw(`{"admin":1}`)}, "query"},
		"undeclared headers":    {bare, Params{Headers: raw(`{"X-A":"1"}`)}, "headers"},
		"undeclared body":       {bare, Params{Body: raw(`{}`)}, "body"},
		"header value CRLF":     {full, header(`{"X-A":"1\r\nX-Admin: 1"}`), "headers/X-A"},
		"header name CRLF":      {full, header(`{"X-A: 1\r\nX-B":"1"}`), "headers"},
		"authorization":         {full, header(`{"authorization":"Bearer mine"}`), "headers/authorization"},
		"host":                  {full, header(`{"Host":"evil.test"}`), "headers/Host"},
		"transfer encoding":     {full, header(`{"Transfer-Encoding":"chunked"}`), "headers/Transfer-Encoding"},
		"method override":       {full, header(`{"X-HTTP-Method-Override":"DELETE"}`), "headers/X-HTTP-Method-Override"},
		"forwarded for":         {full, header(`{"X-Forwarded-Host":"evil.test"}`), "headers/X-Forwarded-Host"},
		"same header two cases": {full, header(`{"X-A":"1","x-a":"2"}`), "headers/x-a"},
	} {
		_, err := op(t, tc.spec).Prepare(tc.params)
		ve, ok := errors.AsType[*domain.ValidationError](err)
		if !ok || ve.Fields[0].Field != tc.field {
			t.Errorf("%s: got %v, want a problem with %s", name, err, tc.field)
		}
	}
}

func TestPathInjection(t *testing.T) {
	for _, tmpl := range []string{"/files/{p}/meta", "/files/{p...}", "/files/x{p}"} {
		o := op(t, domain.SchemaSpec{Method: "GET", Path: tmpl})
		for _, v := range []string{
			"..", ".", "../secret", "a/../../b", "%2e%2e", "%2E%2e%2Fsecret", "%252e%252e%252fsecret", "%25252e%25252e",
			"..%2f", `..\secret`, "%5c..", "..;/x", "..;x=1", "\x00", "a\r\nHost: evil", "%0d%0a", "%00", "", "a//b", "\u0085",
		} {
			val, err := json.Marshal(map[string]string{"p": v})
			if err != nil {
				t.Fatal(err)
			}
			call, err := o.Prepare(Params{Path: val})
			if err != nil {
				continue
			}
			// A prefix makes some values harmless; nothing may still climb or split.
			if tmpl != "/files/x{p}" || strings.ContainsAny(v, "/\\\r\n\x00") || strings.Contains(call.path[1:], "/../") {
				t.Errorf("%s accepted %q as %s", tmpl, v, call.path)
			}
		}
		// Hostile but harmless: it stays inside one escaped segment.
		for _, v := range []string{"@evil.test", "?admin=1", "#frag", "evil.test:80", "100%", "ünï"} {
			val, _ := json.Marshal(map[string]string{"p": v})
			req := build(t, o, Params{Path: val}, bearerTarget("https://api.test/v1"))
			if req.URL.Host != "api.test" || req.URL.RawQuery != "" || req.URL.Fragment != "" || !strings.HasPrefix(req.URL.Path, "/v1/files/") {
				t.Errorf("%q escaped into %s", v, req.URL)
			}
		}
	}
	// Two innocent parameters must not form a dot segment together.
	o := op(t, domain.SchemaSpec{Method: "GET", Path: "/a/.{x}/b"})
	if _, err := o.Prepare(Params{Path: raw(`{"x":"."}`)}); err == nil {
		t.Error("composed dot segment was accepted")
	}
}

// A decoder that keeps the last duplicate must not disagree with the upstream.
func TestDuplicateKeysCannotBypassSchema(t *testing.T) {
	o := op(t, domain.SchemaSpec{Method: "POST", Path: "/x", Request: domain.RequestSchema{Body: raw(`{"properties":{"role":{"const":"user"}}}`)}})
	req := build(t, o, Params{Body: raw(`{"role":"admin","role":"user"}`)}, bearerTarget("https://api.test"))
	if b, _ := io.ReadAll(req.Body); string(b) != `{"role":"user"}` {
		t.Errorf("forwarded %s", b)
	}
}

func TestFormBody(t *testing.T) {
	o := op(t, domain.SchemaSpec{Method: "POST", Path: "/x", Request: domain.RequestSchema{Body: raw(anything), ContentType: formType}})
	req := build(t, o, Params{Body: raw(`{"amount":100,"tag":["a","b c"]}`)}, bearerTarget("https://api.test"))
	if b, _ := io.ReadAll(req.Body); string(b) != "amount=100&tag=a&tag=b+c" || req.Header.Get("Content-Type") != formType {
		t.Errorf("form = %s (%s)", b, req.Header.Get("Content-Type"))
	}
	if _, err := o.Prepare(Params{Body: raw(`{"a":{"b":1}}`)}); err == nil {
		t.Error("nested form value was accepted")
	}
}

func TestResponse(t *testing.T) {
	o := op(t, domain.SchemaSpec{Method: "GET", Path: "/x", Response: domain.ResponseSpec{
		Schema:     raw(`{"required":["data"]}`),
		Projection: map[string]string{"ids": "/data/*/id", "next": "/meta/next"},
	}})
	got, err := o.Response([]byte(`{"data":[{"id":1,"x":0},{"id":2}]}`))
	if err != nil || string(got) != `{"ids":[1,2],"next":null}` {
		t.Errorf("projected %s, %v", got, err)
	}
	for _, bad := range []string{`{}`, `<html>`} {
		if _, err := o.Response([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestCompileCache(t *testing.T) {
	c := New(1 << 20)
	spec := domain.SchemaSpec{Method: "GET", Path: "/x"}
	a, err := c.Compile(spec)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := c.Compile(spec); a != b {
		t.Error("identical descriptors should share one compiled operation")
	}
	spec.Path = "/y"
	if b, _ := c.Compile(spec); a == b {
		t.Error("different descriptors must not share a compiled operation")
	}

	// What counts is the memory they take up, not the size of their source.
	for i := range 50 {
		spec.Path = fmt.Sprintf("/%d", i)
		spec.Request.Query = raw(`{"properties":{"q":{"pattern":"^.{1,1000}$"}}}`)
		if _, err := c.Compile(spec); err != nil {
			t.Fatal(err)
		}
	}
	if n := c.cache.Len(); n > 5 {
		t.Errorf("%d large operations in a cache of 1 MiB", n)
	}
}

func TestBurstCompilesOnce(t *testing.T) {
	c, spec := New(100<<20), domain.SchemaSpec{Method: "GET", Path: "/x"}
	spec.Request.Query = raw(`{"properties":{` + strings.Repeat(`"q":{"type":"string"},`, 500) + `"q":{}}}`)
	got := make([]*Operation, 50)
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() { got[i], _ = c.Compile(spec) })
	}
	wg.Wait()
	for _, op := range got {
		if op == nil || op != got[0] {
			t.Fatal("not one and the same operation for all")
		}
	}
}

func TestTimeoutAndRepeatable(t *testing.T) {
	if got := EffectiveTimeout(0, 5*time.Second, 0, 2*time.Second); got != 2*time.Second {
		t.Errorf("got %s", got)
	}
	if EffectiveTimeout(0, -1) != 0 {
		t.Error("no positive limit means none")
	}
	yes := true
	for _, tc := range []struct {
		spec domain.SchemaSpec
		want bool
	}{
		{domain.SchemaSpec{Method: "GET", Path: "/"}, true},
		{domain.SchemaSpec{Method: "POST", Path: "/"}, false},
		{domain.SchemaSpec{Method: "POST", Path: "/", Idempotent: &yes}, true},
	} {
		if op(t, tc.spec).Repeatable() != tc.want {
			t.Errorf("%s: repeatable should be %v", tc.spec.Method, tc.want)
		}
	}
}

// FuzzPathParam checks the core SSRF property on arbitrary input: whatever is
// accepted stays on the host, below the base path, in the expected segment.
func FuzzPathParam(f *testing.F) {
	for _, s := range []string{"a", "..", "%2e%2e/", "a/b", "//evil", "\\", "%25", "é"} {
		f.Add(s)
	}
	o, err := New(1 << 20).Compile(domain.SchemaSpec{Method: "GET", Path: "/items/{p}/tail"})
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, v string) {
		val, err := json.Marshal(map[string]string{"p": v})
		if err != nil {
			t.Skip()
		}
		call, err := o.Prepare(Params{Path: val})
		if err != nil {
			return
		}
		req, err := call.Build(t.Context(), bearerTarget("https://api.test/v1"))
		if err != nil {
			t.Fatalf("%q was accepted but cannot be built: %v", v, err)
		}
		esc := req.URL.EscapedPath()
		if req.URL.Host != "api.test" || req.URL.RawQuery != "" || strings.Count(esc, "/") != 4 ||
			!strings.HasPrefix(esc, "/v1/items/") || !strings.HasSuffix(esc, "/tail") {
			t.Fatalf("%q produced %s", v, req.URL)
		}
	})
}

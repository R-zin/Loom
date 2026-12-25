package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/auth"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/vault"
)

func (h *harness) as(token, method, path, body string, status int, header ...string) string {
	h.t.Helper()
	w := h.do(token, method, path, body, header...)
	if w.Code != status {
		h.t.Fatalf("%s %s %s = %d, want %d: %s", method, path, body, w.Code, status, w.Body)
	}
	return w.Body.String()
}

func (h *harness) caller(body string) auth.Issued {
	h.t.Helper()
	var out auth.Issued
	h.admin("POST", "/admin/v1/callers", body, 201, &out)
	if !strings.HasPrefix(out.Token, "loom_") {
		h.t.Fatalf("token = %q", out.Token)
	}
	return out
}

// Every caller can ask what it may do, and only platform administrators can ask
// on behalf of another tenant.
func TestMe(t *testing.T) {
	h := newHarness(t, "memory", "a:"+vault.GenerateKey())
	issued := h.caller(`{"name":"on-call","role":"viewer","scopes":["route:operation"],"services":["up"]}`)
	var me struct {
		ID, Name, Role, Tenant string
		Scopes, Services       []string
	}
	if err := json.Unmarshal([]byte(h.as(issued.Token, "GET", "/admin/v1/me", "", 200)), &me); err != nil {
		t.Fatal(err)
	}
	if me.ID != issued.ID || me.Name != "on-call" || me.Role != "viewer" || me.Tenant != "default" ||
		!slices.Equal(me.Scopes, []string{"vault:read", "route:operation"}) || !slices.Equal(me.Services, []string{"up"}) {
		t.Errorf("me = %+v", me)
	}
	h.as(issued.Token, "GET", "/admin/v1/me", "", 403, "X-Loom-Tenant", "globex")
	h.as("", "GET", "/admin/v1/me", "", 401)
	if err := json.Unmarshal([]byte(h.as(adminToken, "GET", "/admin/v1/me", "", 200, "X-Loom-Tenant", "globex")), &me); err != nil {
		t.Fatal(err)
	}
	if me.Tenant != "globex" || len(me.Scopes) != 7 {
		t.Errorf("platform administrator = %+v", me)
	}
}

const inlineCall = `{"service":"up","schema":{"method":"GET","path":"/x"}}`

func okUpstream(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) }

// Every route, tried with every role, so that a route without a check shows up.
func TestScopeMatrix(t *testing.T) {
	h, _ := live(t, `{"allow_passthrough":true}`, okUpstream)
	h.admin("PUT", "/admin/v1/services/up/operations/op", `{"method":"GET","path":"/x"}`, 200, nil)
	routes := []struct {
		scope              domain.Scope
		method, path, body string
	}{
		{domain.ScopeVaultRead, "GET", "/admin/v1/services", ""},
		{domain.ScopeVaultRead, "GET", "/admin/v1/services/up", ""},
		{domain.ScopeVaultRead, "GET", "/admin/v1/services/up/status", ""},
		{domain.ScopeVaultRead, "GET", "/admin/v1/services/up/keys", ""},
		{domain.ScopeVaultRead, "GET", "/admin/v1/services/up/keys/none", ""},
		{domain.ScopeVaultRead, "GET", "/admin/v1/services/up/operations", ""},
		{domain.ScopeVaultRead, "GET", "/admin/v1/services/up/operations/op", ""},
		{domain.ScopeVaultWrite, "POST", "/admin/v1/services", "{}"},
		{domain.ScopeVaultWrite, "PUT", "/admin/v1/services/up", "{}"},
		{domain.ScopeVaultWrite, "DELETE", "/admin/v1/services/none", ""},
		{domain.ScopeVaultWrite, "POST", "/admin/v1/services/up/keys", "{}"},
		{domain.ScopeVaultWrite, "PATCH", "/admin/v1/services/up/keys/none", "{}"},
		{domain.ScopeVaultWrite, "DELETE", "/admin/v1/services/up/keys/none", ""},
		{domain.ScopeVaultWrite, "POST", "/admin/v1/services/up/keys/none/rotate", "{}"},
		{domain.ScopeVaultWrite, "POST", "/admin/v1/services/up/keys/none/enable", ""},
		{domain.ScopeVaultWrite, "POST", "/admin/v1/services/up/keys/none/disable", ""},
		{domain.ScopeVaultWrite, "PUT", "/admin/v1/services/up/operations/new", "{}"},
		{domain.ScopeVaultWrite, "DELETE", "/admin/v1/services/up/operations/none", ""},
		{domain.ScopePlatform, "POST", "/admin/v1/vault/rewrap", ""},
		{domain.ScopeCallers, "GET", "/admin/v1/callers", ""},
		{domain.ScopeCallers, "POST", "/admin/v1/callers", "{}"},
		{domain.ScopeCallers, "GET", "/admin/v1/callers/none", ""},
		{domain.ScopeCallers, "PUT", "/admin/v1/callers/none", "{}"},
		{domain.ScopeCallers, "POST", "/admin/v1/callers/none/rotate", ""},
		{domain.ScopeCallers, "DELETE", "/admin/v1/callers/none", ""},
		{domain.ScopeOperation, "POST", "/v1/route", `{"service":"up","operation":"op"}`},
		{domain.ScopeInline, "POST", "/v1/route", inlineCall},
		{domain.ScopePassthrough, "GET", "/v1/proxy/up/x", ""},
		{domain.ScopeOperation, "POST", "/mcp", ""},
		{domain.ScopeOperation, "POST", "/mcp/up", ""},
	}
	for _, role := range []string{"platform_admin", "admin", "operator", "viewer", "client", "agent"} {
		c := h.caller(`{"name":"` + strings.ReplaceAll(role, "_", "-") + `","role":"` + role + `"}`)
		for _, rt := range routes {
			w := h.do(c.Token, rt.method, rt.path, rt.body)
			if denied := w.Code == http.StatusForbidden; denied == c.Has(rt.scope) {
				t.Errorf("%s: %s %s = %d", role, rt.method, rt.path, w.Code)
			}
			if w := h.do("", rt.method, rt.path, rt.body); w.Code != http.StatusUnauthorized {
				t.Errorf("anonymous %s %s = %d", rt.method, rt.path, w.Code)
			}
		}
	}
	if !strings.Contains(h.logs.String(), `"caller_id":"clr_`) {
		t.Error("logs do not name the caller")
	}
}

func TestServiceAllowlist(t *testing.T) {
	h, _ := live(t, `{"allow_passthrough":true}`, okUpstream)
	h.admin("POST", "/admin/v1/services", `{"name":"other","base_url":"http://127.0.0.1:1"}`, 201, nil)
	tok := h.caller(`{"name":"c","role":"admin","services":["up"]}`).Token
	h.as(tok, "POST", "/v1/route", inlineCall, 200)
	h.as(tok, "POST", "/v1/route", strings.Replace(inlineCall, "up", "other", 1), 403)
	h.as(tok, "GET", "/v1/proxy/other/x", "", 403)
	h.as(tok, "GET", "/admin/v1/services/other/keys", "", 403)
	h.as(tok, "POST", "/admin/v1/services", `{"name":"third","base_url":"https://api.acme.test"}`, 403)
	if out := h.as(tok, "GET", "/admin/v1/services", "", 200); strings.Contains(out, "other") || !strings.Contains(out, `"up"`) {
		t.Errorf("list = %s", out)
	}
	// Neither may such a caller create one with a wider reach.
	h.as(tok, "POST", "/admin/v1/callers", `{"name":"x","role":"client"}`, 403)
	h.as(tok, "POST", "/admin/v1/callers", `{"name":"x","role":"client","services":["up","other"]}`, 403)
	h.as(tok, "POST", "/admin/v1/callers", `{"name":"x","role":"client","services":["up"]}`, 201)
}

func TestNoPrivilegeEscalation(t *testing.T) {
	h := newHarness(t, "memory", "a:"+vault.GenerateKey())
	soon := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	root := h.caller(`{"name":"root","role":"platform_admin"}`)
	manager := h.caller(`{"name":"manager","scopes":["callers:manage","route:operation"]}`)
	boss := h.caller(`{"name":"boss","role":"admin"}`)
	temp := h.caller(`{"name":"temp","role":"admin","expires_at":"` + soon + `"}`)
	const base = "/admin/v1/callers"

	h.as(manager.Token, "POST", base, `{"name":"a","role":"client"}`, 201)
	h.as(manager.Token, "POST", base, `{"name":"b","role":"viewer"}`, 403)
	h.as(boss.Token, "POST", base, `{"name":"b","role":"platform_admin"}`, 403)
	h.as(boss.Token, "POST", base, `{"name":"b","scopes":["platform:admin"]}`, 403)
	h.as(manager.Token, "PUT", base+"/"+manager.ID, `{"role":"admin"}`, 403) // promote itself
	h.as(manager.Token, "POST", base+"/"+boss.ID+"/rotate", "", 403)         // take over a stronger one
	h.as(manager.Token, "PUT", base+"/"+boss.ID, `{"role":"client"}`, 403)   // demote a stronger one
	h.as(boss.Token, "DELETE", base+"/"+root.ID, "", 403)                    // remove a stronger one
	h.as(temp.Token, "PUT", base+"/"+temp.ID, `{"role":"admin"}`, 403)       // outlive its expiry
	h.as(temp.Token, "POST", base, `{"name":"b","role":"client"}`, 403)      // likewise
	h.as(boss.Token, "GET", base, "", 403, tenantHeader, "elsewhere")        // reach into another tenant
	h.as(root.Token, "POST", base, `{"name":"a","role":"god"}`, 422)
	h.as(root.Token, "POST", base, `{"name":"a"}`, 422)
}

func TestTenantIsolation(t *testing.T) {
	h, _ := live(t, `{}`, okUpstream)
	var other auth.Issued
	h.decode(h.as(adminToken, "POST", "/admin/v1/callers", `{"name":"boss","role":"admin"}`, 201, tenantHeader, "globex"), &other)
	boss := h.caller(`{"name":"boss","role":"admin"}`) // names are unique per tenant only
	if other.Tenant != "globex" {
		t.Fatalf("tenant = %s", other.Tenant)
	}
	h.as(other.Token, "GET", "/admin/v1/services/up", "", 404)
	h.as(other.Token, "POST", "/v1/route", inlineCall, 404)
	h.as(other.Token, "GET", "/admin/v1/callers/"+boss.ID, "", 404)
	h.as(other.Token, "DELETE", "/admin/v1/callers/"+boss.ID, "", 404)
	h.as(other.Token, "GET", "/admin/v1/services", "", 403, tenantHeader, "default")
	h.as(other.Token, "GET", "/admin/v1/services", "", 200, tenantHeader, "globex")
	h.as(adminToken, "GET", "/admin/v1/services", "", 403, tenantHeader, "No Such!")
	// The same name in two tenants is two services.
	h.as(other.Token, "POST", "/admin/v1/services", `{"name":"up","base_url":"https://api.acme.test"}`, 201)
	h.as(other.Token, "DELETE", "/admin/v1/services/up", "", 204)
	h.as(boss.Token, "POST", "/v1/route", inlineCall, 200)
}

func TestCallerLifecycle(t *testing.T) {
	h, _ := live(t, `{}`, okUpstream)
	c := h.caller(`{"name":"bot","role":"agent","rate_limit":{"requests":3,"per":"1h","burst":3}}`)
	path := "/admin/v1/callers/" + c.ID
	if out := h.admin("GET", path, "", 200, nil); strings.Contains(out, "token") || strings.Contains(out, "hash") {
		t.Errorf("the token is shown again: %s", out)
	}
	for range 3 {
		h.as(c.Token, "POST", "/v1/route", inlineCall, 200)
	}
	w := h.do(c.Token, "POST", "/v1/route", inlineCall)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "caller_rate_limited") {
		t.Fatalf("over its limit: %d %v %s", w.Code, w.Header(), w.Body)
	}
	h.admin("PUT", path, `{"role":"agent"}`, 200, nil)
	h.as(c.Token, "POST", "/v1/route", inlineCall, 200)

	var next auth.Issued
	h.admin("POST", path+"/rotate", "", 200, &next)
	h.as(c.Token, "POST", "/v1/route", inlineCall, 401)
	h.as(next.Token, "POST", "/v1/route", inlineCall, 200)
	h.as(next.Token[:len(next.Token)-1], "POST", "/v1/route", inlineCall, 401)
	h.admin("PUT", path, `{"role":"agent","status":"disabled"}`, 200, nil)
	h.as(next.Token, "POST", "/v1/route", inlineCall, 401)
	h.admin("PUT", path, `{"role":"agent","expires_at":"2020-01-01T00:00:00Z"}`, 200, nil)
	h.as(next.Token, "POST", "/v1/route", inlineCall, 401)
	h.admin("PUT", path, `{"role":"agent"}`, 200, nil)
	h.as(next.Token, "POST", "/v1/route", inlineCall, 200)
	h.admin("DELETE", path, "", 204, nil)
	h.as(next.Token, "POST", "/v1/route", inlineCall, 401)
	for _, token := range []string{c.Token, next.Token} {
		if strings.Contains(h.logs.String(), token) {
			t.Error("a token was logged")
		}
	}
}

// One caller must never be handed the response stored for another.
func TestIdempotencyIsPerCaller(t *testing.T) {
	h, _ := live(t, `{}`, okUpstream)
	a, b := h.caller(`{"name":"a","role":"agent"}`), h.caller(`{"name":"b","role":"agent"}`)
	call := func(token string, replayed bool) {
		t.Helper()
		if out := h.as(token, "POST", "/v1/route", inlineCall, 200, "Idempotency-Key", "k"); strings.Contains(out, `"replayed":true`) != replayed {
			t.Errorf("replayed != %t: %s", replayed, out)
		}
	}
	call(a.Token, false)
	call(a.Token, true)
	call(b.Token, false)
}

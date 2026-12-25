package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func validService() Service {
	return Service{Tenant: DefaultTenant, Name: "acme", BaseURL: "https://api.acme.test/v1", Auth: AuthSpec{Type: AuthBearer}, Status: StatusActive}
}

func TestServiceValidate(t *testing.T) {
	if err := validService().Validate(); err != nil {
		t.Fatal(err)
	}
	for field, mutate := range map[string]func(*Service){
		"name":                  func(s *Service) { s.Name = "Not Valid" },
		"base_url":              func(s *Service) { s.BaseURL = "ftp://x" },
		"auth.type":             func(s *Service) { s.Auth.Type = "magic" },
		"auth.name":             func(s *Service) { s.Auth = AuthSpec{Type: AuthHeader, Name: "Host"} },
		"policy.strategy":       func(s *Service) { s.Policy.Strategy = "random" },
		"policy.max_attempts":   func(s *Service) { s.Policy.MaxAttempts = 99 },
		"policy.timeout":        func(s *Service) { s.Policy.Timeout = -1 },
		"policy.rate_limit.per": func(s *Service) { s.Policy.RateLimit = &RateLimit{Requests: 1} },
		"status":                func(s *Service) { s.Status = "" },
	} {
		s := validService()
		mutate(&s)
		ve, ok := errors.AsType[*ValidationError](s.Validate())
		if !ok || len(ve.Fields) != 1 || ve.Fields[0].Field != field {
			t.Errorf("%s: got %v", field, ve)
		}
	}
}

func TestParseBaseURL(t *testing.T) {
	for _, ok := range []string{"https://api.test", "http://localhost:8080/base/v1"} {
		if _, err := ParseBaseURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "api.test", "//api.test", "file:///etc/passwd", "gopher://x", "https://", "https://user:pw@api.test",
		"https://api.test?x=1", "https://api.test#f", "https://api.test/../x", "https://api.test/%2e%2e/x",
		`https://api.test\@evil.test`, "https://api.test//x", "https://a b.test", "https://api.test/\r\nx",
	} {
		if _, err := ParseBaseURL(bad); err == nil {
			t.Errorf("accepted %q", bad)
		} else if strings.Contains(err.Error(), "pw") {
			t.Errorf("error echoes credentials: %v", err)
		}
	}
}

func TestDurationJSON(t *testing.T) {
	var d Duration
	if err := json.Unmarshal([]byte(`"1m30s"`), &d); err != nil || d.D() != 90*time.Second {
		t.Fatalf("got %v, %v", d, err)
	}
	if b, _ := json.Marshal(d); string(b) != `"1m30s"` {
		t.Fatalf("got %s", b)
	}
	for _, bad := range []string{`30`, `"soon"`, `{}`} {
		if json.Unmarshal([]byte(bad), &d) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestCloneIsDeep(t *testing.T) {
	exp := time.Now()
	k := KeyCredential{
		Auth: &AuthSpec{Name: "a"}, Quota: Quota{RateLimit: &RateLimit{Requests: 1}}, ExpiresAt: &exp,
		HeaderNames: []string{"X"}, Sealed: SealedSecret{Ciphertext: []byte{1}, WrappedDEK: []byte{1}},
	}
	c := k.Clone()
	c.Auth.Name, c.Quota.RateLimit.Requests, c.HeaderNames[0], c.Sealed.Ciphertext[0], c.Sealed.WrappedDEK[0] = "b", 2, "Y", 2, 2
	*c.ExpiresAt = exp.Add(time.Hour)
	if k.Auth.Name != "a" || k.Quota.RateLimit.Requests != 1 || k.HeaderNames[0] != "X" ||
		k.Sealed.Ciphertext[0] != 1 || k.Sealed.WrappedDEK[0] != 1 || !k.ExpiresAt.Equal(exp) {
		t.Fatalf("clone shares memory: %+v", k)
	}

	yes := true
	spec := SchemaSpec{Tool: &Tool{Description: "a", ReadOnly: &yes, Destructive: &yes}}
	d := spec.Clone()
	d.Tool.Description, *d.Tool.ReadOnly, *d.Tool.Destructive = "b", false, false
	if spec.Tool.Description != "a" || !*spec.Tool.ReadOnly || !*spec.Tool.Destructive {
		t.Fatalf("clone shares memory: %+v", spec.Tool)
	}
}

// Agents only send the combined name, so it has to lead back to one operation.
func TestToolName(t *testing.T) {
	seen := map[string]string{}
	for _, service := range []string{"a", "a_", "a__", "a-b", "a__b", "a_b"} {
		for _, operation := range []string{"b", "b_", "b-c", "b_c", "c"} {
			name, ok := ToolName(service, operation)
			if !ok {
				t.Errorf("%s + %s was refused", service, operation)
			}
			pair := service + " + " + operation
			if other := seen[name]; other != "" {
				t.Errorf("%s names both %s and %s", name, other, pair)
			}
			seen[name] = pair
			if s, o, ok := ParseToolName(name); !ok || s != service || o != operation {
				t.Errorf("%s = %s + %s, %t; want %s", name, s, o, ok, pair)
			}
		}
	}
	long := strings.Repeat("x", 31)
	if name, ok := ToolName(long, long); !ok || len(name) != 64 {
		t.Errorf("%d characters were refused", len(name))
	}
	for _, bad := range [][2]string{{long, long + "x"}, {"a.b", "c"}, {"a", "b.c"}, {"a", "b__c"}, {"1a", "b"}, {"a", "_b"}, {"", "b"}, {"a", ""}, {"A", "b"}} {
		if name, ok := ToolName(bad[0], bad[1]); ok {
			t.Errorf("accepted %q", name)
		}
	}
	for _, bad := range []string{"", "a", "a_b", "__b", "a__", "a__b.c", "a__B"} {
		if s, o, ok := ParseToolName(bad); ok {
			t.Errorf("%q = %q + %q", bad, s, o)
		}
	}
}

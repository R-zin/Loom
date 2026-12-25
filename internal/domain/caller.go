package domain

import (
	"slices"
	"time"
)

// Scope is a single permission.
type Scope string

// Scopes. ScopeVaultWrite is a position of trust: whoever holds it can point a
// service, and with it the service's credentials, at a host of their choice.
const (
	ScopePlatform    Scope = "platform:admin" // everything, in every tenant
	ScopeVaultRead   Scope = "vault:read"     // see services, operations, key metadata
	ScopeVaultWrite  Scope = "vault:write"    // change them, rotate secrets
	ScopeCallers     Scope = "callers:manage"
	ScopeOperation   Scope = "route:operation"   // call registered operations
	ScopeInline      Scope = "route:inline"      // call with a schema of one's own
	ScopePassthrough Scope = "route:passthrough" //nolint:gosec // not a credential
)

// Role is a named bundle of scopes.
type Role string

var roles = map[Role][]Scope{
	"platform_admin": {ScopePlatform},
	"admin":          {ScopeVaultRead, ScopeVaultWrite, ScopeCallers, ScopeOperation, ScopeInline, ScopePassthrough},
	"operator":       {ScopeVaultRead, ScopeVaultWrite},
	"viewer":         {ScopeVaultRead},
	"client":         {ScopeOperation},
	"agent":          {ScopeOperation, ScopeInline},
}

var allScopes = []Scope{ScopePlatform, ScopeVaultRead, ScopeVaultWrite, ScopeCallers, ScopeOperation, ScopeInline, ScopePassthrough}

// Caller is a client of Loom, identified by its own token.
type Caller struct {
	ID     string  `json:"id"`
	Tenant string  `json:"tenant"`
	Name   string  `json:"name"`
	Role   Role    `json:"role,omitempty"`
	Scopes []Scope `json:"scopes,omitempty"` // in addition to the role's
	// Services limits the caller to these service names; empty means all.
	Services  []string   `json:"services,omitempty"`
	RateLimit *RateLimit `json:"rate_limit,omitempty"`
	Status    Status     `json:"status"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Revision  int64      `json:"revision"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	// TokenHash is the SHA-256 of the token. The token has 256 random bits, so
	// a slow password hash would add nothing.
	TokenHash []byte `json:"-"`
}

// Has reports whether the caller holds a scope.
func (c Caller) Has(s Scope) bool {
	held := func(x Scope) bool { return slices.Contains(c.Scopes, x) || slices.Contains(roles[c.Role], x) }
	return held(s) || held(ScopePlatform)
}

// Effective returns every scope the caller holds, whether by role or by name.
func (c Caller) Effective() []Scope {
	return slices.DeleteFunc(slices.Clone(allScopes), func(s Scope) bool { return !c.Has(s) })
}

// MayUse reports whether the caller may touch a service.
func (c Caller) MayUse(service string) bool {
	return len(c.Services) == 0 || slices.Contains(c.Services, service)
}

// Covers reports whether c is at least as powerful as other. Nobody may create
// or manage a caller that they do not cover.
func (c Caller) Covers(other Caller) bool {
	if c.Has(ScopePlatform) {
		return true
	}
	if c.Tenant != other.Tenant {
		return false
	}
	if c.ExpiresAt != nil && (other.ExpiresAt == nil || other.ExpiresAt.After(*c.ExpiresAt)) {
		return false // or a temporary administrator could make itself permanent
	}
	for _, s := range allScopes {
		if other.Has(s) && !c.Has(s) {
			return false
		}
	}
	if len(c.Services) == 0 {
		return true
	}
	return len(other.Services) > 0 && !slices.ContainsFunc(other.Services, func(s string) bool { return !c.MayUse(s) })
}

// Validate checks every invariant and reports all violations together.
func (c Caller) Validate() error {
	var p problems
	p.check(ValidName(c.Tenant), "tenant", "must match %s", nameRE)
	p.check(ValidName(c.Name), "name", "must match %s", nameRE)
	if _, known := roles[c.Role]; c.Role != "" && !known {
		p.add("role", "must be one of platform_admin, admin, operator, viewer, client, agent")
	}
	p.check(c.Role != "" || len(c.Scopes) > 0, "role", "give a role, scopes or both")
	for _, s := range c.Scopes {
		p.check(slices.Contains(allScopes, s), "scopes", "contains an unknown scope")
	}
	p.check(len(c.Services) <= 1000, "services", "must have at most 1000 entries")
	for _, s := range c.Services {
		p.check(ValidName(s), "services", "contains an invalid name")
	}
	c.RateLimit.validate(&p, "rate_limit")
	c.Status.validate(&p)
	return p.err()
}

// Clone returns a deep copy.
func (c Caller) Clone() Caller {
	c.Scopes, c.Services = slices.Clone(c.Scopes), slices.Clone(c.Services)
	c.RateLimit, c.ExpiresAt = clonePtr(c.RateLimit), clonePtr(c.ExpiresAt)
	c.TokenHash = slices.Clone(c.TokenHash)
	return c
}

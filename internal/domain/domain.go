// Package domain holds Loom's core types and their invariants. It depends on
// nothing but the standard library.
package domain

import (
	"crypto/rand"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"
)

// DefaultTenant owns everything created without an explicit tenant.
const DefaultTenant = "default"

// Status is the administrative state of a service or key. Runtime conditions
// such as cooldowns are tracked by the router, not here.
type Status string

// Administrative states.
const (
	StatusActive   Status = "active"
	StatusDisabled Status = "disabled"
)

// AuthType says where a credential goes on the upstream request.
type AuthType string

// Supported credential placements.
const (
	AuthBearer AuthType = "bearer" // Authorization: Bearer <secret>
	AuthHeader AuthType = "header" // <Name>: <Prefix><secret>
	AuthQuery  AuthType = "query"  // ?<Name>=<secret>
	AuthBasic  AuthType = "basic"  // secret is "user:password"
	AuthNone   AuthType = "none"
)

// AuthSpec describes how to attach a credential.
type AuthSpec struct {
	Type   AuthType `json:"type"`
	Name   string   `json:"name,omitempty"`
	Prefix string   `json:"prefix,omitempty"`
}

// RateLimit allows Requests per Per, sustained, with up to Burst at once.
type RateLimit struct {
	Requests int      `json:"requests"`
	Per      Duration `json:"per"`
	Burst    int      `json:"burst,omitempty"`
}

// Service is an external API that Loom can call. Name is unique per tenant; ID
// is unique everywhere.
type Service struct {
	ID          string      `json:"id"`
	Tenant      string      `json:"tenant"`
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	BaseURL     string      `json:"base_url"`
	Auth        AuthSpec    `json:"auth"`
	Policy      RoutePolicy `json:"policy"`
	Status      Status      `json:"status"`
	Revision    int64       `json:"revision"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

// Quota is what the provider grants a single key.
type Quota struct {
	RateLimit   *RateLimit `json:"rate_limit,omitempty"`
	MaxInFlight int        `json:"max_in_flight,omitempty"`
}

// SealedSecret is an envelope-encrypted secret: Ciphertext is encrypted with a
// one-off data key, and WrappedDEK is that data key encrypted with KEKID.
type SealedSecret struct {
	KEKID      string
	WrappedDEK []byte
	Ciphertext []byte
}

// KeyCredential is one member of a service's key pool.
type KeyCredential struct {
	ID        string `json:"id"`
	ServiceID string `json:"service_id"`
	Label     string `json:"label"`
	// Hint is the tail of the secret, so that operators can tell keys apart.
	Hint string `json:"hint,omitempty"`
	// HeaderNames lists extra headers sent with this key; their values are sealed.
	HeaderNames []string `json:"header_names,omitempty"`
	// Auth and BaseURL override the service's settings when set.
	Auth      *AuthSpec  `json:"auth,omitempty"`
	BaseURL   string     `json:"base_url,omitempty"`
	Weight    int        `json:"weight"`
	Quota     Quota      `json:"quota"`
	Status    Status     `json:"status"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// SecretVersion increases with every rotation, Revision with every write.
	SecretVersion int64        `json:"secret_version"`
	Revision      int64        `json:"revision"`
	CreatedAt     time.Time    `json:"created_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
	RotatedAt     time.Time    `json:"rotated_at"`
	Sealed        SealedSecret `json:"-"`
}

// Strategy names a key selection algorithm.
type Strategy string

// Built-in strategies.
const (
	RoundRobin         Strategy = "round_robin"
	WeightedRoundRobin Strategy = "weighted_round_robin"
	LeastInFlight      Strategy = "least_in_flight"
)

// CooldownPolicy governs how long a key rests after the provider refuses it.
type CooldownPolicy struct {
	// Default applies to a 429 without Retry-After; it doubles on each repeat.
	Default Duration `json:"default,omitempty"`
	// Max caps every cooldown, including one asked for by Retry-After.
	Max Duration `json:"max,omitempty"`
	// AuthFailures consecutive 401s quarantine the key for AuthQuarantine.
	AuthFailures   int      `json:"auth_failures,omitempty"`
	AuthQuarantine Duration `json:"auth_quarantine,omitempty"`
}

// BreakerPolicy governs circuit breaking on consecutive 5xx and network errors.
type BreakerPolicy struct {
	KeyFailures      int      `json:"key_failures,omitempty"`
	EndpointFailures int      `json:"endpoint_failures,omitempty"`
	OpenFor          Duration `json:"open_for,omitempty"`
	MaxOpenFor       Duration `json:"max_open_for,omitempty"`
}

// HedgePolicy launches extra attempts for slow, safely repeatable requests.
type HedgePolicy struct {
	Delay Duration `json:"delay,omitempty"` // zero disables hedging
	Max   int      `json:"max,omitempty"`
}

// RoutePolicy controls how requests to a service are scheduled. Zero values
// mean "use the default"; see WithDefaults.
type RoutePolicy struct {
	Strategy  Strategy   `json:"strategy,omitempty"`
	RateLimit *RateLimit `json:"rate_limit,omitempty"` // across all keys
	// MaxAttempts bounds tries that end in 5xx or network errors. Moving off a
	// rate-limited key does not count towards it.
	MaxAttempts    int      `json:"max_attempts,omitempty"`
	Timeout        Duration `json:"timeout,omitempty"`
	AttemptTimeout Duration `json:"attempt_timeout,omitempty"`
	// MaxWait is how long a request may queue for a key to become available.
	MaxWait          Duration       `json:"max_wait,omitempty"`
	Cooldown         CooldownPolicy `json:"cooldown,omitzero"`
	Breaker          BreakerPolicy  `json:"breaker,omitzero"`
	Hedge            HedgePolicy    `json:"hedge,omitzero"`
	MaxRequestBytes  int64          `json:"max_request_bytes,omitempty"`
	MaxResponseBytes int64          `json:"max_response_bytes,omitempty"`
	DisableInline    bool           `json:"disable_inline,omitempty"`
	AllowPassthrough bool           `json:"allow_passthrough,omitempty"`
}

// WithDefaults fills every unset field.
func (p RoutePolicy) WithDefaults() RoutePolicy {
	def(&p.Strategy, RoundRobin)
	def(&p.MaxAttempts, 3)
	def(&p.Timeout, Duration(30*time.Second))
	def(&p.AttemptTimeout, p.Timeout)
	def(&p.Cooldown.Default, Duration(5*time.Second))
	def(&p.Cooldown.Max, Duration(time.Hour))
	def(&p.Cooldown.AuthFailures, 3)
	def(&p.Cooldown.AuthQuarantine, Duration(5*time.Minute))
	def(&p.Breaker.KeyFailures, 5)
	def(&p.Breaker.EndpointFailures, 10)
	def(&p.Breaker.OpenFor, Duration(10*time.Second))
	def(&p.Breaker.MaxOpenFor, Duration(5*time.Minute))
	if p.Hedge.Delay > 0 {
		def(&p.Hedge.Max, 1)
	}
	def(&p.MaxRequestBytes, 4<<20)
	def(&p.MaxResponseBytes, 16<<20)
	return p
}

func def[T comparable](v *T, d T) {
	var zero T
	if *v == zero {
		*v = d
	}
}

// RequestSchema validates each part of a request. A part without a schema may
// not be supplied at all, except path parameters, which the template declares.
type RequestSchema struct {
	Path    json.RawMessage `json:"path,omitempty"`
	Query   json.RawMessage `json:"query,omitempty"`
	Headers json.RawMessage `json:"headers,omitempty"`
	Body    json.RawMessage `json:"body,omitempty"`
	// ContentType says how the JSON body is encoded upstream: a JSON media type
	// (the default is application/json) or application/x-www-form-urlencoded.
	ContentType string `json:"content_type,omitempty"`
}

// ResponseSpec optionally checks and reshapes a successful JSON response.
type ResponseSpec struct {
	Schema json.RawMessage `json:"schema,omitempty"`
	// Projection maps output field names to JSON Pointers into the body.
	Projection map[string]string `json:"projection,omitempty"`
}

// SchemaSpec describes one upstream operation.
type SchemaSpec struct {
	Method string `json:"method"`
	// Path is a template such as /v1/users/{id}; {rest...} spans segments.
	Path     string        `json:"path"`
	Request  RequestSchema `json:"request,omitzero"`
	Response ResponseSpec  `json:"response,omitzero"`
	Timeout  Duration      `json:"timeout,omitempty"`
	// Idempotent overrides the method-based guess of whether a retry is safe.
	Idempotent *bool `json:"idempotent,omitempty"`
	// Tool, if set, publishes the operation to AI agents.
	Tool *Tool `json:"tool,omitempty"`
}

// Tool says how an operation appears to agents that speak the Model Context
// Protocol.
type Tool struct {
	// Description tells the model what the operation does and when to use it.
	Description string `json:"description"`
	// ReadOnly and Destructive override what the method suggests. Clients go by
	// them when they decide which calls need a person's approval.
	ReadOnly    *bool `json:"read_only,omitempty"`
	Destructive *bool `json:"destructive,omitempty"`
	// MaxResultBytes caps the text that one call may add to a conversation.
	MaxResultBytes int `json:"max_result_bytes,omitempty"`
}

// Operation is a SchemaSpec registered under a name within a service.
type Operation struct {
	ServiceID string     `json:"-"`
	Name      string     `json:"name"`
	Spec      SchemaSpec `json:"spec"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// Attempt records one upstream try.
type Attempt struct {
	KeyID      string `json:"key_id"`
	Status     int    `json:"status,omitempty"`
	Outcome    string `json:"outcome"`
	Hedged     bool   `json:"hedged,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// DispatchResult is what a schema-driven call returns to the client.
type DispatchResult struct {
	RequestID  string              `json:"request_id"`
	Service    string              `json:"service"`
	Operation  string              `json:"operation,omitempty"`
	Status     int                 `json:"status"`
	Headers    map[string][]string `json:"headers,omitempty"`
	Body       json.RawMessage     `json:"body,omitempty"`
	BodyBase64 []byte              `json:"body_base64,omitempty"` // non-JSON bodies
	Attempts   []Attempt           `json:"attempts"`
	DurationMS int64               `json:"duration_ms"`
	Replayed   bool                `json:"replayed,omitempty"`
}

// NewID returns a random identifier such as "svc_k3j…".
func NewID(prefix string) string { return prefix + "_" + strings.ToLower(rand.Text()) }

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// Clone returns a deep copy.
func (s Service) Clone() Service {
	s.Policy.RateLimit = clonePtr(s.Policy.RateLimit)
	return s
}

// Clone returns a deep copy.
func (k KeyCredential) Clone() KeyCredential {
	k.HeaderNames = slices.Clone(k.HeaderNames)
	k.Auth = clonePtr(k.Auth)
	k.Quota.RateLimit = clonePtr(k.Quota.RateLimit)
	k.ExpiresAt = clonePtr(k.ExpiresAt)
	k.Sealed.WrappedDEK = slices.Clone(k.Sealed.WrappedDEK)
	k.Sealed.Ciphertext = slices.Clone(k.Sealed.Ciphertext)
	return k
}

// Clone returns a deep copy.
func (s SchemaSpec) Clone() SchemaSpec {
	s.Request.Path = slices.Clone(s.Request.Path)
	s.Request.Query = slices.Clone(s.Request.Query)
	s.Request.Headers = slices.Clone(s.Request.Headers)
	s.Request.Body = slices.Clone(s.Request.Body)
	s.Response.Schema = slices.Clone(s.Response.Schema)
	s.Response.Projection = maps.Clone(s.Response.Projection)
	s.Idempotent = clonePtr(s.Idempotent)
	if s.Tool = clonePtr(s.Tool); s.Tool != nil {
		s.Tool.ReadOnly = clonePtr(s.Tool.ReadOnly)
		s.Tool.Destructive = clonePtr(s.Tool.Destructive)
	}
	return s
}

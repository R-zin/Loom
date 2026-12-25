package domain

import (
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	nameRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	tokenRE = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,128}$")
	// toolRE is what every large model API accepts as a function name.
	toolRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
)

// ValidName reports whether s can name a tenant, service or operation.
func ValidName(s string) bool { return nameRE.MatchString(s) }

const toolSeparator = "__"

// ToolName returns the name under which agents see an operation. It is false if
// the two do not make a name that model APIs accept and ParseToolName can undo.
func ToolName(service, operation string) (string, bool) {
	name := service + toolSeparator + operation
	return name, toolRE.MatchString(name) && ValidName(service) && ValidName(operation) && !strings.Contains(operation, toolSeparator)
}

// ParseToolName is the inverse of ToolName.
func ParseToolName(name string) (service, operation string, ok bool) {
	i := strings.LastIndex(name, toolSeparator)
	if i < 0 {
		return "", "", false
	}
	service, operation = name[:i], name[i+len(toolSeparator):]
	_, ok = ToolName(service, operation)
	return service, operation, ok
}

// ValidHeaderName reports whether s is an RFC 9110 token.
func ValidHeaderName(s string) bool { return tokenRE.MatchString(s) }

// ValidHeaderValue rejects control characters, and so header injection.
func ValidHeaderValue(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return (r < 0x20 && r != '\t') || r == 0x7f })
}

// reservedHeaders are managed by Loom or the HTTP transport.
var reservedHeaders = []string{
	"connection", "content-length", "expect", "host", "keep-alive", "proxy-authenticate",
	"proxy-authorization", "proxy-connection", "te", "trailer", "transfer-encoding", "upgrade",
}

// ReservedHeader reports whether neither keys nor clients may set the header.
func ReservedHeader(name string) bool {
	return slices.Contains(reservedHeaders, strings.ToLower(name))
}

// ParseBaseURL parses and checks an upstream base URL.
func ParseBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("is not a valid URL") // url.Error would echo the input
	}
	switch {
	case u.Scheme != "https" && u.Scheme != "http":
		return nil, errors.New("must use http or https")
	case u.Hostname() == "":
		return nil, errors.New("must include a host")
	case u.User != nil:
		return nil, errors.New("must not contain credentials")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return nil, errors.New("must not contain a query or fragment")
	case strings.Contains(raw, `\`):
		return nil, errors.New("must not contain a backslash")
	case strings.Contains(u.EscapedPath(), "%"):
		return nil, errors.New("path must not be percent-encoded")
	}
	for seg := range strings.SplitSeq(u.Path, "/") {
		if seg == "." || seg == ".." {
			return nil, errors.New("path must not contain dot segments")
		}
	}
	if strings.Contains(u.Path, "//") {
		return nil, errors.New("path must not contain empty segments")
	}
	return u, nil
}

func (a AuthSpec) validate(p *problems, field string) {
	switch a.Type {
	case AuthBearer, AuthBasic, AuthNone:
		p.check(a.Name == "", field+".name", "is only used by header and query auth")
		p.check(a.Prefix == "", field+".prefix", "is only used by header auth")
	case AuthHeader:
		p.check(ValidHeaderName(a.Name), field+".name", "must be a valid header name")
		p.check(!ReservedHeader(a.Name), field+".name", "is a reserved header")
		p.check(ValidHeaderValue(a.Prefix), field+".prefix", "must not contain control characters")
	case AuthQuery:
		p.check(ValidHeaderName(a.Name), field+".name", "must be a simple parameter name")
		p.check(a.Prefix == "", field+".prefix", "is only used by header auth")
	default:
		p.add(field+".type", "must be one of bearer, header, query, basic, none")
	}
}

func (r *RateLimit) validate(p *problems, field string) {
	if r == nil {
		return
	}
	p.check(r.Requests >= 1 && r.Requests <= 1e9, field+".requests", "must be between 1 and 1000000000")
	p.check(r.Per.D() >= time.Millisecond && r.Per.D() <= 31*24*time.Hour, field+".per", "must be between 1ms and 744h")
	p.check(r.Burst >= 0 && r.Burst <= 1e9, field+".burst", "must be between 0 and 1000000000")
}

func (rp RoutePolicy) validate(p *problems) {
	switch rp.Strategy {
	case "", RoundRobin, WeightedRoundRobin, LeastInFlight:
	default:
		p.add("policy.strategy", "must be one of round_robin, weighted_round_robin, least_in_flight")
	}
	rp.RateLimit.validate(p, "policy.rate_limit")
	p.check(rp.MaxAttempts >= 0 && rp.MaxAttempts <= 10, "policy.max_attempts", "must be between 1 and 10")
	for _, d := range []struct {
		name string
		v    Duration
		max  time.Duration
	}{
		{"timeout", rp.Timeout, 30 * time.Minute},
		{"attempt_timeout", rp.AttemptTimeout, 30 * time.Minute},
		{"max_wait", rp.MaxWait, 5 * time.Minute},
		{"cooldown.default", rp.Cooldown.Default, 24 * time.Hour},
		{"cooldown.max", rp.Cooldown.Max, 31 * 24 * time.Hour},
		{"cooldown.auth_quarantine", rp.Cooldown.AuthQuarantine, 31 * 24 * time.Hour},
		{"breaker.open_for", rp.Breaker.OpenFor, 24 * time.Hour},
		{"breaker.max_open_for", rp.Breaker.MaxOpenFor, 24 * time.Hour},
		{"hedge.delay", rp.Hedge.Delay, 5 * time.Minute},
	} {
		p.check(d.v >= 0 && d.v.D() <= d.max, "policy."+d.name, "must be between 0 and %s", d.max)
	}
	p.check(rp.Cooldown.AuthFailures >= 0, "policy.cooldown.auth_failures", "must not be negative")
	p.check(rp.Breaker.KeyFailures >= 0, "policy.breaker.key_failures", "must not be negative")
	p.check(rp.Breaker.EndpointFailures >= 0, "policy.breaker.endpoint_failures", "must not be negative")
	p.check(rp.Hedge.Max >= 0 && rp.Hedge.Max <= 3, "policy.hedge.max", "must be between 0 and 3")
	const maxBytes = 256 << 20
	p.check(rp.MaxRequestBytes >= 0 && rp.MaxRequestBytes <= maxBytes, "policy.max_request_bytes", "must be between 0 and %d", maxBytes)
	p.check(rp.MaxResponseBytes >= 0 && rp.MaxResponseBytes <= maxBytes, "policy.max_response_bytes", "must be between 0 and %d", maxBytes)
}

func (s Status) validate(p *problems) {
	p.check(s == StatusActive || s == StatusDisabled, "status", "must be active or disabled")
}

// Validate checks every invariant and reports all violations together.
func (s Service) Validate() error {
	var p problems
	p.check(ValidName(s.Tenant), "tenant", "must match %s", nameRE)
	p.check(ValidName(s.Name), "name", "must match %s", nameRE)
	p.check(len(s.Description) <= 1024, "description", "must be at most 1024 bytes")
	if _, err := ParseBaseURL(s.BaseURL); err != nil {
		p.add("base_url", "%s", err)
	}
	s.Auth.validate(&p, "auth")
	s.Policy.validate(&p)
	s.Status.validate(&p)
	return p.err()
}

// Validate checks every invariant and reports all violations together.
func (k KeyCredential) Validate() error {
	var p problems
	p.check(k.Label != "" && len(k.Label) <= 128 && ValidHeaderValue(k.Label), "label", "must be 1 to 128 printable bytes")
	if k.BaseURL != "" {
		if _, err := ParseBaseURL(k.BaseURL); err != nil {
			p.add("base_url", "%s", err)
		}
	}
	if k.Auth != nil {
		k.Auth.validate(&p, "auth")
	}
	p.check(k.Weight >= 1 && k.Weight <= 1000, "weight", "must be between 1 and 1000")
	k.Quota.RateLimit.validate(&p, "quota.rate_limit")
	p.check(k.Quota.MaxInFlight >= 0, "quota.max_in_flight", "must not be negative")
	k.Status.validate(&p)
	return p.err()
}

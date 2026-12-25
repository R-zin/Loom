package compiler

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/secret"
)

// forbiddenHeaders carry identity, routing or framing that Loom controls.
var forbiddenHeaders = []string{
	"accept-encoding", "authorization", "content-encoding", "content-type", "cookie", "forwarded", "via",
	"x-http-method", "x-http-method-override", "x-method-override", "x-original-url", "x-real-ip", "x-rewrite-url",
}

// ForbiddenHeader reports whether clients may not set the header.
func ForbiddenHeader(name string) bool {
	n := strings.ToLower(name)
	return domain.ReservedHeader(n) || strings.HasPrefix(n, "x-forwarded-") || strings.HasPrefix(n, "x-loom-") || slices.Contains(forbiddenHeaders, n)
}

// Call is a validated request that is not yet bound to an endpoint or key.
type Call struct {
	method string
	path   string // percent-encoded, starts with "/"
	query  url.Values
	header http.Header
	body   []byte
}

// SetHeader sets a header on every attempt. Callers vouch for its safety.
func (c *Call) SetHeader(name, value string) { c.header.Set(name, value) }

// BodySize returns the length of the request body.
func (c *Call) BodySize() int { return len(c.body) }

// Passthrough builds a Call from a raw client request. The path gets the same
// scrutiny as a template parameter; headers Loom controls are dropped.
func Passthrough(method, escapedPath, rawQuery string, header http.Header, body []byte) (*Call, error) {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return nil, domain.Invalid("method", "must be GET, HEAD, POST, PUT, PATCH or DELETE")
	}
	c := &Call{method: method, header: http.Header{}, body: body}
	segments := strings.Split(strings.TrimPrefix(escapedPath, "/"), "/")
	for i, esc := range segments {
		seg, err := url.PathUnescape(esc)
		if err != nil {
			return nil, domain.Invalid("path", "has an invalid percent-encoding")
		}
		if seg == "" && i == len(segments)-1 {
			c.path += "/"
			break
		}
		if err := checkSegment(seg); err != nil {
			return nil, domain.Invalid("path", "a segment %s", err)
		}
		c.path += "/" + url.PathEscape(seg)
	}
	var err error
	if c.query, err = url.ParseQuery(rawQuery); err != nil {
		return nil, domain.Invalid("query", "is malformed")
	}
	var listed []string // headers the client declared to be per-connection
	for _, v := range header.Values("Connection") {
		for name := range strings.SplitSeq(v, ",") {
			listed = append(listed, http.CanonicalHeaderKey(strings.TrimSpace(name)))
		}
	}
	for name, vs := range header {
		if name == "Content-Type" || (!ForbiddenHeader(name) && !slices.Contains(listed, name)) {
			c.header[name] = slices.Clone(vs)
		}
	}
	return c, nil
}

// Target is the endpoint and credential for one attempt.
type Target struct {
	BaseURL string
	Auth    domain.AuthSpec
	Secret  secret.String
	Headers map[string]secret.String
}

// Build creates the upstream request. The credential is applied last and
// replaces anything the client supplied under the same name.
func (c *Call) Build(ctx context.Context, t Target) (*http.Request, error) {
	base, err := domain.ParseBaseURL(t.BaseURL)
	if err != nil {
		return nil, errors.New("compiler: base URL " + err.Error())
	}
	u := &url.URL{Scheme: base.Scheme, Host: base.Host, RawPath: strings.TrimRight(base.Path, "/") + c.path}
	if u.Path, err = url.PathUnescape(u.RawPath); err != nil {
		return nil, errors.New("compiler: invalid path")
	}
	query := c.query
	if t.Auth.Type == domain.AuthQuery {
		query = url.Values{}
		for k, v := range c.query {
			if !strings.EqualFold(k, t.Auth.Name) {
				query[k] = v
			}
		}
		query.Set(t.Auth.Name, t.Secret.Reveal())
	}
	u.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, c.method, u.String(), bytes.NewReader(c.body))
	if err != nil {
		return nil, errors.New("compiler: cannot build request") // err may quote the URL
	}
	if req.URL.Host != base.Host {
		return nil, errors.New("compiler: request escaped its base URL")
	}
	if len(c.body) == 0 {
		req.Body, req.GetBody = http.NoBody, nil
	}
	req.Header = c.header.Clone()
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "loom")
	}
	for n, v := range t.Headers {
		req.Header.Set(n, v.Reveal())
	}
	return req, authorize(req, t)
}

func authorize(req *http.Request, t Target) error {
	raw := t.Secret.Reveal()
	if t.Auth.Type != domain.AuthNone && (raw == "" || !domain.ValidHeaderValue(raw)) {
		return errors.New("compiler: credential is empty or malformed")
	}
	switch t.Auth.Type {
	case domain.AuthBearer:
		req.Header.Set("Authorization", "Bearer "+raw)
	case domain.AuthBasic:
		if !strings.Contains(raw, ":") {
			return errors.New("compiler: basic credential must be user:password")
		}
		req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(raw)))
	case domain.AuthHeader:
		req.Header.Set(t.Auth.Name, t.Auth.Prefix+raw)
	case domain.AuthQuery, domain.AuthNone: // query auth is part of the URL
	default:
		return errors.New("compiler: unknown auth type")
	}
	return nil
}

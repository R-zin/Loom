// Package compiler turns an operation descriptor plus client parameters into a
// validated, signed HTTP request.
//
// Work is split by how often it happens: Compile runs once per descriptor,
// Prepare once per client request, and Call.Build once per upstream attempt,
// since every attempt may use a different key and endpoint.
package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/lru"
	"github.com/R-zin/Loom/internal/schema"
)

const formType = "application/x-www-form-urlencoded"

// Compiler compiles descriptors and caches the results.
type Compiler struct {
	cache  *lru.Cache[[sha256.Size]byte, *Operation]
	flight singleflight.Group
}

// New returns a Compiler whose cache takes up roughly cacheBytes of memory.
func New(cacheBytes int64) *Compiler {
	return &Compiler{cache: lru.New[[sha256.Size]byte, *Operation](cacheBytes)}
}

// Operation is a compiled descriptor, safe for concurrent use.
type Operation struct {
	method      string
	path        *template
	contentType string
	timeout     time.Duration
	repeatable  bool

	pathSchema, querySchema, headerSchema, bodySchema *schema.Validator

	responseSchema *schema.Validator
	projection     map[string]schema.Pointer

	tool *Tool
}

// Params are the client's inputs. Path, Query and Headers are JSON objects.
type Params struct {
	Path    json.RawMessage `json:"path,omitempty"`
	Query   json.RawMessage `json:"query,omitempty"`
	Headers json.RawMessage `json:"headers,omitempty"`
	Body    json.RawMessage `json:"body,omitempty"`
}

// Compile checks a descriptor and prepares it for use.
func (c *Compiler) Compile(spec domain.SchemaSpec) (*Operation, error) {
	enc, err := json.Marshal(spec)
	if err != nil {
		return nil, domain.Invalid("schema", "is not valid JSON")
	}
	id := sha256.Sum256(enc)
	if op, ok := c.cache.Get(id); ok {
		return op, nil
	}
	// However many calls come in at once, an operation is compiled only once.
	v, err, _ := c.flight.Do(string(id[:]), func() (any, error) {
		if op, ok := c.cache.Get(id); ok {
			return op, nil
		}
		op, err := compile(spec)
		if err != nil {
			return nil, err
		}
		c.cache.Add(id, op, int64(len(enc)+op.size()))
		return op, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*Operation), nil
}

// size estimates how much memory an operation takes up.
func (o *Operation) size() int {
	n := 1024
	for _, s := range []*schema.Validator{o.pathSchema, o.querySchema, o.headerSchema, o.bodySchema, o.responseSchema} {
		if s != nil {
			n += s.Size()
		}
	}
	if o.tool != nil {
		n += len(o.tool.Input) + len(o.tool.Output)
	}
	return n
}

func compile(spec domain.SchemaSpec) (*Operation, error) {
	var bad []domain.FieldError
	fail := func(field string, err error) {
		bad = append(bad, domain.FieldError{Field: field, Message: err.Error()})
	}
	op := &Operation{method: spec.Method, contentType: "application/json", timeout: spec.Timeout.D()}

	switch spec.Method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		op.repeatable = true
	case http.MethodPost, http.MethodPatch:
	default:
		fail("method", errors.New("must be GET, HEAD, POST, PUT, PATCH or DELETE"))
	}
	if spec.Idempotent != nil {
		op.repeatable = *spec.Idempotent
	}
	var err error
	if op.path, err = parseTemplate(spec.Path); err != nil {
		fail("path", err)
	}
	if ct := spec.Request.ContentType; ct != "" {
		mt, _, err := mime.ParseMediaType(ct)
		if err != nil || (mt != formType && mt != "application/json" && !strings.HasSuffix(mt, "+json")) {
			fail("request.content_type", errors.New("must be a JSON media type or "+formType))
		}
		op.contentType = mt
	}
	if len(spec.Request.Body) > 0 && (spec.Method == http.MethodGet || spec.Method == http.MethodHead) {
		fail("request.body", errors.New("is not allowed for "+spec.Method))
	}
	if spec.Timeout < 0 {
		fail("timeout", errors.New("must not be negative"))
	}
	for _, s := range []struct {
		field string
		raw   json.RawMessage
		dst   **schema.Validator
	}{
		{"request.path", spec.Request.Path, &op.pathSchema},
		{"request.query", spec.Request.Query, &op.querySchema},
		{"request.headers", spec.Request.Headers, &op.headerSchema},
		{"request.body", spec.Request.Body, &op.bodySchema},
		{"response.schema", spec.Response.Schema, &op.responseSchema},
	} {
		if len(s.raw) == 0 {
			continue
		}
		if *s.dst, err = schema.Compile(s.raw); err != nil {
			fail(s.field, err)
		}
	}
	if len(spec.Response.Projection) > 100 {
		fail("response.projection", errors.New("must have at most 100 fields"))
	} else if len(spec.Response.Projection) > 0 {
		op.projection = make(map[string]schema.Pointer, len(spec.Response.Projection))
		for _, name := range slices.Sorted(maps.Keys(spec.Response.Projection)) {
			if op.projection[name], err = schema.ParsePointer(spec.Response.Projection[name]); err != nil {
				fail("response.projection."+name, err)
			}
		}
	}
	if spec.Tool != nil {
		checkTool(spec, fail)
		if len(bad) == 0 {
			op.tool = newTool(op, spec, fail)
		}
	}
	if len(bad) > 0 {
		return nil, &domain.ValidationError{Fields: bad}
	}
	return op, nil
}

// Tool is what agents see of the operation, or nil if it is not published.
func (o *Operation) Tool() *Tool { return o.tool }

// Timeout is the descriptor's own limit, or zero.
func (o *Operation) Timeout() time.Duration { return o.timeout }

// Repeatable reports whether the upstream tolerates receiving the request twice.
func (o *Operation) Repeatable() bool { return o.repeatable }

// Prepare validates params and renders everything that does not depend on the
// key. What was validated is exactly what will be sent: the body is re-encoded
// from the parsed value, so duplicate object keys cannot smuggle data past the
// schema.
func (o *Operation) Prepare(p Params) (*Call, error) {
	call := &Call{method: o.method, header: http.Header{}}

	path, err := section("path", p.Path, o.pathSchema)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(o.path.names))
	for _, name := range o.path.names {
		v, ok := path[name]
		if !ok {
			return nil, domain.Invalid("path/"+name, "is required")
		}
		if values[name], ok = scalar(v); !ok {
			return nil, domain.Invalid("path/"+name, "must be a string, number or boolean")
		}
		delete(path, name)
	}
	for name := range path {
		return nil, domain.Invalid("path/"+name, "is not a parameter of this path")
	}
	if call.path, err = o.path.expand(values); err != nil {
		return nil, domain.Invalid("path", "%s", err)
	}

	query, err := declared("query", p.Query, o.querySchema)
	if err != nil {
		return nil, err
	}
	if call.query, err = flatValues("query", query); err != nil {
		return nil, err
	}

	headers, err := declared("headers", p.Headers, o.headerSchema)
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		v, ok := scalar(headers[name])
		switch {
		case !ok || !domain.ValidHeaderValue(v):
			return nil, domain.Invalid("headers/"+name, "must be a scalar without control characters")
		case !domain.ValidHeaderName(name):
			return nil, domain.Invalid("headers", "contains an invalid header name")
		case ForbiddenHeader(name):
			return nil, domain.Invalid("headers/"+name, "may not be set by clients")
		case call.header.Get(name) != "":
			return nil, domain.Invalid("headers/"+name, "is given more than once")
		}
		call.header.Set(name, v)
	}

	return call, o.prepareBody(call, p.Body)
}

func (o *Operation) prepareBody(call *Call, raw json.RawMessage) error {
	if o.bodySchema == nil {
		if len(raw) > 0 {
			return domain.Invalid("body", "is not accepted by this operation")
		}
		return nil
	}
	if len(raw) == 0 {
		// Let the schema decide: only one that accepts null makes a body optional.
		if o.bodySchema.Validate("body", nil) != nil {
			return domain.Invalid("body", "is required")
		}
		return nil
	}
	body, err := schema.Decode(raw)
	if err != nil {
		return domain.Invalid("body", "%s", err)
	}
	if err := o.bodySchema.Validate("body", body); err != nil {
		return err
	}
	call.header.Set("Content-Type", o.contentType)
	if o.contentType == formType {
		fields, ok := body.(map[string]any)
		if !ok {
			return domain.Invalid("body", "must be an object to be form-encoded")
		}
		form, err := flatValues("body", fields)
		if err != nil {
			return err
		}
		call.body = []byte(form.Encode())
		return nil
	}
	call.body, err = encode(body)
	return err
}

// declared is section for inputs that need a schema to be accepted at all.
func declared(name string, raw json.RawMessage, v *schema.Validator) (map[string]any, error) {
	if v == nil && len(raw) > 0 {
		return nil, domain.Invalid(name, "is not accepted by this operation")
	}
	return section(name, raw, v)
}

func section(name string, raw json.RawMessage, v *schema.Validator) (map[string]any, error) {
	obj := map[string]any{}
	if len(raw) > 0 {
		x, err := schema.Decode(raw)
		if err != nil {
			return nil, domain.Invalid(name, "%s", err)
		}
		m, ok := x.(map[string]any)
		if !ok {
			return nil, domain.Invalid(name, "must be an object")
		}
		obj = m
	}
	if v != nil {
		if err := v.Validate(name, obj); err != nil {
			return nil, err
		}
	}
	return obj, nil
}

func scalar(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case bool:
		return fmt.Sprint(v), true
	}
	return "", false
}

// flatValues renders an object of scalars and arrays of scalars. Arrays become
// repeated parameters.
func flatValues(section string, obj map[string]any) (url.Values, error) {
	out := url.Values{}
	for name, v := range obj {
		list, ok := v.([]any)
		if !ok {
			list = []any{v}
		}
		for _, el := range list {
			s, ok := scalar(el)
			if !ok {
				return nil, domain.Invalid(section+"/"+name, "must be a scalar or an array of scalars")
			}
			out.Add(name, s)
		}
	}
	return out, nil
}

func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// ShapesResponse reports whether Response has any work to do.
func (o *Operation) ShapesResponse() bool { return o.responseSchema != nil || o.projection != nil }

// Response checks a successful JSON body against the response schema and
// applies the projection. Projected fields missing upstream become null.
func (o *Operation) Response(body []byte) (json.RawMessage, error) {
	v, err := schema.Decode(body)
	if err != nil {
		return nil, domain.Invalid("response", "%s", err)
	}
	if o.responseSchema != nil {
		if err := o.responseSchema.Validate("response", v); err != nil {
			return nil, err
		}
	}
	if o.projection == nil {
		return body, nil
	}
	out := make(map[string]any, len(o.projection))
	for name, p := range o.projection {
		out[name], _ = p.Lookup(v)
	}
	return encode(out)
}

// EffectiveTimeout returns the smallest positive limit, or zero if none is set.
func EffectiveTimeout(limits ...time.Duration) time.Duration {
	var best time.Duration
	for _, l := range limits {
		if l > 0 && (best == 0 || l < best) {
			best = l
		}
	}
	return best
}

// Package proxy executes requests: it resolves the service and operation, picks
// keys through the balancer, and retries, hedges and shapes responses.
package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/R-zin/Loom/internal/balancer"
	"github.com/R-zin/Loom/internal/compiler"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/registry"
	"github.com/R-zin/Loom/internal/telemetry"
)

// Error is a request that Loom could not complete. Messages are safe to show to
// clients: they never contain upstream addresses or credentials.
type Error struct {
	Status     int
	Code       string
	Message    string
	RetryAfter time.Duration
	Attempts   []domain.Attempt
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// StatusClientClosed is logged when the client left before the answer.
const StatusClientClosed = 499

var errIdempotencyMismatch = &Error{
	Status: http.StatusUnprocessableEntity, Code: "idempotency_mismatch",
	Message: "this idempotency key was used for a different request",
}

// Engine routes requests.
type Engine struct {
	reg       *registry.Registry
	compiler  *compiler.Compiler
	transport http.RoundTripper
	log       *slog.Logger
	metrics   *telemetry.Metrics
	catalog   *catalog
	idem      *idempotency
}

// NewTransport returns a pooled transport for upstream calls. It ignores proxy
// variables and never follows redirects, which RoundTrip leaves to the caller.
func NewTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		DialContext:            dialer.DialContext,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           1024,
		MaxIdleConnsPerHost:    256,
		IdleConnTimeout:        90 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 256 << 10,
	}
}

// NewEngine wires an Engine. Changes made through reg take effect at once.
func NewEngine(reg *registry.Registry, comp *compiler.Compiler, rt http.RoundTripper, log *slog.Logger, m *telemetry.Metrics) *Engine {
	c := &catalog{reg: reg, log: log, metrics: m, entries: map[serviceRef]*entry{}}
	reg.OnChange = func() { c.gen.Add(1) }
	m.Register(c)
	return &Engine{reg: reg, compiler: comp, transport: rt, log: log, metrics: m, catalog: c, idem: newIdempotency()}
}

// Request is a schema-driven call. Exactly one of Operation and Schema is set.
type Request struct {
	Service        string             `json:"service"`
	Operation      string             `json:"operation,omitempty"`
	Schema         *domain.SchemaSpec `json:"schema,omitempty"`
	Params         compiler.Params    `json:"params"`
	Timeout        domain.Duration    `json:"timeout,omitempty"`
	IdempotencyKey string             `json:"idempotency_key,omitempty"`
	// Stream relays the upstream response as is instead of wrapping it.
	Stream bool `json:"stream,omitempty"`
}

// Stream is an upstream response that is still being received. Close it.
type Stream struct {
	Status   int
	Header   http.Header
	Body     io.ReadCloser
	Attempts []domain.Attempt
}

// Labels names a request in metrics and logs.
type Labels struct{ Service, Operation string }

var idemKeyRE = regexp.MustCompile(`^[\x21-\x7e]{1,255}$`)

// plan is a request that passed validation.
type plan struct {
	view       *view
	op         *compiler.Operation
	call       *compiler.Call
	repeatable bool
	stream     bool
	timeout    time.Duration
	// impatient is set if the client chose a shorter deadline than the
	// configuration did; missing it is then no evidence against the upstream.
	impatient bool
}

func (e *Engine) resolve(ctx context.Context, tenant, service string) (*view, error) {
	if !domain.ValidName(service) {
		return nil, domain.Invalid("service", "is missing or malformed")
	}
	v, err := e.catalog.get(ctx, tenant, service)
	if err != nil {
		return nil, err
	}
	if v.Service.Status != domain.StatusActive {
		return nil, &Error{Status: http.StatusForbidden, Code: "service_disabled", Message: "this service is disabled"}
	}
	return v, nil
}

func (e *Engine) plan(ctx context.Context, tenant string, r Request, l *Labels) (*plan, error) {
	v, err := e.resolve(ctx, tenant, r.Service)
	if err != nil {
		return nil, err
	}
	l.Service = v.label

	var spec domain.SchemaSpec
	switch {
	case (r.Operation == "") == (r.Schema == nil):
		return nil, domain.Invalid("operation", "give either an operation name or an inline schema")
	case r.Schema != nil:
		if v.Service.Policy.DisableInline {
			return nil, &Error{Status: http.StatusForbidden, Code: "inline_disabled", Message: "this service only accepts registered operations"}
		}
		spec, l.Operation = *r.Schema, "inline"
	default:
		var ok bool
		if spec, ok = v.Operations[r.Operation]; !ok {
			return nil, fmt.Errorf("operation: %w", domain.ErrNotFound)
		}
		l.Operation = r.Operation
	}
	if r.Timeout < 0 {
		return nil, domain.Invalid("timeout", "must not be negative")
	}
	p := &plan{view: v, stream: r.Stream}
	if p.op, err = e.compiler.Compile(spec); err != nil {
		return nil, err
	}
	if p.stream && p.op.ShapesResponse() {
		return nil, domain.Invalid("stream", "cannot be combined with a response schema or projection")
	}
	if p.call, err = p.op.Prepare(r.Params); err != nil {
		return nil, err
	}
	if err := p.idempotency(r.IdempotencyKey); err != nil {
		return nil, err
	}
	p.repeatable = p.repeatable || p.op.Repeatable()
	policy := v.pool.Policy()
	configured, wanted := policy.Timeout.D(), r.Timeout.D()
	if r.Schema == nil {
		configured = compiler.EffectiveTimeout(configured, p.op.Timeout())
	} else {
		wanted = compiler.EffectiveTimeout(wanted, p.op.Timeout())
	}
	p.timeout = compiler.EffectiveTimeout(configured, wanted)
	p.impatient = p.timeout < configured
	return p, p.checkSize(policy)
}

func (p *plan) checkSize(policy domain.RoutePolicy) error {
	if int64(p.call.BodySize()) > policy.MaxRequestBytes {
		return &Error{
			Status: http.StatusRequestEntityTooLarge, Code: "body_too_large",
			Message: fmt.Sprintf("the body exceeds this service's limit of %d bytes", policy.MaxRequestBytes),
		}
	}
	return nil
}

// idempotency accepts a client's key: it is forwarded, and it vouches that
// sending the request more than once is fine.
func (p *plan) idempotency(key string) error {
	if key == "" {
		return nil
	}
	if !idemKeyRE.MatchString(key) {
		return domain.Invalid("idempotency_key", "must be 1 to 255 visible ASCII characters")
	}
	p.call.SetHeader("Idempotency-Key", key)
	p.repeatable = true
	return nil
}

// Route executes a schema-driven request. The result is a *DispatchResult, or a
// *Stream if r.Stream is set. scope separates clients' idempotency keys.
func (e *Engine) Route(ctx context.Context, tenant, scope string, r Request, l *Labels) (*domain.DispatchResult, *Stream, error) {
	p, err := e.plan(ctx, tenant, r, l)
	if err != nil {
		return nil, nil, err
	}
	if r.Stream {
		s, err := e.open(ctx, p)
		return nil, s, err
	}
	run := func() (*domain.DispatchResult, error) { return e.buffered(ctx, p, r) }
	if r.IdempotencyKey == "" {
		res, err := run()
		return res, nil, err
	}
	enc, err := json.Marshal(struct {
		Operation string
		Schema    *domain.SchemaSpec
		Params    compiler.Params
	}{r.Operation, r.Schema, r.Params})
	if err != nil {
		return nil, nil, domain.Invalid("params", "is not valid JSON")
	}
	res, err := e.idem.do(ctx, idemKey{scope, p.view.Service.ID, r.IdempotencyKey}, sha256.Sum256(enc), run)
	if err != nil {
		return nil, nil, clientGone(ctx, err)
	}
	if res.Replayed {
		res.RequestID = telemetry.RequestID(ctx)
		e.metrics.Replays.WithLabelValues(l.Service).Inc()
	}
	return res, nil, nil
}

func (e *Engine) buffered(ctx context.Context, p *plan, r Request) (*domain.DispatchResult, error) {
	start := time.Now()
	out, err := e.dispatch(ctx, p)
	if err != nil {
		return nil, err
	}
	res := &domain.DispatchResult{
		RequestID: telemetry.RequestID(ctx), Service: p.view.Service.Name, Operation: r.Operation,
		Status: out.status, Headers: out.header, Attempts: out.attempts,
	}
	body := out.body
	if out.status/100 == 2 && p.op.ShapesResponse() {
		if body, err = p.op.Response(body); err != nil {
			return nil, &Error{
				Status: http.StatusBadGateway, Code: "response_mismatch", Attempts: out.attempts,
				Message: "the upstream answered, but not in the expected shape: " + err.Error(),
			}
		}
	}
	setBody(res, body, out.header.Get("Content-Type"))
	res.DurationMS = time.Since(start).Milliseconds()
	return res, nil
}

// setBody embeds JSON as is, text as a JSON string and anything else as base64.
func setBody(res *domain.DispatchResult, body []byte, contentType string) {
	mt, _, _ := mime.ParseMediaType(contentType)
	isJSON := mt == "" || mt == "application/json" || strings.HasSuffix(mt, "+json")
	switch {
	case len(body) == 0:
	case isJSON && json.Valid(body):
		res.Body = body
	case utf8.Valid(body):
		res.Body, _ = json.Marshal(string(body))
	default:
		res.BodyBase64 = body
	}
}

// Passthrough forwards a raw request to a service that allows it. The body has
// been read already, so that the request can move to another key.
func (e *Engine) Passthrough(ctx context.Context, tenant, service, path string, r *http.Request, body []byte, l *Labels) (*Stream, error) {
	v, err := e.resolve(ctx, tenant, service)
	if err != nil {
		return nil, err
	}
	l.Service, l.Operation = v.label, "passthrough"
	policy := v.pool.Policy()
	if !policy.AllowPassthrough {
		return nil, &Error{Status: http.StatusForbidden, Code: "passthrough_disabled", Message: "this service does not allow pass-through requests"}
	}
	p := &plan{view: v, stream: true, timeout: policy.Timeout.D()}
	if p.call, err = compiler.Passthrough(r.Method, path, r.URL.RawQuery, r.Header, body); err != nil {
		return nil, err
	}
	if err := p.checkSize(policy); err != nil {
		return nil, err
	}
	if err := p.idempotency(r.Header.Get("Idempotency-Key")); err != nil {
		return nil, err
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		p.repeatable = true
	}
	return e.open(ctx, p)
}

func (e *Engine) open(ctx context.Context, p *plan) (*Stream, error) {
	out, err := e.dispatch(ctx, p)
	if err != nil {
		return nil, err
	}
	s := &Stream{Status: out.status, Header: out.header, Attempts: out.attempts, Body: out.stream}
	if s.Body == nil {
		s.Body = http.NoBody
	}
	return s, nil
}

// Status describes the runtime condition of a service's keys.
func (e *Engine) Status(ctx context.Context, tenant, service string) ([]balancer.KeyStatus, error) {
	v, err := e.catalog.get(ctx, tenant, service)
	if err != nil {
		return nil, err
	}
	return v.pool.Status(), nil
}

func clientGone(ctx context.Context, err error) error {
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return &Error{Status: StatusClientClosed, Code: "client_closed_request", Message: "the client went away"}
	}
	return err
}

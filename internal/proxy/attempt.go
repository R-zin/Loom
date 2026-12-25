package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/R-zin/Loom/internal/balancer"
	"github.com/R-zin/Loom/internal/compiler"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/telemetry"
)

var (
	errTimeout       = errors.New("timed out")
	errTooLarge      = errors.New("response too large")
	errBadCredential = errors.New("credential cannot be used")
)

// maxErrorBody caps what is kept of a 5xx or 429 response; the rest is cut off.
const maxErrorBody = 1 << 20

// attempt is one upstream try and what it produced.
type attempt struct {
	record   domain.Attempt
	endpoint string
	result   balancer.Result
	unsent   bool // failed before the request can have reached the upstream

	status int // zero if there was no response
	header http.Header
	body   []byte
	stream io.ReadCloser // replaces body for a successful streaming attempt
	err    error
}

// attempt sends the request once, using lease. It returns when the response is
// complete or, when streaming, once its headers are in. ctx ends the attempt
// until then; after that only client does.
func (e *Engine) attempt(ctx, client context.Context, p *plan, policy domain.RoutePolicy, lease *balancer.Lease, hedged bool) *attempt {
	start := time.Now()
	spanCtx, span := telemetry.Tracer().Start(client, "upstream "+p.view.Service.Name, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("loom.service", p.view.label), attribute.String("loom.key_id", lease.Key.ID), attribute.Bool("loom.hedged", hedged)))
	actx, cancel := context.WithCancelCause(spanCtx)
	unlink := context.AfterFunc(ctx, func() { cancel(context.Cause(ctx)) })
	watchdog := time.AfterFunc(policy.AttemptTimeout.D(), func() { cancel(errTimeout) })

	a := &attempt{endpoint: lease.Endpoint, record: domain.Attempt{KeyID: lease.Key.ID, Hedged: hedged}}
	e.exchange(actx, p, policy, lease, a)
	if a.err != nil && a.result.Outcome == balancer.Failure {
		fair := !p.impatient && time.Since(start) >= policy.AttemptTimeout.D()/2
		a.result.Outcome, a.err = blame(ctx, client, actx, fair, a.err)
	}
	if a.stream != nil && !unlink() {
		_ = a.stream.Close() // lost the race against the end of ctx
		a.stream, a.result.Outcome = nil, balancer.Canceled
	}
	if a.stream != nil {
		watchdog.Stop()
		a.stream = &streamBody{
			body: a.stream, watchdog: watchdog, idle: policy.AttemptTimeout.D(), cancel: cancel, client: client,
			settle: lease.Done, result: a.result,
		}
	} else {
		watchdog.Stop()
		unlink()
		cancel(nil)
		lease.Done(a.result)
	}

	elapsed := time.Since(start)
	a.record.Status, a.record.Outcome, a.record.DurationMS = a.status, a.result.Outcome.String(), elapsed.Milliseconds()
	e.metrics.Attempts.WithLabelValues(p.view.label, a.record.Outcome).Inc()
	if a.result.Outcome != balancer.Canceled {
		e.metrics.UpstreamDuration.WithLabelValues(p.view.label).Observe(elapsed.Seconds())
	}
	if a.result.Outcome == balancer.RateLimited {
		e.metrics.RateLimited.WithLabelValues(p.view.label, lease.Key.ID).Inc()
	}
	span.SetAttributes(attribute.Int("http.response.status_code", a.status), attribute.String("loom.outcome", a.record.Outcome))
	if a.result.Outcome != balancer.Success && a.result.Outcome != balancer.Canceled {
		span.SetStatus(codes.Error, a.record.Outcome)
		e.log.WarnContext(spanCtx, "upstream attempt failed", "service", p.view.label, "key_id", lease.Key.ID,
			"outcome", a.record.Outcome, "status", a.status, "duration_ms", a.record.DurationMS, "error", a.err)
	}
	span.End()
	return a
}

// exchange fills in a. Transport errors are provisionally marked Failure.
func (e *Engine) exchange(ctx context.Context, p *plan, policy domain.RoutePolicy, lease *balancer.Lease, a *attempt) {
	auth := p.view.Service.Auth
	if lease.Key.Auth != nil {
		auth = *lease.Key.Auth
	}
	creds, err := e.reg.OpenKey(lease.Key)
	var req *http.Request
	if err == nil {
		req, err = p.call.Build(ctx, compiler.Target{BaseURL: lease.Endpoint, Auth: auth, Secret: creds.Secret, Headers: creds.Headers})
	}
	if err != nil {
		// Treated like a rejection, so the pool moves on and quarantines the key.
		a.result.Outcome, a.unsent, a.err = balancer.AuthFailed, true, errors.Join(errBadCredential, err)
		return
	}
	resp, err := e.transport.RoundTrip(req)
	if err != nil {
		op, ok := errors.AsType[*net.OpError](err)
		a.result.Outcome, a.err, a.unsent = balancer.Failure, err, ok && op.Op == "dial"
		return
	}
	scrub := newScrubber(auth, creds)
	a.status, a.header = resp.StatusCode, scrub.headers(resp.Header)
	a.result = balancer.Classify(resp.StatusCode, resp.Header, time.Now())
	if a.result.Outcome == balancer.Success && p.stream {
		a.stream = struct {
			io.Reader
			io.Closer
		}{scrub.reader(resp.Body), resp.Body}
		return
	}
	defer func() { _ = resp.Body.Close() }()
	limit := policy.MaxResponseBytes
	if a.result.Outcome != balancer.Success {
		limit = min(limit, maxErrorBody)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	switch {
	case int64(len(body)) > limit && a.result.Outcome == balancer.Success:
		a.err = errTooLarge // the key did its job, so the result stands
		return
	case int64(len(body)) > limit:
		body = body[:limit]
	case err != nil && a.result.Outcome == balancer.Success:
		a.status, a.header, a.err, a.result = 0, nil, err, balancer.Result{Outcome: balancer.Failure}
		return
	}
	a.body = scrub.bytes(body)
}

// blame decides whether a transport error is the upstream's fault. It is not if
// the client left, a hedge won, or the overall deadline did not give this attempt
// a fair chance: it was cut short by the client, who could otherwise open
// circuits at will, or mostly used up by earlier attempts.
func blame(ctx, client, attempt context.Context, fair bool, err error) (balancer.Outcome, error) {
	switch {
	case client.Err() != nil:
		return balancer.Canceled, client.Err()
	case errors.Is(context.Cause(attempt), errTimeout):
		return balancer.Failure, errTimeout
	case errors.Is(ctx.Err(), context.DeadlineExceeded) && fair:
		return balancer.Failure, errTimeout
	case ctx.Err() != nil:
		return balancer.Canceled, ctx.Err()
	}
	return balancer.Failure, err
}

// streamBody relays a response body and reports the attempt's result when it
// ends. The watchdog only runs while waiting for the upstream, so that a slow
// client is not mistaken for a stalled upstream.
type streamBody struct {
	body     io.ReadCloser
	watchdog *time.Timer
	idle     time.Duration
	cancel   context.CancelCauseFunc
	client   context.Context //nolint:containedctx // tells a client abort from an upstream failure
	settle   func(balancer.Result)
	result   balancer.Result
	once     sync.Once
}

func (s *streamBody) finish(r balancer.Result) { s.once.Do(func() { s.settle(r) }) }

func (s *streamBody) Read(p []byte) (int, error) {
	s.watchdog.Reset(s.idle)
	n, err := s.body.Read(p)
	s.watchdog.Stop()
	switch {
	case errors.Is(err, io.EOF):
		s.finish(s.result)
	case err != nil && s.client.Err() == nil:
		s.finish(balancer.Result{Outcome: balancer.Failure})
	}
	return n, err
}

func (s *streamBody) Close() error {
	err := s.body.Close()
	s.watchdog.Stop()
	s.finish(balancer.Result{Outcome: balancer.Canceled}) // no effect after a complete read
	s.cancel(nil)
	return err
}

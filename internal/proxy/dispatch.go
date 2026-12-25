package proxy

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"slices"
	"time"

	"github.com/R-zin/Loom/internal/balancer"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/egress"
)

const (
	backoffBase = 50 * time.Millisecond
	backoffMax  = time.Second
)

// outcome is the upstream response that settles a request. Its body is either
// buffered or, for streaming plans, still open.
type outcome struct {
	status   int
	header   http.Header
	body     []byte
	stream   io.ReadCloser
	attempts []domain.Attempt
}

// dispatch runs attempts until one settles the request.
//
//   - A rate-limited or rejected key is replaced by another. The upstream did
//     not process the request, so this is always safe, and it does not count
//     towards MaxAttempts.
//   - Failures (5xx, network) are retried up to MaxAttempts, but only if the
//     request may be repeated or was never sent.
//   - A slow, repeatable request may be hedged; the first good answer wins.
func (e *Engine) dispatch(client context.Context, p *plan) (*outcome, error) {
	pool, policy := p.view.pool, p.view.pool.Policy()
	// ctx covers everything up to the response headers, or the whole body if it
	// is buffered. Attempts end with it, so returning cancels the losers; only a
	// stream whose headers have arrived outlives it.
	ctx, done := context.WithTimeout(client, p.timeout)
	defer done()

	var (
		maxSwitches = pool.Size()
		results     = make(chan *attempt, policy.MaxAttempts+maxSwitches+policy.Hedge.Max+1)
		running     int
		opts        balancer.Options
		attempts    []domain.Attempt
		failures    int
		switches    int
		last        *attempt // most recent bad answer, for when nothing better comes
		hedges      int
		hedge       <-chan time.Time
	)
	if p.repeatable && policy.Hedge.Delay > 0 {
		hedges = policy.Hedge.Max
	}
	launch := func(hedged bool) error {
		o := opts
		if hedged { // never wait, and never double up on a slow key
			o.NoWait, o.Exclude = true, slices.Concat(opts.Exclude, opts.Avoid)
		}
		lease, err := pool.Acquire(ctx, o)
		if err != nil {
			return err
		}
		if hedged {
			e.metrics.Hedges.WithLabelValues(p.view.label).Inc()
		}
		opts.Avoid = append(opts.Avoid, lease.Key.ID)
		running++
		go func() { results <- e.attempt(ctx, client, p, policy, lease, hedged) }()
		if hedges > 0 {
			hedge = time.After(policy.Hedge.Delay.D())
		}
		return nil
	}
	defer func() {
		go func(n int) { // losers may have opened a stream just before the end
			for range n {
				if a := <-results; a.stream != nil {
					_ = a.stream.Close()
				}
			}
		}(running)
	}()

	if err := launch(false); err != nil {
		return nil, unavailable(client, err, nil, nil)
	}
	for {
		var a *attempt
		select {
		case a = <-results:
			running--
		case <-hedge:
			hedge = nil
			hedges--
			_ = launch(true) // having no spare key is not a failure
			continue
		case <-ctx.Done():
			return nil, unavailable(client, ctx.Err(), last, attempts)
		}
		attempts = append(attempts, a.record)

		retry := false
		switch a.result.Outcome {
		case balancer.Success:
			if errors.Is(a.err, errTooLarge) {
				return nil, &Error{
					Status: http.StatusBadGateway, Code: "response_too_large", Attempts: attempts,
					Message: "the upstream response exceeds this service's size limit",
				}
			}
			return a.outcome(attempts), nil
		case balancer.RateLimited:
			switches++
			retry = switches <= maxSwitches
		case balancer.AuthFailed:
			switches++
			retry = switches <= maxSwitches
			opts.Exclude = append(opts.Exclude, a.record.KeyID)
		case balancer.Failure:
			failures++
			retry = failures < policy.MaxAttempts && (p.repeatable || a.unsent)
			opts.Avoid = append(opts.Avoid, a.endpoint)
		case balancer.Canceled: // only happens when ctx is over
			return nil, unavailable(client, ctx.Err(), last, attempts)
		}
		last = a
		if running > 0 {
			continue // a hedge may still succeed
		}
		if !retry {
			return settle(last, attempts)
		}
		if a.result.Outcome == balancer.Failure && !sleep(ctx, failures) {
			return nil, unavailable(client, ctx.Err(), last, attempts)
		}
		if err := launch(false); err != nil {
			if a.result.Outcome == balancer.Failure && ctx.Err() == nil {
				return settle(last, attempts) // the failure says more than "no key left"
			}
			return nil, unavailable(client, err, last, attempts)
		}
	}
}

func (a *attempt) outcome(attempts []domain.Attempt) *outcome {
	return &outcome{status: a.status, header: a.header, body: a.body, stream: a.stream, attempts: attempts}
}

// settle turns a final bad attempt into the answer: a 5xx is passed on as is,
// everything else becomes an error of Loom's own.
func settle(last *attempt, attempts []domain.Attempt) (*outcome, error) {
	err := &Error{Status: http.StatusBadGateway, Attempts: attempts}
	switch {
	case last.result.Outcome == balancer.RateLimited:
		err.Status, err.Code, err.RetryAfter = http.StatusTooManyRequests, "rate_limited", last.result.RetryAfter
		err.Message = "every key was refused by the upstream's rate limit"
	case last.result.Outcome == balancer.AuthFailed:
		err.Code, err.Message = "credentials_rejected", "the upstream rejected every configured key"
	case last.status != 0:
		return last.outcome(attempts), nil
	case errors.Is(last.err, egress.ErrBlocked):
		err.Code, err.Message = "egress_blocked", "the upstream's address is not allowed by the egress policy"
	case errors.Is(last.err, errTimeout):
		err.Status, err.Code, err.Message = http.StatusGatewayTimeout, "upstream_timeout", "the upstream did not answer in time"
	default:
		err.Code, err.Message = "upstream_unreachable", "the upstream could not be reached or dropped the connection"
	}
	return nil, err
}

// unavailable explains why no attempt could be made or finished.
func unavailable(client context.Context, cause error, last *attempt, attempts []domain.Attempt) error {
	if client.Err() != nil && errors.Is(client.Err(), context.Canceled) {
		return clientGone(client, client.Err())
	}
	ue, ok := errors.AsType[*balancer.UnavailableError](cause)
	if !ok {
		return &Error{Status: http.StatusGatewayTimeout, Code: "upstream_timeout", Message: "the request did not complete in time", Attempts: attempts}
	}
	err := &Error{Status: http.StatusServiceUnavailable, RetryAfter: ue.RetryAfter, Attempts: attempts}
	switch {
	case ue.Keys == 0:
		err.Code, err.Message = "no_keys", "the service has no usable key"
	case ue.RateLimited:
		err.Status, err.Code = http.StatusTooManyRequests, "rate_limited"
		err.Message = "all keys are at their limit or cooling down"
	case last != nil && last.result.Outcome == balancer.AuthFailed:
		_, authErr := settle(last, attempts)
		return authErr
	default:
		err.Code, err.Message = "upstream_unavailable", "the upstream is failing; requests are paused until it recovers"
	}
	return err
}

// sleep backs off after the nth failure, with jitter so that clients which
// failed together do not return together. It reports false if ctx ended first.
func sleep(ctx context.Context, n int) bool {
	d := min(backoffBase<<min(n-1, 10), backoffMax)
	d = d/2 + rand.N(d/2+1) //nolint:gosec // jitter needs no secrecy
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

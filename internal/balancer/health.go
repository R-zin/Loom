package balancer

import (
	"sync"
	"time"

	"github.com/R-zin/Loom/internal/domain"
)

// breaker opens after a run of failures. Once its rest period is over it lets a
// single probe through, whose fate decides between closing and a longer rest.
type breaker struct {
	mu       sync.Mutex
	failures int
	open     bool
	until    time.Time
	rest     time.Duration
	probing  bool
}

// ready reports whether a request may pass. If not, it may after the returned
// time, or once the running probe ends if that time is zero.
func (b *breaker) ready(now time.Time) (bool, time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case !b.open:
		return true, time.Time{}
	case now.Before(b.until):
		return false, b.until
	default:
		return !b.probing, time.Time{}
	}
}

// admit is ready plus claiming the probe slot when half-open.
func (b *breaker) admit(now time.Time) (ok, probe bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.open {
		return true, false
	}
	if now.Before(b.until) || b.probing {
		return false, false
	}
	b.probing = true
	return true, true
}

// settle records a result. While open only the probe's result counts: the rest
// were sent before the breaker opened. If this result opens the breaker, settle
// returns for how long.
func (b *breaker) settle(now time.Time, probe bool, o Outcome, threshold int, p domain.BreakerPolicy) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if probe {
		b.probing = false
	}
	switch {
	case o == Canceled || (b.open && !probe):
		return 0
	case o != Failure: // the upstream is alive, whatever it answered
		b.open, b.failures, b.rest = false, 0, 0
		return 0
	case probe:
		b.rest = min(2*b.rest, p.MaxOpenFor.D())
	default:
		if b.failures++; b.failures < threshold {
			return 0
		}
		b.rest = p.OpenFor.D()
	}
	b.open, b.until = true, now.Add(b.rest)
	return b.rest
}

// Reasons a key is taken out of rotation.
const (
	ReasonRateLimited = "rate_limited"
	ReasonExhausted   = "quota_exhausted" // the provider announced it in advance
	ReasonUnavailable = "unavailable"     // a 5xx with Retry-After
	ReasonAuth        = "auth_rejected"
	ReasonBreaker     = "circuit_open"
)

// cooldown keeps a key out of rotation after the provider refused it.
type cooldown struct {
	mu         sync.Mutex
	until      time.Time
	reason     string
	limited    int // consecutive 429s
	lastLimit  time.Time
	authFailed int // consecutive 401s
	health     float64
}

func newCooldown() *cooldown { return &cooldown{health: 1} }

func (c *cooldown) state(now time.Time) (until time.Time, reason string, health float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Before(c.until) {
		return c.until, c.reason, c.health
	}
	return time.Time{}, "", c.health
}

// settle records a result for a request sent at sent. It returns how long the
// key was newly benched for, and why.
func (c *cooldown) settle(now, sent time.Time, r Result, p domain.CooldownPolicy) (time.Duration, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch r.Outcome {
	case Canceled:
		return 0, ""
	case RateLimited:
		c.health *= 0.5
		// Requests that were already under way when the limit hit say nothing new.
		if !sent.Before(c.lastLimit) {
			c.limited++
			c.lastLimit = now
		}
		d := r.RetryAfter
		if d <= 0 {
			d = p.Default.D()
			for i := 1; i < c.limited && d < p.Max.D(); i++ {
				d *= 2
			}
		}
		return c.bench(now, min(d, p.Max.D()), ReasonRateLimited)
	case AuthFailed:
		if c.authFailed++; c.authFailed < p.AuthFailures {
			return 0, ""
		}
		return c.bench(now, p.AuthQuarantine.D(), ReasonAuth)
	case Failure:
		c.health *= 0.5
		if r.RetryAfter > 0 {
			return c.bench(now, min(r.RetryAfter, p.Max.D()), ReasonUnavailable)
		}
		return 0, ""
	default:
		c.health += (1 - c.health) * 0.3
		c.authFailed = 0
		if !sent.Before(c.lastLimit) {
			c.limited = 0
		}
		if r.RetryAfter > 0 {
			return c.bench(now, min(r.RetryAfter, p.Max.D()), ReasonExhausted)
		}
		return 0, ""
	}
}

// bench only ever extends a cooldown: a late answer must not cut one short.
func (c *cooldown) bench(now time.Time, d time.Duration, reason string) (time.Duration, string) {
	until := now.Add(d)
	if !until.After(c.until) {
		return 0, ""
	}
	c.until, c.reason = until, reason
	return d, reason
}

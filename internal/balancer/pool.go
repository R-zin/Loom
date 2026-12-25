// Package balancer decides which key serves which request. It spreads load,
// paces keys to their quota, rests keys the provider has refused and cuts off
// failing endpoints, so that one exhausted key does not fail a caller.
//
// All state lives in this process. Replicas learn about limits independently.
package balancer

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/R-zin/Loom/internal/domain"
)

// UnavailableError means that no key could take the request in time.
type UnavailableError struct {
	// RetryAfter is when a key should be available again; zero if unknown.
	RetryAfter time.Duration
	// Keys is the number of enabled, unexpired keys. If it is zero, waiting is futile.
	Keys int
	// RateLimited tells quotas and cooldowns apart from failing upstreams.
	RateLimited bool

	release bool // a finishing request may free a key at any moment
	pending bool // waiting can help at all
	raced   bool // lost every candidate to concurrent requests
}

func (e *UnavailableError) Error() string {
	if e.Keys == 0 {
		return "no usable key is configured"
	}
	return fmt.Sprintf("all %d keys are busy, cooling down or rate limited", e.Keys)
}

// Event reports that a key or endpoint was taken out of rotation.
type Event struct {
	KeyID    string
	Endpoint string // set instead of KeyID when an endpoint's circuit opened
	Reason   string
	For      time.Duration
}

// Pool schedules requests over one service's keys. It is safe for concurrent use.
type Pool struct {
	onEvent func(Event)
	update  sync.Mutex // serializes Update
	state   atomic.Pointer[state]
	wake    atomic.Pointer[chan struct{}] // closed when capacity may have appeared
}

// state is immutable; Update replaces it as a whole. What must survive an
// update sits behind the pointers.
type state struct {
	policy    domain.RoutePolicy
	limit     *GCRA
	selector  Selector
	members   []*member
	endpoints map[string]*breaker
}

type member struct {
	key      domain.KeyCredential
	endpoint string
	limit    *GCRA
	inFlight *atomic.Int64
	cooldown *cooldown
	breaker  *breaker
	upstream *breaker // shared by all keys on the endpoint
}

// NewPool returns an empty pool; call Update to fill it. onEvent may be nil.
func NewPool(onEvent func(Event)) *Pool {
	if onEvent == nil {
		onEvent = func(Event) {}
	}
	p := &Pool{onEvent: onEvent}
	p.state.Store(&state{policy: domain.RoutePolicy{}.WithDefaults(), selector: &roundRobin{}})
	return p
}

// Update applies a new configuration. Runtime state carries over for keys that
// are still present, except that rotating a secret gives its key a clean record.
func (p *Pool) Update(svc domain.Service, keys []domain.KeyCredential) error {
	p.update.Lock()
	defer p.update.Unlock()
	now, old := time.Now(), p.state.Load()
	next := &state{policy: svc.Policy.WithDefaults(), limit: old.limit, selector: old.selector, endpoints: map[string]*breaker{}}
	if !sameLimit(old.policy.RateLimit, next.policy.RateLimit) {
		next.limit = NewGCRA(next.policy.RateLimit, now)
	}
	if old.policy.Strategy != next.policy.Strategy {
		var err error
		if next.selector, err = NewSelector(next.policy.Strategy); err != nil {
			return err
		}
	}
	previous := make(map[string]*member, len(old.members))
	for _, m := range old.members {
		previous[m.key.ID] = m
	}
	for _, k := range keys {
		m := &member{key: k.Clone(), endpoint: k.BaseURL}
		if m.endpoint == "" {
			m.endpoint = svc.BaseURL
		}
		prev := previous[k.ID]
		if prev != nil {
			m.limit, m.inFlight = prev.limit, prev.inFlight
		} else {
			m.inFlight = &atomic.Int64{}
		}
		if prev == nil || !sameLimit(prev.key.Quota.RateLimit, k.Quota.RateLimit) {
			m.limit = NewGCRA(k.Quota.RateLimit, now)
		}
		if prev != nil && prev.key.SecretVersion == k.SecretVersion {
			m.cooldown, m.breaker = prev.cooldown, prev.breaker
		} else {
			m.cooldown, m.breaker = newCooldown(), &breaker{}
		}
		if next.endpoints[m.endpoint] == nil {
			if next.endpoints[m.endpoint] = old.endpoints[m.endpoint]; next.endpoints[m.endpoint] == nil {
				next.endpoints[m.endpoint] = &breaker{}
			}
		}
		m.upstream = next.endpoints[m.endpoint]
		next.members = append(next.members, m)
	}
	p.state.Store(next)
	p.notify()
	return nil
}

func sameLimit(a, b *domain.RateLimit) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

// Options steer a single Acquire.
type Options struct {
	// Exclude lists key IDs that must not be used.
	Exclude []string
	// Avoid lists key IDs and endpoints to use only if nothing else is ready.
	Avoid []string
	// NoWait fails at once instead of queueing for up to the policy's MaxWait.
	NoWait bool
}

// Lease is the right to send one request with Key. Done must be called.
type Lease struct {
	Key      domain.KeyCredential // shared; do not modify
	Endpoint string

	pool                    *Pool
	policy                  *domain.RoutePolicy
	m                       *member
	sent                    time.Time
	keyProbe, endpointProbe bool
	once                    sync.Once
}

// Policy returns the pool's effective policy.
func (p *Pool) Policy() domain.RoutePolicy { return p.state.Load().policy }

// Size returns the number of keys, usable or not.
func (p *Pool) Size() int { return len(p.state.Load().members) }

// Acquire picks a key for one attempt, queueing if the policy allows it. The
// error is an *UnavailableError or the context's.
func (p *Pool) Acquire(ctx context.Context, o Options) (*Lease, error) {
	start := time.Now()
	for races := 0; ; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Subscribe before looking, so a release in between is not missed.
		wake := p.subscribe()
		now := time.Now()
		st := p.state.Load()
		lease, retry := p.try(st, now, o)
		if lease != nil {
			return lease, nil
		}
		if retry.raced && races < 3 {
			races++
			continue
		}
		left := st.policy.MaxWait.D() - now.Sub(start)
		if o.NoWait || !retry.pending || left <= 0 || (retry.RetryAfter > left && !retry.release) {
			return nil, retry
		}
		wait := left
		if retry.RetryAfter > 0 {
			wait = min(wait, retry.RetryAfter)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (p *Pool) subscribe() <-chan struct{} {
	for {
		if ch := p.wake.Load(); ch != nil {
			return *ch
		}
		ch := make(chan struct{})
		if p.wake.CompareAndSwap(nil, &ch) {
			return ch
		}
	}
}

func (p *Pool) notify() {
	if p.wake.Load() != nil {
		if ch := p.wake.Swap(nil); ch != nil {
			close(*ch)
		}
	}
}

// availability of a member at one instant.
type availability struct {
	usable bool // enabled and unexpired
	ready  bool
	state  string
	at     time.Time // when to look again; zero if that depends on a release
}

func (m *member) availability(now time.Time) availability {
	a := availability{usable: true}
	if m.key.Status != domain.StatusActive {
		return availability{state: "disabled"}
	}
	if m.key.ExpiresAt != nil && !now.Before(*m.key.ExpiresAt) {
		return availability{state: "expired"}
	}
	// The key is blocked until the last of its obstacles is gone.
	block := func(state string, at time.Time) {
		if a.state == "" {
			a.state = state
		}
		if at.After(a.at) {
			a.at = at
		}
	}
	if until, reason, _ := m.cooldown.state(now); !until.IsZero() {
		block(reason, until)
	}
	for _, b := range []*breaker{m.breaker, m.upstream} {
		if ok, at := b.ready(now); !ok {
			block(ReasonBreaker, at)
		}
	}
	if wait := m.limit.Wait(now); wait > 0 {
		block("throttled", now.Add(wait))
	}
	if limit := m.key.Quota.MaxInFlight; limit > 0 && m.inFlight.Load() >= int64(limit) {
		block("busy", time.Time{})
	}
	if a.state == "" {
		a.ready, a.state = true, "ready"
	}
	return a
}

// try makes one non-blocking pass.
func (p *Pool) try(st *state, now time.Time, o Options) (*Lease, *UnavailableError) {
	fail := &UnavailableError{}
	var soonest time.Time
	// Candidates come in tiers: fresh keys on fresh endpoints, fresh keys,
	// and finally anything that is ready.
	var tiers [3][]*member
	for _, m := range st.members {
		a := m.availability(now)
		if !a.usable {
			continue
		}
		fail.Keys++
		if slices.Contains(o.Exclude, m.key.ID) {
			continue
		}
		fail.pending = true
		if !a.ready {
			if a.state != ReasonBreaker && a.state != ReasonUnavailable && a.state != ReasonAuth {
				fail.RateLimited = true
			}
			if a.at.IsZero() {
				fail.release = true
			} else if soonest.IsZero() || a.at.Before(soonest) {
				soonest = a.at
			}
			continue
		}
		tier := 0
		if slices.Contains(o.Avoid, m.key.ID) {
			tier = 2
		} else if slices.Contains(o.Avoid, m.endpoint) {
			tier = 1
		}
		tiers[tier] = append(tiers[tier], m)
	}
	if len(tiers[0])+len(tiers[1])+len(tiers[2]) > 0 {
		if !st.limit.Take(now) {
			fail.RetryAfter, fail.RateLimited = max(st.limit.Wait(now), 1), true
			return nil, fail
		}
		for _, members := range tiers {
			if lease := p.reserve(st, now, members); lease != nil {
				return lease, nil
			}
		}
		st.limit.Refund()
		fail.raced, fail.release = true, true
		return nil, fail
	}
	if !soonest.IsZero() {
		fail.RetryAfter = soonest.Sub(now)
	}
	return nil, fail
}

func (p *Pool) reserve(st *state, now time.Time, members []*member) *Lease {
	if len(members) == 0 {
		return nil
	}
	cands := make([]Candidate, len(members))
	for i, m := range members {
		_, _, health := m.cooldown.state(now)
		cands[i] = Candidate{m.key.ID, m.key.Weight, m.inFlight.Load(), health, m.limit.Headroom(now)}
	}
	for len(members) > 0 {
		i := st.selector.Select(cands)
		if lease := p.claim(st, now, members[i]); lease != nil {
			return lease
		}
		members, cands = slices.Delete(members, i, i+1), slices.Delete(cands, i, i+1)
	}
	return nil
}

// claim takes every resource the attempt needs, or none.
func (p *Pool) claim(st *state, now time.Time, m *member) *Lease {
	if n := m.inFlight.Add(1); m.key.Quota.MaxInFlight > 0 && n > int64(m.key.Quota.MaxInFlight) {
		m.inFlight.Add(-1)
		return nil
	}
	if !m.limit.Take(now) {
		m.inFlight.Add(-1)
		return nil
	}
	ok, keyProbe := m.breaker.admit(now)
	if ok {
		var endpointProbe bool
		if ok, endpointProbe = m.upstream.admit(now); ok {
			return &Lease{
				Key: m.key, Endpoint: m.endpoint, pool: p, policy: &st.policy, m: m,
				sent: now, keyProbe: keyProbe, endpointProbe: endpointProbe,
			}
		}
		m.breaker.settle(now, keyProbe, Canceled, 0, st.policy.Breaker)
	}
	m.limit.Refund()
	m.inFlight.Add(-1)
	return nil
}

// Done releases the key and feeds the result back into scheduling. Only the
// first call counts.
func (l *Lease) Done(r Result) {
	l.once.Do(func() {
		now, m := time.Now(), l.m
		if d, reason := m.cooldown.settle(now, l.sent, r, l.policy.Cooldown); d > 0 {
			l.pool.onEvent(Event{KeyID: m.key.ID, Reason: reason, For: d})
		}
		if d := m.breaker.settle(now, l.keyProbe, r.Outcome, l.policy.Breaker.KeyFailures, l.policy.Breaker); d > 0 {
			l.pool.onEvent(Event{KeyID: m.key.ID, Reason: ReasonBreaker, For: d})
		}
		if d := m.upstream.settle(now, l.endpointProbe, r.Outcome, l.policy.Breaker.EndpointFailures, l.policy.Breaker); d > 0 {
			l.pool.onEvent(Event{Endpoint: m.endpoint, Reason: ReasonBreaker, For: d})
		}
		m.inFlight.Add(-1) // last, so that nobody gets the slot of a key that just failed
		l.pool.notify()
	})
}

// KeyStatus is a key's runtime condition.
type KeyStatus struct {
	KeyID    string     `json:"key_id"`
	Label    string     `json:"label"`
	State    string     `json:"state"` // "ready" or what keeps the key out of rotation
	Until    *time.Time `json:"until,omitempty"`
	InFlight int64      `json:"in_flight"`
	Health   float64    `json:"health"`
	Headroom float64    `json:"headroom"`
}

// Status describes every key at this moment.
func (p *Pool) Status() []KeyStatus {
	now, st := time.Now(), p.state.Load()
	out := make([]KeyStatus, len(st.members))
	for i, m := range st.members {
		a := m.availability(now)
		_, _, health := m.cooldown.state(now)
		out[i] = KeyStatus{
			KeyID: m.key.ID, Label: m.key.Label, State: a.state,
			InFlight: m.inFlight.Load(), Health: health, Headroom: m.limit.Headroom(now),
		}
		if !a.at.IsZero() {
			out[i].Until = &a.at
		}
	}
	return out
}

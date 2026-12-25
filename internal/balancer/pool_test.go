package balancer

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/R-zin/Loom/internal/domain"
)

const seconds = domain.Duration(time.Second)

func newPool(t *testing.T, policy domain.RoutePolicy, keys ...domain.KeyCredential) *Pool {
	t.Helper()
	p := NewPool(nil)
	if err := p.Update(domain.Service{BaseURL: "https://a.test", Policy: policy}, keys); err != nil {
		t.Fatal(err)
	}
	return p
}

func testKey(id string, mutate ...func(*domain.KeyCredential)) domain.KeyCredential {
	k := domain.KeyCredential{ID: id, Label: id, Weight: 1, Status: domain.StatusActive, SecretVersion: 1}
	for _, f := range mutate {
		f(&k)
	}
	return k
}

func acquire(t *testing.T, p *Pool, o Options) *Lease {
	t.Helper()
	l, err := p.Acquire(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func unavailable(t *testing.T, p *Pool, o Options) *UnavailableError {
	t.Helper()
	l, err := p.Acquire(t.Context(), o)
	ue, ok := errors.AsType[*UnavailableError](err)
	if !ok {
		t.Fatalf("lease %v, err %v; want UnavailableError", l, err)
	}
	return ue
}

func TestPoolSkipsUnusableKeys(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	p := newPool(t, domain.RoutePolicy{},
		testKey("off", func(k *domain.KeyCredential) { k.Status = domain.StatusDisabled }),
		testKey("old", func(k *domain.KeyCredential) { k.ExpiresAt = &past }),
		testKey("good"))
	for range 5 {
		l := acquire(t, p, Options{})
		if l.Key.ID != "good" {
			t.Fatalf("got %s", l.Key.ID)
		}
		l.Done(Result{})
	}
	if ue := unavailable(t, p, Options{Exclude: []string{"good"}}); ue.Keys != 1 {
		t.Errorf("keys = %d", ue.Keys)
	}
	if ue := unavailable(t, newPool(t, domain.RoutePolicy{}), Options{}); ue.Keys != 0 {
		t.Errorf("keys = %d", ue.Keys)
	}
}

func TestPoolAvoidPrefersOtherEndpoint(t *testing.T) {
	onB := func(k *domain.KeyCredential) { k.BaseURL = "https://b.test" }
	p := newPool(t, domain.RoutePolicy{}, testKey("a1"), testKey("a2"), testKey("b1", onB))
	avoid := []string{"a1", "https://a.test"}
	for range 4 {
		l := acquire(t, p, Options{Avoid: avoid})
		if l.Key.ID != "b1" {
			t.Fatalf("got %s, want the key on the other endpoint", l.Key.ID)
		}
		l.Done(Result{})
	}
	l := acquire(t, p, Options{Avoid: avoid, Exclude: []string{"b1"}})
	if l.Key.ID != "a2" {
		t.Fatalf("got %s, want the untried key", l.Key.ID)
	}
	l.Done(Result{})
	// Avoided keys still beat failing.
	l = acquire(t, p, Options{Avoid: avoid, Exclude: []string{"b1", "a2"}})
	if l.Key.ID != "a1" {
		t.Fatalf("got %s", l.Key.ID)
	}
	l.Done(Result{})
}

func TestPoolQueuesForCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPool(t, domain.RoutePolicy{MaxWait: 10 * seconds}, testKey("a"))
		acquire(t, p, Options{}).Done(Result{RateLimited, 4 * time.Second})
		if ue := unavailable(t, p, Options{NoWait: true}); ue.RetryAfter != 4*time.Second {
			t.Errorf("RetryAfter = %s", ue.RetryAfter)
		}
		start := time.Now()
		acquire(t, p, Options{}).Done(Result{RateLimited, 30 * time.Second})
		if d := time.Since(start); d != 4*time.Second {
			t.Errorf("waited %s, want 4s", d)
		}
		// Too far away: fail at once instead of wasting the caller's time.
		start = time.Now()
		if ue := unavailable(t, p, Options{}); ue.RetryAfter != 30*time.Second || time.Since(start) != 0 {
			t.Errorf("RetryAfter %s after waiting %s", ue.RetryAfter, time.Since(start))
		}
	})
}

func TestPoolQueuesForRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		one := func(k *domain.KeyCredential) { k.Quota.MaxInFlight = 1 }
		p := newPool(t, domain.RoutePolicy{MaxWait: 10 * seconds}, testKey("busy", one), testKey("cold"))
		held := acquire(t, p, Options{Exclude: []string{"cold"}})
		acquire(t, p, Options{}).Done(Result{RateLimited, time.Hour})
		// One key is benched for an hour, but the other may be released any time.
		go func() { time.Sleep(3 * time.Second); held.Done(Result{}) }()
		start := time.Now()
		l := acquire(t, p, Options{})
		if d := time.Since(start); l.Key.ID != "busy" || d != 3*time.Second {
			t.Errorf("got %s after %s", l.Key.ID, d)
		}
		start = time.Now()
		_ = unavailable(t, p, Options{})
		if d := time.Since(start); d != 10*time.Second {
			t.Errorf("gave up after %s, want MaxWait", d)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := p.Acquire(ctx, Options{}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v", err)
		}
		l.Done(Result{})
	})
}

func TestPoolUpdateKeepsRuntimeState(t *testing.T) {
	p := newPool(t, domain.RoutePolicy{}, testKey("a"), testKey("b"))
	acquire(t, p, Options{Exclude: []string{"b"}}).Done(Result{RateLimited, time.Hour})
	svc := domain.Service{BaseURL: "https://a.test"}
	state := func() string { return p.Status()[0].State }

	if err := p.Update(svc, []domain.KeyCredential{testKey("a", func(k *domain.KeyCredential) { k.Weight = 9 }), testKey("c")}); err != nil {
		t.Fatal(err)
	}
	if state() != ReasonRateLimited || p.Size() != 2 {
		t.Fatalf("a metadata edit must not lift a cooldown: %+v", p.Status())
	}
	if err := p.Update(svc, []domain.KeyCredential{testKey("a", func(k *domain.KeyCredential) { k.SecretVersion = 2 })}); err != nil {
		t.Fatal(err)
	}
	if state() != "ready" {
		t.Fatalf("a rotated key should start fresh, is %s", state())
	}
}

func TestLeaseDoneCountsOnce(t *testing.T) {
	p := newPool(t, domain.RoutePolicy{}, testKey("a"))
	l := acquire(t, p, Options{})
	l.Done(Result{})
	l.Done(Result{Outcome: RateLimited})
	if s := p.Status()[0]; s.InFlight != 0 || s.State != "ready" {
		t.Fatalf("status = %+v", s)
	}
}

// Real goroutines, for the race detector: limits must hold and nothing may leak.
func TestPoolConcurrentInvariants(t *testing.T) {
	const maxInFlight = 3
	capped := func(k *domain.KeyCredential) { k.Quota.MaxInFlight = maxInFlight }
	keys := []domain.KeyCredential{testKey("a", capped), testKey("b", capped), testKey("c", capped)}
	for _, strategy := range []domain.Strategy{domain.RoundRobin, domain.WeightedRoundRobin, domain.LeastInFlight} {
		p := newPool(t, domain.RoutePolicy{Strategy: strategy, MaxWait: 30 * seconds}, keys...)
		var mu sync.Mutex
		running := map[string]int{}
		var wg sync.WaitGroup
		for g := range 24 {
			wg.Go(func() {
				for i := range 100 {
					l, err := p.Acquire(t.Context(), Options{})
					if err != nil {
						t.Error(err)
						return
					}
					mu.Lock()
					if running[l.Key.ID]++; running[l.Key.ID] > maxInFlight {
						t.Errorf("%s: %d in flight", l.Key.ID, running[l.Key.ID])
					}
					mu.Unlock()
					if g == 0 && i%10 == 0 {
						if err := p.Update(domain.Service{BaseURL: "https://a.test", Policy: p.Policy()}, keys); err != nil {
							t.Error(err)
						}
					}
					mu.Lock()
					running[l.Key.ID]--
					mu.Unlock()
					l.Done(Result{Outcome: []Outcome{Success, Canceled}[i%2]})
				}
			})
		}
		wg.Wait()
		for _, s := range p.Status() {
			if s.InFlight != 0 {
				t.Errorf("%s: %s leaks %d in flight", strategy, s.KeyID, s.InFlight)
			}
		}
	}
}

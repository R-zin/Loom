package balancer

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/R-zin/Loom/internal/domain"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func limit(n int, per time.Duration, burst int) *domain.RateLimit {
	return &domain.RateLimit{Requests: n, Per: domain.Duration(per), Burst: burst}
}

func TestGCRA(t *testing.T) {
	g := NewGCRA(limit(10, time.Second, 3), t0) // one per 100ms, three at once
	for i := range 3 {
		if !g.Take(t0) {
			t.Fatalf("burst request %d refused", i)
		}
	}
	if g.Take(t0) || g.Wait(t0) != 100*time.Millisecond || g.Headroom(t0) != 0 {
		t.Fatalf("after the burst: wait %s, headroom %v", g.Wait(t0), g.Headroom(t0))
	}
	if g.Take(t0.Add(99 * time.Millisecond)) {
		t.Fatal("admitted too early")
	}
	if at := t0.Add(100 * time.Millisecond); g.Wait(at) != 0 || !g.Take(at) || g.Take(at) {
		t.Fatal("exactly one request should fit after 100ms")
	}
	g.Refund()
	if !g.Take(t0.Add(100 * time.Millisecond)) {
		t.Fatal("a refunded request should be available again")
	}
	// Idle time refills the burst but never more than that.
	later := t0.Add(time.Hour)
	n := 0
	for g.Take(later) {
		n++
	}
	if n != 3 {
		t.Fatalf("burst after an idle hour = %d", n)
	}
	var none *GCRA
	if !none.Take(t0) || none.Wait(t0) != 0 || none.Headroom(t0) != 1 {
		t.Fatal("a nil limiter must not limit")
	}
}

func TestGCRAConcurrent(t *testing.T) {
	g := NewGCRA(limit(1000, time.Second, 100), t0)
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for range 8 {
		wg.Go(func() {
			n := 0
			for range 1000 {
				if g.Take(t0) {
					n++
				}
			}
			mu.Lock()
			total += n
			mu.Unlock()
		})
	}
	wg.Wait()
	if total != 100 {
		t.Fatalf("admitted %d, want exactly the burst of 100", total)
	}
}

func cands(weights ...int) []Candidate {
	out := make([]Candidate, len(weights))
	for i, w := range weights {
		out[i] = Candidate{KeyID: string(rune('a' + i)), Weight: w, Health: 1, Headroom: 1}
	}
	return out
}

func TestRoundRobinConcurrent(t *testing.T) {
	s, err := NewSelector(domain.RoundRobin)
	if err != nil {
		t.Fatal(err)
	}
	c := cands(1, 1, 1)
	counts := make([]int, 3)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range 9 {
		wg.Go(func() {
			local := make([]int, 3)
			for range 1000 {
				local[s.Select(c)]++
			}
			mu.Lock()
			for i, n := range local {
				counts[i] += n
			}
			mu.Unlock()
		})
	}
	wg.Wait()
	for i, n := range counts {
		if n != 3000 {
			t.Errorf("key %d served %d, want exactly 3000", i, n)
		}
	}
}

func TestWeightedRoundRobin(t *testing.T) {
	s, _ := NewSelector(domain.WeightedRoundRobin)
	c := cands(5, 1, 1)
	seq := ""
	for range 7 {
		seq += c[s.Select(c)].KeyID
	}
	if seq != "aabacaa" { // the light keys are woven in, not queued at the end
		t.Errorf("sequence = %s", seq)
	}

	share := func(c []Candidate) float64 {
		s, _ := NewSelector(domain.WeightedRoundRobin)
		n := 0
		for range 1000 {
			if s.Select(c) == 0 {
				n++
			}
		}
		return float64(n) / 1000
	}
	sick, drained := cands(1, 1), cands(1, 1)
	sick[0].Health, drained[0].Headroom = 0.25, 0.25
	for name, c := range map[string][]Candidate{"health": sick, "headroom": drained} {
		if got := share(c); got < 0.19 || got > 0.21 {
			t.Errorf("%s 0.25: share = %v, want 0.2", name, got)
		}
	}
	dead := cands(1, 1)
	dead[0].Health = 0
	if got := share(dead); got == 0 || got > 0.06 {
		t.Errorf("a failing key should keep a trickle, got %v", got)
	}
}

func TestLeastInFlight(t *testing.T) {
	s, _ := NewSelector(domain.LeastInFlight)
	c := cands(1, 1, 4)
	c[0].InFlight, c[1].InFlight, c[2].InFlight = 3, 1, 4 // per weight: 4, 2, 1.25
	if got := s.Select(c); got != 2 {
		t.Errorf("selected %d", got)
	}
	idle, seen := cands(1, 1, 1), map[int]int{}
	for range 9 {
		seen[s.Select(idle)]++
	}
	if len(seen) != 3 || seen[0] != 3 {
		t.Errorf("ties should rotate: %v", seen)
	}
	if _, err := NewSelector("nope"); err == nil {
		t.Error("unknown strategy accepted")
	}
}

func TestClassify(t *testing.T) {
	h := func(kv ...string) http.Header {
		out := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			out.Set(kv[i], kv[i+1])
		}
		return out
	}
	epoch := "1767225630" // t0 + 30s
	for name, tc := range map[string]struct {
		status int
		h      http.Header
		want   Result
	}{
		"ok":                     {200, nil, Result{Success, 0}},
		"not found":              {404, nil, Result{Success, 0}},
		"plain 429":              {429, nil, Result{RateLimited, 0}},
		"429 seconds":            {429, h("Retry-After", "7"), Result{RateLimited, 7 * time.Second}},
		"429 HTTP date":          {429, h("Retry-After", t0.Add(time.Minute).Format(http.TimeFormat)), Result{RateLimited, time.Minute}},
		"429 past date":          {429, h("Retry-After", t0.Add(-time.Minute).Format(http.TimeFormat)), Result{RateLimited, 0}},
		"429 garbage":            {429, h("Retry-After", "soon"), Result{RateLimited, 0}},
		"429 negative":           {429, h("Retry-After", "-5"), Result{RateLimited, 0}},
		"429 reset epoch":        {429, h("X-RateLimit-Remaining", "0", "X-RateLimit-Reset", epoch), Result{RateLimited, 30 * time.Second}},
		"429 reset duration":     {429, h("x-ratelimit-remaining-requests", "0", "x-ratelimit-reset-requests", "6m0s"), Result{RateLimited, 6 * time.Minute}},
		"429 huge":               {429, h("Retry-After", "99999999"), Result{RateLimited, 365 * 24 * time.Hour}},
		"payment required":       {402, nil, Result{RateLimited, 0}},
		"forbidden":              {403, nil, Result{Success, 0}},
		"forbidden by limit":     {403, h("X-RateLimit-Remaining", "0", "X-RateLimit-Reset", epoch), Result{RateLimited, 30 * time.Second}},
		"unauthorized":           {401, nil, Result{AuthFailed, 0}},
		"server error":           {500, nil, Result{Failure, 0}},
		"maintenance":            {503, h("Retry-After", "10"), Result{Failure, 10 * time.Second}},
		"not implemented":        {501, nil, Result{Success, 0}},
		"last request in window": {200, h("RateLimit-Remaining", "0", "RateLimit-Reset", "12"), Result{Success, 12 * time.Second}},
		"some left":              {200, h("RateLimit-Remaining", "3", "RateLimit-Reset", "12"), Result{Success, 0}},
	} {
		if got := Classify(tc.status, tc.h, t0); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestCooldownRules(t *testing.T) {
	p := domain.RoutePolicy{}.WithDefaults().Cooldown // 5s default, 1h max, 3 auth failures
	c := newCooldown()
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	settle := func(now, sent int, r Result, want time.Duration) {
		t.Helper()
		if d, _ := c.settle(at(now), at(sent), r, p); d != want {
			t.Fatalf("at %ds: benched for %s, want %s", now, d, want)
		}
	}
	settle(0, 0, Result{Outcome: RateLimited}, 5*time.Second)
	settle(1, -1, Result{Outcome: RateLimited}, 5*time.Second)       // sent before the limit hit: does not escalate
	settle(2, 2, Result{Outcome: RateLimited, RetryAfter: 1}, 0)     // never shortens
	settle(10, 10, Result{Outcome: RateLimited}, 20*time.Second)     // third in a row
	settle(11, 1, Result{Outcome: Success}, 0)                       // an old success does not reset the streak
	settle(40, 40, Result{Outcome: RateLimited}, 40*time.Second)     // fourth
	settle(90, 90, Result{Outcome: Success}, 0)                      // resets
	settle(91, 0, Result{Outcome: RateLimited}, 5*time.Second)       // stale answer right after a reset
	settle(100, 100, Result{RateLimited, 48 * time.Hour}, time.Hour) // capped
	c = newCooldown()
	settle(0, 0, Result{Outcome: AuthFailed}, 0)
	settle(0, 0, Result{Outcome: Success}, 0) // breaks the run
	settle(0, 0, Result{Outcome: AuthFailed}, 0)
	settle(0, 0, Result{Outcome: AuthFailed}, 0)
	settle(0, 0, Result{Outcome: AuthFailed}, 5*time.Minute)
	c = newCooldown()
	for i := range 100 {
		c.settle(at(i*10000), at(i*10000), Result{Outcome: RateLimited}, p)
	}
	if until, _, _ := c.state(at(99 * 10000)); until.Sub(at(99*10000)) != time.Hour {
		t.Fatal("backoff must settle at the maximum")
	}
}

func TestBreaker(t *testing.T) {
	p := domain.BreakerPolicy{OpenFor: domain.Duration(10 * time.Second), MaxOpenFor: domain.Duration(30 * time.Second)}
	b := &breaker{}
	settle := func(s int, probe bool, o Outcome) time.Duration {
		return b.settle(t0.Add(time.Duration(s)*time.Second), probe, o, 3, p)
	}
	admit := func(s int, wantOK, wantProbe bool) {
		t.Helper()
		if ok, probe := b.admit(t0.Add(time.Duration(s) * time.Second)); ok != wantOK || probe != wantProbe {
			t.Fatalf("at %ds: admit = %v, %v", s, ok, probe)
		}
	}
	settle(0, false, Failure)
	settle(0, false, Failure)
	settle(0, false, Success) // not consecutive
	settle(0, false, Failure)
	settle(0, false, Failure)
	settle(0, false, Canceled) // neither helps nor harms
	admit(0, true, false)
	if d := settle(0, false, Failure); d != 10*time.Second {
		t.Fatalf("opened for %s", d)
	}
	admit(9, false, false)
	settle(9, false, Success) // sent before it opened
	admit(9, false, false)
	admit(10, true, true)
	admit(10, false, false) // one probe at a time
	settle(10, true, Canceled)
	admit(10, true, true) // the slot was given back
	if d := settle(10, true, Failure); d != 20*time.Second {
		t.Fatalf("reopened for %s", d)
	}
	admit(30, true, true)
	if d := settle(30, true, Failure); d != 30*time.Second {
		t.Fatalf("rest should be capped, got %s", d)
	}
	admit(60, true, true)
	settle(60, true, Success)
	admit(60, true, false)
}

package balancer

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/R-zin/Loom/internal/domain"
)

// The simulations run on virtual time against a provider that enforces fixed
// windows per key, so they are fast and give the same result every time.

type provider struct {
	limit  int // per key and window; a key can override it
	limits map[string]int
	window time.Duration
	down   func(endpoint string) bool

	start    time.Time
	used     map[string]map[int64]int
	accepted map[string]int
	refused  map[string]int
	early    int // requests sent although Retry-After had not passed
	blocked  map[string]time.Time
	failures int
}

func newProvider(limit int, window time.Duration) *provider {
	return &provider{
		limit: limit, window: window, start: time.Now(), limits: map[string]int{}, used: map[string]map[int64]int{},
		accepted: map[string]int{}, refused: map[string]int{}, blocked: map[string]time.Time{},
	}
}

func (u *provider) serve(l *Lease) (int, http.Header) {
	now, id := time.Now(), l.Key.ID
	if u.down != nil && u.down(l.Endpoint) {
		u.failures++
		return http.StatusBadGateway, nil
	}
	if now.Before(u.blocked[id]) {
		u.early++
	}
	limit, ok := u.limits[id]
	if !ok {
		limit = u.limit
	}
	elapsed := now.Sub(u.start)
	w := int64(elapsed / u.window)
	if u.used[id] == nil {
		u.used[id] = map[int64]int{}
	}
	if u.used[id][w]++; limit > 0 && u.used[id][w] > limit {
		u.refused[id]++
		rest := u.window - elapsed%u.window
		secs := int((rest + time.Second - 1) / time.Second)
		u.blocked[id] = now.Add(time.Duration(secs) * time.Second)
		return http.StatusTooManyRequests, http.Header{"Retry-After": {strconv.Itoa(secs)}}
	}
	u.accepted[id]++
	return http.StatusOK, nil
}

// call does what the proxy does: move to another key until one accepts.
func call(t *testing.T, p *Pool, u *provider) bool {
	var avoid []string
	for range 2*p.Size() + 1 {
		l, err := p.Acquire(t.Context(), Options{Avoid: avoid})
		if err != nil {
			return false
		}
		status, h := u.serve(l)
		l.Done(Classify(status, h, time.Now()))
		if status == http.StatusOK {
			return true
		}
		avoid = append(avoid, l.Key.ID, l.Endpoint)
	}
	return false
}

func total(m map[string]int) (n int) {
	for _, v := range m {
		n += v
	}
	return n
}

func keysNamed(n int, mutate ...func(*domain.KeyCredential)) []domain.KeyCredential {
	out := make([]domain.KeyCredential, n)
	for i := range out {
		out[i] = testKey(fmt.Sprintf("k%d", i), mutate...)
	}
	return out
}

func TestSimSpreadsEvenly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, u := newPool(t, domain.RoutePolicy{}, keysNamed(4)...), newProvider(0, time.Second)
		for range 4000 {
			if !call(t, p, u) {
				t.Fatal("call failed")
			}
		}
		for id, n := range u.accepted {
			if n != 1000 {
				t.Errorf("%s served %d, want exactly 1000", id, n)
			}
		}
	})
}

func TestSimWeightsAreHonoured(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		keys := keysNamed(3)
		keys[0].Weight, keys[1].Weight = 6, 3
		p, u := newPool(t, domain.RoutePolicy{Strategy: domain.WeightedRoundRobin}, keys...), newProvider(0, time.Second)
		for range 1000 {
			call(t, p, u)
		}
		if a := u.accepted; a["k0"] != 600 || a["k1"] != 300 || a["k2"] != 100 {
			t.Errorf("spread = %v, want 600/300/100", a)
		}
	})
}

// One key has a far smaller quota than the rest. Callers must never notice.
func TestSimOneExhaustedKeyIsInvisible(t *testing.T) {
	for _, strategy := range []domain.Strategy{domain.RoundRobin, domain.WeightedRoundRobin, domain.LeastInFlight} {
		t.Run(string(strategy), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, u := newPool(t, domain.RoutePolicy{Strategy: strategy}, keysNamed(4)...), newProvider(1000, time.Minute)
				u.limits["k0"] = 5
				for i := range 5 * 60 * 20 { // 20 rps for five minutes
					if !call(t, p, u) {
						t.Fatalf("call %d failed", i)
					}
					time.Sleep(50 * time.Millisecond)
				}
				if u.early > 0 {
					t.Errorf("%d requests ignored a Retry-After", u.early)
				}
				if n := total(u.refused); n > 6 { // about one per window
					t.Errorf("%d refusals in five windows: %v", n, u.refused)
				}
				if u.accepted["k0"] < 20 {
					t.Errorf("k0 served only %d; its quota should still be used", u.accepted["k0"])
				}
			})
		})
	}
}

// Undeclared quotas at 90% of capacity: each key may discover its limit, but a
// refusal must not cascade into more of them.
func TestSimNoCascadeWithUnknownQuotas(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const keys, windows = 5, 10
		p, u := newPool(t, domain.RoutePolicy{}, keysNamed(keys)...), newProvider(100, time.Minute)
		failed := 0
		for range windows * keys * 90 {
			if !call(t, p, u) {
				failed++
			}
			time.Sleep(time.Minute / (keys * 90))
		}
		if failed > 0 || u.early > 0 {
			t.Errorf("%d failed calls, %d requests during a cooldown", failed, u.early)
		}
		if n := total(u.refused); n > keys*windows {
			t.Errorf("%d refusals, want at most one per key and window", n)
		}
	})
}

// With declared quotas Loom paces itself, so the provider never has to refuse.
func TestSimDeclaredQuotasPreventRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const keys, perWindow, windows = 3, 60, 5
		quota := func(k *domain.KeyCredential) { k.Quota.RateLimit = limit(perWindow-5, time.Minute, 5) }
		p := newPool(t, domain.RoutePolicy{MaxWait: 60 * seconds}, keysNamed(keys, quota)...)
		u := newProvider(perWindow, time.Minute)
		served := 0
		for start := time.Now(); time.Since(start) < windows*time.Minute; { // as fast as admitted
			if !call(t, p, u) {
				t.Fatal("call failed")
			}
			served++
		}
		if n := total(u.refused); n > 0 {
			t.Errorf("%d refusals despite pacing", n)
		}
		if least := keys * (perWindow - 5) * windows * 98 / 100; served < least {
			t.Errorf("served %d, want at least %d", served, least)
		}
	})
}

func TestSimServiceWideLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPool(t, domain.RoutePolicy{MaxWait: 10 * seconds, RateLimit: limit(10, time.Second, 1)}, keysNamed(5)...)
		u, start := newProvider(0, time.Second), time.Now()
		for range 101 {
			call(t, p, u)
		}
		if d := time.Since(start); d != 10*time.Second {
			t.Errorf("101 calls at 10/s took %s", d)
		}
	})
}

// An endpoint dies for ten minutes. The other one takes over, the dead one only
// sees the first failures and then sparse probes, and it is used again later.
func TestSimEndpointOutage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		keys := keysNamed(4)
		keys[2].BaseURL, keys[3].BaseURL = "https://b.test", "https://b.test"
		p, u := newPool(t, domain.RoutePolicy{}, keys...), newProvider(0, time.Second)
		start := time.Now()
		u.down = func(endpoint string) bool { return endpoint == "https://b.test" && time.Since(start) < 10*time.Minute }
		for range 10 * 60 * 10 {
			if !call(t, p, u) {
				t.Fatal("call failed although one endpoint is healthy")
			}
			time.Sleep(100 * time.Millisecond)
		}
		if u.failures > 25 {
			t.Errorf("%d of 6000 calls hit the dead endpoint", u.failures)
		}
		time.Sleep(5 * time.Minute) // the longest rest
		before := u.accepted["k2"] + u.accepted["k3"]
		for range 100 {
			call(t, p, u)
		}
		if got := u.accepted["k2"] + u.accepted["k3"] - before; got < 45 {
			t.Errorf("the recovered endpoint served %d of 100", got)
		}
	})
}

// A key that hangs should collect less traffic than its fast sibling.
func TestSimLeastInFlightAvoidsSlowKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPool(t, domain.RoutePolicy{Strategy: domain.LeastInFlight}, keysNamed(2)...)
		served := map[string]int{}
		for range 1000 {
			l := acquire(t, p, Options{})
			served[l.Key.ID]++
			latency := 10 * time.Millisecond
			if l.Key.ID == "k0" {
				latency = time.Second
			}
			time.AfterFunc(latency, func() { l.Done(Result{}) })
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(2 * time.Second)
		if served["k0"]*10 > served["k1"] {
			t.Errorf("slow key served %d, fast key %d", served["k0"], served["k1"])
		}
	})
}

func BenchmarkAcquire(b *testing.B) {
	for _, s := range []domain.Strategy{domain.RoundRobin, domain.WeightedRoundRobin, domain.LeastInFlight} {
		b.Run(string(s), func(b *testing.B) {
			p := NewPool(nil)
			if err := p.Update(domain.Service{Policy: domain.RoutePolicy{Strategy: s}}, keysNamed(8)); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					l, err := p.Acquire(b.Context(), Options{})
					if err != nil {
						b.Fatal(err)
					}
					l.Done(Result{})
				}
			})
		})
	}
}

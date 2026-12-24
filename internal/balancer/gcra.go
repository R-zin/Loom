package balancer

import (
	"math"
	"sync/atomic"
	"time"

	"github.com/R-zin/Loom/internal/domain"
)

// GCRA is a lock-free rate limiter (generic cell rate algorithm). It behaves
// like a token bucket but keeps a single number: the theoretical arrival time
// (TAT), at which the bucket would be full again. A nil *GCRA never limits.
type GCRA struct {
	interval  int64 // nanoseconds that one request is worth
	tolerance int64 // how far TAT may run ahead of now
	epoch     time.Time
	tat       atomic.Int64 // nanoseconds since epoch
}

// NewGCRA returns a limiter for l, or nil if l is nil. An unset burst becomes a
// tenth of the quota: enough to absorb jitter, yet little enough that pacing
// stays close to what a provider's fixed window tolerates.
func NewGCRA(l *domain.RateLimit, now time.Time) *GCRA {
	if l == nil {
		return nil
	}
	burst := l.Burst
	if burst == 0 {
		burst = max(1, l.Requests/10)
	}
	interval := max(1, int64(l.Per)/int64(l.Requests))
	g := &GCRA{interval: interval, tolerance: math.MaxInt64 / 4, epoch: now}
	if int64(burst-1) < g.tolerance/interval {
		g.tolerance = int64(burst-1) * interval
	}
	return g
}

// Take consumes one request if the limit allows it now.
func (g *GCRA) Take(now time.Time) bool {
	if g == nil {
		return true
	}
	n := int64(now.Sub(g.epoch))
	for {
		tat := g.tat.Load()
		base := max(tat, n)
		if base-n > g.tolerance {
			return false
		}
		if g.tat.CompareAndSwap(tat, base+g.interval) {
			return true
		}
	}
}

// Refund returns a request that was taken but never sent.
func (g *GCRA) Refund() {
	if g != nil {
		g.tat.Add(-g.interval)
	}
}

// Wait returns how long until Take can succeed; zero means now.
func (g *GCRA) Wait(now time.Time) time.Duration {
	if g == nil {
		return 0
	}
	return time.Duration(max(0, g.tat.Load()-int64(now.Sub(g.epoch))-g.tolerance))
}

// Headroom is the unused share of the burst, from 0 to 1.
func (g *GCRA) Headroom(now time.Time) float64 {
	if g == nil {
		return 1
	}
	ahead := float64(max(0, g.tat.Load()-int64(now.Sub(g.epoch))))
	return max(0, 1-ahead/float64(g.tolerance+g.interval))
}

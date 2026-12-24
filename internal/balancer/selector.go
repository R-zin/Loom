package balancer

import (
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/R-zin/Loom/internal/domain"
)

// Candidate is a key that could serve the request right now. Keys that are
// cooling down, throttled, busy or broken never become candidates.
type Candidate struct {
	KeyID    string
	Weight   int
	InFlight int64
	Health   float64 // recent success, 0 to 1
	Headroom float64 // unused quota, 0 to 1
}

// Selector chooses among candidates. Implementations must be safe for
// concurrent use and return an index into cands, which is never empty.
type Selector interface {
	Select(cands []Candidate) int
}

// NewSelector returns the selector for a strategy.
func NewSelector(s domain.Strategy) (Selector, error) {
	switch s {
	case domain.RoundRobin:
		return &roundRobin{}, nil
	case domain.WeightedRoundRobin:
		return &weightedRoundRobin{current: map[string]float64{}}, nil
	case domain.LeastInFlight:
		return &leastInFlight{}, nil
	}
	return nil, fmt.Errorf("balancer: unknown strategy %q", s)
}

// roundRobin is a single atomic counter, so it scales across cores.
type roundRobin struct{ next atomic.Uint64 }

func (r *roundRobin) Select(cands []Candidate) int {
	return int((r.next.Add(1) - 1) % uint64(len(cands))) //nolint:gosec // below len(cands)
}

// weightedRoundRobin is nginx's smooth algorithm: it interleaves heavy and
// light keys rather than sending runs to one key. The weight that counts is the
// configured one scaled by health and remaining quota, so a struggling or
// nearly exhausted key fades out before it fails.
type weightedRoundRobin struct {
	mu      sync.Mutex
	current map[string]float64
}

// minShare keeps some traffic on a weak key, or it could never recover.
const minShare = 0.05

func (w *weightedRoundRobin) Select(cands []Candidate) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.current) > 64+4*len(cands) {
		clear(w.current) // forget deleted keys
	}
	best, total := 0, 0.0
	for i, c := range cands {
		weight := float64(c.Weight) * max(minShare, c.Health) * max(minShare, c.Headroom)
		total += weight
		w.current[c.KeyID] += weight
		if w.current[c.KeyID] > w.current[cands[best].KeyID] {
			best = i
		}
	}
	w.current[cands[best].KeyID] -= total
	return best
}

// leastInFlight favours the key with the fewest running requests per unit of
// weight. Ties rotate, or an idle pool would always use its first key.
type leastInFlight struct{ next atomic.Uint64 }

func (l *leastInFlight) Select(cands []Candidate) int {
	n := len(cands)
	start := int((l.next.Add(1) - 1) % uint64(n)) //nolint:gosec // below n
	best := start
	for i := 1; i < n; i++ {
		j := (start + i) % n
		// a/x < b/y without dividing
		if (cands[j].InFlight+1)*int64(cands[best].Weight) < (cands[best].InFlight+1)*int64(cands[j].Weight) {
			best = j
		}
	}
	return best
}

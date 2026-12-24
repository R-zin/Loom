package proxy

import (
	"context"
	"crypto/sha256"
	"sync"
	"time"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/lru"
)

const (
	idempotencyTTL   = 24 * time.Hour
	idempotencyBytes = 64 << 20
)

type idemKey struct{ scope, serviceID, key string }

type fingerprint = [sha256.Size]byte

type idemResult struct {
	fp      fingerprint
	res     domain.DispatchResult
	expires time.Time
}

type flight struct {
	fp   fingerprint
	done chan struct{}
}

// idempotency replays stored results for repeated keys and makes concurrent
// duplicates wait for the first. Results live in this process only.
type idempotency struct {
	saved *lru.Cache[idemKey, idemResult]

	mu      sync.Mutex
	flights map[idemKey]*flight
}

func newIdempotency() *idempotency {
	return &idempotency{saved: lru.New[idemKey, idemResult](idempotencyBytes), flights: map[idemKey]*flight{}}
}

// do runs fn unless a result for k is known. Only definitive answers are kept:
// after an error or a 5xx the same key may be tried again.
func (i *idempotency) do(ctx context.Context, k idemKey, fp fingerprint, fn func() (*domain.DispatchResult, error)) (*domain.DispatchResult, error) {
	for {
		i.mu.Lock()
		if r, ok := i.saved.Get(k); ok && time.Now().Before(r.expires) {
			i.mu.Unlock()
			if r.fp != fp {
				return nil, errIdempotencyMismatch
			}
			res := r.res
			res.Replayed = true
			return &res, nil
		}
		running := i.flights[k]
		if running == nil {
			running = &flight{fp: fp, done: make(chan struct{})}
			i.flights[k] = running
			i.mu.Unlock()
			return i.lead(k, running, fn)
		}
		i.mu.Unlock()
		if running.fp != fp {
			return nil, errIdempotencyMismatch
		}
		select {
		case <-running.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (i *idempotency) lead(k idemKey, f *flight, fn func() (*domain.DispatchResult, error)) (res *domain.DispatchResult, err error) {
	defer func() { // also when fn panics, or waiters would hang
		i.mu.Lock()
		defer i.mu.Unlock()
		if err == nil && res != nil && res.Status < 500 {
			i.saved.Add(k, idemResult{f.fp, *res, time.Now().Add(idempotencyTTL)}, int64(len(res.Body)+len(res.BodyBase64))+2048)
		}
		delete(i.flights, k)
		close(f.done)
	}()
	return fn()
}

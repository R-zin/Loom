package auth

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/secret"
	"github.com/R-zin/Loom/internal/storage"
)

// flaky is a repository whose reads can be made to fail.
type flaky struct {
	storage.Repository
	down  atomic.Bool
	reads atomic.Int32
}

func (f *flaky) GetCaller(ctx context.Context, id string) (domain.Caller, error) {
	f.reads.Add(1)
	if f.down.Load() {
		return domain.Caller{}, errors.New("connection refused")
	}
	return f.Repository.GetCaller(ctx, id)
}

var root = domain.Caller{Tenant: domain.DefaultTenant, Role: "platform_admin"}

func setup(t *testing.T, in Input) (*Authority, *flaky, Issued) {
	t.Helper()
	repo := &flaky{Repository: storage.NewMemory()}
	a := New(repo, slog.New(slog.DiscardHandler), secret.String{})
	in.Name, in.Role = "c", "client"
	c, err := a.Create(t.Context(), root, domain.DefaultTenant, in)
	if err != nil {
		t.Fatal(err)
	}
	return a, repo, c
}

func TestCachingAndOutages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, repo, c := setup(t, Input{})
		check := func(want error) {
			t.Helper()
			if _, _, err := a.Authenticate(t.Context(), c.Token); (want == nil) != (err == nil) || (want != nil && !errors.Is(err, want)) {
				t.Fatalf("err = %v, want %v", err, want)
			}
		}
		for range 100 {
			check(nil)
		}
		if n := repo.reads.Load(); n != 1 {
			t.Errorf("%d reads for 100 requests", n)
		}
		repo.down.Store(true)
		time.Sleep(time.Minute)
		for range 100 {
			check(nil) // known callers survive a short outage
		}
		if n := repo.reads.Load(); n != 2 {
			t.Errorf("a dead database was asked %d times", n-1)
		}
		time.Sleep(maxStale)
		if _, _, err := a.Authenticate(t.Context(), c.Token); err == nil || errors.Is(err, ErrUnauthenticated) {
			t.Errorf("after a long outage: %v", err) // fails closed, but not as a 401
		}
		repo.down.Store(false)
		check(nil)
		// Another replica deletes the caller.
		if err := repo.DeleteCaller(t.Context(), c.ID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(refreshEvery)
		check(ErrUnauthenticated)
	})
}

func TestLimiterIsSharedAndSurvivesRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit := &domain.RateLimit{Requests: 10, Per: domain.Duration(time.Hour), Burst: 10}
		a, _, c := setup(t, Input{RateLimit: limit})
		var ok atomic.Int32
		burst := func() {
			var wg sync.WaitGroup
			for range 50 {
				wg.Go(func() {
					if _, l, err := a.Authenticate(t.Context(), c.Token); err == nil && l.Take(time.Now()) {
						ok.Add(1)
					}
				})
			}
			wg.Wait()
		}
		burst()
		time.Sleep(2 * refreshEvery)
		burst()
		if n := ok.Load(); n != 10 {
			t.Errorf("%d requests passed a limit of 10", n)
		}
	})
}

func TestMalformedTokens(t *testing.T) {
	a, _, c := setup(t, Input{})
	for _, token := range []string{"", "loom_", "loom__", "loom_x", "loom_x_y", "Bearer " + c.Token, c.Token + "x", c.Token[5:]} {
		if _, _, err := a.Authenticate(t.Context(), token); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%q: %v", token, err)
		}
	}
}

// Package auth identifies callers by their token and manages them.
package auth

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/R-zin/Loom/internal/balancer"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/secret"
	"github.com/R-zin/Loom/internal/storage"
)

// Errors returned by the Authority.
var (
	ErrUnauthenticated = errors.New("missing or invalid token")
	ErrForbidden       = errors.New("not permitted")
)

const (
	tokenPrefix  = "loom_"
	callerPrefix = "clr_"
	refreshEvery = 5 * time.Second
	// maxStale is how long a caller stays valid while the database is down.
	// After that Loom fails closed, as the caller may have been revoked.
	maxStale = 5 * time.Minute
)

// Authority authenticates and manages callers.
type Authority struct {
	repo      storage.Repository
	log       *slog.Logger
	bootstrap *[sha256.Size]byte
	gen       atomic.Uint64
	cache     sync.Map // caller ID → *cached
}

type cached struct {
	caller  domain.Caller
	limit   *balancer.GCRA
	readAt  time.Time // when the database last confirmed it
	checkAt time.Time // when to ask again
	gen     uint64
}

// New returns an Authority. A non-empty bootstrap token acts as a platform
// administrator; it exists to create the first callers.
func New(repo storage.Repository, log *slog.Logger, bootstrap secret.String) *Authority {
	a := &Authority{repo: repo, log: log}
	if !bootstrap.Empty() {
		h := sha256.Sum256([]byte(bootstrap.Reveal()))
		a.bootstrap = &h
	}
	return a
}

// Authenticate returns the caller that a token belongs to.
func (a *Authority) Authenticate(ctx context.Context, token string) (domain.Caller, *balancer.GCRA, error) {
	hash := sha256.Sum256([]byte(token))
	if a.bootstrap != nil && subtle.ConstantTimeCompare(hash[:], a.bootstrap[:]) == 1 {
		return domain.Caller{ID: "bootstrap", Name: "bootstrap", Tenant: domain.DefaultTenant, Role: "platform_admin", Status: domain.StatusActive}, nil, nil
	}
	rest, ok := strings.CutPrefix(token, tokenPrefix)
	id, _, ok2 := strings.Cut(rest, "_")
	if !ok || !ok2 || id == "" {
		return domain.Caller{}, nil, ErrUnauthenticated
	}
	c, err := a.load(ctx, callerPrefix+id)
	if err != nil {
		return domain.Caller{}, nil, err
	}
	expired := c.caller.ExpiresAt != nil && !time.Now().Before(*c.caller.ExpiresAt)
	if subtle.ConstantTimeCompare(hash[:], c.caller.TokenHash) != 1 || c.caller.Status != domain.StatusActive || expired {
		return domain.Caller{}, nil, ErrUnauthenticated
	}
	return c.caller, c.limit, nil
}

func (a *Authority) load(ctx context.Context, id string) (*cached, error) {
	var old *cached
	now, gen := time.Now(), a.gen.Load()
	if v, ok := a.cache.Load(id); ok {
		old = v.(*cached)
		if old.gen == gen && now.Before(old.checkAt) {
			return old, nil
		}
	}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	caller, err := a.repo.GetCaller(qctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		a.cache.Delete(id)
		return nil, ErrUnauthenticated
	}
	if err != nil {
		if old == nil || old.gen != gen || now.Sub(old.readAt) > maxStale {
			return nil, err
		}
		a.log.WarnContext(ctx, "database unavailable, using a stale caller record", "caller_id", id, "error", err)
		stale := *old
		stale.checkAt = now.Add(time.Second)
		a.cache.Store(id, &stale)
		return &stale, nil
	}
	next := &cached{caller: caller, readAt: now, checkAt: now.Add(refreshEvery), gen: gen}
	if old != nil && sameLimit(old.caller.RateLimit, caller.RateLimit) {
		next.limit = old.limit
	} else {
		next.limit = balancer.NewGCRA(caller.RateLimit, now)
	}
	if old == nil { // concurrent first requests must share one limiter
		v, _ := a.cache.LoadOrStore(id, next)
		return v.(*cached), nil
	}
	a.cache.Store(id, next)
	return next, nil
}

func sameLimit(x, y *domain.RateLimit) bool { return x == y || (x != nil && y != nil && *x == *y) }

// Input is the writable part of a caller.
type Input struct {
	Name      string            `json:"name"`
	Role      domain.Role       `json:"role"`
	Scopes    []domain.Scope    `json:"scopes"`
	Services  []string          `json:"services"`
	RateLimit *domain.RateLimit `json:"rate_limit"`
	Status    domain.Status     `json:"status"`
	ExpiresAt *time.Time        `json:"expires_at"`
}

func (in Input) apply(c *domain.Caller) {
	c.Role, c.Scopes, c.Services, c.RateLimit, c.ExpiresAt = in.Role, in.Scopes, in.Services, in.RateLimit, in.ExpiresAt
	c.Status = cmp.Or(in.Status, domain.StatusActive)
}

// Issued is a caller together with its token, which is shown only once.
type Issued struct {
	domain.Caller
	Token string `json:"token"`
}

func issue(c *domain.Caller) string {
	token := tokenPrefix + strings.TrimPrefix(c.ID, callerPrefix) + "_" + rand.Text() + rand.Text()
	hash := sha256.Sum256([]byte(token))
	c.TokenHash = hash[:]
	return token
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// Create registers a caller in a tenant on behalf of actor.
func (a *Authority) Create(ctx context.Context, actor domain.Caller, tenant string, in Input) (Issued, error) {
	t := now()
	c := domain.Caller{ID: domain.NewID("clr"), Tenant: tenant, Name: in.Name, Revision: 1, CreatedAt: t, UpdatedAt: t}
	in.apply(&c)
	if err := c.Validate(); err != nil {
		return Issued{}, err
	}
	if !actor.Covers(c) {
		return Issued{}, ErrForbidden
	}
	token := issue(&c)
	return Issued{c, token}, a.repo.CreateCaller(ctx, c)
}

// Get returns a caller of a tenant.
func (a *Authority) Get(ctx context.Context, tenant, id string) (domain.Caller, error) {
	c, err := a.repo.GetCaller(ctx, id)
	if err == nil && c.Tenant != tenant {
		return domain.Caller{}, domain.ErrNotFound
	}
	return c, err
}

// List returns a tenant's callers ordered by name.
func (a *Authority) List(ctx context.Context, tenant string) ([]domain.Caller, error) {
	return a.repo.ListCallers(ctx, tenant)
}

// change loads a caller, lets fn modify it and saves it. The actor must cover
// the caller both before and after, so nobody can take over a stronger one.
func (a *Authority) change(ctx context.Context, actor domain.Caller, tenant, id string, fn func(*domain.Caller) error) (domain.Caller, error) {
	c, err := a.Get(ctx, tenant, id)
	if err != nil {
		return c, err
	}
	if !actor.Covers(c) {
		return c, ErrForbidden
	}
	if err := fn(&c); err != nil {
		return c, err
	}
	c.UpdatedAt = now()
	if err := c.Validate(); err != nil {
		return c, err
	}
	if !actor.Covers(c) {
		return c, ErrForbidden
	}
	if err := a.repo.UpdateCaller(ctx, c); err != nil {
		return c, err
	}
	a.gen.Add(1)
	c.Revision++
	return c, nil
}

// Replace overwrites a caller's settings. Its name and token stay.
func (a *Authority) Replace(ctx context.Context, actor domain.Caller, tenant, id string, in Input) (domain.Caller, error) {
	return a.change(ctx, actor, tenant, id, func(c *domain.Caller) error {
		if in.Name != "" && in.Name != c.Name {
			return domain.Invalid("name", "cannot be changed")
		}
		in.apply(c)
		return nil
	})
}

// Rotate issues a new token; the old one stops working.
func (a *Authority) Rotate(ctx context.Context, actor domain.Caller, tenant, id string) (Issued, error) {
	var token string
	c, err := a.change(ctx, actor, tenant, id, func(c *domain.Caller) error { token = issue(c); return nil })
	if err != nil {
		return Issued{}, err
	}
	return Issued{c, token}, nil
}

// Delete removes a caller.
func (a *Authority) Delete(ctx context.Context, actor domain.Caller, tenant, id string) error {
	c, err := a.Get(ctx, tenant, id)
	if err != nil {
		return err
	}
	if !actor.Covers(c) {
		return ErrForbidden
	}
	if err := a.repo.DeleteCaller(ctx, id); err != nil {
		return err
	}
	a.gen.Add(1)
	return nil
}

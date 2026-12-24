package proxy

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/R-zin/Loom/internal/balancer"
	"github.com/R-zin/Loom/internal/domain"
	"github.com/R-zin/Loom/internal/registry"
	"github.com/R-zin/Loom/internal/telemetry"
)

// refreshEvery bounds how long another replica's change goes unnoticed. Changes
// made through this process apply at once.
const refreshEvery = 5 * time.Second

// catalog caches each service's configuration next to its long-lived pool, so
// that serving a request needs no database access.
type catalog struct {
	reg     *registry.Registry
	log     *slog.Logger
	metrics *telemetry.Metrics
	gen     atomic.Uint64 // bumped by every local change

	mu      sync.Mutex
	entries map[serviceRef]*entry
}

type serviceRef struct{ tenant, name string }

type entry struct {
	load sync.Mutex // one refresh at a time
	cur  atomic.Pointer[view]
}

// view is an immutable snapshot of a service.
type view struct {
	registry.Snapshot
	pool     *balancer.Pool
	label    string // for metrics
	loadedAt time.Time
	gen      uint64
}

func (c *catalog) fresh(v *view) bool {
	return v != nil && v.gen == c.gen.Load() && time.Since(v.loadedAt) < refreshEvery
}

func (c *catalog) get(ctx context.Context, tenant, name string) (*view, error) {
	ref := serviceRef{tenant, name}
	c.mu.Lock()
	e := c.entries[ref]
	if e == nil {
		e = &entry{} // removed again if there is no such service
		c.entries[ref] = e
	}
	c.mu.Unlock()

	if v := e.cur.Load(); c.fresh(v) {
		return v, nil
	}
	e.load.Lock()
	defer e.load.Unlock()
	old := e.cur.Load()
	if c.fresh(old) {
		return old, nil
	}
	gen := c.gen.Load() // before reading, so a concurrent change causes a reload
	snap, err := c.reg.Snapshot(ctx, tenant, name)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		c.mu.Lock()
		delete(c.entries, ref)
		c.mu.Unlock()
		return nil, err
	case err != nil && old != nil && ctx.Err() == nil:
		// Keep serving through a database outage.
		c.log.WarnContext(ctx, "using stale configuration", "service", name, "error", err)
		stale := *old
		stale.loadedAt, stale.gen = time.Now(), gen
		e.cur.Store(&stale)
		return &stale, nil
	case err != nil:
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if other := c.entries[ref]; other != nil && other != e {
		// The entry was removed and recreated meanwhile; keep to a single pool.
		e, old = other, other.cur.Load()
	}
	v := &view{Snapshot: snap, label: tenant + "/" + name, loadedAt: time.Now(), gen: gen}
	if old != nil && old.Service.ID == snap.Service.ID {
		v.pool = old.pool
	} else {
		v.pool = balancer.NewPool(c.observe(v.label))
	}
	if err := v.pool.Update(snap.Service, snap.Keys); err != nil {
		return nil, err
	}
	e.cur.Store(v)
	c.entries[ref] = e
	return v, nil
}

// services lists a tenant's services by name. During a database outage these
// are the ones that this process has loaded before.
func (c *catalog) services(ctx context.Context, tenant string) ([]domain.Service, error) {
	list, err := c.reg.ListServices(ctx, tenant)
	if err == nil || ctx.Err() != nil {
		return list, err
	}
	for _, v := range c.views() {
		if v.Service.Tenant == tenant {
			list = append(list, v.Service)
		}
	}
	if len(list) == 0 {
		return nil, err
	}
	c.log.WarnContext(ctx, "using a stale list of services", "error", err)
	slices.SortFunc(list, func(a, b domain.Service) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

func (c *catalog) observe(label string) func(balancer.Event) {
	return func(e balancer.Event) {
		scope := "key"
		if e.Endpoint != "" {
			scope = "endpoint"
		}
		c.metrics.Cooldowns.WithLabelValues(label, scope, e.Reason).Inc()
		c.log.Warn("taken out of rotation", "service", label, "scope", scope, "key_id", e.KeyID,
			"endpoint", e.Endpoint, "reason", e.Reason, "for", e.For.String())
	}
}

func (c *catalog) views() []*view {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*view, 0, len(c.entries))
	for _, e := range slices.Collect(maps.Values(c.entries)) {
		if v := e.cur.Load(); v != nil {
			out = append(out, v)
		}
	}
	return out
}

var (
	keysDesc     = prometheus.NewDesc("loom_keys", "Keys by runtime state; ready keys can take traffic.", []string{"service", "state"}, nil)
	inFlightDesc = prometheus.NewDesc("loom_in_flight", "Upstream requests currently running.", []string{"service"}, nil)
)

// Describe implements prometheus.Collector.
func (c *catalog) Describe(ch chan<- *prometheus.Desc) { ch <- keysDesc; ch <- inFlightDesc }

// Collect implements prometheus.Collector. It covers services that have been
// used since this process started.
func (c *catalog) Collect(ch chan<- prometheus.Metric) {
	for _, v := range c.views() {
		states, inFlight := map[string]int{"ready": 0}, int64(0)
		for _, s := range v.pool.Status() {
			states[s.State]++
			inFlight += s.InFlight
		}
		for state, n := range states {
			ch <- prometheus.MustNewConstMetric(keysDesc, prometheus.GaugeValue, float64(n), v.label, state)
		}
		ch <- prometheus.MustNewConstMetric(inFlightDesc, prometheus.GaugeValue, float64(inFlight), v.label)
	}
}

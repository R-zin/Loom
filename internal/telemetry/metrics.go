package telemetry

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds Loom's instruments. Label values come from configuration, never
// from request data, which keeps their number bounded.
type Metrics struct {
	reg *prometheus.Registry

	Requests         *prometheus.CounterVec   // service, operation, code
	RequestDuration  *prometheus.HistogramVec // service
	Attempts         *prometheus.CounterVec   // service, outcome
	UpstreamDuration *prometheus.HistogramVec // service
	RateLimited      *prometheus.CounterVec   // service, key_id
	Cooldowns        *prometheus.CounterVec   // service, scope, reason
	Hedges           *prometheus.CounterVec   // service
	Replays          *prometheus.CounterVec   // service
}

// NewMetrics creates the instruments on their own registry.
func NewMetrics() *Metrics {
	m := &Metrics{reg: prometheus.NewRegistry()}
	counter := func(name, help string, labels ...string) *prometheus.CounterVec {
		c := prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "loom", Name: name, Help: help}, labels)
		m.reg.MustRegister(c)
		return c
	}
	histogram := func(name, help string, labels ...string) *prometheus.HistogramVec {
		h := prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "loom", Name: name, Help: help,
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60},
		}, labels)
		m.reg.MustRegister(h)
		return h
	}
	m.Requests = counter("requests_total", "Client requests by the HTTP status Loom answered with; for tool calls, the one that /v1/route would have used.", "service", "operation", "code")
	m.RequestDuration = histogram("request_duration_seconds", "Time to answer a client request; for streams, until the first byte.", "service")
	m.Attempts = counter("upstream_attempts_total", "Upstream attempts by outcome.", "service", "outcome")
	m.UpstreamDuration = histogram("upstream_duration_seconds", "Time per upstream attempt; for streams, until the headers.", "service")
	m.RateLimited = counter("upstream_rate_limited_total", "Upstream refusals (429 and equivalents) by key.", "service", "key_id")
	m.Cooldowns = counter("cooldowns_total", "Times a key or endpoint was taken out of rotation.", "service", "scope", "reason")
	m.Hedges = counter("hedged_attempts_total", "Extra attempts launched because the first was slow.", "service")
	m.Replays = counter("idempotent_replays_total", "Requests answered from a stored result.", "service")
	m.reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Register adds a collector.
func (m *Metrics) Register(c prometheus.Collector) { m.reg.MustRegister(c) }

// Handler serves the metrics in Prometheus format.
func (m *Metrics) Handler() http.Handler { return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{}) }

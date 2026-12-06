package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	RequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "caas_proxy_requests_total",
		Help: "Total number of requests handled by caas-proxy",
	}, []string{"service", "method", "route", "phase", "result"})

	RequestDurationMS = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "caas_proxy_request_duration_ms",
		Help:    "End-to-end proxy request duration in milliseconds",
		Buckets: []float64{1, 2, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000},
	}, []string{"service", "method", "route", "phase", "result"})

	UpstreamDurationMS = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "caas_proxy_upstream_duration_ms",
		Help:    "Upstream roundtrip duration in milliseconds (excluding proxy layer overhead)",
		Buckets: []float64{1, 2, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000},
	}, []string{"service", "method", "route", "phase", "result"})

	ProxyOverheadMS = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "caas_proxy_overhead_ms",
		Help:    "Proxy layer processing overhead in milliseconds (total proxy duration minus upstream duration, or full serve time on cache hits)",
		Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 25, 50, 100},
	}, []string{"service", "method", "route", "phase", "result"})

	ShadowComparisonsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "caas_proxy_shadow_comparisons_total",
		Help: "Shadow mode cache-vs-upstream comparisons",
	}, []string{"service", "method", "route", "outcome"})

	CanaryComparisonsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "caas_proxy_canary_comparisons_total",
		Help: "Live mode async canary cache-vs-upstream comparisons",
	}, []string{"service", "method", "route", "outcome"})

	CacheBytes = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "caas_proxy_cache_bytes",
		Help: "Current cache footprint in bytes",
	}, []string{"layer"})

	EventsPublishedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "caas_proxy_events_published_total",
		Help: "Total traffic events successfully shipped to Control Plane / Kafka",
	})

	EventsFailedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "caas_proxy_events_failed_total",
		Help: "Total traffic events that failed to ship",
	})

	EventsDroppedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "caas_proxy_events_dropped_total",
		Help: "Total traffic events dropped due to full ring buffer",
	})
)

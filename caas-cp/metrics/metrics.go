package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// RulesTotal tracks active rules grouped by service and lifecycle phase.
	RulesTotal = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "caas_cp_rules_total",
			Help: "Number of cache rules managed by the control plane by service and phase.",
		},
		[]string{"service", "phase"},
	)

	// CircuitBreakerTripsTotal counts automatic live-to-shadow demotions triggered by canary drift.
	CircuitBreakerTripsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "caas_cp_circuit_breaker_trips_total",
			Help: "Total number of automatic circuit-breaker trips.",
		},
		[]string{"service", "route", "reason"},
	)

	// EventsIngestedTotal counts incoming traffic events by source (http, kafka).
	EventsIngestedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "caas_cp_events_ingested_total",
			Help: "Total traffic events ingested by the control plane.",
		},
		[]string{"source"},
	)

	// ConnectedProxies tracks the number of currently active proxies reporting heartbeats.
	ConnectedProxies = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "caas_cp_connected_proxies",
			Help: "Number of connected proxies with recent heartbeats.",
		},
	)

	// ProxySyncsTotal counts proxy sync RPC calls.
	ProxySyncsTotal = promauto.NewCounter(
		prometheus.CounterOpts{
			Name: "caas_cp_proxy_syncs_total",
			Help: "Total proxy sync requests processed.",
		},
	)

	// DiscoveredEndpoints tracks total discovered route templates.
	DiscoveredEndpoints = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "caas_cp_discovered_endpoints",
			Help: "Number of discovered API route templates.",
		},
	)

	// SuggestionsTotal tracks suggestions by status.
	SuggestionsTotal = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "caas_cp_suggestions_total",
			Help: "Number of cache suggestions by status.",
		},
		[]string{"status"},
	)
)

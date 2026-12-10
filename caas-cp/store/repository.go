package store

import (
	"context"
	"errors"

	"caas-shared/schemas"
)

// ErrNotFound is returned when a requested entity does not exist in storage.
var ErrNotFound = errors.New("not found")

// Repository abstracts Control Plane persistence across SQLite (dev/single-node) and PostgreSQL (prod).
type Repository interface {
	Init(ctx context.Context) error
	Close() error

	// Ruleset version (strictly monotonic)
	GetRulesetVersion(ctx context.Context) (int64, error)
	BumpRulesetVersion(ctx context.Context) (int64, error)

	// Services
	UpsertService(ctx context.Context, svc schemas.ServiceRoute) error
	DeleteService(ctx context.Context, serviceID string) error
	ListServices(ctx context.Context) ([]schemas.ServiceRoute, error)

	// Cache Rules
	CreateRule(ctx context.Context, rule schemas.CacheRule) (int64, error)
	UpdateRule(ctx context.Context, rule schemas.CacheRule) (int64, error)
	DeleteRule(ctx context.Context, ruleID string) (int64, error)
	PauseAllRules(ctx context.Context, serviceID, reason string) (int, int64, error)
	GetRule(ctx context.Context, ruleID string) (*schemas.CacheRule, error)
	GetRuleByEndpoint(ctx context.Context, serviceID, method, routeTemplate string) (*schemas.CacheRule, error)
	ListRules(ctx context.Context, phase, serviceID string) ([]schemas.CacheRule, error)

	// Rule Runtime Telemetry Stats
	ApplyRuleTelemetryDelta(ctx context.Context, delta schemas.RuleTelemetryDelta) (*schemas.RuleRuntimeStats, error)
	GetRuleStats(ctx context.Context, ruleID string) (*schemas.RuleRuntimeStats, error)
	ListRuleStats(ctx context.Context) (map[string]schemas.RuleRuntimeStats, error)

	// Discovered Endpoints
	UpsertEndpoint(ctx context.Context, ep schemas.EndpointProfile) error
	GetEndpoint(ctx context.Context, id string) (*schemas.EndpointProfile, error)
	ListEndpoints(ctx context.Context, serviceID, authSafety string) ([]schemas.EndpointProfile, error)
	SetEndpointHidden(ctx context.Context, id string, hidden bool) (*schemas.EndpointProfile, error)
	SetEndpointIgnoredResponseHeaders(ctx context.Context, id string, headers []string) (*schemas.EndpointProfile, error)

	// Suggestions
	UpsertSuggestion(ctx context.Context, sug schemas.Suggestion) error
	GetSuggestion(ctx context.Context, id string) (*schemas.Suggestion, error)
	GetSuggestionByEndpoint(ctx context.Context, endpointID string) (*schemas.Suggestion, error)
	ListSuggestions(ctx context.Context, status, serviceID string) ([]schemas.Suggestion, error)
	UpdateSuggestionStatus(ctx context.Context, id, status, ruleID string) error
	UpdateSuggestionAdvice(ctx context.Context, id string, advice schemas.Advice) error

	// Circuit-Breaker Audit Events
	RecordBreakerEvent(ctx context.Context, ev schemas.CircuitBreakerEvent) error
	ListBreakerEvents(ctx context.Context, limit int) ([]schemas.CircuitBreakerEvent, error)
	DeleteBreakerEvent(ctx context.Context, id string) error
	ClearBreakerEvents(ctx context.Context) error

	// Ruleset Version History
	RecordRulesetHistory(ctx context.Context, entry schemas.RulesetHistoryEntry) error
	ListRulesetHistory(ctx context.Context, limit int, serviceID, ruleID string) ([]schemas.RulesetHistoryEntry, error)
}

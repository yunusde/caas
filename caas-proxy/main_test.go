package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"caas-proxy/cache"
	"caas-proxy/router"
	syncclient "caas-proxy/sync"
	"caas-shared/rules"
	"caas-shared/schemas"
)

func TestAdminAPIHealthMetricsRulesAndFlush(t *testing.T) {
	c := cache.NewCache(16, nil)
	now := time.Now()
	c.Set(context.Background(), "k1", cache.CachedResponse{
		Status:    200,
		Body:      []byte("cached-body"),
		CreatedAt: now,
		ExpiresAt: now.Add(time.Minute),
	})

	rtr, err := router.NewRouter("catalog", "http://localhost:3000", nil)
	if err != nil {
		t.Fatal(err)
	}
	matcher, err := rules.NewMatcher(nil, []schemas.CacheRule{
		{
			RuleID:        "r-admin",
			ServiceID:     "catalog",
			Method:        "GET",
			PathPattern:   "/catalog/config",
			RouteTemplate: "/catalog/config",
			TTLSeconds:    60,
			Phase:         schemas.PhaseLive,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	syncCli := syncclient.NewClient(syncclient.Options{
		ProxyID: "p-admin",
		Matcher: matcher,
		Router:  rtr,
	})

	h := newAdminHandler(c, matcher, rtr, syncCli)

	// 1. /health
	recHealth := httptest.NewRecorder()
	h.ServeHTTP(recHealth, httptest.NewRequest(http.MethodGet, "/health", nil))
	if recHealth.Code != http.StatusOK || recHealth.Body.String() != "OK" {
		t.Fatalf("unexpected /health response: %d %q", recHealth.Code, recHealth.Body.String())
	}

	// 2. /metrics
	recMetrics := httptest.NewRecorder()
	h.ServeHTTP(recMetrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if recMetrics.Code != http.StatusOK || !strings.Contains(recMetrics.Body.String(), "caas_proxy_") {
		t.Fatalf("expected Prometheus metrics with caas_proxy_ prefix, got %d", recMetrics.Code)
	}

	// 3. /rules
	recRules := httptest.NewRecorder()
	h.ServeHTTP(recRules, httptest.NewRequest(http.MethodGet, "/rules", nil))
	if recRules.Code != http.StatusOK {
		t.Fatalf("expected 200 on /rules, got %d", recRules.Code)
	}
	var rulesResp struct {
		RulesetVersion int64               `json:"ruleset_version"`
		Rules          []schemas.CacheRule `json:"rules"`
		Services       []string            `json:"services"`
	}
	if err := json.NewDecoder(recRules.Body).Decode(&rulesResp); err != nil {
		t.Fatalf("failed to decode /rules response: %v", err)
	}
	if len(rulesResp.Rules) != 1 || rulesResp.Rules[0].RuleID != "r-admin" || len(rulesResp.Services) != 1 {
		t.Fatalf("unexpected /rules payload: %+v", rulesResp)
	}

	// 4. /flush rejects GET, succeeds on POST and clears cache.
	recFlushGet := httptest.NewRecorder()
	h.ServeHTTP(recFlushGet, httptest.NewRequest(http.MethodGet, "/flush", nil))
	if recFlushGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET /flush, got %d", recFlushGet.Code)
	}

	recFlushPost := httptest.NewRecorder()
	h.ServeHTTP(recFlushPost, httptest.NewRequest(http.MethodPost, "/flush", nil))
	if recFlushPost.Code != http.StatusOK {
		t.Fatalf("expected 200 for POST /flush, got %d", recFlushPost.Code)
	}
	if c.Len() != 0 || c.CurrentBytes() != 0 {
		t.Fatalf("expected cache to be empty after /flush, len=%d bytes=%d", c.Len(), c.CurrentBytes())
	}
}

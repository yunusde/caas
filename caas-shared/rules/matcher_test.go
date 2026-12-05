package rules

import (
	"sync"
	"testing"

	"caas-shared/schemas"
)

func TestMatcherPrecedenceAndKinds(t *testing.T) {
	exclusions := []schemas.ExclusionRule{
		{Method: "*", PathPattern: "/auth/*"},
		{Method: "*", PathPattern: "~^/oauth/.*"},
	}
	staticRules := []schemas.CacheRule{
		{RuleID: "static-1", ServiceID: "catalog", Method: "GET", PathPattern: "/catalog/config", Phase: schemas.PhaseLive, TTLSeconds: 60},
	}

	m, err := NewMatcher(exclusions, staticRules)
	if err != nil {
		t.Fatalf("NewMatcher error: %v", err)
	}

	err = m.UpdateDynamicRules([]schemas.CacheRule{
		{RuleID: "dyn-regex", ServiceID: "catalog", Method: "GET", PathPattern: "~^/catalog/products/[^/]+$", Phase: schemas.PhaseShadow, TTLSeconds: 30},
		{RuleID: "dyn-wild-short", ServiceID: "catalog", Method: "GET", PathPattern: "/catalog/*", Phase: schemas.PhaseLive, TTLSeconds: 10},
		{RuleID: "dyn-wild-long", ServiceID: "catalog", Method: "GET", PathPattern: "/catalog/special/*", Phase: schemas.PhaseLive, TTLSeconds: 20},
		{RuleID: "dyn-exact", ServiceID: "catalog", Method: "GET", PathPattern: "/catalog/special/featured", Phase: schemas.PhaseLive, TTLSeconds: 45},
		{RuleID: "dyn-paused", ServiceID: "catalog", Method: "GET", PathPattern: "/catalog/paused", Phase: schemas.PhasePaused, TTLSeconds: 45},
		{RuleID: "dyn-auth-override-attempt", ServiceID: "catalog", Method: "GET", PathPattern: "/auth/me", Phase: schemas.PhaseLive, TTLSeconds: 60},
	})
	if err != nil {
		t.Fatalf("UpdateDynamicRules error: %v", err)
	}

	// Exclusions always win.
	if res := m.Match("catalog", "GET", "/auth/me"); !res.Excluded || res.Matched {
		t.Fatalf("expected /auth/me to be excluded, got %+v", res)
	}
	if res := m.Match("catalog", "POST", "/oauth/token"); !res.Excluded {
		t.Fatalf("expected /oauth/token to be excluded")
	}

	// Static rule wins over dynamic wildcard.
	if res := m.Match("catalog", "GET", "/catalog/config"); !res.Matched || res.Rule.RuleID != "static-1" {
		t.Fatalf("expected static-1, got %+v", res)
	}

	// Exact beats wildcard.
	if res := m.Match("catalog", "GET", "/catalog/special/featured"); !res.Matched || res.Rule.RuleID != "dyn-exact" {
		t.Fatalf("expected dyn-exact, got %+v", res)
	}

	// Longer wildcard beats shorter wildcard.
	if res := m.Match("catalog", "GET", "/catalog/special/items"); !res.Matched || res.Rule.RuleID != "dyn-wild-long" {
		t.Fatalf("expected dyn-wild-long, got %+v", res)
	}

	// Paused rule does not match directly (falls through to wildcard /catalog/* here).
	if res := m.Match("catalog", "GET", "/catalog/paused"); res.Rule.RuleID == "dyn-paused" {
		t.Fatalf("paused rule should not match")
	}

	// Different service does not match catalog rules.
	if res := m.Match("other-svc", "GET", "/catalog/config"); res.Matched {
		t.Fatalf("expected no match for different service, got %+v", res)
	}
}

func TestMatcherConcurrentUpdate(t *testing.T) {
	m, err := NewMatcher(nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_ = m.Match("svc", "GET", "/items/42")
			}
		}()
	}

	for j := 0; j < 50; j++ {
		_ = m.UpdateDynamicRules([]schemas.CacheRule{
			{RuleID: "r1", ServiceID: "svc", Method: "GET", PathPattern: "~^/items/[^/]+$", Phase: schemas.PhaseLive, TTLSeconds: 30},
		})
	}
	wg.Wait()
}

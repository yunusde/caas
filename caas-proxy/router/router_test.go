package router

import (
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"

	"caas-shared/schemas"
)

func TestRouterSidecarDefaultFallback(t *testing.T) {
	r, err := NewRouter("product-svc", "http://127.0.0.1:3000", nil)
	if err != nil {
		t.Fatalf("NewRouter failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "http://proxy.local/api/v1/products/42", nil)
	target, ok := r.Resolve(req)
	if !ok {
		t.Fatalf("expected default upstream to resolve")
	}
	if target.ServiceID != "product-svc" {
		t.Fatalf("expected service product-svc, got %q", target.ServiceID)
	}
	if target.Target.String() != "http://127.0.0.1:3000" {
		t.Fatalf("unexpected target URL %q", target.Target.String())
	}
	if target.ForwardPath != "/api/v1/products/42" {
		t.Fatalf("unexpected forward path %q", target.ForwardPath)
	}

	ids := r.ServiceIDs()
	if len(ids) != 1 || ids[0] != "product-svc" {
		t.Fatalf("unexpected ServiceIDs: %v", ids)
	}
}

func TestRouterGatewayHostPrefixAndStripPrefix(t *testing.T) {
	staticRoutes := []schemas.ServiceRoute{
		{
			ServiceID:   "catalog-api",
			Upstream:    "http://catalog:3001",
			PathPrefix:  "/catalog",
			StripPrefix: true,
		},
		{
			ServiceID:   "catalog-v2",
			Upstream:    "http://catalog-v2:3002",
			PathPrefix:  "/catalog/v2",
			StripPrefix: true,
		},
		{
			ServiceID:   "users-api",
			Upstream:    "http://users:3003",
			PathPrefix:  "/users",
			StripPrefix: false,
		},
		{
			ServiceID:   "host-api",
			Upstream:    "http://host-svc:3004",
			Host:        "API.Example.com:8080",
			PathPrefix:  "/v1",
			StripPrefix: true,
		},
		{
			ServiceID: "ipv6-api",
			Upstream:  "http://ipv6-svc:3005",
			Host:      "[::1]",
		},
	}

	r, err := NewRouter("fallback-svc", "http://fallback:3099", staticRoutes)
	if err != nil {
		t.Fatalf("NewRouter failed: %v", err)
	}

	cases := []struct {
		name        string
		host        string
		path        string
		wantService string
		wantPath    string
	}{
		{
			name:        "longest prefix wins with strip_prefix",
			host:        "gateway.local",
			path:        "/catalog/v2/items",
			wantService: "catalog-v2",
			wantPath:    "/items",
		},
		{
			name:        "prefix exact match strips to root",
			host:        "gateway.local",
			path:        "/catalog",
			wantService: "catalog-api",
			wantPath:    "/",
		},
		{
			name:        "prefix with trailing slash strips to root",
			host:        "gateway.local",
			path:        "/catalog/",
			wantService: "catalog-api",
			wantPath:    "/",
		},
		{
			name:        "prefix does not match sibling segment",
			host:        "gateway.local",
			path:        "/users-admin/list",
			wantService: "fallback-svc",
			wantPath:    "/users-admin/list",
		},
		{
			name:        "prefix without strip_prefix preserves path",
			host:        "gateway.local",
			path:        "/users/me",
			wantService: "users-api",
			wantPath:    "/users/me",
		},
		{
			name:        "host+prefix case-insensitive and port-stripped",
			host:        "api.example.com:9999",
			path:        "/v1/orders",
			wantService: "host-api",
			wantPath:    "/orders",
		},
		{
			name:        "ipv6 host with port",
			host:        "[::1]:8080",
			path:        "/ping",
			wantService: "ipv6-api",
			wantPath:    "/ping",
		},
		{
			name:        "unmatched falls back to default",
			host:        "gateway.local",
			path:        "/unknown/path",
			wantService: "fallback-svc",
			wantPath:    "/unknown/path",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+tc.path, nil)
			req.Host = tc.host
			got, ok := r.Resolve(req)
			if !ok {
				t.Fatalf("expected route match")
			}
			if got.ServiceID != tc.wantService || got.ForwardPath != tc.wantPath {
				t.Fatalf("got (%q, %q), want (%q, %q)", got.ServiceID, got.ForwardPath, tc.wantService, tc.wantPath)
			}
		})
	}
}

func TestRouterDynamicUpdatesAndConcurrency(t *testing.T) {
	r, err := NewRouter("", "", []schemas.ServiceRoute{
		{ServiceID: "catalog", Upstream: "http://static-catalog:3000", PathPrefix: "/catalog"},
	})
	if err != nil {
		t.Fatalf("NewRouter failed: %v", err)
	}

	// Unmatched when no default upstream.
	if _, ok := r.Resolve(httptest.NewRequest(http.MethodGet, "http://gw/orders", nil)); ok {
		t.Fatalf("expected unmatched request to return false")
	}

	// Dynamic update overrides catalog upstream and adds orders service.
	err = r.UpdateDynamicRoutes([]schemas.ServiceRoute{
		{ServiceID: "catalog", Upstream: "http://dynamic-catalog:4000", PathPrefix: "/catalog"},
		{ServiceID: "orders", Upstream: "http://orders:5000", PathPrefix: "/orders", StripPrefix: true},
		{ServiceID: "", Upstream: "http://ignored:1"}, // invalid empty service_id ignored
	})
	if err != nil {
		t.Fatalf("UpdateDynamicRoutes failed: %v", err)
	}

	gotCatalog, ok := r.Resolve(httptest.NewRequest(http.MethodGet, "http://gw/catalog/items", nil))
	if !ok || gotCatalog.Target.Host != "dynamic-catalog:4000" {
		t.Fatalf("expected overridden catalog target, got %+v ok=%v", gotCatalog, ok)
	}
	gotOrders, ok := r.Resolve(httptest.NewRequest(http.MethodGet, "http://gw/orders/123", nil))
	if !ok || gotOrders.ServiceID != "orders" || gotOrders.ForwardPath != "/123" {
		t.Fatalf("expected dynamic orders route, got %+v ok=%v", gotOrders, ok)
	}

	ids := r.ServiceIDs()
	sort.Strings(ids)
	if len(ids) != 2 || ids[0] != "catalog" || ids[1] != "orders" {
		t.Fatalf("unexpected service IDs: %v", ids)
	}

	// Concurrent Resolve + UpdateDynamicRoutes must be race-free.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_, _ = r.Resolve(httptest.NewRequest(http.MethodGet, "http://gw/orders/1", nil))
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 50; j++ {
			_ = r.UpdateDynamicRoutes([]schemas.ServiceRoute{
				{ServiceID: "orders", Upstream: "http://orders:5000", PathPrefix: "/orders"},
			})
		}
	}()
	wg.Wait()
}

func TestRouterInvalidUpstreamURL(t *testing.T) {
	if _, err := NewRouter("svc", "not-a-valid-url", nil); err == nil {
		t.Fatalf("expected error for invalid default_upstream without scheme/host")
	}
	if _, err := NewRouter("", "", []schemas.ServiceRoute{{ServiceID: "svc", Upstream: "://bad"}}); err == nil {
		t.Fatalf("expected error for invalid static route upstream")
	}
}

func TestRouterBareHostPortForwardsAllPaths(t *testing.T) {
	r, err := NewRouter("demo-api", "localhost:3000", nil)
	if err != nil {
		t.Fatalf("expected bare host:port default_upstream to succeed: %v", err)
	}
	for _, p := range []string{"/catalog/config", "/users/me", "/live/ticker", "/auth/session"} {
		res, ok := r.Resolve(httptest.NewRequest(http.MethodGet, "http://localhost:8080"+p, nil))
		if !ok || res.ServiceID != "demo-api" || res.Target.String() != "http://localhost:3000" || res.ForwardPath != p {
			t.Fatalf("path %s: unexpected resolve result ok=%v res=%+v", p, ok, res)
		}
	}

	// Dynamic catch-all route with only host:port (no path_prefix, no host) forwards all paths.
	if err := r.UpdateDynamicRoutes([]schemas.ServiceRoute{
		{ServiceID: "backend-api", Upstream: "backend.internal:8081"},
	}); err != nil {
		t.Fatalf("expected bare host:port dynamic route to succeed: %v", err)
	}
	res, ok := r.Resolve(httptest.NewRequest(http.MethodPost, "http://localhost:8080/any/arbitrary/path", nil))
	if !ok || res.ServiceID != "backend-api" || res.Target.String() != "http://backend.internal:8081" || res.ForwardPath != "/any/arbitrary/path" {
		t.Fatalf("unexpected catch-all resolve result ok=%v res=%+v", ok, res)
	}
}

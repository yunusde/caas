package keys

import (
	"net/url"
	"testing"
)

func TestGenerateCacheKeyDeterminism(t *testing.T) {
	q1 := url.Values{"b": {"2"}, "a": {"1"}}
	q2 := url.Values{"a": {"1"}, "b": {"2"}}
	h1 := map[string]string{"X-Tenant-ID": "acme", "Accept-Language": "en-US", "Authorization": "Bearer secret1"}
	h2 := map[string]string{"x-tenant-id": "acme", "accept-language": "en-US", "Authorization": "Bearer secret2"}

	k1 := GenerateCacheKey("catalog", 1, 0, "get", "/api/products", q1, h1, []string{"Accept-Language", "X-Tenant-ID"})
	k2 := GenerateCacheKey("catalog", 1, 0, "GET", "/api/products", q2, h2, []string{"X-Tenant-ID", "Accept-Language"})

	if k1 != k2 {
		t.Fatalf("expected identical keys regardless of query/header order or unconfigured auth header; got %s vs %s", k1, k2)
	}

	// Purge epoch change must produce a different key.
	k3 := GenerateCacheKey("catalog", 1, 1, "GET", "/api/products", q2, h2, []string{"X-Tenant-ID", "Accept-Language"})
	if k1 == k3 {
		t.Fatalf("expected different key when purge epoch increments")
	}

	// Variance header value change must produce a different key.
	h3 := map[string]string{"x-tenant-id": "globex", "accept-language": "en-US"}
	k4 := GenerateCacheKey("catalog", 1, 0, "GET", "/api/products", q2, h3, []string{"X-Tenant-ID", "Accept-Language"})
	if k1 == k4 {
		t.Fatalf("expected different key when configured header changes")
	}
}

func TestGenerateConcreteKey(t *testing.T) {
	k1 := GenerateConcreteKey("get", "/products/12", "z=1&a=2")
	k2 := GenerateConcreteKey("GET", "/products/12", "a=2&z=1")
	if k1 != k2 {
		t.Fatalf("expected identical concrete keys, got %q vs %q", k1, k2)
	}
	if k1 != "GET:/products/12?a=2&z=1" {
		t.Fatalf("unexpected concrete key format: %q", k1)
	}
}

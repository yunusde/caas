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

func TestForbiddenAuthHeadersIgnoredInCacheKey(t *testing.T) {
	h1 := map[string]string{"Authorization": "Bearer alice", "Cookie": "sid=1", "X-Api-Key": "k1", "Accept-Language": "en"}
	h2 := map[string]string{"Authorization": "Bearer bob", "Cookie": "sid=2", "X-Api-Key": "k2", "Accept-Language": "en"}

	k1 := GenerateCacheKey("svc", 1, 0, "GET", "/featured", nil, h1, []string{"Authorization", "Cookie", "X-Api-Key", "Accept-Language"})
	k2 := GenerateCacheKey("svc", 1, 0, "GET", "/featured", nil, h2, []string{"Authorization", "Cookie", "X-Api-Key", "Accept-Language"})
	if k1 != k2 {
		t.Fatalf("expected forbidden auth headers to be ignored in cache key generation")
	}

	if err := ValidateCacheKeyHeaders([]string{"Accept-Language", "Authorization"}); err == nil {
		t.Fatalf("expected validation error for Authorization header")
	}
	if err := ValidateCacheKeyHeaders([]string{"Accept-Language", "X-Currency"}); err != nil {
		t.Fatalf("unexpected validation error for safe headers: %v", err)
	}
}

func TestHashRequestBodyCanonicalJSONAndFields(t *testing.T) {
	bodyA := []byte(`{"b": 2, "a": 1, "nested": {"y": true, "x": "ok"}}`)
	bodyB := []byte(`{"nested":{"x":"ok","y":true},"a":1,"b":2}`)
	bodyC := []byte(`{"a": 1, "b": 3, "nested": {"x": "ok", "y": true}}`)

	hA := HashRequestBody(bodyA, nil)
	hB := HashRequestBody(bodyB, nil)
	hC := HashRequestBody(bodyC, nil)
	if hA == "" || hA != hB {
		t.Fatalf("expected identical canonical JSON hash, got %q vs %q", hA, hB)
	}
	if hA == hC {
		t.Fatalf("expected different hash for different JSON values")
	}

	// JSONPath subset should ignore volatile fields like request_id.
	req1 := []byte(`{"request_id": "req-111", "query": "cache", "filters": {"category": "compute", "page": 1}}`)
	req2 := []byte(`{"request_id": "req-999", "filters": {"page": 1, "category": "compute"}, "query": "cache"}`)
	req3 := []byte(`{"request_id": "req-999", "filters": {"page": 2, "category": "compute"}, "query": "cache"}`)

	fields := []string{"$.query", "$.filters.category", "$.filters.page"}
	f1 := HashRequestBody(req1, fields)
	f2 := HashRequestBody(req2, fields)
	f3 := HashRequestBody(req3, fields)
	if f1 != f2 {
		t.Fatalf("expected identical subset hash when only request_id differs: %q vs %q", f1, f2)
	}
	if f1 == f3 {
		t.Fatalf("expected different subset hash when selected field changes")
	}

	// Non-JSON fallback hashes raw bytes.
	raw1 := HashRequestBody([]byte("query=cache&page=1"), nil)
	raw2 := HashRequestBody([]byte("query=cache&page=2"), nil)
	if raw1 == "" || raw1 == raw2 {
		t.Fatalf("expected distinct raw body hashes, got %q vs %q", raw1, raw2)
	}
}

func TestGenerateCacheKeyWithBody(t *testing.T) {
	body1 := []byte(`{"category":"compute","q":"edge"}`)
	body2 := []byte(`{"q": "edge", "category": "compute"}`)
	body3 := []byte(`{"category":"storage","q":"edge"}`)

	k1 := GenerateCacheKeyWithBody("svc", 1, 0, "POST", "/catalog/search", nil, nil, nil, body1, true, nil)
	k2 := GenerateCacheKeyWithBody("svc", 1, 0, "POST", "/catalog/search", nil, nil, nil, body2, true, nil)
	k3 := GenerateCacheKeyWithBody("svc", 1, 0, "POST", "/catalog/search", nil, nil, nil, body3, true, nil)
	if k1 != k2 {
		t.Fatalf("expected identical POST cache keys for canonical equivalent JSON bodies")
	}
	if k1 == k3 {
		t.Fatalf("expected different POST cache keys for different JSON bodies")
	}

	// When includeBody is false, body differences are ignored.
	kNoBody1 := GenerateCacheKeyWithBody("svc", 1, 0, "POST", "/catalog/search", nil, nil, nil, body1, false, nil)
	kNoBody3 := GenerateCacheKeyWithBody("svc", 1, 0, "POST", "/catalog/search", nil, nil, nil, body3, false, nil)
	if kNoBody1 != kNoBody3 {
		t.Fatalf("expected identical keys when includeBody is false")
	}

	// Empty body with includeBody=true must equal GenerateCacheKey (backward compatibility).
	kEmpty := GenerateCacheKeyWithBody("svc", 1, 0, "GET", "/catalog/config", nil, nil, nil, nil, true, nil)
	kLegacy := GenerateCacheKey("svc", 1, 0, "GET", "/catalog/config", nil, nil, nil)
	if kEmpty != kLegacy {
		t.Fatalf("expected empty body to preserve legacy GET cache key")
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

	ctxKey := GenerateConcreteKeyWithContext(
		"post",
		"/catalog/search",
		"",
		"abcdef0123456789ffff",
		map[string]string{"Accept-Language": "tr", "Authorization": "Bearer secret"},
		[]string{"Accept-Language", "Authorization"},
	)
	if ctxKey != "POST:/catalog/search#accept-language=tr|body:abcdef0123456789" {
		t.Fatalf("unexpected concrete key with context: %q", ctxKey)
	}
}

func TestHashResponseAndIgnoredHeaders(t *testing.T) {
	body := []byte(`{"price":42}`)
	h1 := map[string]string{
		"Content-Type": "application/json",
		"Date":         "Thu, 10 Dec 2026 10:00:01 GMT",
		"X-Request-Id": "req-1",
		"X-Version":    "v1",
	}
	h2 := map[string]string{
		"Content-Type": "application/json",
		"Date":         "Thu, 10 Dec 2026 10:00:02 GMT",
		"X-Request-Id": "req-2",
		"X-Version":    "v1",
	}
	h3 := map[string]string{
		"Content-Type": "application/json",
		"Date":         "Thu, 10 Dec 2026 10:00:02 GMT",
		"X-Request-Id": "req-2",
		"X-Version":    "v2",
	}

	// Without ignored headers, volatile headers change the response hash.
	if HashResponse(body, h1, nil) == HashResponse(body, h2, nil) {
		t.Fatalf("expected different response hashes when Date and X-Request-Id differ and are not ignored")
	}

	// With Date and X-Request-Id ignored (case-insensitive), h1 and h2 produce identical hashes.
	ignored := []string{"date", "X-Request-ID"}
	if HashResponse(body, h1, ignored) != HashResponse(body, h2, ignored) {
		t.Fatalf("expected identical response hashes when only ignored headers differ")
	}

	// Non-ignored header change (X-Version) still changes the response hash.
	if HashResponse(body, h1, ignored) == HashResponse(body, h3, ignored) {
		t.Fatalf("expected different response hashes when non-ignored header X-Version differs")
	}

	// MergeHeaderLists deduplicates case-insensitively and sorts.
	merged := MergeHeaderLists([]string{"Date", "X-Request-Id"}, []string{"date", "X-Trace-Id"})
	if len(merged) != 3 {
		t.Fatalf("expected 3 merged headers, got %v", merged)
	}
}

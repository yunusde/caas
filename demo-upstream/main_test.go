package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func doReq(t *testing.T, h http.Handler, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return doReqWithBody(t, h, method, path, "", headers)
}

func doReqWithBody(t *testing.T, h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestHealthEndpoint(t *testing.T) {
	srv := NewServer(ServerConfig{DisableLatency: true})
	rr := doReq(t, srv.Handler(), http.MethodGet, "/health", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("expected status=ok, got %q", body["status"])
	}
}

func TestCatalogConfigStatic(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	srv := NewServer(ServerConfig{
		DisableLatency: true,
		Now:            func() time.Time { return now },
	})

	r1 := doReq(t, srv.Handler(), http.MethodGet, "/catalog/config", nil)
	now = now.Add(10 * time.Minute)
	r2 := doReq(t, srv.Handler(), http.MethodGet, "/catalog/config", nil)

	if r1.Code != http.StatusOK || r2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d and %d", r1.Code, r2.Code)
	}
	if hashBytes(r1.Body.Bytes()) != hashBytes(r2.Body.Bytes()) {
		t.Fatalf("expected identical static response across time, got:\n%s\nvs\n%s", r1.Body.String(), r2.Body.String())
	}
}

func TestCatalogRates45sBucketsAndFlip(t *testing.T) {
	// Start cleanly aligned on a 45s bucket boundary.
	baseUnix := int64(1700000010) // 1700000010 / 45 = 37777778, remainder 0
	current := time.Unix(baseUnix, 0).UTC()
	var mu sync.Mutex
	srv := NewServer(ServerConfig{
		DisableLatency: true,
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return current
		},
	})

	// Initial status should be stable_45s.
	st := doReq(t, srv.Handler(), http.MethodGet, "/admin/status", nil)
	if st.Code != http.StatusOK {
		t.Fatalf("status expected 200, got %d", st.Code)
	}
	var statusPayload map[string]any
	if err := json.Unmarshal(st.Body.Bytes(), &statusPayload); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if statusPayload["rates_volatile"] != false || statusPayload["mode"] != "stable_45s" {
		t.Fatalf("unexpected initial status: %+v", statusPayload)
	}

	// Same 45s window -> identical response hash.
	r1 := doReq(t, srv.Handler(), http.MethodGet, "/catalog/rates", nil)
	mu.Lock()
	current = current.Add(20 * time.Second)
	mu.Unlock()
	r2 := doReq(t, srv.Handler(), http.MethodGet, "/catalog/rates", nil)
	if hashBytes(r1.Body.Bytes()) != hashBytes(r2.Body.Bytes()) {
		t.Fatalf("expected identical /catalog/rates within same 45s window")
	}

	// Next 45s window -> deterministic change.
	mu.Lock()
	current = current.Add(30 * time.Second) // +50s total -> next bucket
	mu.Unlock()
	r3 := doReq(t, srv.Handler(), http.MethodGet, "/catalog/rates", nil)
	if hashBytes(r1.Body.Bytes()) == hashBytes(r3.Body.Bytes()) {
		t.Fatalf("expected /catalog/rates to change in next 45s window")
	}

	// Flip to volatile mode via POST /admin/flip-rates.
	flip1 := doReq(t, srv.Handler(), http.MethodPost, "/admin/flip-rates", nil)
	if flip1.Code != http.StatusOK {
		t.Fatalf("flip-rates expected 200, got %d", flip1.Code)
	}
	var flipBody map[string]any
	if err := json.Unmarshal(flip1.Body.Bytes(), &flipBody); err != nil {
		t.Fatalf("decode flip response: %v", err)
	}
	if flipBody["rates_volatile"] != true || flipBody["mode"] != "volatile" {
		t.Fatalf("expected volatile mode after flip, got %+v", flipBody)
	}

	// In volatile mode, consecutive requests at identical timestamp must differ.
	v1 := doReq(t, srv.Handler(), http.MethodGet, "/catalog/rates", nil)
	v2 := doReq(t, srv.Handler(), http.MethodGet, "/catalog/rates", nil)
	if hashBytes(v1.Body.Bytes()) == hashBytes(v2.Body.Bytes()) {
		t.Fatalf("expected /catalog/rates to change on every request in volatile mode")
	}

	// Toggle back to stable mode.
	flip2 := doReq(t, srv.Handler(), http.MethodPost, "/admin/flip-rates", nil)
	if flip2.Code != http.StatusOK {
		t.Fatalf("second flip-rates expected 200, got %d", flip2.Code)
	}
	s1 := doReq(t, srv.Handler(), http.MethodGet, "/catalog/rates", nil)
	s2 := doReq(t, srv.Handler(), http.MethodGet, "/catalog/rates", nil)
	if hashBytes(s1.Body.Bytes()) != hashBytes(s2.Body.Bytes()) {
		t.Fatalf("expected /catalog/rates to be stable again after toggling back")
	}

	// Explicit query parameter control & validation.
	expTrue := doReq(t, srv.Handler(), http.MethodPost, "/admin/flip-rates?volatile=true", nil)
	if expTrue.Code != http.StatusOK || !strings.Contains(expTrue.Body.String(), `"rates_volatile":true`) {
		t.Fatalf("expected explicit volatile=true to work, got %d %s", expTrue.Code, expTrue.Body.String())
	}
	expBad := doReq(t, srv.Handler(), http.MethodPost, "/admin/flip-rates?volatile=maybe", nil)
	if expBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid volatile param, got %d", expBad.Code)
	}
}

func TestCatalogProducts50IDsAnd90sWindow(t *testing.T) {
	baseUnix := int64(1700000100) // 1700000100 / 90 = 18888890, remainder 0
	current := time.Unix(baseUnix, 0).UTC()
	srv := NewServer(ServerConfig{
		DisableLatency: true,
		Now:            func() time.Time { return current },
	})

	seenHashes := make(map[string]int, 50)
	for id := 1; id <= 50; id++ {
		rr := doReq(t, srv.Handler(), http.MethodGet, fmt.Sprintf("/catalog/products/%d", id), nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("product %d expected 200, got %d", id, rr.Code)
		}
		h := hashBytes(rr.Body.Bytes())
		if prev, exists := seenHashes[h]; exists {
			t.Fatalf("product %d collided with product %d hash", id, prev)
		}
		seenHashes[h] = id
	}

	// Same product within 90s bucket is identical; next 90s bucket changes.
	p1a := doReq(t, srv.Handler(), http.MethodGet, "/catalog/products/7", nil)
	current = current.Add(45 * time.Second)
	p1b := doReq(t, srv.Handler(), http.MethodGet, "/catalog/products/7", nil)
	if hashBytes(p1a.Body.Bytes()) != hashBytes(p1b.Body.Bytes()) {
		t.Fatalf("expected product 7 to stay stable within 90s bucket")
	}

	current = current.Add(50 * time.Second) // +95s total -> next bucket
	p1c := doReq(t, srv.Handler(), http.MethodGet, "/catalog/products/7", nil)
	if hashBytes(p1a.Body.Bytes()) == hashBytes(p1c.Body.Bytes()) {
		t.Fatalf("expected product 7 to change in next 90s bucket")
	}

	// Invalid IDs return 404.
	for _, bad := range []string{"0", "51", "-1", "abc"} {
		rr := doReq(t, srv.Handler(), http.MethodGet, "/catalog/products/"+bad, nil)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("product %q expected 404, got %d", bad, rr.Code)
		}
	}
}

func TestCatalogFeaturedSharedBehindAuth(t *testing.T) {
	srv := NewServer(ServerConfig{DisableLatency: true})

	// Missing Authorization -> 401.
	unauth := doReq(t, srv.Handler(), http.MethodGet, "/catalog/featured", nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Authorization, got %d", unauth.Code)
	}

	// Different authenticated users receive the exact same payload.
	tokens := []string{"Bearer user-alice", "Bearer user-bob", "Bearer user-charlie", "Bearer user-dave"}
	var baseline string
	for _, tok := range tokens {
		rr := doReq(t, srv.Handler(), http.MethodGet, "/catalog/featured", map[string]string{
			"Authorization": tok,
		})
		if rr.Code != http.StatusOK {
			t.Fatalf("token %q expected 200, got %d", tok, rr.Code)
		}
		h := hashBytes(rr.Body.Bytes())
		if baseline == "" {
			baseline = h
		} else if h != baseline {
			t.Fatalf("expected shared payload across users; token %q differed", tok)
		}
	}
}

func TestCatalogFeaturedQueryPostPartialBodyEffect(t *testing.T) {
	srv := NewServer(ServerConfig{DisableLatency: true})

	// Missing Authorization -> 401.
	unauth := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/featured/query", `{"category":"compute"}`, map[string]string{
		"Content-Type": "application/json",
	})
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Authorization, got %d", unauth.Code)
	}

	// Invalid JSON -> 400.
	badJSON := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/featured/query", `{not-json`, map[string]string{
		"Authorization": "Bearer user-alice",
		"Content-Type":  "application/json",
	})
	if badJSON.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d", badJSON.Code)
	}

	// Same effective fields (category, region, limit) with different ignored fields and different users -> identical payload.
	r1 := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/featured/query",
		`{"category":"compute","region":"us-east","limit":3,"request_id":"req-1","client_timestamp":"2026-12-08T01:00:00Z","trace_note":"alpha"}`,
		map[string]string{"Authorization": "Bearer user-alice", "Content-Type": "application/json"},
	)
	r2 := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/featured/query",
		`{"limit":3,"region":"us-east","category":"compute","request_id":"req-999","client_timestamp":"2026-12-08T02:00:00Z","trace_note":"beta"}`,
		map[string]string{"Authorization": "Bearer user-bob", "Content-Type": "application/json"},
	)
	if r1.Code != http.StatusOK || r2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d and %d", r1.Code, r2.Code)
	}
	if hashBytes(r1.Body.Bytes()) != hashBytes(r2.Body.Bytes()) {
		t.Fatalf("expected identical payload when only ignored fields and user differ:\n%s\nvs\n%s", r1.Body.String(), r2.Body.String())
	}

	// Changing any effective field must change the response.
	rDiffCat := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/featured/query",
		`{"category":"storage","region":"us-east","limit":3,"request_id":"req-1"}`,
		map[string]string{"Authorization": "Bearer user-alice", "Content-Type": "application/json"},
	)
	if hashBytes(r1.Body.Bytes()) == hashBytes(rDiffCat.Body.Bytes()) {
		t.Fatalf("expected different payload when category changes")
	}

	rDiffRegion := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/featured/query",
		`{"category":"compute","region":"eu-central","limit":3,"request_id":"req-1"}`,
		map[string]string{"Authorization": "Bearer user-alice", "Content-Type": "application/json"},
	)
	if hashBytes(r1.Body.Bytes()) == hashBytes(rDiffRegion.Body.Bytes()) {
		t.Fatalf("expected different payload when region changes")
	}

	rDiffLimit := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/featured/query",
		`{"category":"compute","region":"us-east","limit":2,"request_id":"req-1"}`,
		map[string]string{"Authorization": "Bearer user-alice", "Content-Type": "application/json"},
	)
	if hashBytes(r1.Body.Bytes()) == hashBytes(rDiffLimit.Body.Bytes()) {
		t.Fatalf("expected different payload when limit changes")
	}
}

func TestCatalogSearchPostBodyAndHeaderVariance(t *testing.T) {
	fixed := time.Unix(1700000100, 0).UTC()
	srv := NewServer(ServerConfig{
		DisableLatency: true,
		Now:            func() time.Time { return fixed },
	})

	r1 := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/search",
		`{"category":"compute","limit":4}`,
		map[string]string{"Content-Type": "application/json", "Accept-Language": "en", "X-Currency": "USD"},
	)
	r2 := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/search",
		`{"limit":4,"category":"compute"}`,
		map[string]string{"Content-Type": "application/json", "Accept-Language": "en", "X-Currency": "USD"},
	)
	if r1.Code != http.StatusOK || r2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d and %d", r1.Code, r2.Code)
	}
	if r1.Header().Get("Vary") != "Accept-Language, X-Currency" {
		t.Fatalf("expected Vary header, got %q", r1.Header().Get("Vary"))
	}
	if hashBytes(r1.Body.Bytes()) != hashBytes(r2.Body.Bytes()) {
		t.Fatalf("expected identical payload for equivalent POST search body + headers")
	}

	rDiffLang := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/search",
		`{"category":"compute","limit":4}`,
		map[string]string{"Content-Type": "application/json", "Accept-Language": "tr", "X-Currency": "USD"},
	)
	if hashBytes(r1.Body.Bytes()) == hashBytes(rDiffLang.Body.Bytes()) {
		t.Fatalf("expected different payload when Accept-Language changes")
	}

	rDiffCur := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/search",
		`{"category":"compute","limit":4}`,
		map[string]string{"Content-Type": "application/json", "Accept-Language": "en", "X-Currency": "EUR"},
	)
	if hashBytes(r1.Body.Bytes()) == hashBytes(rDiffCur.Body.Bytes()) {
		t.Fatalf("expected different payload when X-Currency changes")
	}

	rDiffCat := doReqWithBody(t, srv.Handler(), http.MethodPost, "/catalog/search",
		`{"category":"storage","limit":4}`,
		map[string]string{"Content-Type": "application/json", "Accept-Language": "en", "X-Currency": "USD"},
	)
	if hashBytes(r1.Body.Bytes()) == hashBytes(rDiffCat.Body.Bytes()) {
		t.Fatalf("expected different payload when body category changes")
	}
}

func TestUsersMePersonalizedPrivate(t *testing.T) {
	srv := NewServer(ServerConfig{DisableLatency: true})

	// Missing Authorization -> 401.
	unauth := doReq(t, srv.Handler(), http.MethodGet, "/users/me", nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Authorization, got %d", unauth.Code)
	}

	// Different users get distinct payloads; same user gets deterministic payload.
	tokens := []string{"Bearer user-alice", "Bearer user-bob", "Bearer user-charlie", "Bearer user-dave"}
	hashes := make(map[string]string, len(tokens))
	for _, tok := range tokens {
		r1 := doReq(t, srv.Handler(), http.MethodGet, "/users/me", map[string]string{"Authorization": tok})
		r2 := doReq(t, srv.Handler(), http.MethodGet, "/users/me", map[string]string{"Authorization": tok})
		if r1.Code != http.StatusOK || r2.Code != http.StatusOK {
			t.Fatalf("token %q expected 200, got %d/%d", tok, r1.Code, r2.Code)
		}
		h1, h2 := hashBytes(r1.Body.Bytes()), hashBytes(r2.Body.Bytes())
		if h1 != h2 {
			t.Fatalf("expected deterministic payload for same token %q", tok)
		}
		if prevTok, dup := hashes[h1]; dup {
			t.Fatalf("expected distinct payloads for different users, %q collided with %q", tok, prevTok)
		}
		hashes[h1] = tok
	}
}

func TestLiveTickerVolatile(t *testing.T) {
	fixed := time.Unix(1700000000, 0).UTC()
	srv := NewServer(ServerConfig{
		DisableLatency: true,
		Now:            func() time.Time { return fixed },
	})

	seen := make(map[string]struct{}, 10)
	for i := 0; i < 10; i++ {
		rr := doReq(t, srv.Handler(), http.MethodGet, "/live/ticker", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("ticker expected 200, got %d", rr.Code)
		}
		h := hashBytes(rr.Body.Bytes())
		if _, dup := seen[h]; dup {
			t.Fatalf("expected /live/ticker to change on every request (duplicate at %d)", i)
		}
		seen[h] = struct{}{}
	}
}

func TestAuthSessionSafetyBypassHeaders(t *testing.T) {
	srv := NewServer(ServerConfig{DisableLatency: true})
	rr := doReq(t, srv.Handler(), http.MethodGet, "/auth/session", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	res := rr.Result()
	defer res.Body.Close()
	_, _ = io.ReadAll(res.Body)

	cc := res.Header.Get("Cache-Control")
	if !strings.Contains(cc, "private") || !strings.Contains(cc, "no-store") {
		t.Fatalf("expected Cache-Control private, no-store; got %q", cc)
	}
	cookies := res.Cookies()
	if len(cookies) == 0 || cookies[0].Name != "caas_session" {
		t.Fatalf("expected Set-Cookie caas_session, got %+v", cookies)
	}
}

func TestConcurrentRequestsRaceSafety(t *testing.T) {
	srv := NewServer(ServerConfig{DisableLatency: true})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	var wg sync.WaitGroup
	paths := []string{
		"/catalog/config",
		"/catalog/rates",
		"/catalog/products/1",
		"/catalog/products/42",
		"/catalog/featured",
		"/users/me",
		"/live/ticker",
		"/auth/session",
		"/admin/status",
		"/health",
	}

	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			cli := ts.Client()
			for i := 0; i < 20; i++ {
				if worker == 0 && i%5 == 0 {
					req, _ := http.NewRequest(http.MethodPost, ts.URL+"/admin/flip-rates", nil)
					resp, err := cli.Do(req)
					if err != nil {
						t.Errorf("flip error: %v", err)
						continue
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
					continue
				}
				p := paths[(worker+i)%len(paths)]
				req, _ := http.NewRequest(http.MethodGet, ts.URL+p, nil)
				req.Header.Set("Authorization", fmt.Sprintf("Bearer user-%d", worker%4))
				resp, err := cli.Do(req)
				if err != nil {
					t.Errorf("get %s error: %v", p, err)
					continue
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}(w)
	}
	wg.Wait()
}

func TestCatalogDated30sStaticPayloadAndDateHeader(t *testing.T) {
	now := time.Date(2026, 12, 10, 15, 0, 1, 0, time.UTC)
	srv := NewServer(ServerConfig{
		DisableLatency: true,
		Now:            func() time.Time { return now },
	})

	get := func() (*httptest.ResponseRecorder, string) {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/catalog/dated", nil))
		return rec, rec.Body.String()
	}

	r1, b1 := get()
	now = now.Add(5 * time.Second) // still in same 30s bucket (t=6s), but Date header changed
	r2, b2 := get()
	now = now.Add(30 * time.Second) // next 30s bucket (t=36s)
	r3, b3 := get()

	if r1.Code != http.StatusOK || r2.Code != http.StatusOK || r3.Code != http.StatusOK {
		t.Fatalf("expected 200 OK across all calls, got %d %d %d", r1.Code, r2.Code, r3.Code)
	}
	if b1 != b2 {
		t.Fatalf("expected identical body within 30s window, got:\n%s\nvs\n%s", b1, b2)
	}
	if r1.Header().Get("Date") == r2.Header().Get("Date") {
		t.Fatalf("expected Date header to change per second, got %q", r1.Header().Get("Date"))
	}
	if b1 == b3 {
		t.Fatalf("expected body to change after 30s window boundary")
	}
}

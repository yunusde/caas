package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"caas-cp/advisor"
	"caas-cp/analyzer"
	"caas-cp/config"
	"caas-cp/lifecycle"
	"caas-cp/store"
	"caas-shared/schemas"
)

func setupTestServer(t *testing.T, adv advisor.Advisor, uiDir string) (*httptest.Server, store.Repository) {
	t.Helper()
	repo, err := store.NewSQLiteStore(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	cfg := config.DefaultConfig()
	eng := analyzer.New(cfg.Analyzer, repo)
	mgr := lifecycle.NewManager(repo, cfg.CircuitBreaker)

	srv := NewServer(ServerOptions{
		Repo:      repo,
		Analyzer:  eng,
		Lifecycle: mgr,
		Advisor:   adv,
		UIDir:     uiDir,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, repo
}

func doJSON(t *testing.T, method, url string, body any) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	return resp
}

func TestEndToEndRESTAPIAndSSESync(t *testing.T) {
	// Mock OpenAI server for /suggestions/{id}/advise
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]string{
						"content": `{"rationale":"Static catalog config is ideal for caching.","risk_notes":[],"recommended_action":"Shadow then promote"}`,
					},
				},
			},
		})
	}))
	defer mockLLM.Close()

	// Create dummy SPA UI directory to verify static serving & fallback.
	uiDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<html><body>CaaS UI</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "app.js"), []byte("console.log('caas');"), 0o644); err != nil {
		t.Fatal(err)
	}

	adv := advisor.NewLLMAdvisor(advisor.LLMOptions{
		Provider: "openai",
		APIURL:   mockLLM.URL,
		APIKey:   "mock-key",
		Timeout:  2 * time.Second,
	})
	ts, _ := setupTestServer(t, adv, uiDir)

	// 1. Health & CORS preflight
	resp := doJSON(t, http.MethodGet, ts.URL+"/api/v1/health", nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("unexpected health response: status=%d cors=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	resp.Body.Close()

	optResp := doJSON(t, http.MethodOptions, ts.URL+"/api/v1/rules", nil)
	if optResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 for CORS preflight, got %d", optResp.StatusCode)
	}
	optResp.Body.Close()

	// 2. SPA static asset + client-side route fallback
	jsResp := doJSON(t, http.MethodGet, ts.URL+"/app.js", nil)
	jsBody, _ := io.ReadAll(jsResp.Body)
	jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK || !strings.Contains(string(jsBody), "caas") {
		t.Fatalf("expected static app.js, got %d %q", jsResp.StatusCode, string(jsBody))
	}
	spaResp := doJSON(t, http.MethodGet, ts.URL+"/suggestions", nil)
	spaBody, _ := io.ReadAll(spaResp.Body)
	spaResp.Body.Close()
	if spaResp.StatusCode != http.StatusOK || !strings.Contains(string(spaBody), "CaaS UI") {
		t.Fatalf("expected SPA index.html fallback, got %d %q", spaResp.StatusCode, string(spaBody))
	}

	// 3. Connect SSE stream BEFORE mutating services/rules
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/api/v1/proxy/sync/stream?proxy_id=proxy-edge-1", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer sseResp.Body.Close()

	sseEvents := make(chan schemas.SyncStreamEvent, 16)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data:") {
				raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				var ev schemas.SyncStreamEvent
				if err := json.Unmarshal([]byte(raw), &ev); err == nil {
					sseEvents <- ev
				}
			}
		}
	}()

	nextSSE := func(wantType string) schemas.SyncStreamEvent {
		t.Helper()
		select {
		case ev := <-sseEvents:
			if wantType != "" && ev.Type != wantType {
				t.Fatalf("expected SSE event type %q, got %+v", wantType, ev)
			}
			return ev
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for SSE event %q", wantType)
			return schemas.SyncStreamEvent{}
		}
	}

	// 4. Register service -> triggers SSE ruleset_updated
	svcResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/services", schemas.CreateServiceRequest{
		ServiceID:  "catalog-api",
		Upstream:   "http://demo-upstream:3000",
		PathPrefix: "/catalog",
	})
	if svcResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for POST /services, got %d", svcResp.StatusCode)
	}
	svcResp.Body.Close()
	nextSSE("ruleset_updated")

	listSvcResp := doJSON(t, http.MethodGet, ts.URL+"/api/v1/services", nil)
	var listSvcs schemas.ListServicesResponse
	_ = json.NewDecoder(listSvcResp.Body).Decode(&listSvcs)
	listSvcResp.Body.Close()
	if len(listSvcs.Services) != 1 || listSvcs.Services[0].ServiceID != "catalog-api" {
		t.Fatalf("unexpected services list: %+v", listSvcs)
	}

	// 5. Ingest traffic events (static /catalog/config + personalized /users/me)
	base := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)
	var events []schemas.TrafficEvent
	for i := 0; i < 25; i++ {
		events = append(events, schemas.TrafficEvent{
			ServiceID:      "catalog-api",
			Method:         "GET",
			Path:           "/catalog/config",
			Timestamp:      base.Add(time.Duration(i*2) * time.Second),
			ResponseStatus: 200,
			ResponseHash:   "cfg-hash-1",
			ResponseSize:   1024,
			LatencyMS:      160,
		})
		user := fmt.Sprintf("user-%d", i%3)
		events = append(events, schemas.TrafficEvent{
			ServiceID:       "users-api",
			Method:          "GET",
			Path:            "/users/me",
			Timestamp:       base.Add(time.Duration(i*2) * time.Second),
			HasAuthHeader:   true,
			AuthFingerprint: user,
			ResponseStatus:  200,
			ResponseHash:    "me-" + user,
			ResponseSize:    300,
			LatencyMS:       75,
		})
	}

	ingResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/proxy/ingest", schemas.TrafficEventBatch{
		ProxyID: "proxy-edge-1",
		Events:  events,
	})
	if ingResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 for ingest, got %d", ingResp.StatusCode)
	}
	ingResp.Body.Close()

	// 6. List endpoints & inspect detail
	epResp := doJSON(t, http.MethodGet, ts.URL+"/api/v1/endpoints?service_id=catalog-api", nil)
	var listEps schemas.ListEndpointsResponse
	_ = json.NewDecoder(epResp.Body).Decode(&listEps)
	epResp.Body.Close()
	if len(listEps.Endpoints) != 1 || listEps.Endpoints[0].RouteTemplate != "/catalog/config" {
		t.Fatalf("unexpected filtered endpoints: %+v", listEps)
	}

	detailResp := doJSON(t, http.MethodGet, ts.URL+"/api/v1/endpoints/"+listEps.Endpoints[0].ID, nil)
	var detail schemas.EndpointDetailResponse
	_ = json.NewDecoder(detailResp.Body).Decode(&detail)
	detailResp.Body.Close()
	if detail.Suggestion == nil || len(detail.StabilitySamples) == 0 {
		t.Fatalf("expected suggestion and stability samples in detail response: %+v", detail)
	}

	// 7. List suggestions -> trigger LLM advisor -> move to shadow
	sugResp := doJSON(t, http.MethodGet, ts.URL+"/api/v1/suggestions?status=pending", nil)
	var listSugs schemas.ListSuggestionsResponse
	_ = json.NewDecoder(sugResp.Body).Decode(&listSugs)
	sugResp.Body.Close()
	if len(listSugs.Suggestions) != 1 {
		t.Fatalf("expected 1 pending suggestion (personalized blocked), got %+v", listSugs.Suggestions)
	}
	sugID := listSugs.Suggestions[0].ID

	advResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/suggestions/"+sugID+"/advise", nil)
	var advised schemas.Suggestion
	_ = json.NewDecoder(advResp.Body).Decode(&advised)
	advResp.Body.Close()
	if advResp.StatusCode != http.StatusOK || advised.Advice == nil || advised.Advice.Provider != "openai" {
		t.Fatalf("unexpected advise response: status=%d sug=%+v", advResp.StatusCode, advised)
	}

	shadowResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/suggestions/"+sugID+"/shadow", map[string]any{"ttl_seconds": 30})
	var rws schemas.RuleWithStats
	_ = json.NewDecoder(shadowResp.Body).Decode(&rws)
	shadowResp.Body.Close()
	if shadowResp.StatusCode != http.StatusCreated || rws.Rule.Phase != schemas.PhaseShadow {
		t.Fatalf("unexpected shadow response: status=%d rws=%+v", shadowResp.StatusCode, rws)
	}
	nextSSE("ruleset_updated")
	ruleID := rws.Rule.RuleID

	// 8. Patch rule -> Promote to Live -> Purge -> Verify SSE events
	patchResp := doJSON(t, http.MethodPatch, ts.URL+"/api/v1/rules/"+ruleID, map[string]any{"ttl_seconds": 45})
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on PATCH rule, got %d", patchResp.StatusCode)
	}
	patchResp.Body.Close()
	nextSSE("ruleset_updated")

	promResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/rules/"+ruleID+"/promote", nil)
	_ = json.NewDecoder(promResp.Body).Decode(&rws)
	promResp.Body.Close()
	if promResp.StatusCode != http.StatusOK || rws.Rule.Phase != schemas.PhaseLive {
		t.Fatalf("expected live rule after promote: %+v", rws)
	}
	nextSSE("ruleset_updated")

	purgeResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/rules/"+ruleID+"/purge", nil)
	var purge schemas.PurgeRuleResponse
	_ = json.NewDecoder(purgeResp.Body).Decode(&purge)
	purgeResp.Body.Close()
	if purgeResp.StatusCode != http.StatusOK || purge.PurgeEpoch != 2 {
		t.Fatalf("unexpected purge response: %+v", purge)
	}
	nextSSE("purge")

	// 9. Proxy sync reporting canary drift -> triggers Circuit Breaker auto-demotion!
	syncResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/proxy/sync", schemas.SyncRequest{
		ProxyID:               "proxy-edge-1",
		CurrentRulesetVersion: purge.RulesetVersion,
		TelemetryDeltas: []schemas.RuleTelemetryDelta{
			{
				RuleID:         ruleID,
				ServiceID:      "catalog-api",
				RouteTemplate:  "/catalog/config",
				HitL1:          150,
				Miss:           10,
				CanaryMatch:    1,
				CanaryMismatch: 9,
				TotalLatencyMS: 300,
				RequestCount:   160,
			},
		},
	})
	var syncPayload schemas.SyncResponse
	_ = json.NewDecoder(syncResp.Body).Decode(&syncPayload)
	syncResp.Body.Close()
	if !syncPayload.Changed || len(syncPayload.Rules) != 1 || syncPayload.Rules[0].Phase != schemas.PhaseShadow {
		t.Fatalf("expected circuit breaker auto-demotion in sync response, got %+v", syncPayload)
	}
	nextSSE("ruleset_updated")

	// 10. Circuit breaker events & Overview KPIs
	cbResp := doJSON(t, http.MethodGet, ts.URL+"/api/v1/circuit-breaker/events", nil)
	var cbList schemas.ListBreakerEventsResponse
	_ = json.NewDecoder(cbResp.Body).Decode(&cbList)
	cbResp.Body.Close()
	if len(cbList.Events) != 1 || cbList.Events[0].Reason != "auto_demoted_drift" {
		t.Fatalf("expected 1 breaker event, got %+v", cbList)
	}

	ovResp := doJSON(t, http.MethodGet, ts.URL+"/api/v1/overview", nil)
	var ov schemas.OverviewStats
	_ = json.NewDecoder(ovResp.Body).Decode(&ov)
	ovResp.Body.Close()
	if ov.ConnectedProxies < 1 || ov.ServicesCount != 1 || ov.DiscoveredEndpoints != 2 || ov.TotalCacheHits != 150 || len(ov.RecentBreakerEvents) != 1 {
		t.Fatalf("unexpected overview stats: %+v", ov)
	}

	// 11. Manual rule creation, rollback, dismiss, delete, and /metrics
	manResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/rules", schemas.CreateRuleRequest{
		ServiceID:   "catalog-api",
		Method:      "GET",
		PathPattern: "/catalog/manual",
		TTLSeconds:  60,
		Phase:       schemas.PhaseLive,
	})
	var manRule schemas.RuleWithStats
	_ = json.NewDecoder(manResp.Body).Decode(&manRule)
	manResp.Body.Close()
	if manResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for manual rule, got %d", manResp.StatusCode)
	}

	rbResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/rules/"+manRule.Rule.RuleID+"/rollback", nil)
	if rbResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on rollback, got %d", rbResp.StatusCode)
	}
	rbResp.Body.Close()

	delResp := doJSON(t, http.MethodDelete, ts.URL+"/api/v1/rules/"+manRule.Rule.RuleID, nil)
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on delete, got %d", delResp.StatusCode)
	}
	delResp.Body.Close()

	disResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/suggestions/"+sugID+"/dismiss", nil)
	if disResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on dismiss, got %d", disResp.StatusCode)
	}
	disResp.Body.Close()

	metResp := doJSON(t, http.MethodGet, ts.URL+"/metrics", nil)
	metBody, _ := io.ReadAll(metResp.Body)
	metResp.Body.Close()
	if metResp.StatusCode != http.StatusOK || !strings.Contains(string(metBody), "caas_cp_circuit_breaker_trips_total") {
		t.Fatalf("expected Prometheus metrics with caas_cp_circuit_breaker_trips_total, got status=%d", metResp.StatusCode)
	}
}

func TestProxyManagementAPI(t *testing.T) {
	ts, _ := setupTestServer(t, nil, "")

	started := time.Now().UTC().Add(-5 * time.Minute)
	syncResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/proxy/sync", schemas.SyncRequest{
		ProxyID:               "proxy-eu-1",
		ServiceIDs:            []string{"catalog-api", "orders-api"},
		CurrentRulesetVersion: 0,
		ListenAddr:            ":8080",
		AdminAddr:             ":9090",
		SyncMode:              "sse",
		CacheL1Bytes:          1024 * 512,
		CacheL1MaxBytes:       256 * 1024 * 1024,
		CacheL1Items:          42,
		CacheL2Enabled:        true,
		StartedAt:             &started,
	})
	if syncResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on proxy sync, got %d", syncResp.StatusCode)
	}
	syncResp.Body.Close()

	// 1. List proxies
	listResp := doJSON(t, http.MethodGet, ts.URL+"/api/v1/proxies", nil)
	var listPayload schemas.ListProxiesResponse
	_ = json.NewDecoder(listResp.Body).Decode(&listPayload)
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || len(listPayload.Proxies) != 1 {
		t.Fatalf("expected 1 proxy, got status=%d payload=%+v", listResp.StatusCode, listPayload)
	}
	p := listPayload.Proxies[0]
	if p.ProxyID != "proxy-eu-1" || p.Status != schemas.ProxyStatusOnline || p.CacheL1Items != 42 || !p.CacheL2Enabled {
		t.Fatalf("unexpected proxy info: %+v", p)
	}

	// 2. Disable caching on proxy
	disable := true
	patchResp := doJSON(t, http.MethodPatch, ts.URL+"/api/v1/proxies/proxy-eu-1", schemas.UpdateProxyRequest{
		CachingDisabled: &disable,
	})
	var updated schemas.ProxyInfo
	_ = json.NewDecoder(patchResp.Body).Decode(&updated)
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK || !updated.CachingDisabled {
		t.Fatalf("expected caching_disabled=true, got status=%d info=%+v", patchResp.StatusCode, updated)
	}

	// 3. Flush cache on proxy
	flushResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/proxies/proxy-eu-1/flush", nil)
	var flushAction schemas.ProxyActionResponse
	_ = json.NewDecoder(flushResp.Body).Decode(&flushAction)
	flushResp.Body.Close()
	if flushResp.StatusCode != http.StatusOK || flushAction.FlushEpoch != 1 {
		t.Fatalf("expected flush_epoch=1, got status=%d action=%+v", flushResp.StatusCode, flushAction)
	}

	// 4. Force resync on proxy -> next sync must return Changed=true even with matching ruleset version
	resyncResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/proxies/proxy-eu-1/resync", nil)
	if resyncResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on resync, got %d", resyncResp.StatusCode)
	}
	resyncResp.Body.Close()

	syncResp2 := doJSON(t, http.MethodPost, ts.URL+"/api/v1/proxy/sync", schemas.SyncRequest{
		ProxyID:               "proxy-eu-1",
		CurrentRulesetVersion: listPayload.LatestRulesetVersion,
	})
	var sp2 schemas.SyncResponse
	_ = json.NewDecoder(syncResp2.Body).Decode(&sp2)
	syncResp2.Body.Close()
	if !sp2.Changed || !sp2.CachingDisabled || sp2.FlushEpoch != 1 {
		t.Fatalf("expected forced changed=true, caching_disabled=true, flush_epoch=1, got %+v", sp2)
	}

	// 5. Remove proxy -> 204, then 404 on second remove
	delResp := doJSON(t, http.MethodDelete, ts.URL+"/api/v1/proxies/proxy-eu-1", nil)
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on proxy delete, got %d", delResp.StatusCode)
	}

	delResp2 := doJSON(t, http.MethodDelete, ts.URL+"/api/v1/proxies/proxy-eu-1", nil)
	delResp2.Body.Close()
	if delResp2.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on missing proxy delete, got %d", delResp2.StatusCode)
	}

	// 6. Upstream service validation, create, and delete
	badSvcResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/services", schemas.CreateServiceRequest{
		ServiceID: "bad-svc",
		Upstream:  "not-a-url",
	})
	badSvcResp.Body.Close()
	if badSvcResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid upstream URL, got %d", badSvcResp.StatusCode)
	}

	goodSvcResp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/services", schemas.CreateServiceRequest{
		ServiceID:   "orders-api",
		Upstream:    "http://orders-upstream:8081",
		PathPrefix:  "/orders",
		StripPrefix: true,
	})
	goodSvcResp.Body.Close()
	if goodSvcResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for valid upstream service, got %d", goodSvcResp.StatusCode)
	}

	delSvcResp := doJSON(t, http.MethodDelete, ts.URL+"/api/v1/services/orders-api", nil)
	delSvcResp.Body.Close()
	if delSvcResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on service delete, got %d", delSvcResp.StatusCode)
	}

	delSvcResp2 := doJSON(t, http.MethodDelete, ts.URL+"/api/v1/services/orders-api", nil)
	delSvcResp2.Body.Close()
	if delSvcResp2.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on missing service delete, got %d", delSvcResp2.StatusCode)
	}
}

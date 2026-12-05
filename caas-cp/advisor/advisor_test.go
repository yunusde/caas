package advisor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"caas-shared/schemas"
)

func sampleProfileAndSuggestion() (schemas.EndpointProfile, schemas.Suggestion) {
	profile := schemas.EndpointProfile{
		ID:                     "ep_checkout",
		ServiceID:              "store-api",
		Method:                 "GET",
		RouteTemplate:          "/checkout/quote/{id}",
		TotalRequests:          120,
		DistinctKeys:           10,
		DistinctAuthIdentities: 0,
		AuthSafety:             schemas.AuthSafetyPublic,
		StabilityP10Seconds:    60,
		StabilityP50Seconds:    90,
		LatencyP50MS:           140,
		LatencyP95MS:           210,
		RequestsPerMinute:      45,
		SamplePaths:            []string{"/checkout/quote/secret-order-999"},
	}
	sug := schemas.Suggestion{
		ID:                      "sug_checkout",
		EndpointID:              "ep_checkout",
		ServiceID:               "store-api",
		Method:                  "GET",
		RouteTemplate:           "/checkout/quote/{id}",
		SuggestedTTLSeconds:     30,
		EnableBackgroundRefresh: true,
		RefreshIntervalSeconds:  24,
		SimulatedHitRate:        0.92,
		SimulatedStalenessRate:  0.01,
		EstimatedLatencySavedMS: 130,
		ConfidenceScore:         85,
		AuthSafety:              schemas.AuthSafetyPublic,
	}
	return profile, sug
}

func TestNoopAdvisorSemanticRiskScan(t *testing.T) {
	adv := NewNoopAdvisor()
	if adv.Enabled() {
		t.Fatal("expected NoopAdvisor.Enabled() == false")
	}

	profile, sug := sampleProfileAndSuggestion()
	res, err := adv.Advise(context.Background(), profile, sug)
	if err != nil {
		t.Fatalf("NoopAdvisor.Advise error: %v", err)
	}
	if res.Provider != "noop" || len(res.RiskNotes) == 0 {
		t.Fatalf("expected checkout semantic risk note, got %+v", res)
	}
}

func TestOpenAIAdvisorSanitizedPayload(t *testing.T) {
	var capturedBody string
	var capturedAuth string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		capturedBody = string(raw)

		resp := map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]string{
						"content": `{"rationale":"Stable pricing quotes safe for short TTL.","risk_notes":["Verify checkout quote expiry"],"recommended_action":"Validate in shadow for 10m"}`,
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	adv := NewLLMAdvisor(LLMOptions{
		Provider: "openai",
		APIURL:   srv.URL,
		APIKey:   "test-key-xyz",
		Model:    "gpt-4o-mini",
		Timeout:  2 * time.Second,
	})

	profile, sug := sampleProfileAndSuggestion()
	res, err := adv.Advise(context.Background(), profile, sug)
	if err != nil {
		t.Fatalf("OpenAI Advise failed: %v", err)
	}
	if capturedAuth != "Bearer test-key-xyz" {
		t.Fatalf("expected Bearer auth header, got %q", capturedAuth)
	}
	// Verify zero concrete paths/PII/tokens leaked into LLM request body.
	if strings.Contains(capturedBody, "secret-order-999") {
		t.Fatalf("raw sample path leaked to LLM payload: %s", capturedBody)
	}
	if !strings.Contains(capturedBody, "/checkout/quote/{id}") {
		t.Fatalf("expected route_template in LLM payload: %s", capturedBody)
	}
	if res.Provider != "openai" || res.Rationale != "Stable pricing quotes safe for short TTL." || len(res.RiskNotes) != 1 {
		t.Fatalf("unexpected OpenAI advice: %+v", res)
	}
}

func TestGeminiAdvisorMarkdownFencedJSON(t *testing.T) {
	var capturedQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedQuery = r.URL.RawQuery
		resp := map[string]any{
			"candidates": []map[string]any{
				{
					"content": map[string]any{
						"parts": []map[string]string{
							{"text": "```json\n{\"rationale\":\"Gemini confirmed stable TTL.\",\"risk_notes\":[\"Quote freshness\"],\"recommended_action\":\"Test in shadow\"}\n```"},
						},
					},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	adv := NewLLMAdvisor(LLMOptions{
		Provider: "gemini",
		APIURL:   srv.URL,
		APIKey:   "gem-key",
		Timeout:  2 * time.Second,
	})

	profile, sug := sampleProfileAndSuggestion()
	res, err := adv.Advise(context.Background(), profile, sug)
	if err != nil {
		t.Fatalf("Gemini Advise failed: %v", err)
	}
	if !strings.Contains(capturedQuery, "key=gem-key") {
		t.Fatalf("expected api key query param, got %q", capturedQuery)
	}
	if res.Provider != "gemini" || res.Rationale != "Gemini confirmed stable TTL." {
		t.Fatalf("unexpected Gemini advice: %+v", res)
	}
}

func TestLLMAdvisorTimeoutAndFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	adv := NewLLMAdvisor(LLMOptions{
		Provider: "openai",
		APIURL:   srv.URL,
		Timeout:  50 * time.Millisecond,
	})

	profile, sug := sampleProfileAndSuggestion()
	if _, err := adv.Advise(context.Background(), profile, sug); err == nil {
		t.Fatal("expected timeout error from slow LLM server")
	}

	fallback := AdviseWithFallback(context.Background(), adv, profile, sug)
	if fallback == nil || fallback.Provider != "openai-fallback" || len(fallback.RiskNotes) == 0 {
		t.Fatalf("expected graceful fallback advice, got %+v", fallback)
	}
}

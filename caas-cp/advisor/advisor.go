package advisor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"caas-cp/config"
	"caas-shared/schemas"
)

// Advisor enriches statistical cache suggestions with semantic rationale and risk analysis.
type Advisor interface {
	Name() string
	Enabled() bool
	Advise(ctx context.Context, profile schemas.EndpointProfile, suggestion schemas.Suggestion) (*schemas.Advice, error)
}

// New constructs the configured Advisor (NoopAdvisor when disabled or provider is noop).
func New(cfg config.LLMConfig) Advisor {
	if !cfg.Enabled || cfg.Provider == "" || cfg.Provider == "noop" {
		return NewNoopAdvisor()
	}
	timeout, err := cfg.TimeoutDuration()
	if err != nil || timeout <= 0 {
		timeout = 10 * time.Second
	}
	return NewLLMAdvisor(LLMOptions{
		Provider: cfg.Provider,
		APIURL:   cfg.APIURL,
		APIKey:   cfg.APIKey,
		Model:    cfg.Model,
		Timeout:  timeout,
	})
}

// AdviseWithFallback runs the configured Advisor and gracefully falls back to heuristic advice
// if the LLM provider times out, errors, or is disabled.
func AdviseWithFallback(ctx context.Context, adv Advisor, profile schemas.EndpointProfile, suggestion schemas.Suggestion) *schemas.Advice {
	if adv == nil || !adv.Enabled() {
		fallback, _ := NewNoopAdvisor().Advise(ctx, profile, suggestion)
		return fallback
	}
	res, err := adv.Advise(ctx, profile, suggestion)
	if err != nil || res == nil {
		log.Printf("[ADVISOR] %s advisor failed (%v); falling back to heuristic rationale", adv.Name(), err)
		fallback, _ := NewNoopAdvisor().Advise(ctx, profile, suggestion)
		fallback.Provider = adv.Name() + "-fallback"
		return fallback
	}
	return res
}

// --- Noop / Heuristic Advisor ---

// NoopAdvisor works completely offline with zero external dependencies, providing
// deterministic statistical & path-semantic analysis.
type NoopAdvisor struct{}

func NewNoopAdvisor() *NoopAdvisor {
	return &NoopAdvisor{}
}

func (*NoopAdvisor) Name() string  { return "noop" }
func (*NoopAdvisor) Enabled() bool { return false }

var sensitivePathKeywords = []struct {
	keyword string
	note    string
}{
	{"checkout", "Path contains 'checkout' — verify no transactional or cart state is cached"},
	{"payment", "Path contains 'payment' — double-check financial freshness requirements"},
	{"billing", "Path contains 'billing' — verify tenant isolation and freshness SLA"},
	{"order", "Path contains 'order' — ensure order status updates tolerate the suggested TTL"},
	{"cart", "Path contains 'cart' — verify responses are not session-scoped"},
	{"inventory", "Path contains 'inventory' — confirm short staleness window is acceptable for stock counts"},
	{"reserve", "Path contains 'reserve' — reservation endpoints should rarely be cached"},
	{"balance", "Path contains 'balance' — verify financial staleness tolerance"},
	{"permission", "Path contains 'permission' — authz changes may lag up to TTL"},
	{"role", "Path contains 'role' — RBAC updates may lag up to TTL"},
	{"admin", "Path contains 'admin' — validate whether administrative views need strict real-time consistency"},
}

func (*NoopAdvisor) Advise(_ context.Context, profile schemas.EndpointProfile, suggestion schemas.Suggestion) (*schemas.Advice, error) {
	lowerRoute := strings.ToLower(profile.RouteTemplate)
	risks := make([]string, 0)
	for _, kw := range sensitivePathKeywords {
		if strings.Contains(lowerRoute, kw.keyword) {
			risks = append(risks, kw.note)
		}
	}
	if profile.AuthSafety == schemas.AuthSafetySharedBehindAuth {
		risks = append(risks, fmt.Sprintf("Endpoint receives auth headers; verified shared across %d identities — monitor Shadow accuracy before promoting", profile.DistinctAuthIdentities))
	}
	if suggestion.SimulatedStalenessRate > 0.02 {
		risks = append(risks, fmt.Sprintf("Simulated staleness is %.1f%% — consider a shorter TTL if strict freshness is required", suggestion.SimulatedStalenessRate*100))
	}

	action := "Test in Shadow mode before promoting to Live"
	if len(risks) == 0 && suggestion.ConfidenceScore >= 80 {
		action = fmt.Sprintf("High confidence (%d/100): validate in Shadow mode, then promote to Live with %ds TTL", suggestion.ConfidenceScore, suggestion.SuggestedTTLSeconds)
	} else if len(risks) > 0 {
		action = "Review semantic risk notes carefully and validate in Shadow mode with conservative TTL"
	}

	rationale := suggestion.Rationale
	if rationale == "" {
		rationale = fmt.Sprintf(
			"%s %s observed %d requests (p95=%.0fms). Suggested %ds TTL yields %.0f%% projected hit rate and ~%.0fms saved per request.",
			profile.Method, profile.RouteTemplate, profile.TotalRequests, profile.LatencyP95MS,
			suggestion.SuggestedTTLSeconds, suggestion.SimulatedHitRate*100, suggestion.EstimatedLatencySavedMS,
		)
	}

	return &schemas.Advice{
		Rationale:         rationale,
		RiskNotes:         risks,
		RecommendedAction: action,
		Provider:          "noop",
		GeneratedAt:       time.Now().UTC(),
	}, nil
}

// --- Pluggable HTTP LLM Advisor (OpenAI-compatible & Gemini) ---

type LLMOptions struct {
	Provider string // openai | gemini
	APIURL   string
	APIKey   string
	Model    string
	Timeout  time.Duration
}

// LLMAdvisor calls an OpenAI-compatible or Gemini HTTP endpoint with strictly aggregated
// statistical metadata (zero PII, raw headers, cookies, auth tokens, or response bodies).
type LLMAdvisor struct {
	provider string
	apiURL   string
	apiKey   string
	model    string
	timeout  time.Duration
	client   *http.Client
}

func NewLLMAdvisor(opts LLMOptions) *LLMAdvisor {
	provider := strings.ToLower(strings.TrimSpace(opts.Provider))
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	model := opts.Model
	apiURL := strings.TrimRight(opts.APIURL, "/")

	switch provider {
	case "gemini":
		if model == "" {
			model = "gemini-2.0-flash"
		}
		if apiURL == "" {
			apiURL = fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", model)
		}
	default:
		provider = "openai"
		if model == "" {
			model = "gpt-4o-mini"
		}
		if apiURL == "" {
			apiURL = "https://api.openai.com/v1/chat/completions"
		}
	}

	return &LLMAdvisor{
		provider: provider,
		apiURL:   apiURL,
		apiKey:   opts.APIKey,
		model:    model,
		timeout:  timeout,
		client:   &http.Client{Timeout: timeout},
	}
}

func (a *LLMAdvisor) Name() string  { return a.provider }
func (a *LLMAdvisor) Enabled() bool { return true }

// sanitizedPayload contains ONLY aggregated numeric/template statistics — never PII, tokens, or payloads.
type sanitizedPayload struct {
	ServiceID                 string  `json:"service_id"`
	Method                    string  `json:"method"`
	RouteTemplate             string  `json:"route_template"`
	TotalRequests             int64   `json:"total_requests"`
	DistinctKeys              int     `json:"distinct_keys"`
	DistinctAuthIdentities    int     `json:"distinct_auth_identities"`
	AuthSafety                string  `json:"auth_safety"`
	HashChangesObserved       int64   `json:"hash_changes_observed"`
	StabilityP10Seconds       float64 `json:"stability_p10_seconds"`
	StabilityP50Seconds       float64 `json:"stability_p50_seconds"`
	StabilityP90Seconds       float64 `json:"stability_p90_seconds"`
	LatencyP50MS              float64 `json:"latency_p50_ms"`
	LatencyP95MS              float64 `json:"latency_p95_ms"`
	RequestsPerMinute         float64 `json:"requests_per_minute"`
	ErrorRate                 float64 `json:"error_rate"`
	AvgResponseBytes          int64   `json:"avg_response_bytes"`
	SuggestedTTLSeconds       int     `json:"suggested_ttl_seconds"`
	EnableBackgroundRefresh   bool    `json:"enable_background_refresh"`
	RefreshIntervalSeconds    int     `json:"refresh_interval_seconds"`
	SimulatedHitRate          float64 `json:"simulated_hit_rate"`
	SimulatedStalenessRate    float64 `json:"simulated_staleness_rate"`
	EstimatedLoadReductionPct float64 `json:"estimated_load_reduction_pct"`
	EstimatedLatencySavedMS   float64 `json:"estimated_latency_saved_ms"`
	ConfidenceScore           int     `json:"confidence_score"`
}

type llmAdviceResponse struct {
	Rationale         string   `json:"rationale"`
	RiskNotes         []string `json:"risk_notes"`
	RecommendedAction string   `json:"recommended_action"`
}

const systemPrompt = `You are a caching safety and performance advisor for an API reverse proxy (CaaS).
You receive strictly aggregated endpoint statistics and a proposed cache rule.
Respond with ONLY a valid JSON object matching:
{"rationale":"concise 1-2 sentence plain-English rationale","risk_notes":["semantic risk if any"],"recommended_action":"short operator recommendation"}
Flag semantic risks implied by the route template (e.g., checkout, inventory, permissions, billing) even if statistics look stable.`

func (a *LLMAdvisor) Advise(ctx context.Context, profile schemas.EndpointProfile, suggestion schemas.Suggestion) (*schemas.Advice, error) {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	payload := sanitizedPayload{
		ServiceID:                 profile.ServiceID,
		Method:                    profile.Method,
		RouteTemplate:             profile.RouteTemplate,
		TotalRequests:             profile.TotalRequests,
		DistinctKeys:              profile.DistinctKeys,
		DistinctAuthIdentities:    profile.DistinctAuthIdentities,
		AuthSafety:                profile.AuthSafety,
		HashChangesObserved:       profile.HashChangesObserved,
		StabilityP10Seconds:       profile.StabilityP10Seconds,
		StabilityP50Seconds:       profile.StabilityP50Seconds,
		StabilityP90Seconds:       profile.StabilityP90Seconds,
		LatencyP50MS:              profile.LatencyP50MS,
		LatencyP95MS:              profile.LatencyP95MS,
		RequestsPerMinute:         profile.RequestsPerMinute,
		ErrorRate:                 profile.ErrorRate,
		AvgResponseBytes:          profile.AvgResponseBytes,
		SuggestedTTLSeconds:       suggestion.SuggestedTTLSeconds,
		EnableBackgroundRefresh:   suggestion.EnableBackgroundRefresh,
		RefreshIntervalSeconds:    suggestion.RefreshIntervalSeconds,
		SimulatedHitRate:          suggestion.SimulatedHitRate,
		SimulatedStalenessRate:    suggestion.SimulatedStalenessRate,
		EstimatedLoadReductionPct: suggestion.EstimatedLoadReductionPct,
		EstimatedLatencySavedMS:   suggestion.EstimatedLatencySavedMS,
		ConfidenceScore:           suggestion.ConfidenceScore,
	}

	userContentBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	var text string
	switch a.provider {
	case "gemini":
		text, err = a.callGemini(ctx, string(userContentBytes))
	default:
		text, err = a.callOpenAI(ctx, string(userContentBytes))
	}
	if err != nil {
		return nil, err
	}

	parsed := parseAdviceText(text)
	return &schemas.Advice{
		Rationale:         parsed.Rationale,
		RiskNotes:         parsed.RiskNotes,
		RecommendedAction: parsed.RecommendedAction,
		Provider:          a.provider,
		GeneratedAt:       time.Now().UTC(),
	}, nil
}

func (a *LLMAdvisor) callOpenAI(ctx context.Context, userPrompt string) (string, error) {
	reqBody := map[string]any{
		"model": a.model,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
		"temperature": 0.2,
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.apiURL, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if a.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+a.apiKey)
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("openai request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read openai response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("openai returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decode openai response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("openai returned empty choices")
	}
	return parsed.Choices[0].Message.Content, nil
}

func (a *LLMAdvisor) callGemini(ctx context.Context, userPrompt string) (string, error) {
	endpoint := a.apiURL
	if a.apiKey != "" && !strings.Contains(endpoint, "key=") {
		sep := "?"
		if strings.Contains(endpoint, "?") {
			sep = "&"
		}
		endpoint = endpoint + sep + "key=" + a.apiKey
	}

	reqBody := map[string]any{
		"systemInstruction": map[string]any{
			"parts": []map[string]string{{"text": systemPrompt}},
		},
		"contents": []map[string]any{
			{
				"role":  "user",
				"parts": []map[string]string{{"text": userPrompt}},
			},
		},
		"generationConfig": map[string]any{
			"temperature":      0.2,
			"responseMimeType": "application/json",
		},
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("gemini request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read gemini response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("gemini returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decode gemini response: %w", err)
	}
	if len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
		return "", fmt.Errorf("gemini returned empty candidates")
	}
	return parsed.Candidates[0].Content.Parts[0].Text, nil
}

func parseAdviceText(text string) llmAdviceResponse {
	trimmed := strings.TrimSpace(text)
	// Strip optional ```json ... ``` markdown fences.
	if strings.HasPrefix(trimmed, "```") {
		if idx := strings.Index(trimmed, "\n"); idx >= 0 {
			trimmed = trimmed[idx+1:]
		}
		trimmed = strings.TrimSuffix(strings.TrimSpace(trimmed), "```")
		trimmed = strings.TrimSpace(trimmed)
	}

	var out llmAdviceResponse
	if err := json.Unmarshal([]byte(trimmed), &out); err == nil && out.Rationale != "" {
		return out
	}

	// Fallback: treat raw text as plain-English rationale.
	return llmAdviceResponse{
		Rationale:         trimmed,
		RecommendedAction: "Review advice and test in Shadow mode",
	}
}

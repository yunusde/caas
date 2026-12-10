package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"caas-cp/advisor"
	"caas-cp/analyzer"
	"caas-cp/lifecycle"
	"caas-cp/store"
	"caas-shared/schemas"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Server wires all Control Plane REST endpoints, SSE sync streaming, Prometheus metrics, and optional SPA serving.
type Server struct {
	repo      store.Repository
	analyzer  *analyzer.Analyzer
	lifecycle *lifecycle.Manager
	advisor   advisor.Advisor
	uiDir     string
	mux       *http.ServeMux
}

type ServerOptions struct {
	Repo      store.Repository
	Analyzer  *analyzer.Analyzer
	Lifecycle *lifecycle.Manager
	Advisor   advisor.Advisor
	UIDir     string
}

func NewServer(opts ServerOptions) *Server {
	adv := opts.Advisor
	if adv == nil {
		adv = advisor.NewNoopAdvisor()
	}
	s := &Server{
		repo:      opts.Repo,
		analyzer:  opts.Analyzer,
		lifecycle: opts.Lifecycle,
		advisor:   adv,
		uiDir:     strings.TrimSpace(opts.UIDir),
		mux:       http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.corsMiddleware(s.mux)
}

func (s *Server) registerRoutes() {
	// Proxy Data-Plane Endpoints
	s.mux.HandleFunc("POST /api/v1/proxy/ingest", s.handleProxyIngest)
	s.mux.HandleFunc("POST /api/v1/proxy/sync", s.handleProxySync)
	s.mux.HandleFunc("GET /api/v1/proxy/sync/stream", s.handleProxySyncStream)

	// Operator & Dashboard Endpoints
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/overview", s.handleOverview)

	s.mux.HandleFunc("GET /api/v1/proxies", s.handleListProxies)
	s.mux.HandleFunc("PATCH /api/v1/proxies/{id}", s.handleUpdateProxy)
	s.mux.HandleFunc("POST /api/v1/proxies/{id}/flush", s.handleFlushProxyCache)
	s.mux.HandleFunc("POST /api/v1/proxies/{id}/resync", s.handleResyncProxy)
	s.mux.HandleFunc("DELETE /api/v1/proxies/{id}", s.handleRemoveProxy)

	s.mux.HandleFunc("GET /api/v1/services", s.handleListServices)
	s.mux.HandleFunc("POST /api/v1/services", s.handleCreateService)
	s.mux.HandleFunc("DELETE /api/v1/services/{id}", s.handleDeleteService)

	s.mux.HandleFunc("GET /api/v1/endpoints", s.handleListEndpoints)
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}", s.handleGetEndpoint)
	s.mux.HandleFunc("PATCH /api/v1/endpoints/{id}", s.handleUpdateEndpoint)

	s.mux.HandleFunc("GET /api/v1/suggestions", s.handleListSuggestions)
	s.mux.HandleFunc("POST /api/v1/suggestions/{id}/shadow", s.handleShadowSuggestion)
	s.mux.HandleFunc("POST /api/v1/suggestions/{id}/dismiss", s.handleDismissSuggestion)
	s.mux.HandleFunc("POST /api/v1/suggestions/{id}/advise", s.handleAdviseSuggestion)

	s.mux.HandleFunc("GET /api/v1/rules", s.handleListRules)
	s.mux.HandleFunc("POST /api/v1/rules", s.handleCreateRule)
	s.mux.HandleFunc("POST /api/v1/rules/pause-all", s.handlePauseAllRules)
	s.mux.HandleFunc("PATCH /api/v1/rules/{id}", s.handleUpdateRule)
	s.mux.HandleFunc("DELETE /api/v1/rules/{id}", s.handleDeleteRule)
	s.mux.HandleFunc("POST /api/v1/rules/{id}/promote", s.handlePromoteRule)
	s.mux.HandleFunc("POST /api/v1/rules/{id}/rollback", s.handleRollbackRule)
	s.mux.HandleFunc("POST /api/v1/rules/{id}/purge", s.handlePurgeRule)

	s.mux.HandleFunc("GET /api/v1/circuit-breaker/events", s.handleListBreakerEvents)
	s.mux.HandleFunc("DELETE /api/v1/circuit-breaker/events", s.handleClearBreakerEvents)
	s.mux.HandleFunc("DELETE /api/v1/circuit-breaker/events/{id}", s.handleDeleteBreakerEvent)

	s.mux.HandleFunc("GET /api/v1/ruleset/history", s.handleListRulesetHistory)

	// Observability
	s.mux.Handle("GET /metrics", promhttp.Handler())

	// Optional SPA Static Files
	if s.uiDir != "" {
		s.mux.HandleFunc("/", s.handleSPA)
	}
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// --- Proxy Data-Plane Handlers ---

func (s *Server) handleProxyIngest(w http.ResponseWriter, r *http.Request) {
	var batch schemas.TrafficEventBatch
	if err := decodeJSON(r, &batch, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for i := range batch.Events {
		if batch.Events[i].ProxyID == "" && batch.ProxyID != "" {
			batch.Events[i].ProxyID = batch.ProxyID
		}
	}

	accepted, err := s.analyzer.IngestBatch(r.Context(), batch.Events, "http")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int{"accepted": accepted})
}

func (s *Server) handleProxySync(w http.ResponseWriter, r *http.Request) {
	var req schemas.SyncRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	resp, err := s.lifecycle.HandleProxySync(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleProxySyncStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	proxyID := strings.TrimSpace(r.URL.Query().Get("proxy_id"))
	ch, unsub := s.lifecycle.Subscribe(proxyID)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			raw, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: sync\ndata: %s\n\n", raw)
			flusher.Flush()
		}
	}
}

// --- Operator & Dashboard Handlers ---

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ov, err := s.lifecycle.Overview(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleListProxies(w http.ResponseWriter, r *http.Request) {
	resp, err := s.lifecycle.ListProxies(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.analyzer != nil {
		for i := range resp.Proxies {
			resp.Proxies[i].ObservedResponseHeaders = s.analyzer.ObservedResponseHeadersForProxy(resp.Proxies[i].ProxyID)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUpdateProxy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req schemas.UpdateProxyRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := s.lifecycle.UpdateProxy(r.Context(), id, req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if req.IgnoredResponseHeaders != nil && s.analyzer != nil {
		s.analyzer.ResetProxyStability(r.Context(), id)
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleFlushProxyCache(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.lifecycle.FlushProxyCache(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleResyncProxy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.lifecycle.ResyncProxy(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRemoveProxy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.lifecycle.RemoveProxy(r.Context(), id); err != nil {
		writeDomainError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListServices(w http.ResponseWriter, r *http.Request) {
	svcs, err := s.repo.ListServices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, schemas.ListServicesResponse{Services: svcs})
}

func (s *Server) handleCreateService(w http.ResponseWriter, r *http.Request) {
	var req schemas.CreateServiceRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	svc, err := s.lifecycle.UpsertService(r.Context(), req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, svc)
}

func (s *Server) handleDeleteService(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.lifecycle.DeleteService(r.Context(), id); err != nil {
		writeDomainError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListEndpoints(w http.ResponseWriter, r *http.Request) {
	serviceID := r.URL.Query().Get("service_id")
	authSafety := r.URL.Query().Get("auth_safety")
	eps, err := s.repo.ListEndpoints(r.Context(), serviceID, authSafety)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, schemas.ListEndpointsResponse{Endpoints: eps})
}

func (s *Server) handleGetEndpoint(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ep, err := s.repo.GetEndpoint(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	sug, err := s.repo.GetSuggestionByEndpoint(r.Context(), ep.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ruleWithStats, err := s.lifecycle.GetRuleWithStatsByEndpoint(r.Context(), ep.ServiceID, ep.Method, ep.RouteTemplate)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	samples := s.analyzer.StabilitySamples(ep.ID)
	diag := s.analyzer.DetailDiagnostics(ep.ID)

	var epBreakerEvents []schemas.CircuitBreakerEvent
	if allBreakerEvents, err := s.repo.ListBreakerEvents(r.Context(), 50); err == nil {
		for _, ev := range allBreakerEvents {
			if ev.ServiceID == ep.ServiceID && ev.RouteTemplate == ep.RouteTemplate {
				epBreakerEvents = append(epBreakerEvents, ev)
			}
		}
	}

	writeJSON(w, http.StatusOK, schemas.EndpointDetailResponse{
		Endpoint:                *ep,
		Suggestion:              sug,
		Rule:                    ruleWithStats,
		StabilitySamples:        samples,
		StatusCodeCounts:        diag.StatusCodeCounts,
		AuthDiagnostics:         diag.AuthDiagnostics,
		TTLSimulations:          diag.TTLSimulations,
		ConcreteKeys:            diag.ConcreteKeys,
		RecentEvents:            diag.RecentEvents,
		BreakerEvents:           epBreakerEvents,
		ObservedResponseHeaders: diag.ObservedResponseHeaders,
	})
}

func (s *Server) handleUpdateEndpoint(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req schemas.UpdateEndpointRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ep, err := s.lifecycle.UpdateEndpoint(r.Context(), id, req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if req.IgnoredResponseHeaders != nil && s.analyzer != nil {
		s.analyzer.ResetEndpointStability(r.Context(), id)
		if refreshed, err := s.repo.GetEndpoint(r.Context(), id); err == nil && refreshed != nil {
			ep = refreshed
		}
	}
	writeJSON(w, http.StatusOK, ep)
}

func (s *Server) handleListSuggestions(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	serviceID := r.URL.Query().Get("service_id")
	sugs, err := s.repo.ListSuggestions(r.Context(), status, serviceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, schemas.ListSuggestionsResponse{Suggestions: sugs})
}

func (s *Server) handleShadowSuggestion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req schemas.ShadowSuggestionRequest
	if err := decodeJSON(r, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.lifecycle.ShadowFromSuggestion(r.Context(), id, req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleDismissSuggestion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sug, err := s.lifecycle.DismissSuggestion(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sug)
}

func (s *Server) handleAdviseSuggestion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sug, err := s.repo.GetSuggestion(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	ep, err := s.repo.GetEndpoint(r.Context(), sug.EndpointID)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	adv := advisor.AdviseWithFallback(r.Context(), s.advisor, *ep, *sug)
	if adv != nil {
		if err := s.repo.UpdateSuggestionAdvice(r.Context(), sug.ID, *adv); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	updated, err := s.repo.GetSuggestion(r.Context(), sug.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request) {
	phase := r.URL.Query().Get("phase")
	serviceID := r.URL.Query().Get("service_id")
	resp, err := s.lifecycle.ListRulesWithStats(r.Context(), phase, serviceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	var req schemas.CreateRuleRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.lifecycle.CreateRule(r.Context(), req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req schemas.UpdateRuleRequest
	if err := decodeJSON(r, &req, false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.lifecycle.UpdateRule(r.Context(), id, req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.lifecycle.DeleteRule(r.Context(), id); err != nil {
		writeDomainError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePromoteRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.lifecycle.PromoteRule(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRollbackRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req schemas.RollbackRuleRequest
	if err := decodeJSON(r, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.lifecycle.RollbackRule(r.Context(), id, req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePurgeRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.lifecycle.PurgeRule(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePauseAllRules(w http.ResponseWriter, r *http.Request) {
	var req schemas.PauseAllRulesRequest
	if err := decodeJSON(r, &req, true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.lifecycle.PauseAllRules(r.Context(), req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListBreakerEvents(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 500 {
			limit = v
		}
	}
	events, err := s.repo.ListBreakerEvents(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, schemas.ListBreakerEventsResponse{Events: events})
}

func (s *Server) handleDeleteBreakerEvent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.repo.DeleteBreakerEvent(r.Context(), id); err != nil {
		writeDomainError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleClearBreakerEvents(w http.ResponseWriter, r *http.Request) {
	if err := s.repo.ClearBreakerEvents(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListRulesetHistory(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	serviceID := r.URL.Query().Get("service_id")
	ruleID := r.URL.Query().Get("rule_id")

	resp, err := s.lifecycle.ListRulesetHistory(r.Context(), limit, serviceID, ruleID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- Static SPA Fallback ---

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}

	absRoot, err := filepath.Abs(s.uiDir)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	cleanRel := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
	if cleanRel == "." || cleanRel == "/" {
		cleanRel = "index.html"
	}
	target := filepath.Join(absRoot, cleanRel)

	// Guard against path traversal.
	if target != absRoot && !strings.HasPrefix(target, absRoot+string(os.PathSeparator)) {
		http.NotFound(w, r)
		return
	}

	if info, err := os.Stat(target); err == nil && !info.IsDir() {
		http.ServeFile(w, r, target)
		return
	}

	indexPath := filepath.Join(absRoot, "index.html")
	if _, err := os.Stat(indexPath); err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, indexPath)
}

// --- JSON Helpers ---

func decodeJSON(r *http.Request, dst any, allowEmpty bool) error {
	if r.Body == nil {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("request body is required")
	}
	defer r.Body.Close()

	dec := json.NewDecoder(io.LimitReader(r.Body, 10<<20))
	err := dec.Decode(dst)
	if errors.Is(err, io.EOF) && allowEmpty {
		return nil
	}
	if err != nil {
		return fmt.Errorf("invalid JSON payload: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, schemas.ErrorResponse{Error: msg})
}

func writeDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, lifecycle.ErrValidation):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

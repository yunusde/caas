package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// ServerConfig configures the demo-upstream mock API server.
type ServerConfig struct {
	ListenAddr     string
	DisableLatency bool
	Now            func() time.Time
}

// Server implements all 6 CaaS demo archetypes plus admin & health endpoints.
type Server struct {
	cfg            ServerConfig
	now            func() time.Time
	startedAt      time.Time
	ratesVolatile  atomic.Bool
	ratesSeq       atomic.Uint64
	tickerSeq      atomic.Uint64
	sessionSeq     atomic.Uint64
	requestsServed atomic.Uint64
	mux            *http.ServeMux
}

type productSeed struct {
	ID       int
	SKU      string
	Name     string
	Category string
	BaseUSD  float64
	Rating   float64
}

var productCatalog = buildProductCatalog()

func buildProductCatalog() []productSeed {
	categories := []string{"compute", "storage", "networking", "observability", "security"}
	adjectives := []string{"Edge", "Turbo", "Hyper", "Quantum", "Cloud", "Nano", "Apex", "Flux", "Core", "Prime"}
	nouns := []string{"Gateway", "Cache", "Router", "Collector", "Proxy"}

	items := make([]productSeed, 50)
	for i := 0; i < 50; i++ {
		id := i + 1
		cat := categories[i%len(categories)]
		adj := adjectives[(i/len(nouns))%len(adjectives)]
		noun := nouns[i%len(nouns)]
		items[i] = productSeed{
			ID:       id,
			SKU:      fmt.Sprintf("CAAS-%04d", id),
			Name:     fmt.Sprintf("%s %s %d", adj, noun, id),
			Category: cat,
			BaseUSD:  math.Round((19.99+float64(id)*7.5)*100) / 100,
			Rating:   math.Round((4.1+float64(id%9)*0.1)*10) / 10,
		}
	}
	return items
}

// NewServer creates a configured Server instance.
func NewServer(cfg ServerConfig) *Server {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	s := &Server{
		cfg:       cfg,
		now:       nowFn,
		startedAt: nowFn(),
		mux:       http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /health", s.handleHealth)
	s.mux.HandleFunc("GET /catalog/config", s.handleCatalogConfig)
	s.mux.HandleFunc("GET /catalog/dated", s.handleCatalogDated)
	s.mux.HandleFunc("GET /catalog/rates", s.handleCatalogRates)
	s.mux.HandleFunc("GET /catalog/products/{id}", s.handleCatalogProduct)
	s.mux.HandleFunc("GET /catalog/featured", s.handleCatalogFeatured)
	s.mux.HandleFunc("POST /catalog/featured/query", s.handleCatalogFeaturedQuery)
	s.mux.HandleFunc("POST /catalog/search", s.handleCatalogSearch)
	s.mux.HandleFunc("GET /users/me", s.handleUsersMe)
	s.mux.HandleFunc("GET /live/ticker", s.handleLiveTicker)
	s.mux.HandleFunc("GET /auth/session", s.handleAuthSession)
	s.mux.HandleFunc("POST /admin/flip-rates", s.handleAdminFlipRates)
	s.mux.HandleFunc("GET /admin/status", s.handleAdminStatus)
}

// Handler returns the root HTTP handler wrapped with request counting.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requestsServed.Add(1)
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) simulateLatency(ctx context.Context, d time.Duration) bool {
	if s.cfg.DisableLatency || d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
	})
}

// Archetype 1: Static JSON, ~120ms latency.
func (s *Server) handleCatalogConfig(w http.ResponseWriter, r *http.Request) {
	if !s.simulateLatency(r.Context(), 120*time.Millisecond) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"catalog_version":    "2026.12",
		"default_currency":   "USD",
		"supported_regions":  []string{"us-east", "us-west", "eu-central", "ap-northeast"},
		"max_cart_items":     100,
		"free_shipping_usd":  50.0,
		"maintenance_window": "Sunday 03:00-04:00 UTC",
		"features": map[string]bool{
			"instant_checkout": true,
			"multi_currency":   true,
			"bulk_discounts":   true,
		},
	})
}

// Archetype 1b: 30s static payload with a per-second Date response header (~90ms latency).
// Designed to test ignored response headers: before ignoring Date, response hashes change
// every second; after ignoring Date, the endpoint stabilizes on its 30s payload window.
func (s *Server) handleCatalogDated(w http.ResponseWriter, r *http.Request) {
	if !s.simulateLatency(r.Context(), 90*time.Millisecond) {
		return
	}

	now := s.now().UTC()
	bucket := now.Unix() / 30
	w.Header().Set("Date", now.Format(http.TimeFormat))
	w.Header().Set("X-Service-Tier", "standard")

	writeJSON(w, http.StatusOK, map[string]any{
		"mode":           "static_30s",
		"window_seconds": 30,
		"window_id":      bucket,
		"window_start":   time.Unix(bucket*30, 0).UTC().Format(time.RFC3339),
		"items": []map[string]any{
			{"sku": "CAAS-30S-1", "name": "Edge Gateway", "price_usd": 49.0},
			{"sku": "CAAS-30S-2", "name": "Turbo Cache", "price_usd": 79.0},
		},
	})
}

// Archetype 2: Stable for 45s windows (unless flipped to volatile mode), ~150ms latency.
func (s *Server) handleCatalogRates(w http.ResponseWriter, r *http.Request) {
	if !s.simulateLatency(r.Context(), 150*time.Millisecond) {
		return
	}

	now := s.now().UTC()
	if s.ratesVolatile.Load() {
		seq := s.ratesSeq.Add(1)
		delta := float64(seq%97) * 0.0007
		writeJSON(w, http.StatusOK, map[string]any{
			"base":   "USD",
			"mode":   "volatile",
			"seq":    seq,
			"nonce":  fmt.Sprintf("vol-%d-%d", now.UnixNano(), seq),
			"window": "per-request",
			"rates": map[string]float64{
				"EUR": math.Round((0.9200+delta)*10000) / 10000,
				"GBP": math.Round((0.7900+delta*0.8)*10000) / 10000,
				"JPY": math.Round((149.50+delta*120)*100) / 100,
				"CHF": math.Round((0.8800+delta*0.5)*10000) / 10000,
			},
		})
		return
	}

	bucket := now.Unix() / 45
	drift := float64(bucket%11) * 0.0015
	writeJSON(w, http.StatusOK, map[string]any{
		"base":         "USD",
		"mode":         "stable_45s",
		"window_id":    bucket,
		"window_start": time.Unix(bucket*45, 0).UTC().Format(time.RFC3339),
		"rates": map[string]float64{
			"EUR": math.Round((0.9180+drift)*10000) / 10000,
			"GBP": math.Round((0.7880+drift*0.8)*10000) / 10000,
			"JPY": math.Round((149.20+drift*100)*100) / 100,
			"CHF": math.Round((0.8790+drift*0.6)*10000) / 10000,
		},
	})
}

// Archetype 3: Parameterized /catalog/products/{id} for IDs 1..50, stable ~90s per product, ~140ms latency.
func (s *Server) handleCatalogProduct(w http.ResponseWriter, r *http.Request) {
	if !s.simulateLatency(r.Context(), 140*time.Millisecond) {
		return
	}

	idStr := r.PathValue("id")
	id, err := strconv.Atoi(idStr)
	if err != nil || id < 1 || id > len(productCatalog) {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error": fmt.Sprintf("product %q not found (valid range: 1..%d)", idStr, len(productCatalog)),
		})
		return
	}

	seed := productCatalog[id-1]
	// Deterministic 90-second stability bucket per product.
	bucket := s.now().UTC().Unix() / 90
	stock := 10 + int((bucket+int64(id)*3)%40)
	priceDelta := float64((bucket+int64(id))%5) * 0.50

	writeJSON(w, http.StatusOK, map[string]any{
		"id":          seed.ID,
		"sku":         seed.SKU,
		"name":        seed.Name,
		"category":    seed.Category,
		"price_usd":   math.Round((seed.BaseUSD+priceDelta)*100) / 100,
		"in_stock":    stock,
		"rating":      seed.Rating,
		"window_id":   bucket,
		"description": fmt.Sprintf("Enterprise %s module (%s) engineered for low-latency workloads.", seed.Category, seed.SKU),
	})
}

// Archetype 4: Shared behind Auth (requires Authorization, identical JSON for all authenticated users), ~130ms latency.
func (s *Server) handleCatalogFeatured(w http.ResponseWriter, r *http.Request) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="caas-demo"`)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "missing Authorization header",
		})
		return
	}
	if !s.simulateLatency(r.Context(), 130*time.Millisecond) {
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"campaign": "winter-edge-spotlight",
		"curated":  true,
		"shared":   true,
		"items": []map[string]any{
			{"id": 1, "sku": "CAAS-0001", "name": "Edge Gateway 1", "highlight": "Most Popular"},
			{"id": 7, "sku": "CAAS-0007", "name": "Turbo Cache 7", "highlight": "Editor Pick"},
			{"id": 15, "sku": "CAAS-0015", "name": "Quantum Proxy 15", "highlight": "Best Value"},
			{"id": 24, "sku": "CAAS-0024", "name": "Cloud Collector 24", "highlight": "New Release"},
		},
	})
}

type featuredQueryRequest struct {
	// Effective fields that determine the response payload.
	Category string `json:"category"`
	Region   string `json:"region"`
	Limit    int    `json:"limit"`

	// Non-effective metadata fields accepted in the JSON body but ignored in the response.
	RequestID       string `json:"request_id,omitempty"`
	ClientTimestamp string `json:"client_timestamp,omitempty"`
	TraceNote       string `json:"trace_note,omitempty"`
}

// Archetype 4b: Shared behind Auth via POST with JSON body (~130ms latency).
// Only category, region, and limit affect the response; volatile fields like request_id,
// client_timestamp, and trace_note are ignored.
func (s *Server) handleCatalogFeaturedQuery(w http.ResponseWriter, r *http.Request) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="caas-demo"`)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "missing Authorization header",
		})
		return
	}

	var req featuredQueryRequest
	if r.Body != nil {
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&req); err != nil && err.Error() != "EOF" {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "invalid JSON request body",
			})
			return
		}
	}

	if !s.simulateLatency(r.Context(), 130*time.Millisecond) {
		return
	}

	category := strings.ToLower(strings.TrimSpace(req.Category))
	if category == "" {
		category = "all"
	}
	region := strings.ToLower(strings.TrimSpace(req.Region))
	if region == "" {
		region = "us-east"
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 4
	}
	if limit > 10 {
		limit = 10
	}

	items := make([]map[string]any, 0, limit)
	for _, p := range productCatalog {
		if category != "all" && p.Category != category {
			continue
		}
		items = append(items, map[string]any{
			"id":       p.ID,
			"sku":      p.SKU,
			"name":     p.Name,
			"category": p.Category,
			"rating":   p.Rating,
		})
		if len(items) >= limit {
			break
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"campaign": "winter-edge-spotlight",
		"region":   region,
		"category": category,
		"limit":    limit,
		"curated":  true,
		"shared":   true,
		"items":    items,
	})
}

type catalogSearchRequest struct {
	Category string `json:"category"`
	Limit    int    `json:"limit"`
}

// Archetype 4c: Public POST-for-read search with JSON body + header variance
// (Accept-Language & X-Currency), stable for 60s windows, ~135ms latency.
func (s *Server) handleCatalogSearch(w http.ResponseWriter, r *http.Request) {
	var req catalogSearchRequest
	if r.Body != nil {
		dec := json.NewDecoder(r.Body)
		if err := dec.Decode(&req); err != nil && err.Error() != "EOF" {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "invalid JSON request body",
			})
			return
		}
	}

	if !s.simulateLatency(r.Context(), 135*time.Millisecond) {
		return
	}

	category := strings.ToLower(strings.TrimSpace(req.Category))
	if category == "" {
		category = "all"
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 15 {
		limit = 15
	}

	lang := strings.ToLower(strings.TrimSpace(r.Header.Get("Accept-Language")))
	if lang == "" {
		lang = "en"
	}
	currency := strings.ToUpper(strings.TrimSpace(r.Header.Get("X-Currency")))
	if currency == "" {
		currency = "USD"
	}

	rate := 1.0
	switch currency {
	case "EUR":
		rate = 0.92
	case "TRY":
		rate = 34.50
	default:
		currency = "USD"
	}

	label := "Catalog Search Results"
	switch {
	case strings.HasPrefix(lang, "tr"):
		label = "Katalog Arama Sonuclari"
		lang = "tr"
	case strings.HasPrefix(lang, "de"):
		label = "Katalog-Suchergebnisse"
		lang = "de"
	default:
		lang = "en"
	}

	bucket := s.now().UTC().Unix() / 60
	items := make([]map[string]any, 0, limit)
	for _, p := range productCatalog {
		if category != "all" && p.Category != category {
			continue
		}
		items = append(items, map[string]any{
			"id":       p.ID,
			"sku":      p.SKU,
			"name":     p.Name,
			"category": p.Category,
			"price":    math.Round(p.BaseUSD*rate*100) / 100,
			"currency": currency,
			"rating":   p.Rating,
		})
		if len(items) >= limit {
			break
		}
	}

	w.Header().Set("Vary", "Accept-Language, X-Currency")
	writeJSON(w, http.StatusOK, map[string]any{
		"title":     label,
		"lang":      lang,
		"currency":  currency,
		"category":  category,
		"limit":     limit,
		"window_id": bucket,
		"items":     items,
	})
}

// Archetype 5: Personalized Private (requires Authorization, unique JSON per user token), ~80ms latency.
func (s *Server) handleUsersMe(w http.ResponseWriter, r *http.Request) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="caas-demo"`)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "missing Authorization header",
		})
		return
	}
	if !s.simulateLatency(r.Context(), 80*time.Millisecond) {
		return
	}

	token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer"))
	if token == "" {
		token = auth
	}
	sum := sha256.Sum256([]byte(token))
	digest := hex.EncodeToString(sum[:8])
	tiers := []string{"starter", "pro", "enterprise", "vip"}
	tier := tiers[int(sum[0])%len(tiers)]
	credits := 100 + int(sum[1])*5

	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":       "usr_" + digest[:10],
		"username":      token,
		"email":         fmt.Sprintf("%s@demo.caas.local", sanitizeIdentifier(token)),
		"tier":          tier,
		"credit_usd":    credits,
		"private_token": digest,
		"preferences": map[string]any{
			"theme":         "dark",
			"email_alerts":  sum[2]%2 == 0,
			"default_limit": 25 + int(sum[3]%4)*25,
		},
	})
}

func sanitizeIdentifier(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "user"
	}
	return b.String()
}

// Archetype 6: Volatile every single request, ~40ms latency.
func (s *Server) handleLiveTicker(w http.ResponseWriter, r *http.Request) {
	if !s.simulateLatency(r.Context(), 40*time.Millisecond) {
		return
	}
	seq := s.tickerSeq.Add(1)
	now := s.now().UTC()
	wave := math.Sin(float64(seq) * 0.7)

	writeJSON(w, http.StatusOK, map[string]any{
		"symbol":    "CAAS-IDX",
		"seq":       seq,
		"nonce":     fmt.Sprintf("tick-%d-%d", now.UnixNano(), seq),
		"timestamp": now.Format(time.RFC3339Nano),
		"price_usd": math.Round((142.50+wave*3.75+float64(seq%13)*0.03)*10000) / 10000,
		"volume":    1000 + (seq*37)%5000,
	})
}

// Safety bypass endpoint: sets Set-Cookie and Cache-Control: private, no-store.
func (s *Server) handleAuthSession(w http.ResponseWriter, r *http.Request) {
	if !s.simulateLatency(r.Context(), 25*time.Millisecond) {
		return
	}
	seq := s.sessionSeq.Add(1)
	now := s.now().UTC()
	sessionID := fmt.Sprintf("sess_%d_%d", now.Unix(), seq)

	http.SetCookie(w, &http.Cookie{
		Name:     "caas_session",
		Value:    sessionID,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"session_id": sessionID,
		"issued_at":  now.Format(time.RFC3339),
		"cacheable":  false,
	})
}

// Admin trigger: flips /catalog/rates between 45s stability and volatile every-request mode.
func (s *Server) handleAdminFlipRates(w http.ResponseWriter, r *http.Request) {
	var newState bool
	if q := strings.TrimSpace(r.URL.Query().Get("volatile")); q != "" {
		parsed, err := strconv.ParseBool(q)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "invalid volatile query parameter (expected true or false)",
			})
			return
		}
		s.ratesVolatile.Store(parsed)
		newState = parsed
	} else {
		// Toggle atomically.
		for {
			cur := s.ratesVolatile.Load()
			if s.ratesVolatile.CompareAndSwap(cur, !cur) {
				newState = !cur
				break
			}
		}
	}

	mode := ratesModeLabel(newState)
	log.Printf("[ADMIN] /catalog/rates mode changed -> %s", mode)
	writeJSON(w, http.StatusOK, map[string]any{
		"rates_volatile": newState,
		"mode":           mode,
		"flipped_at":     s.now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleAdminStatus(w http.ResponseWriter, r *http.Request) {
	volatile := s.ratesVolatile.Load()
	writeJSON(w, http.StatusOK, map[string]any{
		"rates_volatile":  volatile,
		"mode":            ratesModeLabel(volatile),
		"uptime_seconds":  int64(s.now().Sub(s.startedAt).Seconds()),
		"requests_served": s.requestsServed.Load(),
	})
}

func ratesModeLabel(volatile bool) string {
	if volatile {
		return "volatile"
	}
	return "stable_45s"
}

func main() {
	defaultAddr := os.Getenv("LISTEN_ADDR")
	if defaultAddr == "" {
		defaultAddr = ":3000"
	}
	addr := flag.String("addr", defaultAddr, "HTTP listen address")
	disableLatency := flag.Bool("disable-latency", os.Getenv("DISABLE_LATENCY") == "true", "Disable simulated upstream latencies")
	flag.Parse()

	srv := NewServer(ServerConfig{
		ListenAddr:     *addr,
		DisableLatency: *disableLatency,
	})

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()

	log.Printf("[DEMO-UPSTREAM] Listening on %s (disable_latency=%v)", *addr, *disableLatency)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("demo-upstream failed: %v", err)
	}
}

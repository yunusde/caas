package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"caas-proxy/cache"
	"caas-proxy/config"
	"caas-proxy/events"
	"caas-proxy/metrics"
	"caas-proxy/proxy"
	"caas-proxy/router"
	syncclient "caas-proxy/sync"
	"caas-proxy/telemetry"
	"caas-shared/rules"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
	configPath := flag.String("config", "caas-proxy.yaml", "Path to caas-proxy config file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	var l2 cache.L2Store
	if cfg.Cache.Redis != nil && cfg.Cache.Redis.Addr != "" {
		l2 = cache.NewRedisL2Store(cfg.Cache.Redis.Addr, cfg.Cache.Redis.Password, cfg.Cache.Redis.DB)
		defer l2.Close()
		log.Printf("[CACHE] L2 Redis enabled at %s", cfg.Cache.Redis.Addr)
	}
	c := cache.NewCache(cfg.Cache.L1MaxSizeMB, l2)

	rtr, err := router.NewRouter(cfg.DefaultServiceID, cfg.DefaultUpstream, cfg.ToServiceRoutes())
	if err != nil {
		log.Fatalf("Failed to initialize router: %v", err)
	}

	matcher, err := rules.NewMatcher(cfg.Exclusions, cfg.Rules)
	if err != nil {
		log.Fatalf("Failed to initialize rule matcher: %v", err)
	}

	var sink events.EventSink
	switch cfg.Events.Transport {
	case "kafka":
		if len(cfg.Events.Kafka.Brokers) == 0 {
			log.Fatalf("events.transport is kafka but events.kafka.brokers is empty")
		}
		sink = events.NewKafkaSink(cfg.Events.Kafka.Brokers, cfg.Events.Kafka.Topic)
		log.Printf("[EVENTS] Using Kafka sink (%v -> %s)", cfg.Events.Kafka.Brokers, cfg.Events.Kafka.Topic)
	case "noop":
		sink = events.NoopSink{}
	default:
		if cfg.ControlPlane.URL != "" {
			sink = events.NewHTTPBatchSink(cfg.ControlPlane.URL)
			log.Printf("[EVENTS] Using HTTP batch sink -> %s", cfg.ControlPlane.URL)
		} else {
			sink = events.NoopSink{}
		}
	}

	dispatcher := events.NewDispatcher(events.DispatcherOptions{
		ProxyID:       cfg.ProxyID,
		Sink:          sink,
		BufferSize:    cfg.Events.BufferSize,
		BatchSize:     cfg.Events.BatchSize,
		FlushInterval: cfg.FlushDuration(),
		OnDrop:        func() { metrics.EventsDroppedTotal.Inc() },
		OnPublished:   func(n int) { metrics.EventsPublishedTotal.Add(float64(n)) },
		OnFailed:      func(n int) { metrics.EventsFailedTotal.Add(float64(n)) },
	})
	defer dispatcher.Close()

	tracker := telemetry.NewTracker()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	p := proxy.NewProxy(proxy.Options{
		ProxyID:                cfg.ProxyID,
		Router:                 rtr,
		Cache:                  c,
		Matcher:                matcher,
		Dispatcher:             dispatcher,
		Tracker:                tracker,
		AuthSalt:               cfg.Privacy.AuthSalt,
		SensitiveFields:        cfg.Privacy.SensitiveFields,
		IgnoredResponseHeaders: cfg.IgnoredResponseHeaders,
		MaxBodyBytes:           cfg.Cache.MaxBodySizeKB * 1024,
	})

	syncCli := syncclient.NewClient(syncclient.Options{
		CPURL:                         cfg.ControlPlane.URL,
		ProxyID:                       cfg.ProxyID,
		SyncMode:                      cfg.ControlPlane.SyncMode,
		ListenAddr:                    cfg.ListenAddr,
		AdminAddr:                     cfg.AdminAddr,
		PollInterval:                  cfg.PollDuration(),
		BackupPath:                    cfg.ControlPlane.RulesBackupPath,
		Cache:                         c,
		Matcher:                       matcher,
		Router:                        rtr,
		Tracker:                       tracker,
		InitialIgnoredResponseHeaders: cfg.IgnoredResponseHeaders,
		OnCachingDisabled:             p.SetCachingDisabled,
		OnIgnoredResponseHeaders:      p.SetIgnoredResponseHeaders,
		OnFlushCache: func(flushCtx context.Context) error {
			if err := c.Flush(flushCtx); err != nil {
				return err
			}
			metrics.CacheBytes.WithLabelValues("l1").Set(0)
			return nil
		},
	})
	syncCli.Start(ctx)
	defer syncCli.Wait()

	adminSrv := &http.Server{
		Addr:    cfg.AdminAddr,
		Handler: newAdminHandler(c, matcher, rtr, syncCli),
	}
	proxySrv := &http.Server{Addr: cfg.ListenAddr, Handler: p}

	go func() {
		log.Printf("[ADMIN] Listening on %s", cfg.AdminAddr)
		if err := adminSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Admin API failed: %v", err)
		}
	}()

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = proxySrv.Shutdown(shutdownCtx)
		_ = adminSrv.Shutdown(shutdownCtx)
	}()

	log.Printf("[PROXY] %s listening on %s (services: %v)", cfg.ProxyID, cfg.ListenAddr, rtr.ServiceIDs())
	if err := proxySrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Proxy failed: %v", err)
	}
}

func newAdminHandler(c *cache.Cache, matcher *rules.Matcher, rtr *router.Router, syncCli *syncclient.Client) http.Handler {
	adminMux := http.NewServeMux()
	adminMux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	})
	adminMux.Handle("/metrics", promhttp.Handler())
	adminMux.HandleFunc("/rules", func(w http.ResponseWriter, r *http.Request) {
		var version int64
		if syncCli != nil {
			version = syncCli.CurrentVersion()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ruleset_version": version,
			"rules":           matcher.Rules(),
			"services":        rtr.ServiceIDs(),
		})
	})
	adminMux.HandleFunc("/flush", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := c.Flush(r.Context()); err != nil {
			http.Error(w, fmt.Sprintf("Flush failed: %v", err), http.StatusInternalServerError)
			return
		}
		metrics.CacheBytes.WithLabelValues("l1").Set(0)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("Cache flushed\n"))
	})
	return adminMux
}

package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"caas-cp/advisor"
	"caas-cp/analyzer"
	"caas-cp/api"
	"caas-cp/config"
	"caas-cp/ingest"
	"caas-cp/lifecycle"
	"caas-cp/store"
	"caas-shared/schemas"
)

func main() {
	configPath := flag.String("config", os.Getenv("CAAS_CP_CONFIG"), "Path to caas-cp YAML config file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("[CP] failed to load config: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	repo, err := store.NewStore(cfg.Storage)
	if err != nil {
		log.Fatalf("[CP] failed to open storage (%s): %v", cfg.Storage.Driver, err)
	}
	defer func() {
		if err := repo.Close(); err != nil {
			log.Printf("[CP] close storage error: %v", err)
		}
	}()

	if err := repo.Init(ctx); err != nil {
		log.Fatalf("[CP] failed to initialize storage schema: %v", err)
	}

	lifeMgr := lifecycle.NewManager(repo, cfg.CircuitBreaker)
	eng := analyzer.New(cfg.Analyzer, repo)

	if cfg.Analyzer.AutoShadow {
		eng.SetAutoShadowHook(func(hCtx context.Context, sug schemas.Suggestion) {
			if _, err := lifeMgr.ShadowFromSuggestion(hCtx, sug.ID, schemas.ShadowSuggestionRequest{}); err != nil {
				log.Printf("[CP] auto-shadow failed for %s: %v", sug.RouteTemplate, err)
			} else {
				log.Printf("[CP] auto-shadowed suggestion %s (%s %s)", sug.ID, sug.Method, sug.RouteTemplate)
			}
		})
	}

	adv := advisor.New(cfg.LLM)

	go eng.StartCheckpointLoop(ctx)

	if cfg.Ingest.Kafka.Enabled {
		consumer := ingest.NewKafkaConsumer(cfg.Ingest.Kafka, eng)
		go func() {
			if err := consumer.Run(ctx); err != nil {
				log.Printf("[CP] kafka consumer stopped: %v", err)
			}
		}()
	}

	apiSrv := api.NewServer(api.ServerOptions{
		Repo:      repo,
		Analyzer:  eng,
		Lifecycle: lifeMgr,
		Advisor:   adv,
		UIDir:     cfg.UIDir,
	})

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			log.Printf("[CP] HTTP shutdown error: %v", err)
		}
	}()

	log.Printf(
		"[CP] starting caas-cp on %s (storage=%s, kafka=%v, llm=%s/%v, ui_dir=%q)",
		cfg.ListenAddr, cfg.Storage.Driver, cfg.Ingest.Kafka.Enabled, cfg.LLM.Provider, cfg.LLM.Enabled, cfg.UIDir,
	)

	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("[CP] HTTP server error: %v", err)
	}
}

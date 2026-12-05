package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load default failed: %v", err)
	}
	if cfg.ListenAddr != ":8085" {
		t.Fatalf("expected listen_addr :8085, got %s", cfg.ListenAddr)
	}
	if cfg.Storage.Driver != "sqlite" {
		t.Fatalf("expected sqlite driver, got %s", cfg.Storage.Driver)
	}
	if cfg.Analyzer.MinRequests != 15 || cfg.Analyzer.MinObservationSeconds != 15 || cfg.Analyzer.MinDistinctAuth != 2 {
		t.Fatalf("unexpected analyzer defaults: %+v", cfg.Analyzer)
	}
	if cfg.CircuitBreaker.MinCanarySamples != 8 || cfg.CircuitBreaker.DefaultMaxDriftRate != 0.05 {
		t.Fatalf("unexpected circuit breaker defaults: %+v", cfg.CircuitBreaker)
	}
}

func TestLoadYAMLWithEnvExpansion(t *testing.T) {
	t.Setenv("TEST_LLM_KEY", "sk-secret-123")
	t.Setenv("TEST_DB_PATH", filepath.Join(t.TempDir(), "custom.db"))

	yamlBody := `
listen_addr: ":9085"
ui_dir: "/app/ui"
storage:
  driver: "sqlite"
  sqlite_path: "${TEST_DB_PATH}"
analyzer:
  min_requests: 30
  min_observation_seconds: 60
  auto_shadow: true
  safety_factor: 0.65
circuit_breaker:
  min_canary_samples: 12
  default_max_drift_rate: 0.08
llm:
  enabled: true
  provider: "openai"
  api_key: "${TEST_LLM_KEY}"
  model: "gpt-4o-mini"
  timeout: "5s"
`
	cfgPath := filepath.Join(t.TempDir(), "caas-cp.yaml")
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load YAML failed: %v", err)
	}
	if cfg.ListenAddr != ":9085" || cfg.UIDir != "/app/ui" {
		t.Fatalf("unexpected listen/ui: %s %s", cfg.ListenAddr, cfg.UIDir)
	}
	if cfg.Storage.DSN != os.Getenv("TEST_DB_PATH") {
		t.Fatalf("expected expanded sqlite_path, got %q", cfg.Storage.DSN)
	}
	if !cfg.Analyzer.AutoShadow || cfg.Analyzer.MinRequests != 30 {
		t.Fatalf("unexpected analyzer config: %+v", cfg.Analyzer)
	}
	if cfg.LLM.APIKey != "sk-secret-123" || !cfg.LLM.Enabled {
		t.Fatalf("unexpected llm config: %+v", cfg.LLM)
	}
	dur, err := cfg.LLM.TimeoutDuration()
	if err != nil || dur != 5*time.Second {
		t.Fatalf("expected 5s timeout, got %v (err=%v)", dur, err)
	}
}

func TestValidateErrors(t *testing.T) {
	cases := []struct {
		name string
		mod  func(*Config)
	}{
		{"bad driver", func(c *Config) { c.Storage.Driver = "mysql" }},
		{"kafka no brokers", func(c *Config) { c.Ingest.Kafka.Enabled = true; c.Ingest.Kafka.Brokers = nil }},
		{"bad llm provider", func(c *Config) { c.LLM.Provider = "unknown" }},
		{"bad llm timeout", func(c *Config) { c.LLM.Timeout = "notaduration" }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.mod(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

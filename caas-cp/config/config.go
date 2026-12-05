package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds all configuration options for caas-cp.
type Config struct {
	ListenAddr     string               `yaml:"listen_addr"`
	UIDir          string               `yaml:"ui_dir"`
	Storage        StorageConfig        `yaml:"storage"`
	Ingest         IngestConfig         `yaml:"ingest"`
	Analyzer       AnalyzerConfig       `yaml:"analyzer"`
	CircuitBreaker CircuitBreakerConfig `yaml:"circuit_breaker"`
	LLM            LLMConfig            `yaml:"llm"`
}

type StorageConfig struct {
	Driver     string `yaml:"driver"`      // sqlite | postgres
	DSN        string `yaml:"dsn"`         // SQLite file path or Postgres connection string
	SQLitePath string `yaml:"sqlite_path"` // Alias for SQLite path
	Path       string `yaml:"path"`        // Alias for SQLite path
}

type IngestConfig struct {
	Kafka KafkaIngestConfig `yaml:"kafka"`
}

type KafkaIngestConfig struct {
	Enabled bool     `yaml:"enabled"`
	Brokers []string `yaml:"brokers"`
	Topic   string   `yaml:"topic"`
	GroupID string   `yaml:"group_id"`
}

type AnalyzerConfig struct {
	MinRequests               int     `yaml:"min_requests"`
	MinObservationSeconds     int     `yaml:"min_observation_seconds"`
	MinDistinctAuth           int     `yaml:"min_distinct_auth"`
	AutoShadow                bool    `yaml:"auto_shadow"`
	SafetyFactor              float64 `yaml:"safety_factor"`
	CardinalityThreshold      int     `yaml:"cardinality_threshold"`
	CheckpointIntervalSeconds int     `yaml:"checkpoint_interval_seconds"`
	EventRingSize             int     `yaml:"event_ring_size"`
	MaxConcreteKeys           int     `yaml:"max_concrete_keys"`
}

type CircuitBreakerConfig struct {
	MinCanarySamples    int     `yaml:"min_canary_samples"`
	DefaultMaxDriftRate float64 `yaml:"default_max_drift_rate"`
	WindowSeconds       int     `yaml:"window_seconds"`
}

type LLMConfig struct {
	Enabled bool   `yaml:"enabled"`
	Provider string `yaml:"provider"` // noop | gemini | openai
	APIURL  string `yaml:"api_url"`
	APIKey  string `yaml:"api_key"`
	Model   string `yaml:"model"`
	Timeout string `yaml:"timeout"`
}

// DefaultConfig returns sensible lightweight defaults suitable for local dev and demos.
func DefaultConfig() Config {
	return Config{
		ListenAddr: ":8085",
		Storage: StorageConfig{
			Driver: "sqlite",
			DSN:    "/tmp/caas-cp.db",
		},
		Ingest: IngestConfig{
			Kafka: KafkaIngestConfig{
				Enabled: false,
				Topic:   "caas-traffic-events",
				GroupID: "caas-cp",
			},
		},
		Analyzer: AnalyzerConfig{
			MinRequests:               15,
			MinObservationSeconds:     15,
			MinDistinctAuth:           2,
			AutoShadow:                false,
			SafetyFactor:              0.7,
			CardinalityThreshold:      25,
			CheckpointIntervalSeconds: 10,
			EventRingSize:             500,
			MaxConcreteKeys:           5000,
		},
		CircuitBreaker: CircuitBreakerConfig{
			MinCanarySamples:    8,
			DefaultMaxDriftRate: 0.05,
			WindowSeconds:       300,
		},
		LLM: LLMConfig{
			Enabled:  false,
			Provider: "noop",
			Timeout:  "10s",
		},
	}
}

// Load reads a YAML configuration file, expands environment variables, applies defaults, and validates it.
// If path is empty, DefaultConfig is returned with env overrides applied.
func Load(path string) (Config, error) {
	cfg := DefaultConfig()

	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("read config %q: %w", path, err)
		}
		// Clear default DSN prior to unmarshaling so sqlite_path/path aliases are honored
		// when dsn is omitted from YAML; normalizeAndFillDefaults restores the default if all are empty.
		cfg.Storage.DSN = ""
		expanded := os.ExpandEnv(string(raw))
		if err := yaml.Unmarshal([]byte(expanded), &cfg); err != nil {
			return cfg, fmt.Errorf("parse config %q: %w", path, err)
		}
	}

	applyEnvOverrides(&cfg)
	cfg.normalizeAndFillDefaults()

	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	if v := os.Getenv("CAAS_CP_LISTEN_ADDR"); v != "" {
		cfg.ListenAddr = v
	}
	if v := os.Getenv("CAAS_CP_UI_DIR"); v != "" {
		cfg.UIDir = v
	}
	if v := os.Getenv("CAAS_STORAGE_DRIVER"); v != "" {
		cfg.Storage.Driver = v
	}
	if v := os.Getenv("CAAS_STORAGE_DSN"); v != "" {
		cfg.Storage.DSN = v
	}
	if v := os.Getenv("CAAS_LLM_API_KEY"); v != "" && cfg.LLM.APIKey == "" {
		cfg.LLM.APIKey = v
	}
}

func (c *Config) normalizeAndFillDefaults() {
	def := DefaultConfig()
	if c.ListenAddr == "" {
		c.ListenAddr = def.ListenAddr
	}
	c.Storage.Driver = strings.ToLower(strings.TrimSpace(c.Storage.Driver))
	if c.Storage.Driver == "" {
		c.Storage.Driver = def.Storage.Driver
	}
	if c.Storage.DSN == "" {
		switch {
		case c.Storage.SQLitePath != "":
			c.Storage.DSN = c.Storage.SQLitePath
		case c.Storage.Path != "":
			c.Storage.DSN = c.Storage.Path
		case c.Storage.Driver == "sqlite":
			c.Storage.DSN = def.Storage.DSN
		}
	}

	if c.Ingest.Kafka.Topic == "" {
		c.Ingest.Kafka.Topic = def.Ingest.Kafka.Topic
	}
	if c.Ingest.Kafka.GroupID == "" {
		c.Ingest.Kafka.GroupID = def.Ingest.Kafka.GroupID
	}

	if c.Analyzer.MinRequests <= 0 {
		c.Analyzer.MinRequests = def.Analyzer.MinRequests
	}
	if c.Analyzer.MinObservationSeconds <= 0 {
		c.Analyzer.MinObservationSeconds = def.Analyzer.MinObservationSeconds
	}
	if c.Analyzer.MinDistinctAuth <= 0 {
		c.Analyzer.MinDistinctAuth = def.Analyzer.MinDistinctAuth
	}
	if c.Analyzer.SafetyFactor <= 0 || c.Analyzer.SafetyFactor > 1.0 {
		c.Analyzer.SafetyFactor = def.Analyzer.SafetyFactor
	}
	if c.Analyzer.CardinalityThreshold <= 0 {
		c.Analyzer.CardinalityThreshold = def.Analyzer.CardinalityThreshold
	}
	if c.Analyzer.CheckpointIntervalSeconds <= 0 {
		c.Analyzer.CheckpointIntervalSeconds = def.Analyzer.CheckpointIntervalSeconds
	}
	if c.Analyzer.EventRingSize <= 0 {
		c.Analyzer.EventRingSize = def.Analyzer.EventRingSize
	}
	if c.Analyzer.MaxConcreteKeys <= 0 {
		c.Analyzer.MaxConcreteKeys = def.Analyzer.MaxConcreteKeys
	}

	if c.CircuitBreaker.MinCanarySamples <= 0 {
		c.CircuitBreaker.MinCanarySamples = def.CircuitBreaker.MinCanarySamples
	}
	if c.CircuitBreaker.DefaultMaxDriftRate <= 0 || c.CircuitBreaker.DefaultMaxDriftRate > 1.0 {
		c.CircuitBreaker.DefaultMaxDriftRate = def.CircuitBreaker.DefaultMaxDriftRate
	}
	if c.CircuitBreaker.WindowSeconds <= 0 {
		c.CircuitBreaker.WindowSeconds = def.CircuitBreaker.WindowSeconds
	}

	c.LLM.Provider = strings.ToLower(strings.TrimSpace(c.LLM.Provider))
	if c.LLM.Provider == "" {
		c.LLM.Provider = "noop"
	}
	if c.LLM.Timeout == "" {
		c.LLM.Timeout = def.LLM.Timeout
	}
}

// Validate checks invariants on the loaded configuration.
func (c *Config) Validate() error {
	switch c.Storage.Driver {
	case "sqlite", "postgres", "postgresql":
		if c.Storage.Driver == "postgresql" {
			c.Storage.Driver = "postgres"
		}
	default:
		return fmt.Errorf("unsupported storage.driver %q (expected sqlite or postgres)", c.Storage.Driver)
	}

	if c.Storage.DSN == "" {
		return fmt.Errorf("storage.dsn is required for driver %q", c.Storage.Driver)
	}

	if c.Ingest.Kafka.Enabled && len(c.Ingest.Kafka.Brokers) == 0 {
		return fmt.Errorf("ingest.kafka.brokers must be non-empty when kafka ingest is enabled")
	}

	switch c.LLM.Provider {
	case "noop", "openai", "gemini":
	default:
		return fmt.Errorf("unsupported llm.provider %q (expected noop, openai, or gemini)", c.LLM.Provider)
	}

	if _, err := c.LLM.TimeoutDuration(); err != nil {
		return fmt.Errorf("invalid llm.timeout %q: %w", c.LLM.Timeout, err)
	}

	return nil
}

// TimeoutDuration parses the LLM timeout string into a time.Duration.
func (l LLMConfig) TimeoutDuration() (time.Duration, error) {
	if l.Timeout == "" {
		return 10 * time.Second, nil
	}
	d, err := time.ParseDuration(l.Timeout)
	if err != nil {
		return 0, err
	}
	if d <= 0 {
		return 0, fmt.Errorf("timeout must be positive")
	}
	return d, nil
}

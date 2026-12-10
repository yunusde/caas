package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"time"

	"caas-shared/schemas"
	"gopkg.in/yaml.v3"
)

type Config struct {
	ProxyID          string                  `yaml:"proxy_id"`
	ListenAddr       string                  `yaml:"listen_addr"`
	AdminAddr        string                  `yaml:"admin_addr"`
	DefaultServiceID string                  `yaml:"default_service_id"`
	DefaultUpstream  string                  `yaml:"default_upstream"`
	Services         []ServiceConfig         `yaml:"services"`
	ControlPlane     CPConfig                `yaml:"control_plane"`
	Events           EventsConfig            `yaml:"events"`
	Privacy          PrivacyConfig           `yaml:"privacy"`
	Cache                  CacheConfig             `yaml:"cache"`
	IgnoredResponseHeaders []string                `yaml:"ignored_response_headers"`
	Exclusions             []schemas.ExclusionRule `yaml:"exclusions"`
	Rules            []schemas.CacheRule     `yaml:"rules"`
}

type ServiceConfig struct {
	ServiceID string       `yaml:"service_id"`
	Upstream  string       `yaml:"upstream"`
	Match     ServiceMatch `yaml:"match"`
}

type ServiceMatch struct {
	Host        string `yaml:"host"`
	PathPrefix  string `yaml:"path_prefix"`
	StripPrefix bool   `yaml:"strip_prefix"`
}

type CPConfig struct {
	URL             string `yaml:"url"`
	SyncMode        string `yaml:"sync_mode"` // sse | poll
	PollInterval    string `yaml:"poll_interval"`
	RulesBackupPath string `yaml:"rules_backup_path"`
}

type EventsConfig struct {
	Transport     string      `yaml:"transport"` // http | kafka | noop
	BatchSize     int         `yaml:"batch_size"`
	FlushInterval string      `yaml:"flush_interval"`
	BufferSize    int         `yaml:"buffer_size"`
	Kafka         KafkaConfig `yaml:"kafka"`
}

type KafkaConfig struct {
	Brokers []string `yaml:"brokers"`
	Topic   string   `yaml:"topic"`
}

type PrivacyConfig struct {
	AuthSalt        string   `yaml:"auth_salt"`
	SensitiveFields []string `yaml:"sensitive_fields"`
}

type CacheConfig struct {
	L1MaxSizeMB   int          `yaml:"l1_max_size_mb"`
	MaxBodySizeKB int          `yaml:"max_body_size_kb"`
	Redis         *RedisConfig `yaml:"redis"`
}

type RedisConfig struct {
	Addr     string `yaml:"addr"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
}

func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	expanded := os.ExpandEnv(string(raw))

	var cfg Config
	if err := yaml.Unmarshal([]byte(expanded), &cfg); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}
	cfg.applyDefaults()
	return &cfg, nil
}

func (c *Config) applyDefaults() {
	if c.ProxyID == "" {
		if h, err := os.Hostname(); err == nil && h != "" {
			c.ProxyID = h
		} else {
			c.ProxyID = "caas-proxy-1"
		}
	}
	if c.ListenAddr == "" {
		c.ListenAddr = ":8080"
	}
	if c.AdminAddr == "" {
		c.AdminAddr = ":9090"
	}
	if c.DefaultServiceID == "" && c.DefaultUpstream != "" {
		c.DefaultServiceID = "default-service"
	}
	if c.ControlPlane.SyncMode == "" {
		c.ControlPlane.SyncMode = "sse"
	}
	if c.ControlPlane.PollInterval == "" {
		c.ControlPlane.PollInterval = "5s"
	}
	if c.ControlPlane.RulesBackupPath == "" {
		c.ControlPlane.RulesBackupPath = "/tmp/caas-rules-backup.json"
	}
	if c.Events.Transport == "" {
		c.Events.Transport = "http"
	}
	if c.Events.BatchSize <= 0 {
		c.Events.BatchSize = 200
	}
	if c.Events.FlushInterval == "" {
		c.Events.FlushInterval = "500ms"
	}
	if c.Events.BufferSize <= 0 {
		c.Events.BufferSize = 10000
	}
	if c.Events.Kafka.Topic == "" {
		c.Events.Kafka.Topic = "caas-traffic-events"
	}
	if c.Cache.L1MaxSizeMB <= 0 {
		c.Cache.L1MaxSizeMB = 256
	}
	if c.Cache.MaxBodySizeKB <= 0 {
		c.Cache.MaxBodySizeKB = 5120
	}
	if c.Privacy.AuthSalt == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		c.Privacy.AuthSalt = hex.EncodeToString(b)
		log.Printf("[CONFIG] privacy.auth_salt not configured; generated ephemeral salt for this session")
	}
}

func (c *Config) PollDuration() time.Duration {
	d, err := time.ParseDuration(c.ControlPlane.PollInterval)
	if err != nil || d <= 0 {
		return 5 * time.Second
	}
	return d
}

func (c *Config) FlushDuration() time.Duration {
	d, err := time.ParseDuration(c.Events.FlushInterval)
	if err != nil || d <= 0 {
		return 500 * time.Millisecond
	}
	return d
}

func (c *Config) ToServiceRoutes() []schemas.ServiceRoute {
	out := make([]schemas.ServiceRoute, 0, len(c.Services))
	for _, s := range c.Services {
		out = append(out, schemas.ServiceRoute{
			ServiceID:   s.ServiceID,
			Upstream:    s.Upstream,
			Host:        s.Match.Host,
			PathPrefix:  s.Match.PathPrefix,
			StripPrefix: s.Match.StripPrefix,
		})
	}
	return out
}

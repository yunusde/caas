package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConfigLoadDefaultsAndEnvExpansion(t *testing.T) {
	t.Setenv("TEST_CAAS_SALT", "my-secret-salt")
	t.Setenv("TEST_CP_URL", "http://cp.internal:8085")

	yamlContent := `
proxy_id: "edge-test"
default_upstream: "http://localhost:3000"
services:
  - service_id: "catalog"
    upstream: "http://catalog:3001"
    match:
      host: "api.local"
      path_prefix: "/catalog"
      strip_prefix: true
control_plane:
  url: "${TEST_CP_URL}"
  poll_interval: "3s"
events:
  flush_interval: "250ms"
privacy:
  auth_salt: "${TEST_CAAS_SALT}"
  sensitive_fields:
    - "$.password"
`
	path := filepath.Join(t.TempDir(), "caas-proxy.yaml")
	if err := os.WriteFile(path, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.ProxyID != "edge-test" || cfg.ListenAddr != ":8080" || cfg.AdminAddr != ":9090" {
		t.Fatalf("unexpected basic/default fields: %+v", cfg)
	}
	if cfg.DefaultServiceID != "default-service" {
		t.Fatalf("expected DefaultServiceID to default, got %q", cfg.DefaultServiceID)
	}
	if cfg.ControlPlane.URL != "http://cp.internal:8085" || cfg.ControlPlane.SyncMode != "sse" {
		t.Fatalf("unexpected CP config: %+v", cfg.ControlPlane)
	}
	if cfg.Privacy.AuthSalt != "my-secret-salt" {
		t.Fatalf("expected env-expanded auth_salt, got %q", cfg.Privacy.AuthSalt)
	}
	if cfg.PollDuration() != 3*time.Second || cfg.FlushDuration() != 250*time.Millisecond {
		t.Fatalf("unexpected durations: poll=%v flush=%v", cfg.PollDuration(), cfg.FlushDuration())
	}
	if cfg.Cache.L1MaxSizeMB != 256 || cfg.Cache.MaxBodySizeKB != 5120 {
		t.Fatalf("unexpected cache defaults: %+v", cfg.Cache)
	}
	routes := cfg.ToServiceRoutes()
	if len(routes) != 1 || routes[0].ServiceID != "catalog" || !routes[0].StripPrefix || routes[0].Host != "api.local" {
		t.Fatalf("unexpected service routes: %+v", routes)
	}
}

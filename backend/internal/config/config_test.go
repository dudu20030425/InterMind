package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStage61COptimization02DefaultsDisabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("host: 127.0.0.1\nport: 8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.Optimization02.Enabled {
		t.Fatal("missing optimization02 configuration enabled the project pipeline")
	}
}

func TestStage61COptimization02CanBeRequested(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("optimization02:\n  enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !config.Optimization02.Enabled {
		t.Fatal("optimization02 request was not decoded")
	}
}

func TestExpandEnvUpdatesGlobalConfig(t *testing.T) {
	t.Setenv("INTERMIND_TEST_JWT_SECRET", "independent-test-secret")
	t.Setenv("INTERMIND_TEST_DSN", "user:password@tcp(127.0.0.1:23316)/intermind")
	config := &Config{
		Database: DatabaseConfig{DSN: "${INTERMIND_TEST_DSN}"},
		Security: SecurityConfig{JWTSecret: "${INTERMIND_TEST_JWT_SECRET}"},
	}
	config.ExpandEnv()
	if config.Security.JWTSecret != "independent-test-secret" ||
		Global.Security.JWTSecret != "independent-test-secret" ||
		Global.Database.DSN != "user:password@tcp(127.0.0.1:23316)/intermind" {
		t.Fatalf("expanded configuration was not synchronized to Global: %+v", Global)
	}
}

package config_test

import (
	"testing"
	"time"

	"github.com/dylantranee/manga-hub/internal/platform/config"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadUsesContractDefaultsWhenUnset(t *testing.T) {
	cfg, err := config.Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := config.Config{
		HTTPAddr:          ":8080",
		TCPAddr:           ":9090",
		UDPAddr:           ":9091",
		GRPCAddr:          ":9092",
		CatalogGRPCTarget: "localhost:9092",
		GRPCTimeout:       2 * time.Second,
		RedisAddr:         "localhost:6379",
		CacheTTL:          30 * time.Second,
		JWTTTL:            24 * time.Hour,
		BackendDBPath:     "./var/backend.db",
		CatalogDBPath:     "./var/catalog.db",
		SeedPath:          "./data/seed.json",
		AdminUsername:     "admin",
		BackendHost:       "localhost",
	}
	if cfg != want {
		t.Fatalf("got %+v\nwant %+v", cfg, want)
	}
}

func TestLoadReadsEveryVariable(t *testing.T) {
	// Variable names as documented in .env.example and docs/CONTRACTS.md.
	cfg, err := config.Load(env(map[string]string{
		"HTTP_ADDR":           ":1",
		"TCP_ADDR":            ":2",
		"UDP_ADDR":            ":3",
		"GRPC_ADDR":           ":4",
		"CATALOG_GRPC_TARGET": "catalog:5",
		"GRPC_TIMEOUT":        "500ms",
		"REDIS_ADDR":          "redis:6",
		"CACHE_TTL":           "7s",
		"JWT_SECRET":          "s3cret",
		"JWT_TTL":             "8h",
		"BACKEND_DB_PATH":     "/b.db",
		"CATALOG_DB_PATH":     "/c.db",
		"SEED_PATH":           "/seed.json",
		"ADMIN_USERNAME":      "root",
		"ADMIN_PASSWORD":      "pw",
		"BACKEND_HOST":        "10.0.0.5",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := config.Config{
		HTTPAddr: ":1", TCPAddr: ":2", UDPAddr: ":3", GRPCAddr: ":4",
		CatalogGRPCTarget: "catalog:5", GRPCTimeout: 500 * time.Millisecond,
		RedisAddr: "redis:6", CacheTTL: 7 * time.Second,
		JWTSecret: "s3cret", JWTTTL: 8 * time.Hour,
		BackendDBPath: "/b.db", CatalogDBPath: "/c.db", SeedPath: "/seed.json",
		AdminUsername: "root", AdminPassword: "pw",
		BackendHost: "10.0.0.5",
	}
	if cfg != want {
		t.Fatalf("got %+v\nwant %+v", cfg, want)
	}
}

func TestLoadRejectsBadDurations(t *testing.T) {
	for _, key := range []string{"GRPC_TIMEOUT", "CACHE_TTL", "JWT_TTL"} {
		for _, v := range []string{"soon", "0s", "-1s"} {
			if _, err := config.Load(env(map[string]string{key: v})); err == nil {
				t.Errorf("%s=%q: want error, got nil", key, v)
			}
		}
	}
}

func TestBackendURLsJoinHostWithListenPorts(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"BACKEND_HOST": "10.0.0.5",
		"HTTP_ADDR":    ":8081",
		"TCP_ADDR":     "0.0.0.0:9095",
		"UDP_ADDR":     ":9096",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.BackendHTTPURL(); got != "http://10.0.0.5:8081" {
		t.Errorf("BackendHTTPURL = %q, want http://10.0.0.5:8081", got)
	}
	if got := cfg.BackendTCPAddr(); got != "10.0.0.5:9095" {
		t.Errorf("BackendTCPAddr = %q, want 10.0.0.5:9095", got)
	}
	if got := cfg.BackendUDPAddr(); got != "10.0.0.5:9096" {
		t.Errorf("BackendUDPAddr = %q, want 10.0.0.5:9096", got)
	}
	if got := cfg.BackendWSURL(); got != "ws://10.0.0.5:8081/ws" {
		t.Errorf("BackendWSURL = %q, want ws://10.0.0.5:8081/ws", got)
	}
}

func TestBackendURLsDefaultToLocalhost(t *testing.T) {
	cfg, err := config.Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.BackendHTTPURL(); got != "http://localhost:8080" {
		t.Errorf("BackendHTTPURL = %q, want http://localhost:8080", got)
	}
	if got := cfg.BackendTCPAddr(); got != "localhost:9090" {
		t.Errorf("BackendTCPAddr = %q, want localhost:9090", got)
	}
	if got := cfg.BackendUDPAddr(); got != "localhost:9091" {
		t.Errorf("BackendUDPAddr = %q, want localhost:9091", got)
	}
	if got := cfg.BackendWSURL(); got != "ws://localhost:8080/ws" {
		t.Errorf("BackendWSURL = %q, want ws://localhost:8080/ws", got)
	}
}

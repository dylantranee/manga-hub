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

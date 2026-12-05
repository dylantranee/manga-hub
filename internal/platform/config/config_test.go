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

func TestLoadReadsOverrides(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"HTTP_ADDR":    ":18080",
		"GRPC_TIMEOUT": "500ms",
		"JWT_SECRET":   "s3cret",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.HTTPAddr != ":18080" || cfg.GRPCTimeout != 500*time.Millisecond || cfg.JWTSecret != "s3cret" {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
}

func TestLoadRejectsBadDurations(t *testing.T) {
	for _, v := range []string{"soon", "0s", "-1s"} {
		_, err := config.Load(env(map[string]string{"GRPC_TIMEOUT": v}))
		if err == nil {
			t.Errorf("GRPC_TIMEOUT=%q: want error, got nil", v)
		}
	}
}

package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dylantranee/manga-hub/internal/platform/config"
)

func env(kv map[string]string) config.Lookup {
	return func(k string) (string, bool) { v, ok := kv[k]; return v, ok }
}

func TestBackendDefaults(t *testing.T) {
	c, err := config.LoadBackend(env(map[string]string{"JWT_SECRET": "x"}))
	if err != nil {
		t.Fatalf("LoadBackend: %v", err)
	}
	if c.HTTPAddr != ":8080" || c.TCPAddr != ":9090" || c.UDPAddr != ":9091" ||
		c.CatalogTarget != "localhost:9092" || c.GRPCTimeout != 2*time.Second ||
		c.RedisAddr != "localhost:6379" || c.CacheTTL != 30*time.Second ||
		c.JWTTTL != 24*time.Hour || c.DBPath != "./var/backend.db" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestBackendOverrides(t *testing.T) {
	c, err := config.LoadBackend(env(map[string]string{
		"JWT_SECRET": "x", "HTTP_ADDR": ":18080", "TCP_ADDR": ":19090", "UDP_ADDR": ":19091",
		"CATALOG_GRPC_TARGET": "cat:1", "GRPC_TIMEOUT": "500ms", "REDIS_ADDR": "redis:1",
		"CACHE_TTL": "1m", "JWT_TTL": "2h", "BACKEND_DB_PATH": "/tmp/b.db",
		"ADMIN_USERNAME": "root", "ADMIN_PASSWORD": "pw",
	}))
	if err != nil {
		t.Fatalf("LoadBackend: %v", err)
	}
	want := config.Backend{
		HTTPAddr: ":18080", TCPAddr: ":19090", UDPAddr: ":19091", CatalogTarget: "cat:1",
		GRPCTimeout: 500 * time.Millisecond, RedisAddr: "redis:1", CacheTTL: time.Minute,
		JWTSecret: "x", JWTTTL: 2 * time.Hour, DBPath: "/tmp/b.db",
		AdminUsername: "root", AdminPassword: "pw",
	}
	if c != want {
		t.Fatalf("got  %+v\nwant %+v", c, want)
	}
}

func TestBackendAdminDefaults(t *testing.T) {
	c, err := config.LoadBackend(env(map[string]string{"JWT_SECRET": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.AdminUsername != "admin" || c.AdminPassword != "" {
		t.Fatalf("admin defaults: %q %q", c.AdminUsername, c.AdminPassword)
	}
}

func TestCatalogOverrides(t *testing.T) {
	c, err := config.LoadCatalog(env(map[string]string{"GRPC_ADDR": ":1", "CATALOG_DB_PATH": "c.db", "SEED_PATH": "s.json"}))
	if err != nil || c != (config.Catalog{GRPCAddr: ":1", DBPath: "c.db", SeedPath: "s.json"}) {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestClientAcceptsHostPortAddresses(t *testing.T) {
	c, err := config.LoadClient(env(map[string]string{"HTTP_ADDR": "0.0.0.0:8081", "UDP_ADDR": "127.0.0.1:9999"}))
	if err != nil {
		t.Fatalf("LoadClient: %v", err)
	}
	if c.HTTPBaseURL() != "http://localhost:8081" || c.UDPAddress() != "localhost:9999" {
		t.Fatalf("got %s %s", c.HTTPBaseURL(), c.UDPAddress())
	}
}

func TestBackendRequiresJWTSecret(t *testing.T) {
	_, err := config.LoadBackend(env(nil))
	if err == nil || !strings.Contains(err.Error(), "JWT_SECRET") {
		t.Fatalf("err = %v, want mention of JWT_SECRET", err)
	}
}

func TestBackendRejectsBadDurations(t *testing.T) {
	for _, key := range []string{"GRPC_TIMEOUT", "CACHE_TTL", "JWT_TTL"} {
		for _, val := range []string{"soon", "0s", "-1s"} {
			_, err := config.LoadBackend(env(map[string]string{"JWT_SECRET": "x", key: val}))
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%q: err = %v, want error naming %s", key, val, err, key)
			}
		}
	}
}

func TestCatalogDefaults(t *testing.T) {
	c, err := config.LoadCatalog(env(nil))
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	if c.GRPCAddr != ":9092" || c.DBPath != "./var/catalog.db" || c.SeedPath != "./data/seed.json" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestClientDerivesEndpoints(t *testing.T) {
	c, err := config.LoadClient(env(map[string]string{"BACKEND_HOST": "10.0.0.5", "HTTP_ADDR": ":18080"}))
	if err != nil {
		t.Fatalf("LoadClient: %v", err)
	}
	if got := c.HTTPBaseURL(); got != "http://10.0.0.5:18080" {
		t.Errorf("HTTPBaseURL = %q", got)
	}
	if got := c.WebSocketURL(); got != "ws://10.0.0.5:18080/ws" {
		t.Errorf("WebSocketURL = %q", got)
	}
	if got := c.TCPAddress(); got != "10.0.0.5:9090" {
		t.Errorf("TCPAddress = %q", got)
	}
	if got := c.UDPAddress(); got != "10.0.0.5:9091" {
		t.Errorf("UDPAddress = %q", got)
	}
}

func TestClientDefaultsToLocalhost(t *testing.T) {
	c, err := config.LoadClient(env(nil))
	if err != nil {
		t.Fatalf("LoadClient: %v", err)
	}
	if c.HTTPBaseURL() != "http://localhost:8080" {
		t.Fatalf("HTTPBaseURL = %q", c.HTTPBaseURL())
	}
}

func TestClientRejectsAddressWithoutPort(t *testing.T) {
	_, err := config.LoadClient(env(map[string]string{"TCP_ADDR": "nope"}))
	if err == nil || !strings.Contains(err.Error(), "TCP_ADDR") {
		t.Fatalf("err = %v, want error naming TCP_ADDR", err)
	}
}

func TestLoadDotEnvMissingFileIsFine(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := config.LoadDotEnv(); err != nil {
		t.Fatalf("LoadDotEnv without .env: %v", err)
	}
}

func TestLoadDotEnvKeepsProcessEnvironment(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("MH_TEST_A=file\nMH_TEST_B=file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("MH_TEST_A", "process")
	t.Setenv("MH_TEST_B", "")
	os.Unsetenv("MH_TEST_B")

	if err := config.LoadDotEnv(); err != nil {
		t.Fatalf("LoadDotEnv: %v", err)
	}
	if got := os.Getenv("MH_TEST_A"); got != "process" {
		t.Errorf("MH_TEST_A = %q, want process value to win", got)
	}
	if got := os.Getenv("MH_TEST_B"); got != "file" {
		t.Errorf("MH_TEST_B = %q, want value from .env", got)
	}
}

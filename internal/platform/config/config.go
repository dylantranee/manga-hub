package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"time"

	"github.com/joho/godotenv"
)

// Lookup reads one environment variable; os.LookupEnv in production.
type Lookup func(key string) (string, bool)

// LoadDotEnv loads ./.env if it exists. Variables already set in the process
// environment win over the file.
func LoadDotEnv() error {
	if _, err := os.Stat(".env"); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := godotenv.Load(); err != nil {
		return fmt.Errorf("load .env: %w", err)
	}
	return nil
}

// Backend configures cmd/backend.
type Backend struct {
	HTTPAddr      string
	TCPAddr       string
	UDPAddr       string
	CatalogTarget string
	GRPCTimeout   time.Duration
	RedisAddr     string
	CacheTTL      time.Duration
	JWTSecret     string
	JWTTTL        time.Duration
	DBPath        string
	AdminUsername string
	AdminPassword string
}

// Catalog configures cmd/catalog.
type Catalog struct {
	GRPCAddr string
	DBPath   string
	SeedPath string
}

// Client configures cmd/tui.
type Client struct {
	BackendHost string
	HTTPPort    string
	TCPPort     string
	UDPPort     string
}

// LoadBackend reads backend settings. JWT_SECRET is required.
func LoadBackend(get Lookup) (Backend, error) {
	r := reader{get: get}
	c := Backend{
		HTTPAddr:      r.str("HTTP_ADDR", ":8080"),
		TCPAddr:       r.str("TCP_ADDR", ":9090"),
		UDPAddr:       r.str("UDP_ADDR", ":9091"),
		CatalogTarget: r.str("CATALOG_GRPC_TARGET", "localhost:9092"),
		GRPCTimeout:   r.duration("GRPC_TIMEOUT", 2*time.Second),
		RedisAddr:     r.str("REDIS_ADDR", "localhost:6379"),
		CacheTTL:      r.duration("CACHE_TTL", 30*time.Second),
		JWTSecret:     r.str("JWT_SECRET", ""),
		JWTTTL:        r.duration("JWT_TTL", 24*time.Hour),
		DBPath:        r.str("BACKEND_DB_PATH", "./var/backend.db"),
		AdminUsername: r.str("ADMIN_USERNAME", "admin"),
		AdminPassword: r.str("ADMIN_PASSWORD", ""),
	}
	if c.JWTSecret == "" {
		r.errs = append(r.errs, errors.New("JWT_SECRET is required"))
	}
	return c, r.err()
}

// LoadCatalog reads catalog service settings.
func LoadCatalog(get Lookup) (Catalog, error) {
	r := reader{get: get}
	c := Catalog{
		GRPCAddr: r.str("GRPC_ADDR", ":9092"),
		DBPath:   r.str("CATALOG_DB_PATH", "./var/catalog.db"),
		SeedPath: r.str("SEED_PATH", "./data/seed.json"),
	}
	return c, r.err()
}

// LoadClient reads TUI settings. Ports come from the same *_ADDR variables the
// backend listens on, so one .env serves all programs.
func LoadClient(get Lookup) (Client, error) {
	r := reader{get: get}
	c := Client{
		BackendHost: r.str("BACKEND_HOST", "localhost"),
		HTTPPort:    r.port("HTTP_ADDR", ":8080"),
		TCPPort:     r.port("TCP_ADDR", ":9090"),
		UDPPort:     r.port("UDP_ADDR", ":9091"),
	}
	return c, r.err()
}

// HTTPBaseURL is the backend REST base URL, e.g. http://localhost:8080.
func (c Client) HTTPBaseURL() string { return "http://" + net.JoinHostPort(c.BackendHost, c.HTTPPort) }

// WebSocketURL is the discussion endpoint, e.g. ws://localhost:8080/ws.
func (c Client) WebSocketURL() string {
	return "ws://" + net.JoinHostPort(c.BackendHost, c.HTTPPort) + "/ws"
}

// TCPAddress is the progress sync server address.
func (c Client) TCPAddress() string { return net.JoinHostPort(c.BackendHost, c.TCPPort) }

// UDPAddress is the notification server address.
func (c Client) UDPAddress() string { return net.JoinHostPort(c.BackendHost, c.UDPPort) }

type reader struct {
	get  Lookup
	errs []error
}

func (r *reader) str(key, def string) string {
	if v, ok := r.get(key); ok && v != "" {
		return v
	}
	return def
}

func (r *reader) duration(key string, def time.Duration) time.Duration {
	raw := r.str(key, "")
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		r.errs = append(r.errs, fmt.Errorf("%s=%q: want a positive duration such as 2s", key, raw))
		return def
	}
	return d
}

func (r *reader) port(key, def string) string {
	addr := r.str(key, def)
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		r.errs = append(r.errs, fmt.Errorf("%s=%q: want host:port or :port", key, addr))
		return ""
	}
	return port
}

func (r *reader) err() error { return errors.Join(r.errs...) }

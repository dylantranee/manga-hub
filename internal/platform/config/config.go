package config

import (
	"fmt"
	"net"
	"time"
)

// Config holds every setting the three programs read from the environment.
// Each program uses the fields it needs and validates the ones it requires.
type Config struct {
	HTTPAddr          string
	TCPAddr           string
	UDPAddr           string
	GRPCAddr          string
	CatalogGRPCTarget string
	GRPCTimeout       time.Duration
	RedisAddr         string
	CacheTTL          time.Duration
	JWTSecret         string
	JWTTTL            time.Duration
	BackendDBPath     string
	CatalogDBPath     string
	SeedPath          string
	AdminUsername     string
	AdminPassword     string
	// BackendHost is the host the TUI dials; ports come from HTTPAddr and TCPAddr.
	BackendHost string
}

// Load reads the configuration through getenv (os.Getenv in production),
// applying the defaults documented in docs/CONTRACTS.md for unset variables.
func Load(getenv func(string) string) (Config, error) {
	str := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return def
	}
	var firstErr error
	dur := func(key string, def time.Duration) time.Duration {
		v := getenv(key)
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err == nil && d <= 0 {
			err = fmt.Errorf("must be positive")
		}
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("config: %s=%q: %w", key, v, err)
			}
			return def
		}
		return d
	}

	cfg := Config{
		HTTPAddr:          str("HTTP_ADDR", ":8080"),
		TCPAddr:           str("TCP_ADDR", ":9090"),
		UDPAddr:           str("UDP_ADDR", ":9091"),
		GRPCAddr:          str("GRPC_ADDR", ":9092"),
		CatalogGRPCTarget: str("CATALOG_GRPC_TARGET", "localhost:9092"),
		GRPCTimeout:       dur("GRPC_TIMEOUT", 2*time.Second),
		RedisAddr:         str("REDIS_ADDR", "localhost:6379"),
		CacheTTL:          dur("CACHE_TTL", 30*time.Second),
		JWTSecret:         getenv("JWT_SECRET"),
		JWTTTL:            dur("JWT_TTL", 24*time.Hour),
		BackendDBPath:     str("BACKEND_DB_PATH", "./var/backend.db"),
		CatalogDBPath:     str("CATALOG_DB_PATH", "./var/catalog.db"),
		SeedPath:          str("SEED_PATH", "./data/seed.json"),
		AdminUsername:     str("ADMIN_USERNAME", "admin"),
		AdminPassword:     getenv("ADMIN_PASSWORD"),
		BackendHost:       str("BACKEND_HOST", "localhost"),
	}
	if firstErr != nil {
		return Config{}, firstErr
	}
	return cfg, nil
}

// BackendHTTPURL is the base URL the TUI uses for HTTP: BackendHost joined
// with the port of HTTPAddr, for example http://localhost:8080.
func (c Config) BackendHTTPURL() string {
	return "http://" + net.JoinHostPort(c.BackendHost, port(c.HTTPAddr))
}

// BackendTCPAddr is the address the TUI dials for progress sync: BackendHost
// joined with the port of TCPAddr, for example localhost:9090.
func (c Config) BackendTCPAddr() string {
	return net.JoinHostPort(c.BackendHost, port(c.TCPAddr))
}

// BackendUDPAddr is the address the TUI sends notification datagrams to:
// BackendHost joined with the port of UDPAddr, for example localhost:9091.
func (c Config) BackendUDPAddr() string {
	return net.JoinHostPort(c.BackendHost, port(c.UDPAddr))
}

// BackendWSURL is the discussion WebSocket URL: BackendHost joined with the
// port of HTTPAddr, path /ws, for example ws://localhost:8080/ws.
func (c Config) BackendWSURL() string {
	return "ws://" + net.JoinHostPort(c.BackendHost, port(c.HTTPAddr)) + "/ws"
}

// port returns the port of a listen address such as ":8080" or "0.0.0.0:8080".
func port(addr string) string {
	if _, p, err := net.SplitHostPort(addr); err == nil {
		return p
	}
	return addr
}

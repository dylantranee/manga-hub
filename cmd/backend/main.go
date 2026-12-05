package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	catalogapp "github.com/dylantranee/manga-hub/internal/catalog/app"
	cataloginfra "github.com/dylantranee/manga-hub/internal/catalog/infra"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	notificationtransport "github.com/dylantranee/manga-hub/internal/notification/transport"
	"github.com/dylantranee/manga-hub/internal/platform/config"
	"github.com/dylantranee/manga-hub/internal/platform/sqlite"
	synctransport "github.com/dylantranee/manga-hub/internal/sync/transport"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("backend stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	if err := config.LoadDotEnv(".env"); err != nil {
		return err
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	if cfg.JWTSecret == "" {
		return errors.New("JWT_SECRET is required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// grpc.NewClient connects lazily: the backend starts even if the catalog
	// is down, and catalog calls then fail fast with 503.
	conn, err := grpc.NewClient(cfg.CatalogGRPCTarget, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("catalog client: %w", err)
	}
	defer conn.Close()
	catalog := cataloginfra.NewCatalogClient(conn, cfg.GRPCTimeout)

	db, err := sqlite.Open(cfg.BackendDBPath)
	if err != nil {
		return err
	}
	defer db.Close()

	tokens := identityinfra.NewTokenService([]byte(cfg.JWTSecret), cfg.JWTTTL)
	accounts, err := newAccounts(db, tokens, bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if err := seedAdmin(ctx, accounts, cfg, log); err != nil {
		return err
	}

	// The Redis client also connects lazily: if Redis is down, details are
	// served from the catalog with X-Cache: MISS and a logged warning.
	cache := cataloginfra.NewRedisCache(cfg.RedisAddr, "manga:", cfg.CacheTTL)
	defer cache.Close()

	udp := notificationtransport.NewUDPServer(cfg.UDPAddr, tokens, log.With("component", "udp"))
	// tcp is the library's ProgressPublisher: committed progress is pushed to
	// the user's other TCP sessions.
	tcp := synctransport.NewTCPServer(cfg.TCPAddr, tokens, log.With("component", "tcp"))
	library, err := newLibrary(db, catalog, tcp, log)
	if err != nil {
		return err
	}

	gin.SetMode(gin.ReleaseMode)
	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: newRouter(routerDeps{
			Verifier:  tokens,
			Accounts:  accounts,
			Release:   catalogapp.NewReleaseChapters(catalog, udp, cache, log),
			Discovery: catalogapp.NewDiscovery(catalog, cache, log),
			Library:   library,
			Log:       log,
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errc := make(chan error, 3)
	go func() { errc <- udp.Run(ctx) }()
	go func() { errc <- tcp.Run(ctx) }()
	go func() {
		log.Info("http listening", "addr", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errc <- fmt.Errorf("http: %w", err)
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-errc:
		if err != nil {
			stop()
			shutdown(srv, log)
			return err
		}
		<-ctx.Done()
	}
	log.Info("shutting down")
	shutdown(srv, log)
	return nil
}

func shutdown(srv *http.Server, log *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Warn("http shutdown", "err", err)
	}
}

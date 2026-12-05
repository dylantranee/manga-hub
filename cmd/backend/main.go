package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	catalogapp "github.com/dylantranee/manga-hub/internal/catalog/app"
	cataloginfra "github.com/dylantranee/manga-hub/internal/catalog/infra"
	catalogtransport "github.com/dylantranee/manga-hub/internal/catalog/transport"
	discussiontransport "github.com/dylantranee/manga-hub/internal/discussion/transport"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	identitytransport "github.com/dylantranee/manga-hub/internal/identity/transport"
	notificationinfra "github.com/dylantranee/manga-hub/internal/notification/infra"
	"github.com/dylantranee/manga-hub/internal/platform/config"
	"github.com/dylantranee/manga-hub/internal/platform/logging"
	catalogv1 "github.com/dylantranee/manga-hub/proto/catalog/v1"
)

func main() {
	log := logging.New("backend", os.Stderr)
	if err := run(log); err != nil {
		log.Error("backend stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	if err := config.LoadDotEnv(); err != nil {
		return err
	}
	cfg, err := config.LoadBackend(os.LookupEnv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tokens, err := identityinfra.NewJWT(cfg.JWTSecret, cfg.JWTTTL)
	if err != nil {
		return err
	}
	requireUser := identitytransport.RequireUser(tokens)

	// gRPC client to the separate catalog process. NewClient does not dial
	// eagerly, so the backend starts even when the catalog is down; calls then
	// fail with Unavailable within GRPC_TIMEOUT and map to HTTP 503.
	conn, err := grpc.NewClient(cfg.CatalogTarget, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	catalog := cataloginfra.NewGRPCCatalog(catalogv1.NewCatalogServiceClient(conn), cfg.GRPCTimeout)

	// Notification context (owner Khoi Nguyen): replace the placeholder with
	// the UDP notifier and start its server here, for example:
	//   udp := notificationinfra.NewUDPServer(cfg.UDPAddr, tokens, log)
	//   go udp.Serve(ctx)
	notifier := notificationinfra.NewLogNotifier(log)

	releaser := catalogapp.NewReleaser(catalog, notifier, log)

	if os.Getenv(gin.EnvGinMode) == "" {
		gin.SetMode(gin.ReleaseMode)
	}
	router := gin.New()
	router.Use(gin.Recovery(), requestLogger(log))

	api := router.Group("/api")
	api.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok", "catalog": conn.GetState().String()})
	})
	admin := api.Group("/admin", requireUser, identitytransport.RequireAdmin())
	catalogtransport.RegisterAdminRoutes(admin, releaser)

	// Discussion context (owner Khoi Nguyen): GET /ws behind the JWT check.
	discussiontransport.RegisterRoutes(router, requireUser)

	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: router, ReadHeaderTimeout: 5 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		log.Info("http listening", "addr", cfg.HTTPAddr, "catalog", cfg.CatalogTarget)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func requestLogger(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		attrs := []any{"method", c.Request.Method, "path", c.FullPath(), "status", c.Writer.Status(), "duration", time.Since(start)}
		if len(c.Errors) > 0 {
			attrs = append(attrs, "err", c.Errors.String())
		}
		log.Info("http", attrs...)
	}
}

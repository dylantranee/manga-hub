package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"

	"github.com/dylantranee/manga-hub/internal/catalog/infra"
	"github.com/dylantranee/manga-hub/internal/catalog/transport"
	"github.com/dylantranee/manga-hub/internal/platform/config"
	"github.com/dylantranee/manga-hub/internal/platform/sqlite"
	catalogv1 "github.com/dylantranee/manga-hub/proto/catalog/v1"
)

// shutdownGrace bounds how long in-flight RPCs may finish after SIGINT/SIGTERM.
const shutdownGrace = 5 * time.Second

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("catalog stopped", "err", err)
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := sqlite.Open(cfg.CatalogDBPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := infra.Migrate(db); err != nil {
		return err
	}
	n, err := infra.ImportSeed(ctx, db, cfg.SeedPath)
	if err != nil {
		return err
	}
	if n > 0 {
		log.Info("seed imported", "path", cfg.SeedPath, "manga", n)
	} else {
		log.Info("seed skipped, catalog not empty", "db", cfg.CatalogDBPath)
	}

	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return err
	}
	srv := grpc.NewServer(grpc.UnaryInterceptor(transport.LoggingInterceptor(log)))
	catalogv1.RegisterCatalogServiceServer(srv, transport.NewCatalogServer(infra.NewMangaRepository(db)))

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(lis) }()
	log.Info("catalog listening", "addr", lis.Addr().String(), "db", cfg.CatalogDBPath)

	select {
	case <-ctx.Done():
		log.Info("shutting down")
		stopped := make(chan struct{})
		go func() {
			srv.GracefulStop()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(shutdownGrace):
			log.Warn("graceful stop timed out, closing open RPCs", "after", shutdownGrace)
			srv.Stop()
			<-stopped
		}
		return nil
	case err := <-errc:
		if errors.Is(err, grpc.ErrServerStopped) {
			return nil
		}
		return err
	}
}

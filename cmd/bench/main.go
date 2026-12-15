package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/dylantranee/manga-hub/internal/platform/config"
)

// opts are the knobs of one run; defaults are the documented medium run.
type opts struct {
	reads        int     // detail reads in the cache phase
	clients      int     // concurrent readers in the cache phase
	releaseEvery int     // one chapter release per this many reads (0: none)
	zipfS        float64 // Zipf skew, > 1; larger means fewer, hotter titles
	roundTrips   int     // round trips per protocol phase
	timeout      time.Duration
	seed         uint64
}

func main() {
	if err := config.LoadDotEnv(".env"); err != nil {
		fmt.Fprintln(os.Stderr, "bench:", err)
		os.Exit(1)
	}
	var o opts
	flag.IntVar(&o.reads, "reads", 5000, "GET /api/manga/:id requests in the cache phase")
	flag.IntVar(&o.clients, "clients", 10, "concurrent readers in the cache phase")
	flag.IntVar(&o.releaseEvery, "release-every", 100, "one chapter release per this many reads (0 disables)")
	flag.Float64Var(&o.zipfS, "zipf", 1.1, "Zipf skew of title popularity (> 1)")
	flag.IntVar(&o.roundTrips, "round-trips", 500, "round trips per TCP, UDP and WebSocket phase")
	flag.DurationVar(&o.timeout, "timeout", 2*time.Second, "wait for one delivery before counting it lost")
	flag.Uint64Var(&o.seed, "seed", 1, "seed of the read sequence")
	flag.Parse()

	if err := run(context.Background(), o, os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "bench:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o opts, getenv func(string) string, out io.Writer) error {
	if o.reads < 1 || o.clients < 1 || o.roundTrips < 1 || o.releaseEvery < 0 {
		return errors.New("-reads, -clients and -round-trips must be positive, -release-every not negative")
	}
	if o.zipfS <= 1 {
		return errors.New("-zipf must be greater than 1")
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	if cfg.AdminPassword == "" {
		return errors.New("ADMIN_PASSWORD is not set (in the environment or .env)")
	}

	h := newHTTP(cfg.BackendHTTPURL(), o.clients)
	admin, err := h.login(ctx, cfg.AdminUsername, cfg.AdminPassword)
	if err != nil {
		return fmt.Errorf("log in as %s: %w", cfg.AdminUsername, err)
	}
	// Usernames unique per run, so a rerun on the same database works.
	runID := strconv.FormatInt(time.Now().Unix(), 36)
	alice, err := h.newUser(ctx, "bench-a-"+runID)
	if err != nil {
		return err
	}
	bob, err := h.newUser(ctx, "bench-b-"+runID)
	if err != nil {
		return err
	}
	titles, err := h.catalog(ctx, alice)
	if err != nil {
		return err
	}
	if len(titles) < 2 {
		return fmt.Errorf("catalog has %d titles, need at least 2", len(titles))
	}
	rel := newReleaser(h, admin, titles)

	fmt.Fprintf(out, "# MangaHub benchmark\n\n")
	fmt.Fprintf(out, "Run %s, %s, %s/%s, %d CPUs, backend %s.\n\n",
		time.Now().Format(time.RFC3339), runtime.Version(), runtime.GOOS, runtime.GOARCH,
		runtime.NumCPU(), cfg.BackendHTTPURL())

	reads := o
	reads.releaseEvery = 0
	fmt.Fprintf(os.Stderr, "cache, reads only: %d reads, %d clients, %d titles\n", o.reads, o.clients, len(titles))
	readsOnly, err := benchCache(ctx, h, alice, rel, titles, reads)
	if err != nil {
		return fmt.Errorf("cache phase: %w", err)
	}
	names := []string{"Reads only"}
	results := []cacheResult{readsOnly}
	if o.releaseEvery > 0 {
		// Let every cached copy expire so the second scenario also starts cold.
		wait := cfg.CacheTTL + time.Second
		fmt.Fprintf(os.Stderr, "cache: waiting %s (CACHE_TTL) for entries to expire\n", wait)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
		fmt.Fprintf(os.Stderr, "cache, with releases: one per %d reads\n", o.releaseEvery)
		withReleases, err := benchCache(ctx, h, alice, rel, titles, o)
		if err != nil {
			return fmt.Errorf("cache phase: %w", err)
		}
		names = append(names, fmt.Sprintf("1 release per %d reads", o.releaseEvery))
		results = append(results, withReleases)
	}
	printCache(out, o, len(titles), names, results)

	fmt.Fprintf(os.Stderr, "tcp: %d progress updates\n", o.roundTrips)
	tcp, err := benchTCP(ctx, h, cfg.BackendTCPAddr(), alice, titles[0], o)
	if err != nil {
		return fmt.Errorf("tcp phase: %w", err)
	}
	fmt.Fprintf(os.Stderr, "udp: %d releases\n", o.roundTrips)
	udp, err := benchUDP(ctx, cfg.BackendUDPAddr(), alice, rel, titles[len(titles)-1].ID, o)
	if err != nil {
		return fmt.Errorf("udp phase: %w", err)
	}
	fmt.Fprintf(os.Stderr, "websocket: %d chat messages\n", o.roundTrips)
	ws, err := benchWS(ctx, cfg.BackendWSURL(), alice, bob, "bench-"+runID, o)
	if err != nil {
		return fmt.Errorf("websocket phase: %w", err)
	}
	printDelivery(out, o, tcp, udp, ws)
	return nil
}

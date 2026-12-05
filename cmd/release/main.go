package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/dylantranee/manga-hub/internal/platform/config"
	"github.com/dylantranee/manga-hub/internal/tui/api"
)

// requestTimeout bounds each HTTP call so a dead backend fails fast.
const requestTimeout = 5 * time.Second

const usage = "usage: go run ./cmd/release <manga-id> <total-chapters>"

func main() {
	err := config.LoadDotEnv(".env")
	if err == nil {
		err = run(context.Background(), os.Args[1:], os.Getenv, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

// token holds the admin JWT once logged in; the client reads it per request.
type token struct{ jwt string }

func (t *token) Token() string     { return t.jwt }
func (t *token) SessionID() string { return "" }

func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	if len(args) != 2 {
		return errors.New(usage)
	}
	total, err := strconv.Atoi(args[1])
	if err != nil {
		return fmt.Errorf("total-chapters %q is not a number; %s", args[1], usage)
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	if cfg.AdminPassword == "" {
		return errors.New("ADMIN_PASSWORD is not set (in the environment or .env)")
	}

	tok := &token{}
	client := api.New(cfg.BackendHTTPURL(), tok, requestTimeout)
	sess, err := client.Login(ctx, cfg.AdminUsername, cfg.AdminPassword)
	if err != nil {
		return fmt.Errorf("log in as %s: %w", cfg.AdminUsername, err)
	}
	tok.jwt = sess.Token

	m, err := client.Release(ctx, args[0], total)
	if err != nil {
		return fmt.Errorf("release %s: %w", args[0], err)
	}
	_, err = fmt.Fprintf(out, "Released %s (%s): %d chapters\n", m.Title, m.ID, m.TotalChapters)
	return err
}

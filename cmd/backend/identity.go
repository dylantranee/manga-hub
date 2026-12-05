package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	identityapp "github.com/dylantranee/manga-hub/internal/identity/app"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	"github.com/dylantranee/manga-hub/internal/platform/config"
)

// newAccounts creates the users table on db and wires the identity use cases.
func newAccounts(db *sql.DB, tokens *identityinfra.TokenService, bcryptCost int) (*identityapp.Accounts, error) {
	if err := identityinfra.Migrate(db); err != nil {
		return nil, err
	}
	return identityapp.NewAccounts(identityinfra.NewUserRepository(db), identityinfra.NewBcryptHasher(bcryptCost), tokens)
}

// seedAdmin creates the ADMIN_USERNAME account if it is missing. An empty
// password or a name held by a regular account only logs a warning; settings
// that break the account rules stop the backend.
func seedAdmin(ctx context.Context, accounts *identityapp.Accounts, cfg config.Config, log *slog.Logger) error {
	if cfg.AdminPassword == "" {
		log.Warn("ADMIN_PASSWORD is empty; admin account not seeded")
		return nil
	}
	err := accounts.EnsureAdmin(ctx, cfg.AdminUsername, cfg.AdminPassword)
	if errors.Is(err, identityapp.ErrAdminNameHeldByUser) {
		log.Warn("admin username held by a non-admin account; no admin seeded", "username", cfg.AdminUsername)
		return nil
	}
	if err != nil {
		return fmt.Errorf("seed admin %q: %w", cfg.AdminUsername, err)
	}
	return nil
}

package main

import (
	"database/sql"

	identityapp "github.com/dylantranee/manga-hub/internal/identity/app"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
)

// newAccounts creates the users table on db and wires the identity use cases.
func newAccounts(db *sql.DB, tokens *identityinfra.TokenService, bcryptCost int) (*identityapp.Accounts, error) {
	if err := identityinfra.Migrate(db); err != nil {
		return nil, err
	}
	return identityapp.NewAccounts(identityinfra.NewUserRepository(db), identityinfra.NewBcryptHasher(bcryptCost), tokens), nil
}

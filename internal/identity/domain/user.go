package domain

import (
	"context"
	"errors"
	"time"
)

// User is a registered account. PasswordHash is never sent to clients.
type User struct {
	ID           string
	Username     string
	PasswordHash string
	IsAdmin      bool
	CreatedAt    time.Time
}

var (
	// ErrUsernameTaken is returned when another account already has the username.
	ErrUsernameTaken = errors.New("username taken")
	// ErrUserNotFound is returned by a repository lookup that matches no account.
	ErrUserNotFound = errors.New("user not found")
	// ErrInvalidInput is returned for a username or password that breaks the rules.
	ErrInvalidInput = errors.New("invalid input")
	// ErrInvalidCredentials is returned by login for an unknown username or a
	// wrong password alike, so callers cannot tell which one failed.
	ErrInvalidCredentials = errors.New("invalid credentials")
)

// TokenIssuer signs a token carrying the claims.
type TokenIssuer interface {
	Issue(c Claims) (string, error)
}

// UserRepository stores accounts.
type UserRepository interface {
	// Create stores u with a new ID and creation time and returns the stored
	// user. A duplicate username is ErrUsernameTaken.
	Create(ctx context.Context, u User) (User, error)
	// FindByUsername returns ErrUserNotFound when no account matches.
	FindByUsername(ctx context.Context, username string) (User, error)
}

// PasswordHasher hashes passwords and checks a password against a hash.
type PasswordHasher interface {
	Hash(password string) (string, error)
	Matches(hash, password string) bool
}

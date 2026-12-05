package app

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/dylantranee/manga-hub/internal/identity/domain"
)

// Accounts implements registration, login and the admin seed.
type Accounts struct {
	users  domain.UserRepository
	hasher domain.PasswordHasher
	tokens domain.TokenIssuer
	// dummyHash is checked when the username is unknown, so that login takes
	// about as long as for a wrong password and does not reveal which
	// usernames exist.
	dummyHash string
}

// NewAccounts wires the use cases to their ports. It hashes a dummy password
// once with hasher, at the hasher's configured cost.
func NewAccounts(users domain.UserRepository, hasher domain.PasswordHasher, tokens domain.TokenIssuer) (*Accounts, error) {
	dummy, err := hasher.Hash("dummy-password-for-timing")
	if err != nil {
		return nil, err
	}
	return &Accounts{users: users, hasher: hasher, tokens: tokens, dummyHash: dummy}, nil
}

// Login checks the credentials and returns a signed token with the user.
// An empty username (after trimming) or password is domain.ErrInvalidInput;
// an unknown user and a wrong password are both domain.ErrInvalidCredentials.
func (a *Accounts) Login(ctx context.Context, username, password string) (string, domain.User, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return "", domain.User{}, domain.ErrInvalidInput
	}
	u, err := a.users.FindByUsername(ctx, username)
	if errors.Is(err, domain.ErrUserNotFound) {
		a.hasher.Matches(a.dummyHash, password) // equalize timing; result ignored
		return "", domain.User{}, domain.ErrInvalidCredentials
	}
	if err != nil {
		return "", domain.User{}, err
	}
	if !a.hasher.Matches(u.PasswordHash, password) {
		return "", domain.User{}, domain.ErrInvalidCredentials
	}
	token, err := a.tokens.Issue(domain.Claims{UserID: u.ID, Username: u.Username, IsAdmin: u.IsAdmin})
	if err != nil {
		return "", domain.User{}, err
	}
	return token, u, nil
}

// Register creates a non-admin account. The username is trimmed and must be
// 1..32 characters; the password must be at least 8 characters and at most
// 72 bytes.
// Errors: domain.ErrInvalidInput, domain.ErrUsernameTaken.
func (a *Accounts) Register(ctx context.Context, username, password string) (domain.User, error) {
	return a.create(ctx, username, password, false)
}

// ErrAdminNameHeldByUser is returned by EnsureAdmin when a non-admin account
// already has the admin username; no admin is seeded and that account is not
// promoted.
var ErrAdminNameHeldByUser = errors.New("admin username held by a non-admin account")

// EnsureAdmin creates an admin account with username and password unless an
// account with that username (case-insensitive) already exists; an existing
// account is never changed. An existing admin is success; an existing
// non-admin is ErrAdminNameHeldByUser. The same input rules as Register
// apply (domain.ErrInvalidInput).
func (a *Accounts) EnsureAdmin(ctx context.Context, username, password string) error {
	username, err := validate(username, password)
	if err != nil {
		return err
	}
	u, err := a.users.FindByUsername(ctx, username)
	if err == nil {
		if !u.IsAdmin {
			return ErrAdminNameHeldByUser
		}
		return nil
	}
	if !errors.Is(err, domain.ErrUserNotFound) {
		return err
	}
	_, err = a.create(ctx, username, password, true)
	if errors.Is(err, domain.ErrUsernameTaken) {
		return nil // created concurrently by another process
	}
	return err
}

// validate applies the account rules and returns the trimmed username.
func validate(username, password string) (string, error) {
	username = strings.TrimSpace(username)
	// bcrypt hashes at most 72 bytes, so longer passwords are rejected.
	if n := utf8.RuneCountInString(username); n < 1 || n > 32 || utf8.RuneCountInString(password) < 8 || len(password) > 72 {
		return "", domain.ErrInvalidInput
	}
	return username, nil
}

func (a *Accounts) create(ctx context.Context, username, password string, admin bool) (domain.User, error) {
	username, err := validate(username, password)
	if err != nil {
		return domain.User{}, err
	}
	hash, err := a.hasher.Hash(password)
	if err != nil {
		return domain.User{}, err
	}
	return a.users.Create(ctx, domain.User{Username: username, PasswordHash: hash, IsAdmin: admin})
}

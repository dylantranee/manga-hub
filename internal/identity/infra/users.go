package infra

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/mattn/go-sqlite3"

	"github.com/dylantranee/manga-hub/internal/identity/domain"
)

// Migrate creates the users table if it does not exist. Usernames are stored
// as typed and compared case-insensitively (SQLite NOCASE folds ASCII only).
func Migrate(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS users (
		id            TEXT PRIMARY KEY,
		username      TEXT NOT NULL UNIQUE COLLATE NOCASE,
		password_hash TEXT NOT NULL,
		is_admin      INTEGER NOT NULL DEFAULT 0,
		created_at    TEXT NOT NULL
	)`)
	if err != nil {
		return fmt.Errorf("identity: migrate users: %w", err)
	}
	return nil
}

// UserRepository stores accounts in the SQLite users table.
type UserRepository struct {
	db *sql.DB
}

// NewUserRepository returns a repository on db; run Migrate first.
func NewUserRepository(db *sql.DB) *UserRepository {
	return &UserRepository{db: db}
}

var _ domain.UserRepository = (*UserRepository)(nil)

// Create inserts u with a new "u_" + random hex ID. The UNIQUE constraint on
// username makes concurrent duplicates fail with domain.ErrUsernameTaken.
func (r *UserRepository) Create(ctx context.Context, u domain.User) (domain.User, error) {
	id, err := newUserID()
	if err != nil {
		return domain.User{}, err
	}
	u.ID = id
	u.CreatedAt = time.Now().UTC().Truncate(time.Second)
	_, err = r.db.ExecContext(ctx,
		`INSERT INTO users (id, username, password_hash, is_admin, created_at) VALUES (?, ?, ?, ?, ?)`,
		u.ID, u.Username, u.PasswordHash, u.IsAdmin, u.CreatedAt.Format(time.RFC3339))
	if err != nil {
		var se sqlite3.Error
		if errors.As(err, &se) && se.ExtendedCode == sqlite3.ErrConstraintUnique {
			return domain.User{}, domain.ErrUsernameTaken
		}
		return domain.User{}, fmt.Errorf("identity: insert user: %w", err)
	}
	return u, nil
}

// FindByUsername returns domain.ErrUserNotFound when no row matches.
func (r *UserRepository) FindByUsername(ctx context.Context, username string) (domain.User, error) {
	var (
		u       domain.User
		created string
	)
	err := r.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, is_admin, created_at FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.IsAdmin, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.User{}, domain.ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("identity: find user: %w", err)
	}
	if u.CreatedAt, err = time.Parse(time.RFC3339, created); err != nil {
		return domain.User{}, fmt.Errorf("identity: user %s created_at: %w", u.ID, err)
	}
	return u, nil
}

func newUserID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("identity: user id: %w", err)
	}
	return "u_" + hex.EncodeToString(b), nil
}

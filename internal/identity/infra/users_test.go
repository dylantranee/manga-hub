package infra_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/dylantranee/manga-hub/internal/identity/app"
	"github.com/dylantranee/manga-hub/internal/identity/domain"
	"github.com/dylantranee/manga-hub/internal/identity/infra"
	"github.com/dylantranee/manga-hub/internal/platform/sqlite"
)

func openUsers(t *testing.T, path string) (*sql.DB, *infra.UserRepository) {
	t.Helper()
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := infra.Migrate(db); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db, infra.NewUserRepository(db)
}

func TestRegisteredPasswordIsStoredAsBcryptHash(t *testing.T) {
	db, repo := openUsers(t, filepath.Join(t.TempDir(), "backend.db"))
	defer db.Close()
	accounts, err := app.NewAccounts(repo, infra.NewBcryptHasher(bcrypt.MinCost), infra.NewTokenService([]byte("k"), time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Register(context.Background(), "alice", "secret123"); err != nil {
		t.Fatal(err)
	}

	u, err := repo.FindByUsername(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if u.PasswordHash == "secret123" || !strings.HasPrefix(u.PasswordHash, "$2") {
		t.Fatalf("password_hash = %q, want a bcrypt hash", u.PasswordHash)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte("secret123")); err != nil {
		t.Fatalf("hash does not match the password: %v", err)
	}
}

func TestCreateRejectsDuplicateUsername(t *testing.T) {
	db, repo := openUsers(t, filepath.Join(t.TempDir(), "backend.db"))
	defer db.Close()
	ctx := context.Background()
	if _, err := repo.Create(ctx, domain.User{Username: "alice", PasswordHash: "h1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(ctx, domain.User{Username: "alice", PasswordHash: "h2"}); !errors.Is(err, domain.ErrUsernameTaken) {
		t.Fatalf("err = %v, want ErrUsernameTaken", err)
	}
}

func TestConcurrentCreateOfSameUsernameSucceedsOnce(t *testing.T) {
	db, repo := openUsers(t, filepath.Join(t.TempDir(), "backend.db"))
	defer db.Close()
	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = repo.Create(context.Background(), domain.User{Username: "alice", PasswordHash: "h"})
		}()
	}
	wg.Wait()
	ok, taken := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, domain.ErrUsernameTaken):
			taken++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 1 || taken != n-1 {
		t.Fatalf("ok = %d, taken = %d; want 1 and %d", ok, taken, n-1)
	}
}

func TestUsersPersistAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backend.db")
	db, repo := openUsers(t, path)
	created, err := repo.Create(context.Background(), domain.User{Username: "admin", PasswordHash: "h", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, repo = openUsers(t, path) // Migrate runs again on an existing table.
	defer db.Close()
	got, err := repo.FindByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != created.ID || got.Username != "admin" || got.PasswordHash != "h" || !got.IsAdmin || !got.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("got %+v, want %+v", got, created)
	}
}

func TestFindByUsernameReportsUnknownUser(t *testing.T) {
	db, repo := openUsers(t, filepath.Join(t.TempDir(), "backend.db"))
	defer db.Close()
	if _, err := repo.FindByUsername(context.Background(), "nobody"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("err = %v, want ErrUserNotFound", err)
	}
}

package infra

import (
	"fmt"

	"golang.org/x/crypto/bcrypt"

	"github.com/dylantranee/manga-hub/internal/identity/domain"
)

// BcryptHasher hashes passwords with bcrypt at a fixed cost.
type BcryptHasher struct {
	cost int
}

// NewBcryptHasher returns a hasher using cost (bcrypt.DefaultCost in
// production, bcrypt.MinCost in tests).
func NewBcryptHasher(cost int) *BcryptHasher {
	return &BcryptHasher{cost: cost}
}

var _ domain.PasswordHasher = (*BcryptHasher)(nil)

// Hash returns the bcrypt hash of password.
func (h *BcryptHasher) Hash(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), h.cost)
	if err != nil {
		return "", fmt.Errorf("identity: hash password: %w", err)
	}
	return string(b), nil
}

// Matches reports whether password matches hash. bcrypt ignores bytes past
// 72, so a longer password never matches (Hash rejects it too).
func (h *BcryptHasher) Matches(hash, password string) bool {
	if len(password) > 72 {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

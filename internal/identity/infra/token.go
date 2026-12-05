package infra

import (
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/dylantranee/manga-hub/internal/identity/domain"
)

// TokenService issues and verifies HS256 JWTs with the claims sub, username,
// is_admin and exp (docs/CONTRACTS.md, Identity).
type TokenService struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

// NewTokenService returns a service signing with secret; tokens expire after ttl.
func NewTokenService(secret []byte, ttl time.Duration) *TokenService {
	return &TokenService{secret: secret, ttl: ttl, now: time.Now}
}

type tokenClaims struct {
	Username string `json:"username"`
	IsAdmin  bool   `json:"is_admin"`
	jwt.RegisteredClaims
}

// Issue signs a token for c.
func (s *TokenService) Issue(c domain.Claims) (string, error) {
	tc := tokenClaims{
		Username: c.Username,
		IsAdmin:  c.IsAdmin,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   c.UserID,
			ExpiresAt: jwt.NewNumericDate(s.now().Add(s.ttl)),
		},
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, tc).SignedString(s.secret)
	if err != nil {
		return "", fmt.Errorf("sign token: %w", err)
	}
	return tok, nil
}

// Verify accepts only HS256 tokens signed with the service secret that carry
// a subject and an unexpired exp. Any failure is domain.ErrInvalidToken.
func (s *TokenService) Verify(token string) (domain.Claims, error) {
	var tc tokenClaims
	_, err := jwt.ParseWithClaims(token, &tc,
		func(*jwt.Token) (any, error) { return s.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(s.now),
	)
	if err != nil || tc.Subject == "" {
		return domain.Claims{}, domain.ErrInvalidToken
	}
	return domain.Claims{UserID: tc.Subject, Username: tc.Username, IsAdmin: tc.IsAdmin}, nil
}

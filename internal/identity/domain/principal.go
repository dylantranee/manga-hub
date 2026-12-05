package domain

import (
	"errors"
	"time"
)

// ErrInvalidToken is returned when a token is malformed, expired or signed
// with the wrong key.
var ErrInvalidToken = errors.New("invalid token")

// Principal is the verified identity carried by an access token. Servers take
// the user from here, never from client-supplied fields.
type Principal struct {
	UserID   string
	Username string
	IsAdmin  bool
}

// TokenIssuer creates signed access tokens.
type TokenIssuer interface {
	Issue(p Principal) (token string, expiresAt time.Time, err error)
}

// TokenVerifier validates access tokens. It returns ErrInvalidToken (possibly
// wrapped) for any token that must be rejected.
type TokenVerifier interface {
	Verify(token string) (Principal, error)
}

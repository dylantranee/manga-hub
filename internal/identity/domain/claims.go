package domain

import "errors"

// Claims is the verified identity carried by a token. Servers take the user
// from here, never from a client-supplied user ID.
type Claims struct {
	UserID   string
	Username string
	IsAdmin  bool
}

// ErrInvalidToken is returned for any token that fails verification
// (malformed, bad signature, wrong algorithm, expired).
var ErrInvalidToken = errors.New("invalid token")

// TokenVerifier checks a bearer token and returns its claims.
// HTTP middleware, the TCP sync server and the UDP notifier all use it.
type TokenVerifier interface {
	Verify(token string) (Claims, error)
}

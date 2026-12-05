package infra_test

import (
	"errors"
	"testing"
	"time"

	"github.com/dylantranee/manga-hub/internal/identity/domain"
	"github.com/dylantranee/manga-hub/internal/identity/infra"
)

var alice = domain.Claims{UserID: "u_1", Username: "alice", IsAdmin: true}

func TestIssuedTokenVerifiesToSameClaims(t *testing.T) {
	ts := infra.NewTokenService([]byte("secret"), time.Hour)
	tok, err := ts.Issue(alice)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	got, err := ts.Verify(tok)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got != alice {
		t.Fatalf("got %+v, want %+v", got, alice)
	}
}

func TestVerifyRejectsBadTokens(t *testing.T) {
	ts := infra.NewTokenService([]byte("secret"), time.Hour)
	good, _ := ts.Issue(alice)
	expired, _ := infra.NewTokenService([]byte("secret"), -time.Minute).Issue(alice)
	otherKey, _ := infra.NewTokenService([]byte("other"), time.Hour).Issue(alice)
	noSubject, _ := ts.Issue(domain.Claims{Username: "ghost"})

	cases := map[string]string{
		"empty":      "",
		"garbage":    "not.a.jwt",
		"tampered":   good[:len(good)-2] + "xx",
		"expired":    expired,
		"wrong key":  otherKey,
		"no subject": noSubject,
		// {"alg":"none"} header, payload {"sub":"u_1","is_admin":true,"exp":9999999999}, no signature.
		"alg none": "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiJ1XzEiLCJpc19hZG1pbiI6dHJ1ZSwiZXhwIjo5OTk5OTk5OTk5fQ.",
		// Same payload signed HS512 with "secret": right key, disallowed algorithm.
		"HS512": "eyJhbGciOiJIUzUxMiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJ1XzEiLCJpc19hZG1pbiI6dHJ1ZSwiZXhwIjo5OTk5OTk5OTk5fQ.1qagR-rKhza1Hq44K34XZAFY5tvQAN93El1Xlpf7LC_iOrJzAFI1qL5_eGsQaF6ROfCJGM-LxeLJujEYitGQfA",
	}
	for name, tok := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ts.Verify(tok); !errors.Is(err, domain.ErrInvalidToken) {
				t.Fatalf("err = %v, want ErrInvalidToken", err)
			}
		})
	}
}

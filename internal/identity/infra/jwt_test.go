package infra_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/dylantranee/manga-hub/internal/identity/domain"
	"github.com/dylantranee/manga-hub/internal/identity/infra"
)

func newJWT(t *testing.T, secret string, ttl time.Duration) *infra.JWT {
	t.Helper()
	j, err := infra.NewJWT(secret, ttl)
	if err != nil {
		t.Fatalf("NewJWT: %v", err)
	}
	return j
}

func TestNewJWTRejectsEmptySecret(t *testing.T) {
	if _, err := infra.NewJWT("", time.Hour); err == nil {
		t.Fatal("expected error for empty secret")
	}
}

func TestNewJWTRejectsNonPositiveTTL(t *testing.T) {
	if _, err := infra.NewJWT("s3cret", 0); err == nil {
		t.Fatal("expected error for zero ttl")
	}
}

func TestIssueThenVerifyRoundTrip(t *testing.T) {
	j := newJWT(t, "s3cret", time.Hour)
	want := domain.Principal{UserID: "u_1", Username: "alice", IsAdmin: true}

	token, exp, err := j.Issue(want)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if until := time.Until(exp); until < 59*time.Minute || until > time.Hour+time.Second {
		t.Fatalf("expiry %v not about 1h from now", exp)
	}

	got, err := j.Verify(token)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got != want {
		t.Fatalf("principal = %+v, want %+v", got, want)
	}
}

func TestVerifyRejectsExpiredToken(t *testing.T) {
	j := newJWT(t, "s3cret", time.Minute).WithClock(func() time.Time {
		return time.Now().Add(-2 * time.Hour)
	})
	token, _, err := j.Issue(domain.Principal{UserID: "u_1", Username: "alice"})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}

	verifier := newJWT(t, "s3cret", time.Minute)
	if _, err := verifier.Verify(token); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

func TestVerifyRejectsWrongSecret(t *testing.T) {
	token, _, err := newJWT(t, "secret-a", time.Hour).Issue(domain.Principal{UserID: "u_1", Username: "alice"})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if _, err := newJWT(t, "secret-b", time.Hour).Verify(token); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

func TestVerifyRejectsGarbageAndTampering(t *testing.T) {
	j := newJWT(t, "s3cret", time.Hour)
	token, _, err := j.Issue(domain.Principal{UserID: "u_1", Username: "alice"})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	parts := strings.Split(token, ".")
	tampered := parts[0] + "." + parts[1] + "x." + parts[2]

	for name, tok := range map[string]string{"empty": "", "garbage": "not.a.jwt", "tampered": tampered} {
		if _, err := j.Verify(tok); !errors.Is(err, domain.ErrInvalidToken) {
			t.Errorf("%s: err = %v, want ErrInvalidToken", name, err)
		}
	}
}

func TestVerifyRejectsNoneAlgorithm(t *testing.T) {
	// header {"alg":"none","typ":"JWT"}, payload {"sub":"u_1","username":"alice","is_admin":true,"exp":9999999999}
	unsigned := "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0." +
		"eyJzdWIiOiJ1XzEiLCJ1c2VybmFtZSI6ImFsaWNlIiwiaXNfYWRtaW4iOnRydWUsImV4cCI6OTk5OTk5OTk5OX0."
	if _, err := newJWT(t, "s3cret", time.Hour).Verify(unsigned); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

func sign(t *testing.T, method jwt.SigningMethod, secret string, c jwt.MapClaims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(method, c).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestVerifyRejectsOtherHMACAlgorithms(t *testing.T) {
	tok := sign(t, jwt.SigningMethodHS384, "s3cret", jwt.MapClaims{
		"sub": "u_1", "username": "alice", "exp": time.Now().Add(time.Hour).Unix(),
	})
	if _, err := newJWT(t, "s3cret", time.Hour).Verify(tok); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

func TestVerifyRejectsTokenWithoutExpiry(t *testing.T) {
	tok := sign(t, jwt.SigningMethodHS256, "s3cret", jwt.MapClaims{"sub": "u_1", "username": "alice"})
	if _, err := newJWT(t, "s3cret", time.Hour).Verify(tok); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

func TestVerifyRejectsTokenWithoutSubject(t *testing.T) {
	j := newJWT(t, "s3cret", time.Hour)
	tok, _, err := j.Issue(domain.Principal{Username: "alice"})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if _, err := j.Verify(tok); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

func TestNewJWTRejectsNegativeTTL(t *testing.T) {
	if _, err := infra.NewJWT("s3cret", -time.Minute); err == nil {
		t.Fatal("expected error for negative ttl")
	}
}

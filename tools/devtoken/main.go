// Command devtoken prints a signed access token for local testing before the
// login flow exists. It reads JWT_SECRET and JWT_TTL from the environment or
// .env, exactly like the backend.
//
//	go run ./tools/devtoken -user alice
//	go run ./tools/devtoken -user admin -admin
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/dylantranee/manga-hub/internal/identity/domain"
	"github.com/dylantranee/manga-hub/internal/identity/infra"
	"github.com/dylantranee/manga-hub/internal/platform/config"
)

func main() {
	user := flag.String("user", "alice", "username")
	id := flag.String("id", "", "user ID (default dev_<username>)")
	admin := flag.Bool("admin", false, "grant is_admin")
	flag.Parse()

	if err := run(*user, *id, *admin); err != nil {
		fmt.Fprintln(os.Stderr, "devtoken:", err)
		os.Exit(1)
	}
}

func run(user, id string, admin bool) error {
	if err := config.LoadDotEnv(); err != nil {
		return err
	}
	cfg, err := config.LoadBackend(os.LookupEnv)
	if err != nil {
		return err
	}
	j, err := infra.NewJWT(cfg.JWTSecret, cfg.JWTTTL)
	if err != nil {
		return err
	}
	if id == "" {
		id = "dev_" + user
	}
	tok, _, err := j.Issue(domain.Principal{UserID: id, Username: user, IsAdmin: admin})
	if err != nil {
		return err
	}
	fmt.Println(tok)
	return nil
}

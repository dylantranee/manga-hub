package main

import (
	"database/sql"
	"log/slog"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	libraryapp "github.com/dylantranee/manga-hub/internal/library/app"
	librarydomain "github.com/dylantranee/manga-hub/internal/library/domain"
	libraryinfra "github.com/dylantranee/manga-hub/internal/library/infra"
)

// newLibrary creates the user_library table on db and wires the library use
// cases. Run it after newAccounts: user_library references users.
func newLibrary(db *sql.DB, catalog catalogdomain.Catalog, publisher librarydomain.ProgressPublisher, log *slog.Logger) (*libraryapp.Library, error) {
	if err := libraryinfra.Migrate(db); err != nil {
		return nil, err
	}
	return libraryapp.NewLibrary(libraryinfra.NewRepository(db), catalog, publisher, log), nil
}

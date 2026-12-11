package main

import (
	"database/sql"
	"log/slog"

	discussioninfra "github.com/dylantranee/manga-hub/internal/discussion/infra"
	discussiontransport "github.com/dylantranee/manga-hub/internal/discussion/transport"
)

// newDiscussion creates the WebSocket discussion server with chat history
// stored in the backend database.
func newDiscussion(db *sql.DB, log *slog.Logger) (*discussiontransport.Server, error) {
	if err := discussioninfra.Migrate(db); err != nil {
		return nil, err
	}
	return discussiontransport.NewServer(log, discussioninfra.NewMessageStore(db)), nil
}

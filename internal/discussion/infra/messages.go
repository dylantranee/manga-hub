package infra

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/dylantranee/manga-hub/internal/discussion/domain"
)

// Migrate creates the discussion_messages table and its room index if they
// do not exist. Usernames are stored as they were when the message was sent.
func Migrate(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS discussion_messages (
		id       INTEGER PRIMARY KEY AUTOINCREMENT,
		room     TEXT NOT NULL,
		user_id  TEXT NOT NULL,
		username TEXT NOT NULL,
		text     TEXT NOT NULL,
		sent_at  INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS discussion_messages_room ON discussion_messages (room, id)`)
	if err != nil {
		return fmt.Errorf("discussion: migrate discussion_messages: %w", err)
	}
	return nil
}

// MessageStore keeps chat history in the SQLite discussion_messages table.
type MessageStore struct {
	db *sql.DB
}

// NewMessageStore returns a store on db; run Migrate first.
func NewMessageStore(db *sql.DB) *MessageStore {
	return &MessageStore{db: db}
}

var _ domain.MessageStore = (*MessageStore)(nil)

// Append stores m with its time in Unix milliseconds.
func (s *MessageStore) Append(ctx context.Context, m domain.Message) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO discussion_messages (room, user_id, username, text, sent_at) VALUES (?, ?, ?, ?, ?)`,
		m.Room, m.UserID, m.Username, m.Text, m.At.UnixMilli())
	if err != nil {
		return fmt.Errorf("discussion: insert message: %w", err)
	}
	return nil
}

// Recent returns up to limit of room's latest messages in the order they were stored.
func (s *MessageStore) Recent(ctx context.Context, room string, limit int) ([]domain.Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT room, user_id, username, text, sent_at FROM discussion_messages
		 WHERE room = ? ORDER BY id DESC LIMIT ?`, room, limit)
	if err != nil {
		return nil, fmt.Errorf("discussion: recent messages: %w", err)
	}
	defer rows.Close()
	var out []domain.Message
	for rows.Next() {
		var m domain.Message
		var ms int64
		if err := rows.Scan(&m.Room, &m.UserID, &m.Username, &m.Text, &ms); err != nil {
			return nil, fmt.Errorf("discussion: scan message: %w", err)
		}
		m.At = time.UnixMilli(ms)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("discussion: recent messages: %w", err)
	}
	slices.Reverse(out)
	return out, nil
}

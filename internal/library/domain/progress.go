package domain

import "context"

// Status is a library entry's reading status.
type Status string

// The only valid statuses (docs/CONTRACTS.md).
const (
	StatusPlanToRead Status = "plan-to-read"
	StatusReading    Status = "reading"
	StatusCompleted  Status = "completed"
)

// Valid reports whether s is one of the contract statuses.
func (s Status) Valid() bool {
	switch s {
	case StatusPlanToRead, StatusReading, StatusCompleted:
		return true
	}
	return false
}

// ProgressUpdated is emitted after a progress change is committed to storage.
// OriginSessionID is the X-Session-ID of the session that made the change ("" if none);
// that session is not sent the event.
type ProgressUpdated struct {
	UserID          string
	MangaID         string
	Chapter         int
	Status          Status
	Version         int
	OriginSessionID string
}

// ProgressPublisher delivers ProgressUpdated to the user's other live sessions.
// The sync context implements it over TCP. Delivery is best-effort: an error is logged
// by the caller and never undoes the committed change.
type ProgressPublisher interface {
	PublishProgress(ctx context.Context, ev ProgressUpdated) error
}

package app

import (
	"context"
	"log/slog"

	librarydomain "github.com/dylantranee/manga-hub/internal/library/domain"
	"github.com/dylantranee/manga-hub/internal/sync/domain"
)

// Publisher pushes committed progress changes to the user's other sessions.
type Publisher struct {
	sessions *domain.Registry
	log      *slog.Logger
}

var _ librarydomain.ProgressPublisher = (*Publisher)(nil)

// NewPublisher wires the use case to the live sessions.
func NewPublisher(sessions *domain.Registry, log *slog.Logger) *Publisher {
	return &Publisher{sessions: sessions, log: log}
}

// PublishProgress delivers ev to every session of ev.UserID except
// ev.OriginSessionID. It never blocks on the network: a session that cannot
// keep up is closed without affecting the others.
func (p *Publisher) PublishProgress(_ context.Context, ev librarydomain.ProgressUpdated) error {
	u := domain.Update{
		MangaID: ev.MangaID,
		Chapter: ev.Chapter,
		Status:  string(ev.Status),
		Version: ev.Version,
	}
	for _, s := range p.sessions.Recipients(ev.UserID, ev.OriginSessionID) {
		if !s.Deliver(u) {
			p.log.Warn("tcp session too slow, dropping", "session_id", s.ID())
			s.Close()
		}
	}
	return nil
}

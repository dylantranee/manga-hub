package transport

import (
	"context"
	"log/slog"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
)

// UDPServer handles subscribe/unsubscribe datagrams on UDP_ADDR and sends
// new_chapter notifications to subscribed addresses (docs/CONTRACTS.md, UDP).
// It implements catalog/domain.ChapterNotifier.
//
// PLACEHOLDER: Run only waits for shutdown and NotifyChapterReleased only
// logs. Owner Khoi Nguyen replaces the bodies; keep these signatures.
type UDPServer struct {
	addr     string
	verifier identitydomain.TokenVerifier
	log      *slog.Logger
}

var _ catalogdomain.ChapterNotifier = (*UDPServer)(nil)

// NewUDPServer creates a server for addr; verifier checks subscribe tokens.
func NewUDPServer(addr string, verifier identitydomain.TokenVerifier, log *slog.Logger) *UDPServer {
	return &UDPServer{addr: addr, verifier: verifier, log: log}
}

// Run serves until ctx is cancelled, then releases its socket and returns nil.
// It returns an error only if the server cannot start.
func (s *UDPServer) Run(ctx context.Context) error {
	s.log.Info("udp notifications: placeholder, not listening", "addr", s.addr)
	<-ctx.Done()
	return nil
}

// NotifyChapterReleased sends new_chapter to every subscribed address.
// Best-effort: a failed send is logged and skipped, never returned as fatal.
func (s *UDPServer) NotifyChapterReleased(ctx context.Context, ev catalogdomain.ChapterReleased) error {
	s.log.Info("udp notifications: placeholder, dropping new_chapter",
		"manga_id", ev.MangaID, "chapter", ev.TotalChapters)
	return nil
}

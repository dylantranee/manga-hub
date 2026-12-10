package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	catalogdomain "github.com/dylantranee/manga-hub/internal/catalog/domain"
	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	"github.com/dylantranee/manga-hub/internal/notification/app"
	"github.com/dylantranee/manga-hub/internal/notification/domain"
)

const (
	// maxDatagramSize covers a full standard UDP payload so the JSON decoder
	// sees the entire datagram.
	maxDatagramSize = 64 << 10
	// datagramWriteTime bounds each socket write and the server's reply budget.
	datagramWriteTime = 100 * time.Millisecond
)

// UDPServer handles authenticated subscriptions and sends best-effort
// new_chapter notifications from the same socket, using the UDP wire format in
// docs/CONTRACTS.md. It implements catalogdomain.ChapterNotifier by delegating
// to the notification use case (app.Notifier); this package owns only the
// socket and the wire format.
type UDPServer struct {
	addr     string
	verifier identitydomain.TokenVerifier
	log      *slog.Logger

	subs     *domain.Registry
	notifier *app.Notifier

	// mu protects the active socket.
	mu   sync.Mutex
	conn *net.UDPConn

	// Setting a write deadline affects the entire socket. A single permit
	// keeps each deadline paired with its write and lets callers cancel their wait.
	writer chan struct{}
}

var _ catalogdomain.ChapterNotifier = (*UDPServer)(nil)

// NewUDPServer creates a server for addr. Run binds the socket, and verifier
// checks JWTs for subscribe and unsubscribe requests.
func NewUDPServer(addr string, verifier identitydomain.TokenVerifier, log *slog.Logger) *UDPServer {
	s := &UDPServer{
		addr:     addr,
		verifier: verifier,
		log:      log,
		subs:     domain.NewRegistry(),
		writer:   make(chan struct{}, 1),
	}
	s.notifier = app.NewNotifier(s.subs, s, log)
	return s
}

// Run binds the socket, logs the bound address when ready, and serves until
// ctx is canceled. On shutdown it closes the socket and clears subscriptions.
// It returns an error only if the server cannot start.
func (s *UDPServer) Run(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil
	}
	var listen net.ListenConfig
	packetConn, err := listen.ListenPacket(ctx, "udp", s.addr)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("udp listen %s: %w", s.addr, err)
	}
	conn := packetConn.(*net.UDPConn)
	s.mu.Lock()
	if s.conn != nil {
		s.mu.Unlock()
		conn.Close()
		return errors.New("udp notifications already running")
	}
	s.conn = conn
	s.mu.Unlock()

	// Closing the socket wakes a blocked read when the context is canceled.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer func() {
		stop()
		conn.Close()
		s.mu.Lock()
		s.conn = nil
		s.mu.Unlock()
		s.subs.Clear()
	}()
	s.log.Info("udp notifications listening", "addr", conn.LocalAddr().String())

	buf := make([]byte, maxDatagramSize)
	for ctx.Err() == nil {
		n, addr, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			s.log.Warn("udp notification read failed", "err", err)
			continue
		}
		s.handleDatagram(ctx, conn, addr, buf[:n])
	}
	return nil
}

// subscriptionRequest is the shared wire message for subscribe and unsubscribe.
type subscriptionRequest struct {
	Type  string `json:"type"`
	Token string `json:"token"`
}

// handleDatagram verifies the JWT in a supported JSON request before changing
// the subscriptions. The source address identifies a session, so one user can
// subscribe independently from several sockets.
func (s *UDPServer) handleDatagram(ctx context.Context, conn *net.UDPConn, addr netip.AddrPort, data []byte) {
	var req subscriptionRequest
	data = bytes.TrimLeft(data, " \t\r\n")
	if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, &req) != nil {
		return
	}
	if req.Type != "subscribe" && req.Type != "unsubscribe" {
		return
	}

	claims, err := s.verifier.Verify(req.Token)
	if err != nil {
		s.sendReply(ctx, conn, addr, []byte(`{"type":"error","message":"invalid token"}`))
		return
	}

	reply := []byte(`{"type":"subscribed"}`)
	if req.Type == "subscribe" {
		s.subs.Subscribe(addr, claims.UserID)
	} else {
		// Acknowledge that the caller has no subscription at this address.
		s.subs.Unsubscribe(addr, claims.UserID)
		reply = []byte(`{"type":"unsubscribed"}`)
	}
	s.sendReply(ctx, conn, addr, reply)
}

// sendReply bounds the time the receive loop spends on a reply, including
// contention for the writer permit.
func (s *UDPServer) sendReply(ctx context.Context, conn *net.UDPConn, addr netip.AddrPort, reply []byte) {
	ctx, cancel := context.WithTimeout(ctx, datagramWriteTime)
	defer cancel()
	if errors.Is(s.sendDatagram(ctx, conn, addr, reply), context.DeadlineExceeded) {
		s.log.Debug("udp reply skipped waiting for writer permit", "addr", addr.String())
	}
}

// newChapterMessage represents a catalog release in the UDP wire format.
type newChapterMessage struct {
	Type    string `json:"type"`
	MangaID string `json:"manga_id"`
	Title   string `json:"title"`
	Chapter int    `json:"chapter"`
}

// NotifyChapterReleased sends new_chapter to every subscribed address through
// app.Notifier. A successful write means the kernel accepted the datagram.
func (s *UDPServer) NotifyChapterReleased(ctx context.Context, ev catalogdomain.ChapterReleased) error {
	return s.notifier.NotifyChapterReleased(ctx, ev)
}

// Send implements app.Sender: it writes n to addr as one new_chapter datagram.
// A socket error at addr is logged and returns nil; cancellation, a deadline
// before writing, or a closed or missing socket is returned.
func (s *UDPServer) Send(ctx context.Context, addr netip.AddrPort, n domain.NewChapter) error {
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	if conn == nil {
		return net.ErrClosed
	}
	// Marshal cannot fail: every field is a string or an int.
	data, _ := json.Marshal(newChapterMessage{
		Type:    "new_chapter",
		MangaID: n.MangaID,
		Title:   n.Title,
		Chapter: n.Chapter,
	})
	return s.sendDatagram(ctx, conn, addr, data)
}

// sendDatagram holds the writer permit across the deadline change and socket
// write. It logs per-destination socket errors and reports cancellation, a
// context deadline before writing, or socket closure to the caller.
func (s *UDPServer) sendDatagram(ctx context.Context, conn *net.UDPConn, addr netip.AddrPort, data []byte) error {
	select {
	case s.writer <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	// Both the permit and context cancellation can be ready at the same time.
	if err := ctx.Err(); err != nil {
		<-s.writer
		return err
	}
	deadline := time.Now().Add(datagramWriteTime)
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		deadline = limit
	}
	err := conn.SetWriteDeadline(deadline)
	if err == nil {
		_, err = conn.WriteToUDPAddrPort(data, addr)
	}
	<-s.writer
	if errors.Is(err, net.ErrClosed) {
		return err
	}
	if err != nil {
		s.log.Warn("udp notification send failed", "addr", addr.String(), "err", err)
	}
	return nil
}

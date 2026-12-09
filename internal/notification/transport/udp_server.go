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
)

const (
	// maxDatagramSize covers a full standard UDP payload so the JSON decoder
	// sees the entire datagram.
	maxDatagramSize = 64 << 10
	// datagramWriteTime bounds each socket write and the server's reply budget.
	datagramWriteTime = 100 * time.Millisecond
	// notificationTime caps the network I/O budget for a chapter release,
	// including time spent waiting for the writer permit.
	notificationTime = 500 * time.Millisecond
)

// UDPServer handles authenticated subscriptions and sends best-effort
// new_chapter notifications from the same socket. It implements
// catalogdomain.ChapterNotifier using the UDP wire format in docs/CONTRACTS.md.
type UDPServer struct {
	addr     string
	verifier identitydomain.TokenVerifier
	log      *slog.Logger

	// mu protects the active socket and its subscriptions. Releasing it
	// before network writes lets clients change subscriptions during a broadcast.
	mu   sync.Mutex
	conn *net.UDPConn
	// subscribers maps each source IP and port to its verified user ID.
	subscribers map[netip.AddrPort]string

	// Setting a write deadline affects the entire socket. A single permit
	// keeps each deadline paired with its write and lets callers cancel their wait.
	writer chan struct{}
}

var _ catalogdomain.ChapterNotifier = (*UDPServer)(nil)

// NewUDPServer creates a server for addr. Run binds the socket, and verifier
// checks JWTs for subscribe and unsubscribe requests.
func NewUDPServer(addr string, verifier identitydomain.TokenVerifier, log *slog.Logger) *UDPServer {
	return &UDPServer{addr: addr, verifier: verifier, log: log, writer: make(chan struct{}, 1)}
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
	s.subscribers = make(map[netip.AddrPort]string)
	s.mu.Unlock()

	// Closing the socket wakes a blocked read when the context is canceled.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer func() {
		stop()
		conn.Close()
		s.mu.Lock()
		s.conn = nil
		s.subscribers = nil
		s.mu.Unlock()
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
// the registry. The source address identifies a session, so one user can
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

	var reply []byte
	s.mu.Lock()
	if req.Type == "subscribe" {
		s.subscribers[addr] = claims.UserID
		reply = []byte(`{"type":"subscribed"}`)
	} else {
		// Acknowledge that the caller has no subscription at this address.
		// If there is an entry owned by another user, it stays registered.
		if s.subscribers[addr] == claims.UserID {
			delete(s.subscribers, addr)
		}
		reply = []byte(`{"type":"unsubscribed"}`)
	}
	s.mu.Unlock()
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

// NotifyChapterReleased attempts to send new_chapter to a snapshot of the
// subscribed addresses. The caller's context and notification budget can end
// the broadcast early. Individual socket send errors are logged and skipped.
// A successful write means the kernel accepted the datagram for sending.
func (s *UDPServer) NotifyChapterReleased(ctx context.Context, ev catalogdomain.ChapterReleased) error {
	ctx, cancel := context.WithTimeout(ctx, notificationTime)
	defer cancel()

	// An unsubscribe affects later snapshots. An in-flight broadcast may
	// still send to that address.
	s.mu.Lock()
	conn := s.conn
	targets := make([]netip.AddrPort, 0, len(s.subscribers))
	for addr := range s.subscribers {
		targets = append(targets, addr)
	}
	s.mu.Unlock()
	if conn == nil || len(targets) == 0 {
		return nil
	}

	logSkipped := func(err error, count int, stage string) {
		if errors.Is(err, context.DeadlineExceeded) {
			s.log.Warn("udp notification broadcast deadline exceeded",
				"manga_id", ev.MangaID, "skipped", count, "stage", stage)
		}
	}
	if err := ctx.Err(); err != nil {
		logSkipped(err, len(targets), "before_send")
		return nil
	}

	data, err := json.Marshal(newChapterMessage{
		Type:    "new_chapter",
		MangaID: ev.MangaID,
		Title:   ev.Title,
		Chapter: ev.TotalChapters,
	})
	if err != nil {
		return fmt.Errorf("encode new_chapter: %w", err)
	}
	for i, addr := range targets {
		if err := ctx.Err(); err != nil {
			logSkipped(err, len(targets)-i, "before_send")
			break
		}
		if err := s.sendDatagram(ctx, conn, addr, data); err != nil {
			logSkipped(err, len(targets)-i, "writer_permit")
			break
		}
	}
	return nil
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

package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	librarydomain "github.com/dylantranee/manga-hub/internal/library/domain"
	"github.com/dylantranee/manga-hub/internal/sync/app"
	"github.com/dylantranee/manga-hub/internal/sync/domain"
)

// Defaults for TCPServer's tunable fields.
const (
	DefaultAuthTimeout  = 5 * time.Second
	DefaultWriteTimeout = 5 * time.Second
)

// TCPServer is the progress-sync server (docs/CONTRACTS.md, TCP progress sync).
type TCPServer struct {
	// AuthTimeout is how long a new connection has to send its auth message.
	AuthTimeout time.Duration
	// WriteTimeout bounds each write to a session.
	WriteTimeout time.Duration

	addr     string
	verifier identitydomain.TokenVerifier
	log      *slog.Logger

	sessions  *domain.Registry
	publisher *app.Publisher

	mu    sync.Mutex
	ln    net.Listener
	conns map[net.Conn]struct{}
	wg    sync.WaitGroup
}

var _ librarydomain.ProgressPublisher = (*TCPServer)(nil)

// outboundBuffer is how many lines a session may have queued before it is
// treated as too slow and dropped.
const outboundBuffer = 64

// NewTCPServer creates a server for addr; verifier checks auth tokens.
func NewTCPServer(addr string, verifier identitydomain.TokenVerifier, log *slog.Logger) *TCPServer {
	sessions := domain.NewRegistry()
	return &TCPServer{
		AuthTimeout:  DefaultAuthTimeout,
		WriteTimeout: DefaultWriteTimeout,
		addr:         addr,
		verifier:     verifier,
		log:          log,
		sessions:     sessions,
		publisher:    app.NewPublisher(sessions, log),
		conns:        make(map[net.Conn]struct{}),
	}
}

// Listen binds the listening socket. Calling it before Run is optional; it
// lets callers read Addr (for example after binding 127.0.0.1:0).
func (s *TCPServer) Listen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		return nil
	}
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("tcp listen %s: %w", s.addr, err)
	}
	s.ln = ln
	return nil
}

// Addr returns the bound address, or nil before Listen.
func (s *TCPServer) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}

// Run serves until ctx is cancelled, then closes the listener and every
// connection and waits for their goroutines. It listens first if Listen was
// not called, and returns an error only if it cannot listen.
func (s *TCPServer) Run(ctx context.Context) error {
	if err := s.Listen(); err != nil {
		return err
	}
	s.mu.Lock()
	ln := s.ln
	s.mu.Unlock()
	s.log.Info("tcp sync listening", "addr", ln.Addr().String())

	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-stopped:
		}
		ln.Close()
	}()

	var backoff time.Duration
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			// Temporary failure (for example out of file descriptors): back
			// off like net/http, 5ms doubling up to 1s, so it does not spin.
			if backoff == 0 {
				backoff = 5 * time.Millisecond
			} else {
				backoff = min(2*backoff, time.Second)
			}
			s.log.Warn("tcp accept, retrying", "err", err, "backoff", backoff)
			select {
			case <-ctx.Done():
			case <-time.After(backoff):
			}
			continue
		}
		backoff = 0
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serve(conn)
		}()
	}
	close(stopped)

	s.mu.Lock()
	for c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}

type authMsg struct {
	Type  string `json:"type"`
	Token string `json:"token"`
}

type authOK struct {
	Type      string `json:"type"`
	UserID    string `json:"user_id"`
	SessionID string `json:"session_id"`
}

type authError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

func (s *TCPServer) serve(conn net.Conn) {
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		conn.Close()
	}()

	sc := bufio.NewScanner(conn)
	_ = conn.SetReadDeadline(time.Now().Add(s.AuthTimeout))
	if !sc.Scan() {
		return
	}
	var m authMsg
	if err := json.Unmarshal(sc.Bytes(), &m); err != nil || m.Type != "auth" {
		return
	}
	claims, err := s.verifier.Verify(m.Token)
	if err != nil {
		_ = s.writeLine(conn, authError{Type: "auth_error", Message: "invalid token"})
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	sess := &session{
		srv:    s,
		id:     domain.NewSessionID(),
		userID: claims.UserID,
		conn:   conn,
		out:    make(chan []byte, outboundBuffer),
		done:   make(chan struct{}),
	}
	// auth_ok is queued before the session is registered: it precedes every
	// event, and once the client reads it the session already receives events.
	ok, _ := json.Marshal(authOK{Type: "auth_ok", UserID: sess.userID, SessionID: sess.id})
	sess.out <- append(ok, '\n')
	s.sessions.Add(sess)
	s.log.Info("tcp session opened", "user_id", sess.userID, "session_id", sess.id)

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.writeLoop(sess)
	}()

	// Clients send nothing after auth; reading only detects disconnects.
	for sc.Scan() {
	}
	s.dropSession(sess)
}

// session is an authenticated connection; it implements domain.Session.
// Only its writeLoop writes to conn.
type session struct {
	srv    *TCPServer
	id     string
	userID string
	conn   net.Conn
	out    chan []byte
	done   chan struct{}
	once   sync.Once
}

// writeLoop sends queued lines until the session is dropped. A failed or
// timed-out write drops the session.
func (s *TCPServer) writeLoop(sess *session) {
	for {
		select {
		case <-sess.done:
			return
		case line := <-sess.out:
			select {
			case <-sess.done: // dropped while this line was queued
				return
			default:
			}
			_ = sess.conn.SetWriteDeadline(time.Now().Add(s.WriteTimeout))
			if _, err := sess.conn.Write(line); err != nil {
				select {
				case <-sess.done: // closed on purpose (disconnect, slow, shutdown)
				default:
					s.log.Warn("tcp write failed, dropping session", "session_id", sess.id, "err", err)
					s.dropSession(sess)
				}
				return
			}
		}
	}
}

func (sess *session) ID() string     { return sess.id }
func (sess *session) UserID() string { return sess.userID }

// Deliver queues u as a progress_updated line. It reports false, without
// blocking, when the session's queue is full.
func (sess *session) Deliver(u domain.Update) bool {
	// Marshal cannot fail: every field is a string or an int.
	b, _ := json.Marshal(progressUpdated{
		Type:    "progress_updated",
		MangaID: u.MangaID,
		Chapter: u.Chapter,
		Status:  u.Status,
		Version: u.Version,
	})
	select {
	case sess.out <- append(b, '\n'):
		return true
	default:
		return false
	}
}

// Close drops the session.
func (sess *session) Close() { sess.srv.dropSession(sess) }

// dropSession unregisters sess and closes its connection. Safe to call more than once.
func (s *TCPServer) dropSession(sess *session) {
	s.sessions.Remove(sess)
	sess.once.Do(func() {
		close(sess.done)
		sess.conn.Close()
		s.log.Info("tcp session closed", "user_id", sess.userID, "session_id", sess.id)
	})
}

type progressUpdated struct {
	Type    string `json:"type"`
	MangaID string `json:"manga_id"`
	Chapter int    `json:"chapter"`
	Status  string `json:"status"`
	Version int    `json:"version"`
}

// PublishProgress sends ev to the user's other sessions through the sync
// use case (app.Publisher); other users' sessions never receive it. It never
// blocks on the network: a session whose queue is full is dropped.
func (s *TCPServer) PublishProgress(ctx context.Context, ev librarydomain.ProgressUpdated) error {
	return s.publisher.PublishProgress(ctx, ev)
}

func (s *TCPServer) writeLine(conn net.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(s.WriteTimeout))
	_, err = conn.Write(append(b, '\n'))
	return err
}

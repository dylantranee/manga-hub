package transport

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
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

	mu    sync.Mutex
	ln    net.Listener
	conns map[net.Conn]struct{}
	wg    sync.WaitGroup
}

// NewTCPServer creates a server for addr; verifier checks auth tokens.
func NewTCPServer(addr string, verifier identitydomain.TokenVerifier, log *slog.Logger) *TCPServer {
	return &TCPServer{
		AuthTimeout:  DefaultAuthTimeout,
		WriteTimeout: DefaultWriteTimeout,
		addr:         addr,
		verifier:     verifier,
		log:          log,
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

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			s.log.Warn("tcp accept", "err", err)
			continue
		}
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

	sid := newSessionID()
	s.writeLine(conn, authOK{Type: "auth_ok", UserID: claims.UserID, SessionID: sid})

	for sc.Scan() {
	}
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

func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "s_" + hex.EncodeToString(b[:])
}

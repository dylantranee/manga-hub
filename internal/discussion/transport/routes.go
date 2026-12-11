package transport

import (
	"context"
	"log/slog"
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/dylantranee/manga-hub/internal/discussion/app"
	"github.com/dylantranee/manga-hub/internal/discussion/domain"
	identitytransport "github.com/dylantranee/manga-hub/internal/identity/transport"
	"github.com/dylantranee/manga-hub/internal/platform/httpx"
)

// Server owns one router's discussion hub and the lifetime of its upgrades.
type Server struct {
	hub    *app.Hub
	log    *slog.Logger
	limits timing

	// The same lock admits handlers and starts shutdown. An admitted handler
	// is counted even while upgrading and until its reader and writer exit.
	mu      sync.Mutex
	closing bool
	nextID  domain.ConnectionID
	active  int
	peers   map[domain.ConnectionID]*peer
	drained chan struct{}
}

// NewServer creates a discussion server with the production timeouts. store
// keeps chat history across restarts; nil keeps it in memory only.
func NewServer(log *slog.Logger, store domain.MessageStore) *Server {
	return newServer(log, defaultTiming(), store)
}

func newServer(log *slog.Logger, limits timing, store domain.MessageStore) *Server {
	return &Server{
		hub: app.NewHub(log, nil, store), log: log, limits: limits,
		peers: make(map[domain.ConnectionID]*peer), drained: make(chan struct{}),
	}
}

// RegisterRoutes mounts an independent discussion server, with in-memory
// history, behind requireUser. Callers that own the HTTP server can keep a
// Server and shut it down explicitly.
func RegisterRoutes(r gin.IRoutes, requireUser gin.HandlerFunc) {
	NewServer(slog.Default(), nil).RegisterRoutes(r, requireUser)
}

// RegisterRoutes mounts this instance's authenticated WebSocket endpoint.
func (s *Server) RegisterRoutes(r gin.IRoutes, requireUser gin.HandlerFunc) {
	r.GET("/ws", requireUser, s.serve)
}

func (s *Server) serve(c *gin.Context) {
	claims, ok := identitytransport.ClaimsFrom(c)
	if !ok {
		httpx.Error(c, http.StatusUnauthorized, "unauthorized", "missing verified identity")
		return
	}

	id, ok := s.admit()
	if !ok {
		httpx.Error(c, http.StatusServiceUnavailable, "discussion_unavailable", "discussion is shutting down")
		return
	}
	defer s.release(id)

	upgrader := websocket.Upgrader{
		HandshakeTimeout: s.limits.handshake,
		Error: func(_ http.ResponseWriter, _ *http.Request, status int, _ error) {
			httpx.Error(c, status, "websocket_upgrade_failed", "could not upgrade to WebSocket")
		},
	}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		s.log.Debug("discussion upgrade failed", "connection_id", id, "err", err)
		return
	}
	p := newPeer(conn)
	if !s.attach(id, p) {
		p.Stop()
		return
	}

	s.hub.Connect(domain.Participant{ID: id, UserID: claims.UserID, Username: claims.Username}, p)
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		p.writeLoop(id, s.limits, s.log)
	}()
	defer func() {
		p.Stop()
		s.hub.Disconnect(id)
		<-writerDone
	}()
	if err := p.readLoop(s.hub, id, s.limits); err != nil {
		s.log.Debug("discussion connection ended", "connection_id", id, "err", err)
	}
}

// admit counts the handler before it upgrades so shutdown also waits for
// connections that have no registered WebSocket yet.
func (s *Server) admit() (domain.ConnectionID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return 0, false
	}
	s.active++
	s.nextID++
	return s.nextID, true
}

// attach checks again because shutdown may have started during the upgrade.
func (s *Server) attach(id domain.ConnectionID, p *peer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return false
	}
	s.peers[id] = p
	return true
}

// release runs after cleanup and after the writer exits. The last handler
// wakes shutdown callers, including when the last upgrade failed.
func (s *Server) release(id domain.ConnectionID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.peers, id)
	s.active--
	if s.closing && s.active == 0 {
		close(s.drained)
	}
}

// Shutdown stops admissions, closes upgraded connections and waits for all
// admitted handlers, including any in-flight upgrade or writer. Repeated
// callers wait on the same completion signal. Neither closing a socket nor
// waiting for a handler requires the lifecycle lock.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	var peers []*peer
	if !s.closing {
		s.closing = true
		for _, p := range s.peers {
			peers = append(peers, p)
		}
		if s.active == 0 {
			close(s.drained)
		}
	}
	s.mu.Unlock()

	for _, p := range peers {
		p.Stop()
	}
	select {
	case <-s.drained:
		return nil
	default:
	}
	select {
	case <-s.drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

package domain

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
)

// Update is a committed progress change pushed to a user's other sessions.
type Update struct {
	MangaID string
	Chapter int
	Status  string
	Version int
}

// Session is one authenticated progress-sync connection. The transport
// implements it.
type Session interface {
	ID() string
	UserID() string
	// Deliver queues u without blocking and reports false when the session
	// cannot keep up.
	Deliver(u Update) bool
	// Close ends the session. It is safe to call more than once.
	Close()
}

// NewSessionID returns a random session ID of the form s_<32 hex digits>.
func NewSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "s_" + hex.EncodeToString(b[:])
}

// Registry holds the live sessions and decides which of them receive an
// update. It is safe for concurrent use.
type Registry struct {
	mu       sync.Mutex
	sessions map[string]Session
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{sessions: make(map[string]Session)}
}

// Add registers s under its ID.
func (r *Registry) Add(s Session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessions[s.ID()] = s
}

// Remove unregisters s. A different session registered under the same ID
// stays.
func (r *Registry) Remove(s Session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions[s.ID()] == s {
		delete(r.sessions, s.ID())
	}
}

// Recipients returns userID's sessions except originSessionID, the session
// that made the change. Other users' sessions are never included.
func (r *Registry) Recipients(userID, originSessionID string) []Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Session
	for id, s := range r.sessions {
		if s.UserID() == userID && id != originSessionID {
			out = append(out, s)
		}
	}
	return out
}

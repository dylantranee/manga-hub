package domain

import (
	"net/netip"
	"sync"
)

// NewChapter is the notification sent to subscribers when a release adds
// chapters to a manga.
type NewChapter struct {
	MangaID string
	Title   string
	Chapter int
}

// Registry holds the subscribed addresses. An address identifies one client
// session, so a user can subscribe from several sessions at once. It is safe
// for concurrent use.
type Registry struct {
	mu   sync.Mutex
	subs map[netip.AddrPort]string // address -> verified user ID
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{subs: make(map[netip.AddrPort]string)}
}

// Subscribe records addr for userID, replacing any earlier owner.
func (r *Registry) Subscribe(addr netip.AddrPort, userID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subs[addr] = userID
}

// Unsubscribe removes addr if userID owns it. An address owned by another
// user stays subscribed.
func (r *Registry) Unsubscribe(addr netip.AddrPort, userID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.subs[addr] == userID {
		delete(r.subs, addr)
	}
}

// Addresses returns a snapshot of the subscribed addresses. Later changes do
// not affect it.
func (r *Registry) Addresses() []netip.AddrPort {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]netip.AddrPort, 0, len(r.subs))
	for addr := range r.subs {
		out = append(out, addr)
	}
	return out
}

// Clear removes every subscription.
func (r *Registry) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.subs)
}

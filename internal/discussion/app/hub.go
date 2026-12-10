package app

import (
	"log/slog"
	"sync"
	"time"

	"github.com/dylantranee/manga-hub/internal/discussion/domain"
)

// Delivery is the transport's endpoint for a connection. TrySend must return
// immediately, including when the queue is full. Stop may close the socket and
// is always called outside the hub lock.
type Delivery interface {
	TrySend(domain.Event) bool
	Stop()
}

type broadcast struct {
	event domain.Event
	to    []domain.ConnectionID
}

// Hub orders membership changes and the enqueue of their events. The hub
// mutex is taken before the registry mutex. Transport workers run separately,
// so a network write can never keep the hub locked.
type Hub struct {
	mu       sync.Mutex
	registry *domain.Registry
	peers    map[domain.ConnectionID]Delivery
	log      *slog.Logger
}

// NewHub creates an independent set of chat rooms.
func NewHub(log *slog.Logger) *Hub {
	return &Hub{
		registry: domain.NewRegistry(),
		peers:    make(map[domain.ConnectionID]Delivery),
		log:      log,
	}
}

// Connect registers a verified participant and its outgoing queue.
func (h *Hub) Connect(p domain.Participant, d Delivery) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.registry.Register(p)
	h.peers[p.ID] = d
}

// Join makes a connection a member of room or confirms an existing membership.
func (h *Hub) Join(id domain.ConnectionID, room string) {
	h.mu.Lock()
	p, ids, ok := h.registry.Join(id, room)
	if !ok {
		h.mu.Unlock()
		return
	}
	h.finish([]broadcast{{event: domain.Event{Type: "joined", Room: room, User: p.Username}, to: ids}}, nil)
}

// Leave removes a connection from room and acknowledges the change.
func (h *Hub) Leave(id domain.ConnectionID, room string) {
	h.mu.Lock()
	p, ids, ok := h.registry.Leave(id, room)
	if !ok {
		h.finish([]broadcast{errorReply(id, "not a member of room "+room)}, nil)
		return
	}
	h.finish([]broadcast{{event: domain.Event{Type: "left", Room: room, User: p.Username}, to: ids}}, nil)
}

// Chat publishes a message to the connection's room, including the sender.
func (h *Hub) Chat(id domain.ConnectionID, room, text string) {
	h.mu.Lock()
	p, ids, ok := h.registry.ChatRecipients(id, room)
	if !ok {
		h.finish([]broadcast{errorReply(id, "not a member of room "+room)}, nil)
		return
	}
	event := domain.Event{Type: "chat", Room: room, User: p.Username, Text: text, Unix: time.Now().Unix()}
	h.finish([]broadcast{{event: event, to: ids}}, nil)
}

// Reject replies only to the client whose request could not be decoded.
func (h *Hub) Reject(id domain.ConnectionID, message string) {
	h.mu.Lock()
	h.finish([]broadcast{errorReply(id, message)}, nil)
}

func errorReply(id domain.ConnectionID, message string) broadcast {
	return broadcast{event: domain.Event{Type: "error", Message: message}, to: []domain.ConnectionID{id}}
}

// Disconnect removes a connection once, even if it was already evicted.
func (h *Hub) Disconnect(id domain.ConnectionID) {
	h.mu.Lock()
	toStop, pending := h.remove(id)
	h.finish(pending, toStop)
}

// remove updates membership under the hub lock and prepares the left events.
// Removing the endpoint first also makes its later reader cleanup a no-op.
func (h *Hub) remove(id domain.ConnectionID) ([]Delivery, []broadcast) {
	d, ok := h.peers[id]
	if !ok {
		return nil, nil
	}
	delete(h.peers, id)
	p, rooms := h.registry.Remove(id)
	pending := make([]broadcast, 0, len(rooms))
	for _, room := range rooms {
		pending = append(pending, broadcast{
			event: domain.Event{Type: "left", Room: room.Room, User: p.Username},
			to:    room.Recipients,
		})
	}
	return []Delivery{d}, pending
}

// finish enqueues each event before moving on to the next. An evicted peer's
// left events go on the end of the work list, so one full queue cannot delay
// delivery to the remaining peers. It releases the hub lock before any Stop.
func (h *Hub) finish(pending []broadcast, toStop []Delivery) {
	var evicted []domain.ConnectionID
	for i := 0; i < len(pending); i++ {
		item := pending[i]
		for _, id := range item.to {
			endpoint := h.peers[id]
			if endpoint == nil || endpoint.TrySend(item.event) {
				continue
			}
			stops, left := h.remove(id)
			evicted = append(evicted, id)
			toStop = append(toStop, stops...)
			pending = append(pending, left...)
		}
	}
	h.mu.Unlock()
	for _, endpoint := range toStop {
		endpoint.Stop()
	}
	for _, id := range evicted {
		h.log.Debug("discussion peer evicted", "connection_id", id, "reason", "outbound queue full or closed")
	}
}

package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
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
	now      func() time.Time
	store    domain.MessageStore
	recent   map[string]*roomHistory
}

// maxCachedRooms bounds the rooms whose history is kept in memory. Only rooms
// with no members and no write in flight are dropped; they reload on join.
const maxCachedRooms = 1024

// storeTimeout bounds one history read or write.
const storeTimeout = 2 * time.Second

// roomHistory is a room's latest messages, guarded by the hub lock. pending
// counts writes to the store that have not finished, which keeps the room
// cached until the store has every message the cache has.
type roomHistory struct {
	messages []domain.Message
	pending  int
}

// NewHub creates an independent set of chat rooms. now stamps chat events;
// nil means time.Now. store keeps history across restarts; with nil, history
// lasts only as long as the hub.
func NewHub(log *slog.Logger, now func() time.Time, store domain.MessageStore) *Hub {
	if now == nil {
		now = time.Now
	}
	return &Hub{
		registry: domain.NewRegistry(),
		peers:    make(map[domain.ConnectionID]Delivery),
		log:      log,
		now:      now,
		store:    store,
		recent:   make(map[string]*roomHistory),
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
// A new member then receives the room's recent history, and everyone in the
// room receives the updated member list.
func (h *Hub) Join(id domain.ConnectionID, room string) {
	h.mu.Lock()
	res, err := h.registry.Join(id, room)
	switch {
	case errors.Is(err, domain.ErrTooManyRooms):
		h.finish([]broadcast{reply(id, domain.Rejected(err.Error()))}, nil)
		return
	case err != nil:
		h.mu.Unlock()
		return
	}
	pending := []broadcast{{event: domain.Joined(room, res.Participant.Username), to: res.Recipients}}
	if res.New {
		for _, m := range h.history(room).messages {
			pending = append(pending, reply(id, domain.History(m)))
		}
		pending = append(pending, broadcast{event: domain.Members(room, res.Members), to: res.Recipients})
	}
	h.finish(pending, nil)
}

// Leave removes a connection from room and acknowledges the change.
func (h *Hub) Leave(id domain.ConnectionID, room string) {
	h.mu.Lock()
	p, rest, ok := h.registry.Leave(id, room)
	if !ok {
		h.finish([]broadcast{reply(id, domain.NotMember(room))}, nil)
		return
	}
	h.finish([]broadcast{
		{event: domain.Left(room, p.Username), to: append(rest.Recipients, id)},
		{event: domain.Members(room, rest.Usernames), to: rest.Recipients},
	}, nil)
}

// Chat publishes a message to the connection's room, including the sender.
func (h *Hub) Chat(id domain.ConnectionID, room, text string) {
	h.mu.Lock()
	p, ids, ok := h.registry.ChatRecipients(id, room)
	if !ok {
		h.finish([]broadcast{reply(id, domain.NotMember(room))}, nil)
		return
	}
	m := domain.Message{Room: room, UserID: p.UserID, Username: p.Username, Text: text, At: h.now()}
	rh := h.history(room)
	rh.messages = append(rh.messages, m)
	if len(rh.messages) > domain.HistorySize {
		rh.messages = slices.Clone(rh.messages[len(rh.messages)-domain.HistorySize:])
	}
	if h.store != nil {
		rh.pending++
	}
	h.finish([]broadcast{{event: domain.Chat(room, p.Username, text, m.At), to: ids}}, nil)
	h.persist(rh, m)
}

// persist writes m after the hub lock is released, so a slow disk only delays
// the sender's next request.
func (h *Hub) persist(rh *roomHistory, m domain.Message) {
	if h.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	err := h.store.Append(ctx, m)
	cancel()
	if err != nil {
		h.log.Warn("discussion message not stored", "room", m.Room, "err", err)
	}
	h.mu.Lock()
	rh.pending--
	h.mu.Unlock()
}

// history returns room's cached messages, loading them from the store on a
// miss. It is called with the hub lock held; a miss reads the store under the
// lock so no message can be posted between the read and the cache insert.
func (h *Hub) history(room string) *roomHistory {
	if rh := h.recent[room]; rh != nil {
		return rh
	}
	rh := &roomHistory{}
	if h.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		messages, err := h.store.Recent(ctx, room, domain.HistorySize)
		cancel()
		if err != nil {
			// Serve an empty history now; the next join tries the store again.
			h.log.Warn("discussion history not loaded", "room", room, "err", err)
			return rh
		}
		rh.messages = messages
	}
	h.recent[room] = rh
	h.evict(room)
	return rh
}

// evict drops idle rooms other than keep while the cache is over its bound.
func (h *Hub) evict(keep string) {
	for room, rh := range h.recent {
		if len(h.recent) <= maxCachedRooms {
			return
		}
		if room != keep && rh.pending == 0 && !h.registry.Occupied(room) {
			delete(h.recent, room)
		}
	}
}

// Reject replies only to the client whose request could not be decoded.
func (h *Hub) Reject(id domain.ConnectionID, message string) {
	h.mu.Lock()
	h.finish([]broadcast{reply(id, domain.Rejected(message))}, nil)
}

func reply(id domain.ConnectionID, ev domain.Event) broadcast {
	return broadcast{event: ev, to: []domain.ConnectionID{id}}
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
		pending = append(pending,
			broadcast{event: domain.Left(room.Room, p.Username), to: room.Recipients},
			broadcast{event: domain.Members(room.Room, room.Usernames), to: room.Recipients},
		)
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

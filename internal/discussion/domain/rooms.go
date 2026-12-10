package domain

import "sync"

// ConnectionID identifies one connection, including between sessions of the same user.
type ConnectionID uint64

// Participant carries the verified identity of a discussion connection.
type Participant struct {
	ID       ConnectionID
	UserID   string
	Username string
}

// Event is a discussion notification before it is encoded for the network.
type Event struct {
	Type    string
	Room    string
	User    string
	Text    string
	Unix    int64
	Message string
}

// RoomMembers is a snapshot of the recipients remaining in a room.
type RoomMembers struct {
	Room       string
	Recipients []ConnectionID
}

type membership struct {
	participant Participant
	rooms       map[string]struct{}
}

// Registry protects both indexes of room membership with one mutex. It only
// returns snapshots and never calls the hub or performs delivery under its lock.
type Registry struct {
	mu           sync.Mutex
	participants map[ConnectionID]membership
	rooms        map[string]map[ConnectionID]struct{}
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		participants: make(map[ConnectionID]membership),
		rooms:        make(map[string]map[ConnectionID]struct{}),
	}
}

// Register adds a connection before it can join any rooms.
func (r *Registry) Register(p Participant) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.participants[p.ID] = membership{participant: p, rooms: make(map[string]struct{})}
}

// Join adds id to room and returns the recipients of the join event. A repeat
// join confirms membership only to the connection that requested it.
func (r *Registry) Join(id ConnectionID, room string) (Participant, []ConnectionID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	member, ok := r.participants[id]
	if !ok {
		return Participant{}, nil, false
	}
	if _, joined := member.rooms[room]; joined {
		return member.participant, []ConnectionID{id}, true
	}
	members := r.rooms[room]
	if members == nil {
		members = make(map[ConnectionID]struct{})
		r.rooms[room] = members
	}
	members[id] = struct{}{}
	member.rooms[room] = struct{}{}
	return member.participant, recipients(members), true
}

// Leave removes id from room and returns the remaining members plus id, which
// receives the same event as an acknowledgement.
func (r *Registry) Leave(id ConnectionID, room string) (Participant, []ConnectionID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	member := r.participants[id]
	if _, joined := member.rooms[room]; !joined {
		return Participant{}, nil, false
	}
	r.removeFromRoom(id, room, member)
	return member.participant, append(recipients(r.rooms[room]), id), true
}

// ChatRecipients checks membership and takes the room snapshot together.
func (r *Registry) ChatRecipients(id ConnectionID, room string) (Participant, []ConnectionID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	member := r.participants[id]
	if _, joined := member.rooms[room]; !joined {
		return Participant{}, nil, false
	}
	return member.participant, recipients(r.rooms[room]), true
}

// Remove unregisters id once and returns a snapshot of its former rooms.
func (r *Registry) Remove(id ConnectionID) (Participant, []RoomMembers) {
	r.mu.Lock()
	defer r.mu.Unlock()
	member, ok := r.participants[id]
	if !ok {
		return Participant{}, nil
	}
	rooms := make([]RoomMembers, 0, len(member.rooms))
	for room := range member.rooms {
		r.removeFromRoom(id, room, member)
		rooms = append(rooms, RoomMembers{Room: room, Recipients: recipients(r.rooms[room])})
	}
	delete(r.participants, id)
	return member.participant, rooms
}

// removeFromRoom is called only with mu held.
func (r *Registry) removeFromRoom(id ConnectionID, room string, member membership) {
	members := r.rooms[room]
	delete(members, id)
	delete(member.rooms, room)
	if len(members) == 0 {
		delete(r.rooms, room)
	}
}

func recipients(members map[ConnectionID]struct{}) []ConnectionID {
	ids := make([]ConnectionID, 0, len(members))
	for id := range members {
		ids = append(ids, id)
	}
	return ids
}

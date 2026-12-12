package domain

import (
	"slices"
	"sync"
)

// ConnectionID identifies one connection, including between sessions of the same user.
type ConnectionID uint64

// Participant carries the verified identity of a discussion connection.
type Participant struct {
	ID       ConnectionID
	UserID   string
	Username string
}

// RoomMembers is a snapshot of the recipients remaining in a room and their
// sorted, distinct usernames.
type RoomMembers struct {
	Room       string
	Recipients []ConnectionID
	Usernames  []string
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

// JoinResult describes a successful join.
type JoinResult struct {
	Participant Participant
	// Recipients receive the joined event.
	Recipients []ConnectionID
	// New is false for a repeat join, which only the requester is told about.
	New bool
	// Members are the room's sorted, distinct usernames after the join.
	Members []string
}

// Join adds id to room. A repeat join confirms membership only to the
// connection that requested it. A connection already in
// MaxRoomsPerConnection rooms gets ErrTooManyRooms.
func (r *Registry) Join(id ConnectionID, room string) (JoinResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	member, ok := r.participants[id]
	if !ok {
		return JoinResult{}, ErrUnknownMember
	}
	if _, joined := member.rooms[room]; joined {
		return JoinResult{Participant: member.participant, Recipients: []ConnectionID{id}}, nil
	}
	if len(member.rooms) >= MaxRoomsPerConnection {
		return JoinResult{}, ErrTooManyRooms
	}
	members := r.rooms[room]
	if members == nil {
		members = make(map[ConnectionID]struct{})
		r.rooms[room] = members
	}
	members[id] = struct{}{}
	member.rooms[room] = struct{}{}
	return JoinResult{Participant: member.participant, Recipients: recipients(members), New: true, Members: r.usernames(room)}, nil
}

// usernames is called only with mu held.
func (r *Registry) usernames(room string) []string {
	names := make([]string, 0, len(r.rooms[room]))
	for id := range r.rooms[room] {
		if name := r.participants[id].participant.Username; !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// Occupied reports whether room has any members.
func (r *Registry) Occupied(room string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.rooms[room]) > 0
}

// Leave removes id from room. It returns the remaining members, whose
// recipients plus id receive the left event.
func (r *Registry) Leave(id ConnectionID, room string) (Participant, RoomMembers, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	member := r.participants[id]
	if _, joined := member.rooms[room]; !joined {
		return Participant{}, RoomMembers{}, false
	}
	r.removeFromRoom(id, room, member)
	return member.participant, r.snapshot(room), true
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
		rooms = append(rooms, r.snapshot(room))
	}
	delete(r.participants, id)
	return member.participant, rooms
}

// snapshot is called only with mu held.
func (r *Registry) snapshot(room string) RoomMembers {
	return RoomMembers{Room: room, Recipients: recipients(r.rooms[room]), Usernames: r.usernames(room)}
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

package domain

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Limits on what a participant may send or hold.
const (
	MaxRoomBytes          = 64
	MaxTextBytes          = 4 << 10
	MaxRoomsPerConnection = 16
	// HistorySize is how many past chat messages a new member receives.
	HistorySize = 50
)

var (
	ErrInvalidRoom   = errors.New("invalid room name")
	ErrInvalidText   = errors.New("invalid chat text")
	ErrTooManyRooms  = errors.New("room limit of " + strconv.Itoa(MaxRoomsPerConnection) + " reached")
	ErrUnknownMember = errors.New("unknown connection")
)

// ParseRoom trims a requested room name and checks it. Names are case-sensitive.
func ParseRoom(raw string) (string, error) {
	if strings.ContainsFunc(raw, unicode.IsControl) {
		return "", ErrInvalidRoom
	}
	room := strings.TrimSpace(raw)
	if room == "" || len(room) > MaxRoomBytes {
		return "", ErrInvalidRoom
	}
	return room, nil
}

// ValidateText checks a chat message body.
func ValidateText(text string) error {
	if strings.TrimSpace(text) == "" || len(text) > MaxTextBytes {
		return ErrInvalidText
	}
	return nil
}

// EventType names the kind of a discussion event.
type EventType string

const (
	EventJoined EventType = "joined"
	EventLeft   EventType = "left"
	EventChat   EventType = "chat"
	EventError  EventType = "error"
	// EventHistory replays one past chat message to a new member.
	EventHistory EventType = "history"
	// EventMembers tells a new member who else is in the room.
	EventMembers EventType = "members"
)

// Event is a discussion notification before it is encoded for the network.
// Text and At are set for chat and history, Message for errors and Users for
// members.
type Event struct {
	Type    EventType
	Room    string
	User    string
	Text    string
	At      time.Time
	Message string
	Users   []string
}

// Message is one chat message kept for room history.
type Message struct {
	Room     string
	UserID   string
	Username string
	Text     string
	At       time.Time
}

// MessageStore keeps chat history beyond the life of the process.
type MessageStore interface {
	// Append stores one message.
	Append(ctx context.Context, m Message) error
	// Recent returns up to limit of room's latest messages, oldest first.
	Recent(ctx context.Context, room string, limit int) ([]Message, error)
}

// Joined announces that user entered room.
func Joined(room, user string) Event { return Event{Type: EventJoined, Room: room, User: user} }

// Left announces that user left room.
func Left(room, user string) Event { return Event{Type: EventLeft, Room: room, User: user} }

// Chat carries one message posted to room by user at the given time.
func Chat(room, user, text string, at time.Time) Event {
	return Event{Type: EventChat, Room: room, User: user, Text: text, At: at}
}

// History replays a stored message to a new member.
func History(m Message) Event {
	return Event{Type: EventHistory, Room: m.Room, User: m.Username, Text: m.Text, At: m.At}
}

// Members lists the usernames already in room when a member joins.
func Members(room string, users []string) Event {
	return Event{Type: EventMembers, Room: room, Users: users}
}

// Rejected is a private reply to a request that could not be applied.
func Rejected(message string) Event { return Event{Type: EventError, Message: message} }

// NotMember is the rejection for a chat or leave outside the room.
func NotMember(room string) Event { return Rejected("not a member of room " + room) }

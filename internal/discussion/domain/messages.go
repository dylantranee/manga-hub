package domain

import (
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
)

// Event is a discussion notification before it is encoded for the network.
// Text and At are set only for chat; Message only for errors.
type Event struct {
	Type    EventType
	Room    string
	User    string
	Text    string
	At      time.Time
	Message string
}

// Joined announces that user entered room.
func Joined(room, user string) Event { return Event{Type: EventJoined, Room: room, User: user} }

// Left announces that user left room.
func Left(room, user string) Event { return Event{Type: EventLeft, Room: room, User: user} }

// Chat carries one message posted to room by user at the given time.
func Chat(room, user, text string, at time.Time) Event {
	return Event{Type: EventChat, Room: room, User: user, Text: text, At: at}
}

// Rejected is a private reply to a request that could not be applied.
func Rejected(message string) Event { return Event{Type: EventError, Message: message} }

// NotMember is the rejection for a chat or leave outside the room.
func NotMember(room string) Event { return Rejected("not a member of room " + room) }

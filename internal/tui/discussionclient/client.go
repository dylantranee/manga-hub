// Package discussionclient manages one login's discussion connection without UI widgets.
package discussionclient

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxChatBytes = 4096
	maxRoomBytes = 64
	maxFrame     = 32 << 10
	maxEvents    = 100
	commandSize  = 16
	incomingSize = 256
)

// Connection describes the WebSocket lifecycle independently of room membership.
type Connection string

const (
	Inactive     Connection = "Inactive"
	Connecting   Connection = "Connecting"
	Connected    Connection = "Connected"
	Disconnected Connection = "Disconnected"
	AuthFailed   Connection = "Authentication failed"
)

// Membership describes the single room this client is working with.
type Membership string

const (
	NoRoom  Membership = "No room"
	Joining Membership = "Joining"
	Joined  Membership = "Joined"
	Leaving Membership = "Leaving"
)

// State is a thread-safe view of the current connection and membership.
type State struct {
	Connection Connection
	Membership Membership
	Room       string
	Target     string
	Err        string
	Retry      bool
	SocketGen  uint64
	RoomGen    uint64
	// DeliveryUncertain warns about chat queued on a lost connection.
	DeliveryUncertain bool
}

// Event is an entry in the current room's buffer: joined or left (someone
// else came or went), chat, history (a message sent before this client
// joined) or present. Present lists the other users when this client joins,
// and appears empty again when the last of them leaves. Unix is used for
// chat and history, Users only for present.
type Event struct {
	Type  string
	Room  string
	User  string
	Text  string
	Unix  int64
	Users []string
}

// Snapshot contains the current state and independent copies of its events
// and of the room's latest member list (nil until the server sends one).
type Snapshot struct {
	State   State
	Events  []Event
	Members []string
}

var (
	ErrBusy      = errors.New("wait for the current room change")
	ErrQueueFull = errors.New("discussion queue is full; try again")
	ErrNotOnline = errors.New("WebSocket is not connected")
	ErrNotJoined = errors.New("join a room before sending or leaving")
	ErrRoom      = errors.New("room ID must be valid UTF-8, at most 64 bytes, with no surrounding whitespace or control characters")
	// ErrChat matches every chat validation error with errors.Is. The
	// specific errors read as sentences because the screen shows them as is.
	ErrChat              = errors.New("invalid message")
	ErrEmptyChat   error = chatError("Type a message first.")
	ErrLongChat    error = chatError("Message is too long.")
	ErrInvalidChat error = chatError("Message contains invalid text.")
)

type chatError string

func (e chatError) Error() string      { return string(e) }
func (chatError) Is(target error) bool { return target == ErrChat }

type commandKind uint8

const (
	joinRoom commandKind = iota
	leaveRoom
	sendChat
)

type command struct {
	kind   commandKind
	room   string
	target string
	text   string
}

// Client owns one login's WebSocket worker, a bounded command queue for each
// socket, and the current room buffer. Set OnChange before starting Run.
type Client struct {
	OnChange func()

	url      string
	token    string
	username string
	timing   timing

	// Admission and the UI-facing state transition happen under the same
	// lock. The actor reads commands in FIFO order from its socket's queue.
	mu       sync.Mutex
	state    State
	events   []Event
	members  []string
	commands chan command
	// An echo identifies an account, so it cannot clear this flag for one
	// socket. The private leave barrier does prove K03 processed prior writes.
	chatSinceBarrier bool
}

// New creates a client for one authenticated login.
func New(url, token, username string) *Client {
	return &Client{
		url: url, token: token, username: username, timing: defaultTiming(),
		state: State{Connection: Inactive, Membership: NoRoom},
	}
}

// ValidRoomID reports whether an ID can be sent to K03 without changing it.
func ValidRoomID(room string) bool {
	return room != "" && len(room) <= maxRoomBytes && utf8.ValidString(room) &&
		strings.TrimSpace(room) == room && !strings.ContainsFunc(room, unicode.IsControl)
}

// State returns a copy of the current connection and membership state.
func (c *Client) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// Snapshot returns a copy of the current state and the bounded room buffer.
func (c *Client) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	events := slices.Clone(c.events)
	for i := range events {
		events[i].Users = slices.Clone(events[i].Users)
	}
	return Snapshot{State: c.state, Events: events, Members: slices.Clone(c.members)}
}

// Join queues an initial join or an ordered switch from a confirmed room.
func (c *Client) Join(room string) error {
	if !ValidRoomID(room) {
		return ErrRoom
	}
	return c.admit(joinRoom, room, "")
}

// Leave queues one transition out of a confirmed room.
func (c *Client) Leave() error {
	return c.admit(leaveRoom, "", "")
}

// Send queues text for the confirmed room. Success means it was queued.
func (c *Client) Send(text string) error {
	switch {
	case strings.TrimSpace(text) == "":
		return ErrEmptyChat
	case len(text) > MaxChatBytes:
		return ErrLongChat
	case !utf8.ValidString(text):
		return ErrInvalidChat
	}
	return c.admit(sendChat, "", text)
}

func validChat(text string) bool {
	return utf8.ValidString(text) && len(text) <= MaxChatBytes && strings.TrimSpace(text) != ""
}

func (c *Client) admit(kind commandKind, target, text string) error {
	c.mu.Lock()
	changed, err := c.admitLocked(kind, target, text)
	c.mu.Unlock()
	if changed {
		c.notify()
	}
	return err
}

func (c *Client) admitLocked(kind commandKind, target, text string) (bool, error) {
	s := &c.state
	if s.Connection != Connected {
		return false, ErrNotOnline
	}
	if s.Membership == Joining || s.Membership == Leaving {
		return false, ErrBusy
	}
	if kind != joinRoom && s.Membership != Joined {
		return false, ErrNotJoined
	}
	if kind == joinRoom && s.Membership == Joined && s.Room == target {
		return false, nil
	}

	cmd := command{kind: kind, room: s.Room, target: target, text: text}
	if kind == joinRoom && s.Membership == Joined {
		cmd.kind = leaveRoom
	}
	select {
	case c.commands <- cmd:
	default:
		return false, ErrQueueFull
	}
	if kind == sendChat {
		c.chatSinceBarrier = true
		return false, nil
	}
	if cmd.kind == leaveRoom {
		s.Membership = Leaving
	} else {
		s.Membership = Joining
	}
	s.Target, s.Err = target, ""
	s.RoomGen++
	c.events, c.members = nil, nil
	return true, nil
}

func (c *Client) notify() {
	if c.OnChange != nil {
		c.OnChange()
	}
}

func (c *Client) setConnection(status Connection, err string, retry bool, commands chan command) {
	c.mu.Lock()
	gen := c.state.SocketGen
	if status == Connected {
		gen++
	}
	uncertain := c.state.DeliveryUncertain
	if c.state.Connection == Connected && status == Disconnected {
		uncertain = uncertain || c.chatSinceBarrier
	}
	c.state = State{
		Connection: status, Membership: NoRoom, Err: err, Retry: retry,
		SocketGen: gen, RoomGen: c.state.RoomGen + 1,
		DeliveryUncertain: status != Inactive && uncertain,
	}
	c.events, c.members = nil, nil
	c.commands = commands
	c.chatSinceBarrier = false
	c.mu.Unlock()
	c.notify()
}

type timing struct {
	dial, write, read, transition  time.Duration
	minBackoff, maxBackoff, stable time.Duration
}

func defaultTiming() timing {
	return timing{
		dial: 5 * time.Second, write: 5 * time.Second, read: 60 * time.Second,
		transition: 5 * time.Second, minBackoff: 500 * time.Millisecond,
		maxBackoff: 10 * time.Second, stable: 5 * time.Second,
	}
}

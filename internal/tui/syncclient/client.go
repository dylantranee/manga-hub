// Package syncclient is the TUI side of TCP progress sync (docs/CONTRACTS.md,
// TCP progress sync). It authenticates, records the session ID the server
// assigns, delivers progress_updated events and reconnects with backoff when
// the connection drops.
//
// Callbacks run on the client's own goroutine: they must not touch tview
// widgets directly, but hand work to tui.Dispatcher.
package syncclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// Status is the connection state shown on the Connection Status screen.
type Status int

const (
	// Disconnected: not connected; the client is waiting to retry, or stopped.
	Disconnected Status = iota
	// Connecting: dialing or waiting for auth_ok.
	Connecting
	// Connected: authenticated; events are delivered.
	Connected
	// AuthFailed: the server rejected the token; the client has stopped.
	AuthFailed
)

func (s Status) String() string {
	switch s {
	case Connecting:
		return "connecting"
	case Connected:
		return "connected"
	case AuthFailed:
		return "auth failed"
	}
	return "disconnected"
}

// State is a snapshot of the connection.
type State struct {
	Status Status
	// SessionID is the server-assigned session while Connected, else "".
	SessionID string
	// Err describes the last failure, if any.
	Err string
}

// Event is one progress_updated message.
type Event struct {
	MangaID string
	Chapter int
	Status  string
	Version int
}

// ErrAuthRejected is returned by Run when the server answers auth_error.
var ErrAuthRejected = errors.New("progress sync: token rejected")

// Defaults for Client's tunable fields.
const (
	DefaultMinBackoff  = 500 * time.Millisecond
	DefaultMaxBackoff  = 10 * time.Second
	DefaultDialTimeout = 5 * time.Second
	DefaultAuthTimeout = 5 * time.Second
	DefaultStableAfter = 5 * time.Second
)

// Client is one progress-sync connection. Set the exported fields before Run.
type Client struct {
	// OnEvent receives each progress_updated, in arrival order.
	OnEvent func(Event)
	// OnState receives every state change.
	OnState func(State)

	MinBackoff, MaxBackoff   time.Duration
	DialTimeout, AuthTimeout time.Duration
	// StableAfter is how long a connection must stay up before the next
	// reconnect starts again from MinBackoff.
	StableAfter time.Duration

	addr  string
	token string

	mu    sync.Mutex
	state State
}

// New returns a client that dials addr and authenticates with token.
func New(addr, token string) *Client {
	return &Client{
		MinBackoff:  DefaultMinBackoff,
		MaxBackoff:  DefaultMaxBackoff,
		DialTimeout: DefaultDialTimeout,
		AuthTimeout: DefaultAuthTimeout,
		StableAfter: DefaultStableAfter,
		addr:        addr,
		token:       token,
	}
}

// State returns the current connection state. Safe from any goroutine.
func (c *Client) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// SessionID returns the current session ID, or "" when not connected.
func (c *Client) SessionID() string { return c.State().SessionID }

func (c *Client) setState(s State) {
	c.mu.Lock()
	c.state = s
	c.mu.Unlock()
	if c.OnState != nil {
		c.OnState(s)
	}
}

// Run connects and keeps the connection up until ctx is cancelled (returns
// nil) or the server rejects the token (returns ErrAuthRejected). After a
// drop it waits MinBackoff, doubling up to MaxBackoff while attempts keep
// failing; only a connection that stayed up for StableAfter resets the
// wait, so a server that accepts and then drops at once is not hammered.
func (c *Client) Run(ctx context.Context) error {
	backoff := c.MinBackoff
	for {
		upFor, err := c.connectOnce(ctx)
		if ctx.Err() != nil {
			c.setState(State{Status: Disconnected})
			return nil
		}
		if errors.Is(err, ErrAuthRejected) {
			c.setState(State{Status: AuthFailed, Err: err.Error()})
			return err
		}
		if upFor >= c.StableAfter {
			backoff = c.MinBackoff
		}
		msg := "connection closed"
		if err != nil {
			msg = err.Error()
		}
		c.setState(State{Status: Disconnected, Err: msg})

		t := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			c.setState(State{Status: Disconnected})
			return nil
		case <-t.C:
		}
		backoff = min(2*backoff, c.MaxBackoff)
	}
}

type message struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
	Message   string `json:"message"`
	MangaID   string `json:"manga_id"`
	Chapter   int    `json:"chapter"`
	Status    string `json:"status"`
	Version   int    `json:"version"`
}

// connectOnce runs one connection until it ends. upFor is how long it was
// Connected (0 if it never got auth_ok).
func (c *Client) connectOnce(ctx context.Context) (upFor time.Duration, err error) {
	c.setState(State{Status: Connecting})
	d := net.Dialer{Timeout: c.DialTimeout}
	conn, err := d.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return 0, fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()
	// Unblock the reader when ctx is cancelled.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	auth, _ := json.Marshal(struct {
		Type  string `json:"type"`
		Token string `json:"token"`
	}{"auth", c.token})
	_ = conn.SetDeadline(time.Now().Add(c.AuthTimeout))
	if _, err := conn.Write(append(auth, '\n')); err != nil {
		return 0, fmt.Errorf("send auth: %w", err)
	}

	sc := bufio.NewScanner(conn)
	if !sc.Scan() {
		return 0, readErr(sc, "auth reply")
	}
	var m message
	if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
		return 0, fmt.Errorf("auth reply: %w", err)
	}
	switch m.Type {
	case "auth_ok":
	case "auth_error":
		return 0, fmt.Errorf("%w: %s", ErrAuthRejected, m.Message)
	default:
		return 0, fmt.Errorf("auth reply: unexpected type %q", m.Type)
	}
	_ = conn.SetDeadline(time.Time{})
	c.setState(State{Status: Connected, SessionID: m.SessionID})
	connectedAt := time.Now()

	for sc.Scan() {
		var ev message
		if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Type != "progress_updated" {
			continue // unknown or malformed lines are skipped, not fatal
		}
		if c.OnEvent != nil {
			c.OnEvent(Event{MangaID: ev.MangaID, Chapter: ev.Chapter, Status: ev.Status, Version: ev.Version})
		}
	}
	return time.Since(connectedAt), readErr(sc, "read")
}

func readErr(sc *bufio.Scanner, what string) error {
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return fmt.Errorf("%s: %w", what, io.EOF)
}

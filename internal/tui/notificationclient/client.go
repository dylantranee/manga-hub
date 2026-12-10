// Package notificationclient receives best-effort chapter alerts over UDP.
package notificationclient

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"sync"
	"time"
)

const (
	dialTimeout = 2 * time.Second
	ackTimeout  = 2 * time.Second
	writeTime   = 100 * time.Millisecond
)

// Status describes the subscription evidence available to the client.
type Status uint8

const (
	Inactive Status = iota
	Unsubscribed
	Subscribing
	Subscribed
	Unsubscribing
	Unconfirmed
	Unavailable
)

// State is a subscription snapshot. Subscribed means a subscribe ACK was seen.
type State struct {
	Status   Status
	Err      string
	Revision uint64
}

// Receives reports whether alerts are shown in this state: after a subscribe
// ACK, and while unconfirmed, because a lost or late ACK does not mean the
// server failed to register the address.
func (s State) Receives() bool {
	return s.Status == Subscribed || s.Status == Unconfirmed
}

// Event is a chapter alert tagged with the local subscription revision.
type Event struct {
	MangaID  string
	Title    string
	Chapter  int
	Revision uint64
}

// Client handles one login. Set callbacks before starting Run.
type Client struct {
	OnState func()
	OnEvent func(Event)

	addr, token string
	mu          sync.Mutex
	state       State
	commands    chan string
}

// New creates a client that opens its socket on the first subscribe request.
func New(addr, token string) *Client {
	return &Client{
		addr:     addr,
		token:    token,
		state:    State{Status: Unsubscribed},
		commands: make(chan string, 1),
	}
}

// State returns the current subscription snapshot and is safe across goroutines.
func (c *Client) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// Subscribe queues a subscribe request if one is applicable.
func (c *Client) Subscribe() bool {
	return c.request("subscribe", Subscribing, Unsubscribed, Unconfirmed, Unavailable)
}

// Unsubscribe queues an unsubscribe request if the socket may be subscribed.
func (c *Client) Unsubscribe() bool {
	return c.request("unsubscribe", Unsubscribing, Subscribed, Unconfirmed)
}

// request reserves the single pending operation before the UI returns.
func (c *Client) request(action string, pending Status, allowed ...Status) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !slices.Contains(allowed, c.state.Status) {
		return false
	}
	select {
	case c.commands <- action:
		c.state = State{Status: pending, Revision: c.state.Revision + 1}
		return true
	default:
		return false
	}
}

func (c *Client) setStatus(status Status, errText string) {
	c.mu.Lock()
	c.state.Status = status
	c.state.Err = errText
	c.mu.Unlock()
	if c.OnState != nil {
		c.OnState()
	}
}

type message struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	MangaID string `json:"manga_id"`
	Title   string `json:"title"`
	Chapter int    `json:"chapter"`
}

type result struct {
	message message
	err     error
}

// socket groups a reader and its results so a replaced socket cannot feed Run.
type socket struct {
	conn         net.Conn
	results      chan result
	stopReader   context.CancelFunc
	readerDone   chan struct{}
	maySubscribe bool
}

// Run owns socket writes and ACK timing. startReader starts a guarded reader.
func (c *Client) Run(ctx context.Context, startReader func(func())) {
	var active *socket
	var reads <-chan result
	var pending string
	var timer *time.Timer
	var timeout <-chan time.Time
	clearPending := func() {
		if timer != nil {
			timer.Stop()
		}
		pending, timer, timeout = "", nil, nil
	}
	defer func() {
		clearPending()
		c.closeSocket(active)
		c.setStatus(Inactive, "")
	}()

	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case action := <-c.commands:
			if ctx.Err() != nil {
				return
			}
			if c.OnState != nil {
				c.OnState()
			}
			if active == nil {
				var err error
				active, err = c.openSocket(ctx, startReader)
				if err != nil {
					if ctx.Err() == nil {
						c.setStatus(Unavailable, "UDP unavailable. Press S to try again.")
					}
					continue
				}
				reads = active.results
			}
			if ctx.Err() != nil {
				return
			}
			if action == "subscribe" {
				active.maySubscribe = true
			}
			if err := c.write(active.conn, action); err != nil {
				c.setStatus(Unconfirmed, "UDP send failed. Press S or U to try again.")
				continue
			}
			pending = action
			timer = time.NewTimer(ackTimeout)
			timeout = timer.C
		case <-timeout:
			clearPending()
			c.setStatus(Unconfirmed, "No UDP acknowledgement. Press S or U to try again.")
		case read := <-reads:
			if ctx.Err() != nil {
				return
			}
			if read.err != nil {
				clearPending()
				c.closeSocket(active)
				active, reads = nil, nil
				c.handleSocketFailure()
				continue
			}
			if c.handleMessage(read.message, pending, active) {
				clearPending()
			}
		}
	}
}

// handleSocketFailure drops a command queued just as the reader stopped.
func (c *Client) handleSocketFailure() {
	c.mu.Lock()
	select {
	case <-c.commands:
	default:
	}
	c.state.Status = Unavailable
	c.state.Err = "UDP unavailable. Press S to try again."
	c.mu.Unlock()
	if c.OnState != nil {
		c.OnState()
	}
}

// handleMessage reports whether a control reply completed the pending action.
func (c *Client) handleMessage(msg message, pending string, active *socket) bool {
	switch msg.Type {
	case "subscribed":
		if pending == "subscribe" {
			c.setStatus(Subscribed, "")
			return true
		}
	case "unsubscribed":
		if pending == "unsubscribe" {
			active.maySubscribe = false
			c.setStatus(Unsubscribed, "")
			return true
		}
	case "error":
		if pending != "" {
			errText := "UDP request rejected. Press S or U to try again."
			if msg.Message == "invalid token" {
				errText = "UDP token rejected. Log in again."
			}
			c.setStatus(Unconfirmed, errText)
			return true
		}
	case "new_chapter":
		state := c.State()
		if state.Receives() && msg.MangaID != "" && msg.Chapter > 0 && c.OnEvent != nil {
			c.OnEvent(Event{MangaID: msg.MangaID, Title: msg.Title, Chapter: msg.Chapter, Revision: state.Revision})
		}
	}
	return false
}

// openSocket binds an ephemeral source port and filters datagrams by peer.
func (c *Client) openSocket(ctx context.Context, startReader func(func())) (*socket, error) {
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "udp", c.addr)
	if err != nil {
		return nil, err
	}
	readerCtx, stop := context.WithCancel(ctx)
	active := &socket{
		conn:       conn,
		results:    make(chan result, 16),
		stopReader: stop,
		readerDone: make(chan struct{}),
	}
	startReader(func() { active.read(readerCtx) })
	return active, nil
}

// read keeps packet boundaries and leaves state transitions to Run.
func (s *socket) read(ctx context.Context) {
	defer close(s.readerDone)
	buf := make([]byte, 64<<10)
	for {
		n, err := s.conn.Read(buf)
		var msg message
		if err == nil && (json.Unmarshal(buf[:n], &msg) != nil || msg.Type == "") {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case s.results <- result{message: msg, err: err}:
		}
		if err != nil {
			return
		}
	}
}

// closeSocket sends one best-effort unsubscribe before closing the source port.
func (c *Client) closeSocket(active *socket) {
	if active == nil {
		return
	}
	if active.maySubscribe {
		_ = c.write(active.conn, "unsubscribe")
	}
	active.stopReader()
	active.conn.Close()
	<-active.readerDone
}

func (c *Client) write(conn net.Conn, action string) error {
	data, err := json.Marshal(struct {
		Type  string `json:"type"`
		Token string `json:"token"`
	}{Type: action, Token: c.token})
	if err != nil {
		return err
	}
	if err := conn.SetWriteDeadline(time.Now().Add(writeTime)); err != nil {
		return err
	}
	_, err = conn.Write(data)
	return err
}

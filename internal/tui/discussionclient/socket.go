package discussionclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

type request struct {
	Type string `json:"type"`
	Room string `json:"room"`
	Text string `json:"text,omitempty"`
}

type response struct {
	Type    string    `json:"type"`
	Room    string    `json:"room"`
	User    string    `json:"user"`
	Text    string    `json:"text"`
	Unix    *int64    `json:"ts"`
	Message string    `json:"message"`
	Users   *[]string `json:"users"`
}

type transition struct {
	kind   commandKind
	room   string
	target string
}

// Run keeps a login connected until cancellation or a permanent handshake
// rejection. startWorker starts the socket reader through the TUI Guard.
func (c *Client) Run(ctx context.Context, startWorker func(func())) {
	address, err := url.Parse(c.url)
	if err != nil || (address.Scheme != "ws" && address.Scheme != "wss") || address.Host == "" || address.User != nil {
		c.setConnection(Disconnected, "Invalid WebSocket address", false, nil)
		<-ctx.Done()
		c.setConnection(Inactive, "", false, nil)
		return
	}
	backoff := c.timing.minBackoff
	for ctx.Err() == nil {
		c.setConnection(Connecting, "", false, nil)
		conn, res, err := c.dial(ctx)
		status := 0
		if res != nil {
			status = res.StatusCode
			_ = res.Body.Close()
		}
		if ctx.Err() != nil {
			if conn != nil {
				_ = conn.Close()
			}
			break
		}
		switch status {
		case http.StatusUnauthorized:
			c.setConnection(AuthFailed, "Discussion authentication failed. Log out and log in again.", false, nil)
			<-ctx.Done()
		case http.StatusForbidden, http.StatusNotFound, http.StatusNotImplemented:
			c.setConnection(Disconnected, fmt.Sprintf("WebSocket handshake refused (HTTP %d)", status), false, nil)
			<-ctx.Done()
		}
		if ctx.Err() != nil {
			break
		}

		// Network failures get a plain message; protocol failures keep their
		// reason because they point at a bug rather than at the network.
		message := "Can't reach the server."
		if err == nil {
			up := time.Now()
			err = c.runSocket(ctx, conn, startWorker)
			if time.Since(up) >= c.timing.stable {
				backoff = c.timing.minBackoff
			}
			message = "Lost connection to the server."
			if err != nil && !networkFailure(err) {
				message = "Discussion connection closed: " + err.Error()
			}
		} else if errors.Is(err, websocket.ErrBadHandshake) && status != 0 {
			message = fmt.Sprintf("WebSocket handshake failed (HTTP %d)", status)
		}
		if ctx.Err() != nil {
			break
		}
		c.setConnection(Disconnected, message, true, nil)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
		backoff = min(backoff*2, c.timing.maxBackoff)
	}
	c.setConnection(Inactive, "", false, nil)
}

// networkFailure reports whether err came from the connection itself rather
// than from this client rejecting what the server sent.
func networkFailure(err error) bool {
	var closeErr *websocket.CloseError
	var netErr net.Error
	return errors.As(err, &closeErr) || errors.As(err, &netErr) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// dial closes the raw connection on logout even if the peer is still
// withholding the HTTP upgrade response. After upgrade the socket worker
// installs its own cancellation callback.
func (c *Client) dial(ctx context.Context) (*websocket.Conn, *http.Response, error) {
	var stop func() bool
	network := net.Dialer{}
	dialer := websocket.Dialer{
		HandshakeTimeout: c.timing.dial,
		NetDialContext: func(dialCtx context.Context, networkName, addr string) (net.Conn, error) {
			conn, err := network.DialContext(dialCtx, networkName, addr)
			if err == nil {
				stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
			}
			return conn, err
		},
	}
	conn, res, err := dialer.DialContext(ctx, c.url, http.Header{
		"Authorization": []string{"Bearer " + c.token},
	})
	if stop != nil {
		stop()
	}
	return conn, res, err
}

// runSocket owns the writer and transition timer. The command queue belongs
// only to this socket, so no accepted command can migrate to a later dial.
func (c *Client) runSocket(ctx context.Context, conn *websocket.Conn, startWorker func(func())) error {
	commands := make(chan command, commandSize)
	incoming := make(chan response, incomingSize)
	readerDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	var readErr error
	startWorker(func() {
		defer close(readerDone)
		readErr = c.readSocket(ctx, conn, incoming)
		// A failed reader can no longer confirm writes or transitions.
		// Close immediately to interrupt any write already in progress.
		_ = conn.Close()
	})
	defer func() {
		stop()
		_ = conn.Close()
		<-readerDone
	}()

	c.setConnection(Connected, "", false, commands)
	var pending *transition
	timer := time.NewTimer(c.timing.transition)
	timer.Stop()
	defer timer.Stop()
	var timeout <-chan time.Time
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-readerDone:
			return readErr
		default:
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-readerDone:
			return readErr
		case <-timeout:
			return errors.New("room change was not confirmed")
		case cmd := <-commands:
			next, err := c.writeCommand(conn, cmd)
			if err != nil {
				if cmd.kind == sendChat {
					return fmt.Errorf("chat write failed: %w", err)
				}
				return fmt.Errorf("room change was not confirmed: %w", err)
			}
			if next != nil {
				pending = next
				timer.Reset(c.timing.transition)
				timeout = timer.C
			}
		case msg := <-incoming:
			confirmed, err := c.applyResponse(msg, pending)
			if err != nil {
				return err
			}
			if !confirmed {
				continue
			}
			timer.Stop()
			timeout = nil
			if pending.kind == leaveRoom && pending.target != "" {
				room := pending.target
				c.enterJoining(room)
				pending, err = c.writeCommand(conn, command{kind: joinRoom, target: room})
				if err != nil {
					return fmt.Errorf("room change was not confirmed: %w", err)
				}
				timer.Reset(c.timing.transition)
				timeout = timer.C
			} else {
				pending = nil
			}
		}
	}
}

func (c *Client) writeCommand(conn *websocket.Conn, cmd command) (*transition, error) {
	write := func(req request) error {
		if err := conn.SetWriteDeadline(time.Now().Add(c.timing.write)); err != nil {
			return err
		}
		return conn.WriteJSON(req)
	}
	switch cmd.kind {
	case sendChat:
		// Earlier accepted chat remains valid until the later leave is written.
		return nil, write(request{Type: "chat", Room: cmd.room, Text: cmd.text})
	case joinRoom:
		return &transition{kind: joinRoom, room: cmd.target}, write(request{Type: "join", Room: cmd.target})
	case leaveRoom:
		// K03 reads commands sequentially and queues application responses
		// under its hub lock. The second leave's private error proves both
		// that membership ended and that earlier queued events were read.
		req := request{Type: "leave", Room: cmd.room}
		if err := write(req); err != nil {
			return nil, err
		}
		return &transition{kind: leaveRoom, room: cmd.room, target: cmd.target}, write(req)
	default:
		return nil, errors.New("unknown discussion command")
	}
}

func (c *Client) enterJoining(room string) {
	c.mu.Lock()
	c.state.Membership, c.state.Room, c.state.Target = Joining, "", room
	c.mu.Unlock()
	c.notify()
}

// applyResponse only accepts a leave confirmation while the actor has an
// ordered pair of leaves in flight. A broadcast with the same username is
// never evidence of this client's departure.
func (c *Client) applyResponse(msg response, pending *transition) (bool, error) {
	c.mu.Lock()
	s := &c.state
	confirmed, changed := false, false
	var failure error
	switch {
	case msg.Type == "error":
		switch {
		case pending != nil && pending.kind == leaveRoom && msg.Message == "not a member of room "+pending.room:
			confirmed = true
			c.chatSinceBarrier = false
			if pending.target == "" {
				s.Membership, s.Room, s.Err = NoRoom, "", ""
				changed = true
			}
		case s.Membership == Joining || s.Membership == Leaving:
			failure = fmt.Errorf("room change was not confirmed: %s", msg.Message)
		case s.Membership == Joined && msg.Message == "not a member of room "+s.Room:
			failure = errors.New("room membership was lost")
		default:
			s.Err, changed = msg.Message, true
		}
	case pending != nil && pending.kind == joinRoom:
		if msg.Type != "joined" || msg.Room != pending.room || msg.User != c.username {
			failure = errors.New("unexpected event before room confirmation")
			break
		}
		// The header confirms this client's own join, so it is not listed.
		s.Membership, s.Room, s.Target, s.Err = Joined, msg.Room, "", ""
		s.DeliveryUncertain = false
		confirmed, changed = true, true
	case s.Membership == Joined && msg.Room == s.Room && msg.Type == "members":
		// Only the first list after joining is written to the chat; later
		// changes already show as joined and left lines.
		first := c.members == nil
		c.members = slices.Clone(*msg.Users)
		if first {
			c.appendLocked(Event{Type: "present", Room: msg.Room, Users: c.others(c.members)})
		}
		changed = true
	case s.Membership == Joined && msg.Room == s.Room:
		ev := Event{Type: msg.Type, Room: msg.Room, User: msg.User, Text: msg.Text}
		if msg.Unix != nil {
			ev.Unix = *msg.Unix
		}
		c.appendLocked(ev)
		changed = true
	}
	c.mu.Unlock()
	if changed {
		c.notify()
	}
	return confirmed, failure
}

// others is members without this client's own username.
func (c *Client) others(members []string) []string {
	out := make([]string, 0, len(members))
	for _, name := range members {
		if name != c.username {
			out = append(out, name)
		}
	}
	return out
}

func (c *Client) appendLocked(ev Event) {
	if len(c.events) == maxEvents {
		copy(c.events, c.events[1:])
		c.events = c.events[:maxEvents-1]
	}
	c.events = append(c.events, ev)
}

// readSocket owns read deadlines and handles the server's Ping even while F4
// is hidden. Overflow invalidates the socket instead of losing a room event.
func (c *Client) readSocket(ctx context.Context, conn *websocket.Conn, incoming chan<- response) error {
	conn.SetReadLimit(maxFrame)
	renew := func() error { return conn.SetReadDeadline(time.Now().Add(c.timing.read)) }
	if err := renew(); err != nil {
		return err
	}
	answer := conn.PingHandler()
	conn.SetPingHandler(func(data string) error {
		if err := renew(); err != nil {
			return err
		}
		return answer(data)
	})
	for ctx.Err() == nil {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		msg, err := decodeResponse(kind, data)
		if err != nil {
			return err
		}
		if err := renew(); err != nil {
			return err
		}
		select {
		case incoming <- msg:
		default:
			return errors.New("incoming discussion queue is full")
		}
	}
	return ctx.Err()
}

func decodeResponse(kind int, data []byte) (response, error) {
	data = bytes.Trim(data, " \t\r\n")
	var msg response
	if kind == websocket.TextMessage && utf8.Valid(data) && len(data) > 0 &&
		data[0] == '{' && json.Unmarshal(data, &msg) == nil {
		switch msg.Type {
		case "error":
			if msg.Message != "" && msg.Room == "" && msg.User == "" && msg.Text == "" && msg.Unix == nil && msg.Users == nil {
				return msg, nil
			}
		case "joined", "left":
			if ValidRoomID(msg.Room) && msg.User != "" && msg.Text == "" && msg.Unix == nil && msg.Message == "" && msg.Users == nil {
				return msg, nil
			}
		case "chat", "history":
			if ValidRoomID(msg.Room) && msg.User != "" && validChat(msg.Text) && msg.Unix != nil && msg.Message == "" && msg.Users == nil {
				return msg, nil
			}
		case "members":
			if ValidRoomID(msg.Room) && msg.User == "" && msg.Text == "" && msg.Unix == nil && msg.Message == "" &&
				msg.Users != nil && !slices.Contains(*msg.Users, "") {
				return msg, nil
			}
		}
	}
	return response{}, errors.New("malformed discussion event")
}

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/gorilla/websocket"
)

// event is one decoded server message and when the client read it.
type event struct {
	Type      string   `json:"type"`
	SessionID string   `json:"session_id"`
	MangaID   string   `json:"manga_id"`
	Chapter   int      `json:"chapter"`
	Version   int      `json:"version"`
	Message   string   `json:"message"`
	User      string   `json:"user"`
	Text      string   `json:"text"`
	Users     []string `json:"users"`
	at        time.Time
}

// await returns the first event on ch that matches, discarding others, or
// an error after timeout.
func await(ch <-chan event, timeout time.Duration, match func(event) bool) (event, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return event{}, errors.New("connection closed")
			}
			if match(ev) {
				return ev, nil
			}
		case <-deadline.C:
			return event{}, errors.New("timed out")
		}
	}
}

// tcpSession is one authenticated progress-sync connection whose lines are
// timestamped as they arrive.
type tcpSession struct {
	conn net.Conn
	id   string
	ev   chan event
}

func dialTCP(addr string, u user, timeout time.Duration) (*tcpSession, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	s := &tcpSession{conn: conn, ev: make(chan event, 64)}
	go func() {
		defer close(s.ev)
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			at := time.Now()
			var ev event
			if json.Unmarshal(sc.Bytes(), &ev) == nil {
				ev.at = at
				s.ev <- ev
			}
		}
	}()
	msg, _ := json.Marshal(map[string]string{"type": "auth", "token": u.Token})
	if _, err := conn.Write(append(msg, '\n')); err != nil {
		conn.Close()
		return nil, err
	}
	ev, err := await(s.ev, timeout, func(e event) bool { return e.Type == "auth_ok" || e.Type == "auth_error" })
	if err == nil && ev.Type != "auth_ok" {
		err = fmt.Errorf("auth: %s", ev.Message)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	s.id = ev.SessionID
	return s, nil
}

// benchTCP opens two sync sessions of one user, A and B, and saves progress
// as A (X-Session-ID set, so A is skipped). It times each PUT until B reads
// the progress_updated with the new version, and counts pushes echoed to A.
func benchTCP(ctx context.Context, h *httpClient, addr string, u user, m manga, o opts) (delivery, error) {
	d := delivery{name: "TCP progress sync", trigger: "PUT /api/library/:id/progress"}
	var entry struct {
		Entry struct {
			Version       int `json:"version"`
			TotalChapters int `json:"total_chapters"`
		} `json:"entry"`
	}
	add := map[string]string{"manga_id": m.ID, "status": "reading"}
	if _, err := h.do(ctx, http.MethodPost, "/api/library", u.Token, add, &entry, nil); err != nil {
		return d, err
	}
	a, err := dialTCP(addr, u, o.timeout)
	if err != nil {
		return d, fmt.Errorf("session A: %w", err)
	}
	defer a.conn.Close()
	b, err := dialTCP(addr, u, o.timeout)
	if err != nil {
		return d, fmt.Errorf("session B: %w", err)
	}
	defer b.conn.Close()

	hdr := http.Header{"X-Session-Id": {a.id}}
	path := "/api/library/" + url.PathEscape(m.ID) + "/progress"
	version := entry.Entry.Version
	total := max(entry.Entry.TotalChapters, 1)
	for i := range o.roundTrips {
		in := map[string]any{"current_chapter": 1 + i%total, "status": "reading"}
		t0 := time.Now()
		if _, err := h.do(ctx, http.MethodPut, path, u.Token, in, nil, hdr); err != nil {
			return d, err
		}
		d.request = append(d.request, time.Since(t0))
		version++
		want := version
		ev, err := await(b.ev, o.timeout, func(e event) bool {
			return e.Type == "progress_updated" && e.MangaID == m.ID && e.Version >= want
		})
		if err != nil {
			d.lost++
			continue
		}
		d.latency = append(d.latency, ev.at.Sub(t0))
	}
	echoed := 0
	for len(a.ev) > 0 {
		if (<-a.ev).Type == "progress_updated" {
			echoed++
		}
	}
	d.extra = fmt.Sprintf("pushes received by the originating session (should be 0): %d", echoed)
	return d, nil
}

// benchUDP subscribes one socket for u and releases a chapter of mangaID per
// round trip, timing each release until the new_chapter datagram arrives.
func benchUDP(ctx context.Context, addr string, u user, rel *releaser, mangaID string, o opts) (delivery, error) {
	d := delivery{name: "UDP notification", trigger: "POST /api/admin/manga/:id/release"}
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return d, err
	}
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		return d, err
	}
	defer conn.Close()
	evs := make(chan event, 64)
	go func() {
		defer close(evs)
		buf := make([]byte, 64<<10)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				continue // ICMP refusals surface as read errors on a connected socket
			}
			at := time.Now()
			var ev event
			if json.Unmarshal(buf[:n], &ev) == nil {
				ev.at = at
				evs <- ev
			}
		}
	}()
	send := func(typ string) error {
		msg, _ := json.Marshal(map[string]string{"type": typ, "token": u.Token})
		_, err := conn.Write(msg)
		return err
	}
	if err := send("subscribe"); err != nil {
		return d, err
	}
	if _, err := await(evs, o.timeout, func(e event) bool { return e.Type == "subscribed" }); err != nil {
		return d, fmt.Errorf("subscribe: %w", err)
	}
	defer send("unsubscribe")

	for range o.roundTrips {
		t0 := time.Now()
		total, err := rel.release(ctx, mangaID)
		if err != nil {
			return d, err
		}
		d.request = append(d.request, time.Since(t0))
		ev, err := await(evs, o.timeout, func(e event) bool {
			return e.Type == "new_chapter" && e.MangaID == mangaID && e.Chapter == total
		})
		if err != nil {
			d.lost++
			continue
		}
		d.latency = append(d.latency, ev.at.Sub(t0))
	}
	return d, nil
}

// wsConn is one discussion connection whose messages are timestamped as
// they arrive. Only the benchmark goroutine writes to it.
type wsConn struct {
	c  *websocket.Conn
	ev chan event
}

func dialWS(ctx context.Context, wsURL string, u user) (*wsConn, error) {
	hdr := http.Header{"Authorization": {"Bearer " + u.Token}}
	c, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, hdr)
	if err != nil {
		return nil, err
	}
	w := &wsConn{c: c, ev: make(chan event, 1024)}
	go func() {
		defer close(w.ev)
		for {
			_, b, err := c.ReadMessage()
			if err != nil {
				return
			}
			at := time.Now()
			var ev event
			if json.Unmarshal(b, &ev) == nil {
				ev.at = at
				select {
				case w.ev <- ev:
				default: // nobody waits on this connection; drop
				}
			}
		}
	}()
	return w, nil
}

func (w *wsConn) send(v any) error { return w.c.WriteJSON(v) }

// benchWS joins two users to a fresh room and times each chat sent by the
// first until the second reads it.
func benchWS(ctx context.Context, wsURL string, alice, bob user, room string, o opts) (delivery, error) {
	d := delivery{name: "WebSocket chat", trigger: "chat message (client send)"}
	a, err := dialWS(ctx, wsURL, alice)
	if err != nil {
		return d, fmt.Errorf("dial %s: %w", alice.Username, err)
	}
	defer a.c.Close()
	b, err := dialWS(ctx, wsURL, bob)
	if err != nil {
		return d, fmt.Errorf("dial %s: %w", bob.Username, err)
	}
	defer b.c.Close()

	join := map[string]string{"type": "join", "room": room}
	if err := a.send(join); err != nil {
		return d, err
	}
	if _, err := await(a.ev, o.timeout, func(e event) bool { return e.Type == "members" }); err != nil {
		return d, fmt.Errorf("join as %s: %w", alice.Username, err)
	}
	if err := b.send(join); err != nil {
		return d, err
	}
	both := func(e event) bool {
		return e.Type == "members" && slices.Contains(e.Users, alice.Username) && slices.Contains(e.Users, bob.Username)
	}
	if _, err := await(b.ev, o.timeout, both); err != nil {
		return d, fmt.Errorf("join as %s: %w", bob.Username, err)
	}

	for i := range o.roundTrips {
		text := fmt.Sprintf("bench %d", i)
		t0 := time.Now()
		if err := a.send(map[string]string{"type": "chat", "room": room, "text": text}); err != nil {
			return d, err
		}
		ev, err := await(b.ev, o.timeout, func(e event) bool { return e.Type == "chat" && e.Text == text })
		if err != nil {
			d.lost++
			continue
		}
		d.latency = append(d.latency, ev.at.Sub(t0))
	}
	return d, nil
}

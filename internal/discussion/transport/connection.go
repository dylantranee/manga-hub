package transport

import (
	"errors"
	"log/slog"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dylantranee/manga-hub/internal/discussion/app"
	"github.com/dylantranee/manga-hub/internal/discussion/domain"
	"github.com/gorilla/websocket"
)

// outboundBuffer leaves room for a join's history replay (up to
// domain.HistorySize events plus joined and members) on top of live traffic.
const outboundBuffer = 128

type timing struct {
	handshake time.Duration
	write     time.Duration
	ping      time.Duration
	pong      time.Duration
}

func defaultTiming() timing {
	return timing{handshake: 5 * time.Second, write: 5 * time.Second, ping: 20 * time.Second, pong: 60 * time.Second}
}

// peer owns one WebSocket and its outgoing queue. The handler reads, and
// writeLoop alone writes application messages and sets the write deadline.
type peer struct {
	conn *websocket.Conn
	out  chan domain.Event
	done chan struct{}
	once sync.Once
}

func newPeer(conn *websocket.Conn) *peer {
	return &peer{conn: conn, out: make(chan domain.Event, outboundBuffer), done: make(chan struct{})}
}

// TrySend queues an event without waiting for the writer or the network.
func (p *peer) TrySend(ev domain.Event) bool {
	select {
	case <-p.done:
		return false
	default:
	}
	select {
	case p.out <- ev:
		return true
	default:
		return false
	}
}

// Stop closes the socket to wake both loops. The outbound channel stays open
// because the hub may be enqueuing while the socket is being stopped.
func (p *peer) Stop() {
	p.once.Do(func() {
		close(p.done)
		_ = p.conn.Close()
	})
}

// readLoop also processes control frames. A Pong renews the read deadline,
// so an idle but responsive connection can stay in its rooms.
func (p *peer) readLoop(hub *app.Hub, id domain.ConnectionID, limits timing) error {
	p.conn.SetReadLimit(maxMessageSize)
	if err := p.conn.SetReadDeadline(time.Now().Add(limits.pong)); err != nil {
		return err
	}
	p.conn.SetPongHandler(func(string) error {
		return p.conn.SetReadDeadline(time.Now().Add(limits.pong))
	})
	for {
		kind, data, err := p.conn.ReadMessage()
		if err != nil {
			return err
		}
		// A stopped socket can still have a complete message buffered.
		select {
		case <-p.done:
			return nil
		default:
		}
		if kind != websocket.TextMessage {
			hub.Reject(id, "expected a text message")
			continue
		}
		if !utf8.Valid(data) {
			// Invalid text encoding fails the connection (RFC 6455 §8.1).
			// Gorilla allows this bounded control write alongside writeLoop.
			const reason = "invalid UTF-8 text message"
			payload := websocket.FormatCloseMessage(websocket.CloseInvalidFramePayloadData, reason)
			_ = p.conn.WriteControl(websocket.CloseMessage, payload, time.Now().Add(limits.write))
			return errors.New(reason)
		}
		req, err := decodeRequest(data)
		if err != nil {
			hub.Reject(id, err.Error())
			continue
		}
		switch req.Type {
		case "join":
			hub.Join(id, req.Room)
		case "leave":
			hub.Leave(id, req.Room)
		case "chat":
			hub.Chat(id, req.Room, req.Text)
		}
	}
}

// writeLoop stops the connection on a failed write so the handler's reader
// wakes and unregisters the peer. The handler joins this loop at cleanup.
func (p *peer) writeLoop(id domain.ConnectionID, limits timing, log *slog.Logger) {
	defer p.Stop()
	ping := time.NewTicker(limits.ping)
	defer ping.Stop()

	for {
		select {
		case <-p.done:
			return
		default:
		}
		// Check for a due Ping before consuming another queued event.
		select {
		case <-ping.C:
			if !p.sendPing(id, limits.write, log) {
				return
			}
			continue
		default:
		}
		select {
		case <-p.done:
			return
		case <-ping.C:
			if !p.sendPing(id, limits.write, log) {
				return
			}
		case ev := <-p.out:
			err := p.conn.SetWriteDeadline(time.Now().Add(limits.write))
			if err == nil {
				err = p.conn.WriteJSON(encodeEvent(ev))
			}
			if err != nil {
				log.Debug("discussion write failed", "connection_id", id, "err", err)
				return
			}
		}
	}
}

func (p *peer) sendPing(id domain.ConnectionID, write time.Duration, log *slog.Logger) bool {
	if err := p.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(write)); err != nil {
		log.Debug("discussion ping failed", "connection_id", id, "err", err)
		return false
	}
	return true
}

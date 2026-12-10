package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"github.com/dylantranee/manga-hub/internal/discussion/domain"
)

const (
	maxMessageSize = 32 << 10
	maxTextSize    = 4 << 10
	maxRoomSize    = 64
)

type request struct {
	Type string `json:"type"`
	Room string `json:"room"`
	Text string `json:"text"`
}

type response struct {
	Type    string `json:"type"`
	Room    string `json:"room,omitempty"`
	User    string `json:"user,omitempty"`
	Text    string `json:"text,omitempty"`
	Unix    *int64 `json:"ts,omitempty"`
	Message string `json:"message,omitempty"`
}

// decodeRequest validates one complete text message before it reaches the hub.
// The object check rejects null, which Go would otherwise decode into an empty struct.
func decodeRequest(data []byte) (request, error) {
	var req request
	data = bytes.Trim(data, " \t\r\n")
	if len(data) == 0 || data[0] != '{' || json.Unmarshal(data, &req) != nil {
		return req, errors.New("expected one JSON object")
	}
	switch req.Type {
	case "join", "leave", "chat":
	default:
		return req, errors.New("unsupported message type")
	}
	if strings.ContainsFunc(req.Room, unicode.IsControl) {
		return req, errors.New("invalid room name")
	}
	req.Room = strings.TrimSpace(req.Room)
	if req.Room == "" || len(req.Room) > maxRoomSize {
		return req, errors.New("invalid room name")
	}
	if req.Type == "chat" && (strings.TrimSpace(req.Text) == "" || len(req.Text) > maxTextSize) {
		return req, errors.New("invalid chat text")
	}
	return req, nil
}

// encodeEvent adds the timestamp field only to chat events, including a
// timestamp of zero if the server clock is at the Unix epoch.
func encodeEvent(ev domain.Event) response {
	msg := response{Type: ev.Type, Room: ev.Room, User: ev.User, Text: ev.Text, Message: ev.Message}
	if ev.Type == "chat" {
		msg.Unix = &ev.Unix
	}
	return msg
}

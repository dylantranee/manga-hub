package transport

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/dylantranee/manga-hub/internal/discussion/domain"
)

const maxMessageSize = 32 << 10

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
	room, err := domain.ParseRoom(req.Room)
	if err != nil {
		return req, err
	}
	req.Room = room
	if req.Type == "chat" {
		if err := domain.ValidateText(req.Text); err != nil {
			return req, err
		}
	}
	return req, nil
}

// encodeEvent adds the timestamp field only to chat events, including a
// timestamp of zero if the server clock is at the Unix epoch.
func encodeEvent(ev domain.Event) response {
	msg := response{Type: string(ev.Type), Room: ev.Room, User: ev.User, Text: ev.Text, Message: ev.Message}
	if ev.Type == domain.EventChat {
		unix := ev.At.Unix()
		msg.Unix = &unix
	}
	return msg
}

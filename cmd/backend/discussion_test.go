package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	identitydomain "github.com/dylantranee/manga-hub/internal/identity/domain"
	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	identitytransport "github.com/dylantranee/manga-hub/internal/identity/transport"
	"github.com/dylantranee/manga-hub/internal/platform/sqlite"
)

type wsEvent struct {
	Type  string    `json:"type"`
	Room  string    `json:"room"`
	User  string    `json:"user"`
	Text  string    `json:"text"`
	Unix  *int64    `json:"ts"`
	Users *[]string `json:"users"`
}

// runDiscussion starts the production discussion server on the database at
// path and returns its WebSocket URL and a function that stops the "backend".
func runDiscussion(t *testing.T, path string, tokens *identityinfra.TokenService) (string, func()) {
	t.Helper()
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	server, err := newDiscussion(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	server.RegisterRoutes(r, identitytransport.RequireUser(tokens))
	httpServer := httptest.NewServer(r)
	stop := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			t.Error(err)
		}
		httpServer.Close()
		db.Close()
	}
	return "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws", stop
}

func dialAs(t *testing.T, url string, tokens *identityinfra.TokenService, user string) *websocket.Conn {
	t.Helper()
	token, err := tokens.Issue(identitydomain.Claims{UserID: "id_" + user, Username: user})
	if err != nil {
		t.Fatal(err)
	}
	conn, res, err := websocket.DefaultDialer.DialContext(t.Context(), url, http.Header{"Authorization": {"Bearer " + token}})
	if res != nil {
		res.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func exchange(t *testing.T, conn *websocket.Conn, request string, replies int) []wsEvent {
	t.Helper()
	if err := conn.WriteMessage(websocket.TextMessage, []byte(request)); err != nil {
		t.Fatal(err)
	}
	out := make([]wsEvent, replies)
	for i := range out {
		if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := conn.ReadJSON(&out[i]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestDiscussionHistorySurvivesBackendRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backend.db")
	tokens := identityinfra.NewTokenService([]byte("test-secret"), time.Hour)

	url, stop := runDiscussion(t, path, tokens)
	alice := dialAs(t, url, tokens, "alice")
	exchange(t, alice, `{"type":"join","room":"general"}`, 2)
	exchange(t, alice, `{"type":"chat","room":"general","text":"before restart"}`, 1)
	stop()

	url, stop = runDiscussion(t, path, tokens)
	defer stop()
	bob := dialAs(t, url, tokens, "bob")
	got := exchange(t, bob, `{"type":"join","room":"general"}`, 3)
	if got[0].Type != "joined" || got[0].User != "bob" {
		t.Fatalf("first event = %+v, want bob joined", got[0])
	}
	if h := got[1]; h.Type != "history" || h.Room != "general" || h.User != "alice" || h.Text != "before restart" || h.Unix == nil {
		t.Fatalf("history = %+v", h)
	}
	if m := got[2]; m.Type != "members" || m.Users == nil || len(*m.Users) != 1 || (*m.Users)[0] != "bob" {
		t.Fatalf("members = %+v, want [bob]", m)
	}
}

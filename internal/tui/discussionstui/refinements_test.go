package discussionstui_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	identityinfra "github.com/dylantranee/manga-hub/internal/identity/infra"
	"github.com/dylantranee/manga-hub/internal/tui/api"
	"github.com/dylantranee/manga-hub/internal/tui/discussionclient"
)

func TestF4GeneralRemainsVisibleWhileMangaScrolls(t *testing.T) {
	httpURL, wsURL, tokens := fixture(t, func(c *gin.Context) {
		manga := make([]api.Manga, 20)
		for i := range manga {
			manga[i] = api.Manga{ID: fmt.Sprintf("manga-%02d", i), Title: fmt.Sprintf("Manga %02d", i)}
		}
		c.JSON(http.StatusOK, gin.H{"manga": manga})
	})
	ui := makeTerminalSize(t, httpURL, wsURL, 100, 18)
	ui.login(t, tokens, "alice")
	ui.key(tcell.KeyF4)
	ui.see(t, "WS: Connected")
	ui.see(t, "20 manga rooms")
	ui.see(t, "General")
	ui.key(tcell.KeyEnd)
	scrolled := ui.see(t, "Manga 19")
	if !strings.Contains(scrolled, "General") || strings.Contains(scrolled, "Manga 00") {
		t.Fatalf("expected General fixed above the scrolled manga: %s", scrolled)
	}
	ui.key(tcell.KeyEnter)
	ui.see(t, "# Manga 19")
	if state := ui.screen.WSState(); state.Room != "manga-19" || state.Membership != discussionclient.Joined {
		t.Fatalf("wrong room selected after scrolling: %+v", state)
	}
}

func TestF4ChatViewportAndDraftWhileReadingOlderMessages(t *testing.T) {
	httpURL, wsURL, tokens := fixture(t, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"manga": []api.Manga{}})
	})
	bob := peer(t, wsURL, issue(t, tokens, "bob"))
	transmit(t, bob, "join", "general", "")
	read(t, bob)
	ui := makeTerminal(t, httpURL, wsURL)
	ui.login(t, tokens, "alice")
	ui.key(tcell.KeyF4)
	ui.see(t, "WS: Connected")
	ui.key(tcell.KeyEnter)
	ui.see(t, "# General · Joined")
	read(t, bob)
	ui.key(tcell.KeyBacktab)
	ui.typeText("draft survives scrolling")
	ui.see(t, "draft survives scrolling")

	for i := range 60 {
		text := fmt.Sprintf("history-%03d", i)
		transmit(t, bob, "chat", "general", text)
		read(t, bob)
		if i%5 == 4 {
			ui.see(t, text)
		}
	}
	ui.key(tcell.KeyPgUp)
	ui.key(tcell.KeyPgUp)
	older := ui.see(t, "history-000")
	if strings.Contains(older, "history-059") {
		t.Fatal("Page Up did not move away from the latest chat")
	}
	ui.key(tcell.KeyPgDn)
	down := ui.see(t, "history-030")
	if strings.Contains(down, "history-000") {
		t.Fatal("Page Down left the viewport at its first page")
	}
	// Move focus from the draft to the chat without scrolling. A redraw
	// barrier after dispatch ensures the new event was rendered off-screen.
	ui.key(tcell.KeyBacktab)
	ui.do(t, func() {})
	calls := ui.updates.calls.Load()
	transmit(t, bob, "chat", "general", "latest-after-scroll")
	read(t, bob)
	until(t, "incoming chat redraw", func() bool { return ui.updates.calls.Load() > calls })
	ui.do(t, func() {})
	ui.do(t, func() {})
	held := ui.visible()
	if !strings.Contains(held, "history-030") || strings.Contains(held, "latest-after-scroll") ||
		!strings.Contains(held, "draft survives scrolling") {
		t.Fatal("incoming chat moved the viewport or changed the draft")
	}
	ui.key(tcell.KeyEnd)
	latest := ui.see(t, "latest-after-scroll")
	if strings.Contains(latest, "history-030") {
		t.Fatal("End did not return to the latest page")
	}
	ui.key(tcell.KeyTab)
	ui.key(tcell.KeyEnter)
	if msg := read(t, bob); msg["text"] != "draft survives scrolling" {
		t.Fatalf("focus or draft was not preserved during scrolling: %+v", msg)
	}
}

func TestF4WSStateConcurrentLifecycle(t *testing.T) {
	tokens := identityinfra.NewTokenService([]byte("discussion-status-race"), uiWait)
	sockets := make(chan *websocket.Conn, 4)
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws" {
			_ = json.NewEncoder(w).Encode(map[string][]api.Manga{"manga": {}})
			return
		}
		if conn, err := upgrader.Upgrade(w, r, nil); err == nil {
			sockets <- conn
		}
	}))
	t.Cleanup(server.Close)
	ui := makeTerminal(t, server.URL, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws")
	stop := make(chan struct{})
	done := make(chan struct{})
	var reads atomic.Int64
	var invalid atomic.Bool
	var sawDisconnect atomic.Bool
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			state := ui.screen.WSState()
			if state.Connection == discussionclient.Disconnected && state.SocketGen > 0 {
				sawDisconnect.Store(true)
			}
			if (state.Membership == discussionclient.Joined && (state.Connection != discussionclient.Connected || state.Room == "")) ||
				(state.Connection == discussionclient.Inactive && (state.Room != "" || state.Membership != discussionclient.NoRoom)) {
				invalid.Store(true)
			}
			reads.Add(1)
			runtime.Gosched()
		}
	}()
	t.Cleanup(func() {
		close(stop)
		waitValue(t, done)
		if invalid.Load() || reads.Load() < 2 {
			t.Error("concurrent reads saw an invalid state or did not run")
		}
	})

	ui.login(t, tokens, "alice")
	first := waitValue(t, sockets)
	t.Cleanup(func() { first.Close() })
	ui.key(tcell.KeyF4)
	ui.see(t, "WS: Connected")
	fresh := ui.screen.WSState()
	if fresh.Membership != discussionclient.NoRoom {
		t.Fatalf("connected socket began in a room: %+v", fresh)
	}
	ui.key(tcell.KeyEnter)
	if msg := read(t, first); msg["type"] != "join" {
		t.Fatalf("first command = %+v", msg)
	}
	check(t, first.WriteJSON(map[string]string{"type": "joined", "room": "general", "user": "alice"}))
	ui.see(t, "# General · Joined")
	check(t, first.Close())
	until(t, "concurrent reader sees disconnect", sawDisconnect.Load)
	second := waitValue(t, sockets)
	t.Cleanup(func() { second.Close() })
	until(t, "replacement socket", func() bool {
		st := ui.screen.WSState()
		return st.Connection == discussionclient.Connected && st.SocketGen > fresh.SocketGen
	})
	if st := ui.screen.WSState(); st.Membership != discussionclient.NoRoom || st.Room != "" {
		t.Fatalf("replacement socket retained membership: %+v", st)
	}
	ui.key(tcell.KeyF10)
	ui.see(t, "Login screen")
	if st := ui.screen.WSState(); st.Connection != discussionclient.Inactive || st.SocketGen != 0 {
		t.Fatalf("old login state remained visible: %+v", st)
	}
}

func TestF4RefineHintOnlyWhenResultsWereCutOff(t *testing.T) {
	for _, tc := range []struct {
		name    string
		matches int
		rooms   string
		hint    bool
	}{
		{"exactly a page", 20, "20 manga rooms", false},
		{"more than a page", 25, "20 manga rooms", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var limit atomic.Value
			limit.Store("")
			httpURL, wsURL, tokens := fixture(t, func(c *gin.Context) {
				limit.Store(c.Query("limit"))
				n := tc.matches
				if l, err := strconv.Atoi(c.Query("limit")); err == nil && l < n {
					n = l
				}
				manga := make([]api.Manga, n)
				for i := range manga {
					manga[i] = api.Manga{ID: fmt.Sprintf("manga-%02d", i), Title: fmt.Sprintf("Manga %02d", i)}
				}
				c.JSON(http.StatusOK, gin.H{"manga": manga})
			})
			ui := makeTerminal(t, httpURL, wsURL)
			ui.login(t, tokens, "alice")
			ui.key(tcell.KeyF4)
			got := ui.see(t, tc.rooms)
			if strings.Contains(got, "Refine search") != tc.hint {
				t.Fatalf("Refine search hint = %v, want %v: %s", !tc.hint, tc.hint, got)
			}
			if strings.Contains(got, "Manga 20") {
				t.Fatal("showed a 21st manga room")
			}
			if l := limit.Load(); l != "21" {
				t.Fatalf("search limit = %q, want 21", l)
			}
		})
	}
}

package discussionstui

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui/discussionclient"
)

func (s *Screen) build() {
	// Keep General and both category labels visible while manga rows scroll.
	// ↑ on the first room wraps to the last and ↓ on the last to the first.
	s.rooms = tview.NewTable().SetFixed(3, 0).SetSelectable(true, false).SetWrapSelection(true, false)
	s.rooms.SetFocusFunc(func() { s.listFocused = true; s.paintRooms() })
	s.rooms.SetBlurFunc(func() { s.listFocused = false; s.paintRooms() })
	s.rooms.SetSelectedFunc(func(row, _ int) {
		if choice, ok := s.rows[row]; ok {
			s.perform(func(c *discussionclient.Client) error { return c.Join(choice.id) }, false)
		}
	})
	s.query = tview.NewInputField().SetLabel("Search: ")
	s.query.SetChangedFunc(func(string) {
		if !s.resetting {
			s.cancelCatalogSearch()
			s.catalog.SetText("Enter to search manga")
		}
	})
	s.query.SetDoneFunc(func(key tcell.Key) {
		if key == tcell.KeyEnter {
			s.search()
		}
	})
	s.catalog = tview.NewTextView()
	left := tview.NewFlex().SetDirection(tview.FlexRow)
	left.SetBorder(true).SetTitle(" Rooms ")
	left.AddItem(s.query, 1, 0, false).
		AddItem(s.catalog, 1, 0, false).
		AddItem(s.rooms, 0, 1, true)

	s.room = tview.NewTextView()
	s.history = tview.NewTextView().SetDynamicColors(true).SetScrollable(true).SetWordWrap(true)
	s.feedback = tview.NewTextView().SetDynamicColors(true)
	s.draft = tview.NewInputField().SetLabel("Message: ")
	s.draft.SetDoneFunc(func(key tcell.Key) {
		if key == tcell.KeyEnter {
			s.perform(func(c *discussionclient.Client) error { return c.Send(s.draft.GetText()) }, true)
		}
	})
	right := tview.NewFlex().SetDirection(tview.FlexRow)
	right.SetBorder(true).SetTitle(" Chat ")
	right.AddItem(s.room, 1, 0, false).
		AddItem(s.history, 0, 1, true).
		AddItem(s.feedback, 1, 0, false).
		AddItem(s.draft, 1, 0, false)

	panels := tview.NewFlex().AddItem(collapsingLine{left, s.catalog}, 0, 1, true).AddItem(right, 0, 2, false)
	help := tview.NewTextView().SetDynamicColors(true).
		SetText("[yellow]Enter[-] Join/Send   [yellow]Tab[-] Next box   [yellow]↑/↓[-] Move/Scroll   [yellow]Ctrl+L[-] Leave")
	s.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(panels, 0, 1, true).
		AddItem(help, 1, 0, false)
	s.root.SetBorder(true).SetTitle(" Live Discussion ")
	s.root.SetInputCapture(s.handleKey)
	// Tab follows the screen: search box, room list, chat, message.
	s.focusable = []tview.Primitive{s.query, s.rooms, s.history, s.draft}
}

func (s *Screen) render(snap discussionclient.Snapshot) {
	st := snap.State

	room := "Choose a room and press Enter"
	switch st.Membership {
	case discussionclient.Joining:
		room = "Joining " + s.title(st.Target) + "…"
	case discussionclient.Joined:
		room = "# " + s.title(st.Room)
	case discussionclient.Leaving:
		room = "Leaving " + s.title(st.Room) + "…"
	}
	s.room.SetText(displayText(room))
	s.draft.SetDisabled(st.Membership != discussionclient.Joined)

	joined := ""
	if st.Membership == discussionclient.Joined {
		joined = st.Room
	}
	if joined != s.joined {
		s.joined = joined
		s.paintRooms()
	}
	// Focus follows the task: a confirmed join started from the list moves
	// to the message box, and leaving moves from the chat back to the list.
	if st.Membership == discussionclient.Joined && st.RoomGen != s.joinFocus {
		s.joinFocus = st.RoomGen
		if s.rooms.HasFocus() {
			s.focus(s.draft)
		}
	}
	if st.Membership == discussionclient.NoRoom && (s.draft.HasFocus() || s.history.HasFocus()) {
		s.focus(s.rooms)
	}
	s.renderFeedback(st)
	s.renderHistory(snap.Events)
}

// connectionStatus is one sentence about the connection, or "" when it is
// healthy.
func connectionStatus(st discussionclient.State) string {
	var parts []string
	switch st.Connection {
	case discussionclient.Inactive, discussionclient.Connected:
	case discussionclient.Connecting:
		parts = append(parts, "Connecting…")
	default:
		reason := st.Err
		if reason == "" {
			reason = string(st.Connection)
		}
		parts = append(parts, sentence(reason))
		if st.Retry {
			parts = append(parts, "Retrying.")
		}
	}
	if st.DeliveryUncertain {
		parts = append(parts, "Recent messages may not have arrived.")
	}
	return strings.Join(parts, " ")
}

func sentence(text string) string {
	if text == "" || strings.HasSuffix(text, ".") {
		return text
	}
	return text + "."
}

// renderFeedback writes the one red line above Message. While the socket is
// down it explains why; otherwise it shows problems with the user's actions,
// or the warning that recent chat may not have arrived.
func (s *Screen) renderFeedback(st discussionclient.State) {
	message := connectionStatus(st)
	if st.Connection == discussionclient.Connected {
		if st.Err != "" {
			message = st.Err
		}
		if s.localErr != "" {
			message = s.localErr
		}
	}
	s.feedback.SetText("[red]" + tview.Escape(displayText(message)) + "[-]")
}

func (s *Screen) renderHistory(events []discussionclient.Event) {
	now := time.Now()
	var out strings.Builder
	for i, ev := range events {
		if i > 0 {
			out.WriteByte('\n')
		}
		user := tview.Escape(displayText(ev.User))
		switch ev.Type {
		case "chat", "history":
			// Replayed history looks like live chat; the presence line after
			// it marks where the replay ends.
			fmt.Fprintf(&out, "%s %s: %s", tview.Escape("["+stamp(ev.Unix, now)+"]"), user, tview.Escape(displayText(ev.Text)))
		case "joined", "left":
			fmt.Fprintf(&out, "[yellow]-- %s %s the room --[-]", user, ev.Type)
		case "present":
			fmt.Fprintf(&out, "[yellow]-- %s --[-]", present(ev.Users))
		}
	}
	text := out.String()
	if text == s.rendered {
		return
	}
	s.rendered = text
	row, col := s.history.GetScrollOffset()
	s.history.SetText(text)
	if s.follow {
		s.history.ScrollToEnd()
	} else {
		s.history.ScrollTo(row, col)
	}
}

// present says who else is in the room as a sentence.
func present(users []string) string {
	names := make([]string, len(users))
	for i, name := range users {
		names[i] = tview.Escape(displayText(name))
	}
	switch len(names) {
	case 0:
		return "No one else is here"
	case 1:
		return names[0] + " is here"
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1] + " are here"
	}
}

// stamp shows the time for today's messages and adds the date for older ones.
func stamp(unix int64, now time.Time) string {
	at := time.Unix(unix, 0).Local()
	if y, m, d := at.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return at.Format("15:04")
	}
	return at.Format("Jan 2 15:04")
}

// displayText makes a server string safe to use on a single terminal line.
// Each dynamic-color widget also escapes it before inserting it into markup.
func displayText(text string) string {
	return strings.Map(func(ch rune) rune {
		switch ch {
		case '\r', '\n', '\t':
			return ' '
		default:
			if unicode.IsControl(ch) {
				return -1
			}
			return ch
		}
	}, text)
}

// collapsingLine is a Flex that gives line no row while it is empty, so the
// room list starts right under the search box. It resizes while drawing, on
// the UI goroutine.
type collapsingLine struct {
	*tview.Flex
	line *tview.TextView
}

func (f collapsingLine) Draw(screen tcell.Screen) {
	height := 0
	if f.line.GetText(true) != "" {
		height = 1
	}
	f.ResizeItem(f.line, height, 0)
	f.Flex.Draw(screen)
}

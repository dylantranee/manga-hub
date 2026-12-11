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
	s.rooms = tview.NewTable().SetFixed(3, 0).SetSelectable(true, false)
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

	s.connection = tview.NewTextView()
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

	panels := tview.NewFlex().AddItem(left, 0, 1, true).AddItem(right, 0, 2, false)
	help := tview.NewTextView().SetDynamicColors(true).
		SetText("[yellow]Tab/Shift+Tab[-] Focus  [yellow]Enter[-] Search/Join/Send  [yellow]Ctrl+L[-] Leave  [yellow]PgUp/PgDn[-] Scroll  [yellow]End[-] Latest")
	s.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(s.connection, 1, 0, false).
		AddItem(panels, 0, 1, true).
		AddItem(help, 1, 0, false)
	s.root.SetBorder(true).SetTitle(" Live Discussion ")
	s.root.SetInputCapture(s.handleKey)
	s.focusable = []tview.Primitive{s.rooms, s.query, s.history, s.draft}
}

func (s *Screen) render(snap discussionclient.Snapshot) {
	st := snap.State
	parts := []string{"WS: " + string(st.Connection)}
	if st.Retry {
		parts = append(parts, "Retrying")
	}
	if st.DeliveryUncertain {
		parts = append(parts, "Recent messages may not have arrived")
	}
	s.connection.SetText(strings.Join(parts, ". "))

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
	s.renderFeedback(st)
	s.renderHistory(snap.Events)
}

func (s *Screen) renderFeedback(st discussionclient.State) {
	message := st.Err
	if s.localErr != "" {
		message = s.localErr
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
		case "chat":
			fmt.Fprintf(&out, "%s %s: %s", tview.Escape("["+stamp(ev.Unix, now)+"]"), user, tview.Escape(displayText(ev.Text)))
		case "history":
			// Messages sent before this client joined are dimmed.
			fmt.Fprintf(&out, "[gray]%s %s: %s[-]", tview.Escape("["+stamp(ev.Unix, now)+"]"), user, tview.Escape(displayText(ev.Text)))
		case "joined", "left":
			fmt.Fprintf(&out, "[yellow]-- %s %s the room --[-]", user, ev.Type)
		case "members":
			if len(ev.Users) == 0 {
				out.WriteString("[yellow]-- No one else is here --[-]")
				break
			}
			names := make([]string, len(ev.Users))
			for i, name := range ev.Users {
				names[i] = tview.Escape(displayText(name))
			}
			fmt.Fprintf(&out, "[yellow]-- Already here: %s --[-]", strings.Join(names, ", "))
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

package statusstui

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui/discussionclient"
	"github.com/dylantranee/manga-hub/internal/tui/notificationclient"
	"github.com/dylantranee/manga-hub/internal/tui/syncclient"
)

type sources struct {
	tcp syncclient.State
	udp notificationclient.State
	ws  discussionclient.State
}

type row struct {
	status string
	color  tcell.Color
}

type display struct {
	gen  uint64
	rows [3]row
}

// displayState turns the three snapshots into one colored status per protocol.
func displayState(gen uint64, loggedIn bool, state sources) display {
	if !loggedIn {
		state = sources{ws: discussionclient.State{Connection: discussionclient.Inactive, Membership: discussionclient.NoRoom}}
	}
	tcp := row{"Disconnected", tcell.ColorRed}
	switch state.tcp.Status {
	case syncclient.Connecting:
		tcp = row{"Connecting", tcell.ColorYellow}
	case syncclient.Connected:
		tcp = row{"Connected", tcell.ColorGreen}
	case syncclient.AuthFailed:
		tcp = row{"Authentication failed", tcell.ColorRed}
	}
	udp := row{color: tview.Styles.PrimaryTextColor}
	switch state.udp.Status {
	case notificationclient.Inactive:
		udp.status = "Inactive"
	case notificationclient.Unsubscribed:
		udp.status = "Unsubscribed"
	case notificationclient.Subscribing:
		udp = row{"Subscribing", tcell.ColorYellow}
	case notificationclient.Subscribed:
		udp = row{"Subscribed", tcell.ColorGreen}
	case notificationclient.Unsubscribing:
		udp = row{"Unsubscribing", tcell.ColorYellow}
	case notificationclient.Unconfirmed:
		udp = row{"Unconfirmed", tcell.ColorYellow}
	case notificationclient.Unavailable:
		udp = row{"Unavailable", tcell.ColorRed}
	}
	ws := row{string(state.ws.Connection), tview.Styles.PrimaryTextColor}
	switch state.ws.Connection {
	case discussionclient.Connecting:
		ws.color = tcell.ColorYellow
	case discussionclient.Connected:
		ws.color = tcell.ColorGreen
	case discussionclient.Disconnected:
		ws.color = tcell.ColorRed
	case discussionclient.AuthFailed:
		ws = row{"Authentication failed", tcell.ColorRed}
	}
	return display{gen: gen, rows: [3]row{tcp, udp, ws}}
}

// safeText keeps dynamic content on one terminal line and escapes color tags.
func safeText(text string) string {
	text = strings.ToValidUTF8(text, "�")
	text = strings.Map(func(r rune) rune {
		switch r {
		case '\r', '\n', '\t':
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	return tview.Escape(text)
}

func (s *Screen) build() {
	s.table = tview.NewTable().SetSelectable(false, false)
	s.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(s.table, 4, 0, false).
		AddItem(nil, 0, 1, false)
	s.root.SetBorder(true).SetTitle(" Connection Status ")
	// All children have Focus=false, so Flex focuses its own Box. Shell.Show
	// transfers that focus on navigation, including logout and expiry.
	s.root.SetFocusFunc(func() {
		s.mu.Lock()
		s.visible = !s.closed
		s.mu.Unlock()
	})
	s.root.SetBlurFunc(func() {
		s.mu.Lock()
		s.visible = false
		s.mu.Unlock()
	})
	s.root.SetDrawFunc(func(_ tcell.Screen, x, y, width, height int) (int, int, int, int) {
		// SetDrawFunc receives the outer rectangle and must return the inner
		// rectangle. Reserve the frame before sizing the table.
		x, y, width, height = x+1, y+1, max(0, width-2), max(0, height-2)
		s.layout(width, height)
		return x, y, width, height
	})
}

var (
	headers  = [4]string{"Protocol", "Feature", "Server", "Status"}
	labels   = [3][2]string{{"TCP", "Progress sync"}, {"UDP", "Notifications"}, {"WebSocket", "Discussion"}}
	plainRow = tview.Styles.PrimaryTextColor
)

func (s *Screen) render(next display) {
	s.shown = next
	for column, title := range headers {
		s.table.SetCell(0, column, tview.NewTableCell(title).SetTextColor(tcell.ColorYellow).SetSelectable(false))
	}
	for i, row := range next.rows {
		s.table.SetCell(i+1, 0, tview.NewTableCell(labels[i][0]).SetTextColor(plainRow).SetSelectable(false))
		s.table.SetCell(i+1, 1, tview.NewTableCell(labels[i][1]).SetTextColor(plainRow).SetSelectable(false))
		s.table.SetCell(i+1, 2, tview.NewTableCell(safeText(s.servers[i])).SetTextColor(plainRow).SetSelectable(false))
		s.table.SetCell(i+1, 3, tview.NewTableCell(row.status).SetTextColor(row.color).SetSelectable(false))
	}
}

// layout runs during Box.Draw, before Flex assigns rectangles to its children.
// Fixed widths keep the columns still while values change; in a narrow
// terminal the Table truncates values and keeps the full text.
func (s *Screen) layout(width, height int) {
	if width <= 0 || height <= 0 || s.table.GetRowCount() == 0 {
		return
	}
	s.root.ResizeItem(s.table, min(4, height), 0)
	// Three cells separate the columns, as in the Library table. The Table
	// adds one itself; header padding adds the other two.
	const gap = 3
	left := width
	for column, w := range s.widths {
		w = max(1, min(w, left))
		left -= w + gap
		for r := 1; r < 4; r++ {
			s.table.GetCell(r, column).SetMaxWidth(w)
		}
		header := s.table.GetCell(0, column)
		if column < len(s.widths)-1 {
			header.SetText(fmt.Sprintf("%-*s", w+gap-1, headers[column])).SetMaxWidth(w + gap - 1)
		} else {
			header.SetMaxWidth(w)
		}
	}
}

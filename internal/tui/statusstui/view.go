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
	status, details string
	color           tcell.Color
}

type display struct {
	gen  uint64
	rows [3]row
}

// displayState turns the three snapshots into table rows. Only Status is
// colored; Details is plain and says only what Status does not.
func displayState(gen uint64, loggedIn bool, state sources) display {
	if !loggedIn {
		state = sources{ws: discussionclient.State{Connection: discussionclient.Inactive, Membership: discussionclient.NoRoom}}
	}
	tcp := row{status: "Disconnected", details: tcpReason(state.tcp.Err), color: tcell.ColorRed}
	switch state.tcp.Status {
	case syncclient.Connecting:
		tcp = row{status: "Connecting", color: tcell.ColorYellow}
	case syncclient.Connected:
		tcp = row{status: "Connected", color: tcell.ColorGreen}
	case syncclient.AuthFailed:
		tcp = row{status: "Authentication failed", details: "Log in again.", color: tcell.ColorRed}
	}
	udp := row{color: tview.Styles.PrimaryTextColor}
	switch state.udp.Status {
	case notificationclient.Inactive:
		udp.status = "Inactive"
	case notificationclient.Unsubscribed:
		udp.status = "Unsubscribed"
	case notificationclient.Subscribing:
		udp.status, udp.color = "Subscribing", tcell.ColorYellow
	case notificationclient.Subscribed:
		udp.status, udp.color = "Subscribed", tcell.ColorGreen
	case notificationclient.Unsubscribing:
		udp.status, udp.color = "Unsubscribing", tcell.ColorYellow
	case notificationclient.Unconfirmed:
		udp.status, udp.details, udp.color = "Unconfirmed", "Alerts may arrive.", tcell.ColorYellow
	case notificationclient.Unavailable:
		udp.status, udp.color = "Unavailable", tcell.ColorRed
	}
	if reason := udpReason(state.udp.Err); reason != "" {
		udp.details = strings.TrimSpace(reason + " " + udp.details)
	}
	ws := row{status: string(state.ws.Connection), color: tview.Styles.PrimaryTextColor}
	switch state.ws.Connection {
	case discussionclient.Connecting:
		ws.color = tcell.ColorYellow
	case discussionclient.Connected:
		ws.color, ws.details = tcell.ColorGreen, "Not in a room. Join one in F4."
		switch state.ws.Membership {
		case discussionclient.Joining:
			ws.details = "Joining " + roomName(state.ws.Target)
		case discussionclient.Joined:
			ws.details = "Joined " + roomName(state.ws.Room)
		case discussionclient.Leaving:
			ws.details = "Leaving " + roomName(state.ws.Room)
			if state.ws.Target != "" {
				ws.details += ". Next " + roomName(state.ws.Target)
			}
		}
	case discussionclient.Disconnected:
		ws.color, ws.details = tcell.ColorRed, wsReason(state.ws.Err)
		if state.ws.Retry {
			ws.details = strings.TrimSpace(ws.details + " Retrying.")
		}
	case discussionclient.AuthFailed:
		ws.status, ws.details, ws.color = "Authentication failed", "Log in again.", tcell.ColorRed
	}
	return display{gen: gen, rows: [3]row{tcp, udp, ws}}
}

// tcpReason maps a syncclient error to a sentence. The client keeps retrying
// after every disconnect, so each reason says so. Raw socket text is never
// shown; the TUI log keeps it.
func tcpReason(err string) string {
	switch {
	case err == "":
		return ""
	case strings.HasPrefix(err, "dial"):
		return "Can't reach the server. Retrying."
	case strings.Contains(err, "i/o timeout"):
		return "The server stopped responding. Retrying."
	case err == "read: EOF", err == "connection closed",
		strings.Contains(err, "connection reset by peer"), strings.Contains(err, "forcibly closed"):
		return "Lost connection to the server. Retrying."
	}
	return "Progress sync failed. Retrying."
}

// udpReason points at F5, where the subscription is changed.
func udpReason(err string) string {
	for _, press := range []string{"Press S or U to try again.", "Press S to try again."} {
		if strings.HasSuffix(err, press) {
			return strings.TrimSpace(strings.TrimSpace(strings.TrimSuffix(err, press)) + " Open F5 to retry.")
		}
	}
	return err
}

// wsReason keeps discussionclient's sentences but hides raw protocol errors.
func wsReason(err string) string {
	if strings.HasPrefix(err, "Discussion connection closed:") {
		return "Lost connection to the server."
	}
	if err != "" && !strings.HasSuffix(err, ".") {
		err += "."
	}
	return err
}

func roomName(id string) string {
	if id == "general" {
		return "General"
	}
	return id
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
	headers  = [5]string{"Protocol", "Feature", "Server", "Status", "Details"}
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
		s.table.SetCell(i+1, 4, tview.NewTableCell(safeText(row.details)).SetTextColor(plainRow).SetExpansion(1).SetSelectable(false))
	}
}

// layout runs during Box.Draw, before Flex assigns rectangles to its children.
// Fixed widths keep the columns still while values change; the Table
// truncates long values and keeps the full text for a wider terminal.
func (s *Screen) layout(width, height int) {
	if width <= 0 || height <= 0 || s.table.GetRowCount() == 0 {
		return
	}
	s.root.ResizeItem(s.table, min(4, height), 0)
	// Three cells separate the columns, as in the Library table. The Table
	// adds one itself; header padding adds the other two.
	const gap = 3
	left := width
	var cols [5]int
	for i, w := range s.widths {
		cols[i] = max(1, min(w, left-gap))
		left -= cols[i] + gap
	}
	cols[4] = max(1, left)
	for column, w := range cols {
		for r := 1; r < 4; r++ {
			s.table.GetCell(r, column).SetMaxWidth(w)
		}
		if column < 4 {
			s.table.GetCell(0, column).SetText(fmt.Sprintf("%-*s", w+gap-1, headers[column])).SetMaxWidth(w + gap - 1)
		} else {
			s.table.GetCell(0, column).SetMaxWidth(w)
		}
	}
}

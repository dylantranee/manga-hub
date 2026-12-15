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
	status, details    string
	color, detailColor tcell.Color
}

type feedback struct {
	text  string
	color tcell.Color
}

type display struct {
	gen      uint64
	rows     [3]row
	feedback [4]feedback
}

func displayState(gen uint64, loggedIn bool, state sources) display {
	if !loggedIn {
		state = sources{ws: discussionclient.State{Connection: discussionclient.Inactive, Membership: discussionclient.NoRoom}}
	}
	d := display{gen: gen}
	tcp := row{status: "Disconnected", details: "Waiting for progress sync.", color: tcell.ColorRed}
	switch state.tcp.Status {
	case syncclient.Connecting:
		tcp = row{status: "Connecting", details: "Opening progress sync session.", color: tcell.ColorYellow}
	case syncclient.Connected:
		tcp = row{status: "Connected", color: tcell.ColorGreen}
		if state.tcp.SessionID != "" {
			tcp.details = "Session " + state.tcp.SessionID
		}
	case syncclient.AuthFailed:
		tcp = row{status: "Authentication failed", details: "Log in again.", color: tcell.ColorRed}
	}
	udp := row{color: tcell.ColorWhite}
	switch state.udp.Status {
	case notificationclient.Inactive:
		udp.status, udp.details = "Inactive", "No notification session."
	case notificationclient.Unsubscribed:
		udp.status, udp.details = "Unsubscribed", "Notifications are off."
	case notificationclient.Subscribing:
		udp.status, udp.details, udp.color = "Subscribing", "Waiting for subscription acknowledgement.", tcell.ColorYellow
	case notificationclient.Subscribed:
		udp.status, udp.details, udp.color = "Subscribed", "Subscription acknowledged.", tcell.ColorGreen
	case notificationclient.Unsubscribing:
		udp.status, udp.details, udp.color = "Unsubscribing", "Waiting for unsubscribe acknowledgement.", tcell.ColorYellow
	case notificationclient.Unconfirmed:
		udp.status, udp.details, udp.color = "Unconfirmed", "Subscription uncertain. Alerts may arrive.", tcell.ColorYellow
	case notificationclient.Unavailable:
		udp.status, udp.color = "Unavailable", tcell.ColorRed
	}
	ws := row{status: string(state.ws.Connection), details: "No room.", color: tcell.ColorWhite}
	switch state.ws.Connection {
	case discussionclient.Connecting:
		ws.color = tcell.ColorYellow
	case discussionclient.Connected:
		ws.color = tcell.ColorGreen
		switch state.ws.Membership {
		case discussionclient.Joining:
			ws.details, ws.detailColor = "Joining "+roomName(state.ws.Target), tcell.ColorYellow
		case discussionclient.Joined:
			ws.details, ws.detailColor = "Joined "+roomName(state.ws.Room), tcell.ColorGreen
		case discussionclient.Leaving:
			ws.details, ws.detailColor = "Leaving "+roomName(state.ws.Room), tcell.ColorYellow
			if state.ws.Target != "" {
				ws.details += ". Next " + roomName(state.ws.Target)
			}
		}
	case discussionclient.Disconnected:
		ws.color = tcell.ColorRed
		if state.ws.Retry {
			ws.details += " Retrying."
		}
	case discussionclient.AuthFailed:
		ws.details, ws.color = "Log in again.", tcell.ColorRed
	}
	udpError := strings.ReplaceAll(state.udp.Err, "Press S or U to try again.", "Open F5 to retry.")
	udpError = strings.ReplaceAll(udpError, "Press S to try again.", "Open F5 to retry.")
	udpErrorColor := tcell.ColorRed
	if strings.HasPrefix(udpError, "No UDP acknowledgement.") {
		udpErrorColor = tcell.ColorYellow
	}
	d.rows = [3]row{tcp, udp, ws}
	d.feedback = [4]feedback{
		{text: tcpFeedback(state.tcp), color: tcell.ColorRed},
		{text: udpError, color: udpErrorColor},
		{text: state.ws.Err, color: tcell.ColorRed},
	}
	if state.ws.DeliveryUncertain {
		d.feedback[3] = feedback{text: "Recent messages may not have arrived.", color: tcell.ColorYellow}
	}
	return d
}

func tcpFeedback(state syncclient.State) string {
	// syncclient prefixes established-stream errors with "read:". Only a
	// closed or reset stream becomes the short message; timeouts and other
	// socket, scanner, dial and authentication errors keep their reason.
	if state.Status != syncclient.Disconnected {
		return state.Err
	}
	if state.Err == "read: EOF" || state.Err == "connection closed" {
		return "Lost connection to the server."
	}
	if strings.HasPrefix(state.Err, "read: read tcp ") &&
		(strings.Contains(state.Err, "connection reset by peer") || strings.Contains(state.Err, "forcibly closed")) {
		return "Lost connection to the server."
	}
	return state.Err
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
	s.feedback = tview.NewTextView().SetDynamicColors(true)
	s.notes = tview.NewTextView().SetWrap(true)
	s.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(s.table, 4, 0, false).
		AddItem(s.feedback, 0, 0, false).
		AddItem(nil, 0, 1, false).
		AddItem(s.notes, 2, 0, false)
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
		// rectangle. Reserve the frame before sizing the table and feedback.
		x, y, width, height = x+1, y+1, max(0, width-2), max(0, height-2)
		s.layout(width, height)
		return x, y, width, height
	})
}

func (s *Screen) render(next display) {
	s.shown = next
	for column, title := range []string{"Protocol", "Status", "Details"} {
		s.table.SetCell(0, column, tview.NewTableCell(title).SetTextColor(tcell.ColorYellow).SetSelectable(false))
	}
	for i, row := range next.rows {
		s.table.SetCell(i+1, 0, tview.NewTableCell("").SetSelectable(false))
		s.table.SetCell(i+1, 1, tview.NewTableCell(row.status).SetTextColor(row.color).SetSelectable(false))
		color := row.detailColor
		if color == tcell.ColorDefault {
			color = tview.Styles.PrimaryTextColor
		}
		s.table.SetCell(i+1, 2, tview.NewTableCell(safeText(row.details)).SetTextColor(color).SetExpansion(1).SetSelectable(false))
	}
}

// layout runs during Box.Draw, before Flex assigns rectangles to its children.
// Table performs cell-width truncation and preserves the original text.
func (s *Screen) layout(width, height int) {
	if width <= 0 || height <= 0 || s.table.GetRowCount() == 0 {
		return
	}
	s.root.ResizeItem(s.table, min(4, height), 0)
	labels := [4]string{"Protocol", "TCP - Progress Sync", "UDP - Notifications", "WebSocket - Discussion"}
	protocolWidth := 24
	if width < 78 {
		labels = [4]string{"Protocol", "TCP", "UDP", "WebSocket"}
		protocolWidth = min(9, max(1, width/4))
	}
	statusWidth := min(21, max(1, width-protocolWidth-3))
	detailsWidth := max(1, width-protocolWidth-statusWidth-2)
	for i, label := range labels {
		s.table.GetCell(i, 0).SetText(fmt.Sprintf("%-*s", protocolWidth, label)).SetMaxWidth(protocolWidth)
		s.table.GetCell(i, 1).SetMaxWidth(statusWidth)
		s.table.GetCell(i, 2).SetMaxWidth(detailsWidth)
	}
	s.table.GetCell(0, 1).SetText(fmt.Sprintf("%-*s", statusWidth, "Status"))
	var messages []string
	prefixes := [4]string{"TCP", "UDP", "WebSocket", "WebSocket"}
	for i, item := range s.shown.feedback {
		if item.text == "" {
			continue
		}
		lines := tview.WordWrap(prefixes[i]+" — "+safeText(item.text), width)
		if len(lines) > 2 {
			lines = lines[:2]
			last := tview.WordWrap(lines[1], max(1, width-1))
			lines[1] = last[0] + "…"
		}
		for _, line := range lines {
			messages = append(messages, "["+item.color.String()+"]"+line+"[-]")
		}
	}
	note := "UDP subscription does not guarantee server availability.\nStatus updates automatically."
	feedbackHeight := min(len(messages), max(0, height-4))
	noteHeight := min(len(tview.WordWrap(note, width)), max(0, height-4-feedbackHeight))
	s.notes.SetText(note)
	s.root.ResizeItem(s.notes, noteHeight, 0)
	s.feedback.SetText(strings.Join(messages, "\n"))
	s.root.ResizeItem(s.feedback, feedbackHeight, 0)
}

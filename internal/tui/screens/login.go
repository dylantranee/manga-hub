package screens

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
)

// Login registers accounts and logs in. On success it records the login in
// the Session (which fires the OnLogin hooks) and opens the Browser; on
// failure it shows the server's message and stays.
type Login struct {
	deps Deps
	root *tview.Flex
	form *tview.Form
	user *tview.InputField
	pass *tview.InputField
	msg  *tview.TextView
	busy bool
}

// NewLogin builds the Login screen.
func NewLogin(d Deps) *Login {
	l := &Login{deps: d, msg: message()}
	l.user = tview.NewInputField().SetLabel("Username ").SetFieldWidth(32)
	l.pass = tview.NewInputField().SetLabel("Password ").SetFieldWidth(32).SetMaskCharacter('*')
	l.form = tview.NewForm().
		AddFormItem(l.user).
		AddFormItem(l.pass).
		AddButton("Login", l.login).
		AddButton("Register", l.register)
	// One MangaHub frame holds the form, its message and its help line, as
	// every other screen's frame holds its own.
	// No side padding on the form, so its fields line up with the message
	// and help line below; one blank row separates the buttons from them.
	l.form.SetBorderPadding(1, 1, 0, 0)
	box := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(l.form, 7, 0, true).
		AddItem(l.msg, 1, 0, false).
		AddItem(helpLine("Tab", "Next field", "Enter", "Press button", "Ctrl+C", "Quit"), 1, 0, false)
	box.SetBorder(true).SetTitle(" MangaHub ")
	l.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(box, 11, 0, true).
		AddItem(nil, 0, 1, false)
	return l
}

func (l *Login) Name() string          { return tui.ScreenLogin }
func (l *Login) Root() tview.Primitive { return l.root }

func (l *Login) OnShow() {
	l.form.SetFocus(0)
	l.deps.Focus(l.form)
}

func (l *Login) login() {
	if l.busy {
		return
	}
	username, password := l.user.GetText(), l.pass.GetText()
	if !l.check(username, password, false) {
		return
	}
	l.busy = true
	showInfo(l.msg, "Logging in…")
	async(l.deps, func(ctx context.Context) (api.Session, error) {
		return l.deps.API.Login(ctx, username, password)
	}, func(s api.Session, err error) {
		l.busy = false
		if err != nil {
			l.deps.Log.Info("login failed", "username", username, "err", err)
			showError(l.msg, err)
			return
		}
		l.deps.Log.Info("logged in", "user_id", s.User.ID)
		l.pass.SetText("")
		l.msg.SetText("")
		l.deps.Session.Login(s.Token, tui.User{ID: s.User.ID, Username: s.User.Username, IsAdmin: s.User.IsAdmin})
		_ = l.deps.Nav.Show(tui.ScreenBrowser)
	})
}

func (l *Login) register() {
	if l.busy {
		return
	}
	username, password := l.user.GetText(), l.pass.GetText()
	if !l.check(username, password, true) {
		return
	}
	l.busy = true
	showInfo(l.msg, "Creating account…")
	async(l.deps, func(ctx context.Context) (api.User, error) {
		return l.deps.API.Register(ctx, username, password)
	}, func(u api.User, err error) {
		l.busy = false
		if err != nil {
			showError(l.msg, err)
			return
		}
		l.deps.Log.Info("registered", "user_id", u.ID)
		showSuccess(l.msg, "Account "+u.Username+" created. Press Login.")
		// Focus the Login button (after the two fields) so Enter logs in.
		l.form.SetFocus(2)
		l.deps.Focus(l.form)
	})
}

// Reset clears the username, password and message so the next person to use
// the terminal starts from an empty form. Call it on the UI goroutine when the
// session ends.
func (l *Login) Reset() {
	l.user.SetText("")
	l.pass.SetText("")
	l.msg.SetText("")
}

// check says what is missing or wrong before anything is sent, using the
// backend's rules (username trimmed, 1 to 32 characters; password at least 8
// characters and at most 72 bytes), and moves the cursor to that field. The
// length rules apply to Register only; Login just needs both fields.
func (l *Login) check(username, password string, register bool) bool {
	username = strings.TrimSpace(username)
	problem, field := "", 0
	switch {
	case username == "" && password == "":
		problem = "Enter a username and password."
	case username == "":
		problem = "Enter a username."
	case password == "":
		problem, field = "Enter a password.", 1
	case register && utf8.RuneCountInString(username) > 32:
		problem = "Username must be at most 32 characters."
	case register && utf8.RuneCountInString(password) < 8:
		problem, field = "Password must be at least 8 characters.", 1
	case register && len(password) > 72:
		problem, field = "Password must be at most 72 bytes.", 1
	}
	if problem == "" {
		return true
	}
	showError(l.msg, errors.New(problem))
	l.form.SetFocus(field)
	if l.deps.Focus != nil {
		l.deps.Focus(l.form)
	}
	return false
}

// ShowEnded tells the user, under the MangaHub box, why the login ended:
// a green confirmation after Logout, or red when the session expired and
// they have to log in again.
func (l *Login) ShowEnded(expired bool) {
	if expired {
		showError(l.msg, errors.New("Session expired. Log in again."))
		return
	}
	showSuccess(l.msg, "Logged out.")
}

package screens

import (
	"context"

	"github.com/rivo/tview"

	"github.com/dylantranee/manga-hub/internal/tui"
	"github.com/dylantranee/manga-hub/internal/tui/api"
)

// Login registers accounts and logs in. On success it calls onLogin and
// opens the Browser; on failure it shows the server's message and stays.
type Login struct {
	deps    Deps
	onLogin func(api.Session)
	root    *tview.Flex
	form    *tview.Form
	user    *tview.InputField
	pass    *tview.InputField
	msg     *tview.TextView
	busy    bool
}

// NewLogin builds the Login screen. onLogin runs on the UI goroutine after a
// successful login, before the Browser is shown.
func NewLogin(d Deps, onLogin func(api.Session)) *Login {
	l := &Login{deps: d, onLogin: onLogin, msg: message()}
	l.user = tview.NewInputField().SetLabel("Username ").SetFieldWidth(32)
	l.pass = tview.NewInputField().SetLabel("Password ").SetFieldWidth(32).SetMaskCharacter('*')
	l.form = tview.NewForm().
		AddFormItem(l.user).
		AddFormItem(l.pass).
		AddButton("Login", l.login).
		AddButton("Register", l.register)
	l.form.SetBorder(true).SetTitle(" MangaHub: log in or register ")
	l.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(l.form, 9, 0, true).
		AddItem(l.msg, 2, 0, false).
		AddItem(tview.NewTextView().SetText("Tab moves between fields and buttons; Enter presses a button."), 1, 0, false)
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
	l.busy = true
	username, password := l.user.GetText(), l.pass.GetText()
	showInfo(l.msg, "Logging in...")
	async(l.deps.Dispatch, func(ctx context.Context) (api.Session, error) {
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
		l.onLogin(s)
		_ = l.deps.Nav.Show(tui.ScreenBrowser)
	})
}

func (l *Login) register() {
	if l.busy {
		return
	}
	l.busy = true
	username, password := l.user.GetText(), l.pass.GetText()
	showInfo(l.msg, "Creating account...")
	async(l.deps.Dispatch, func(ctx context.Context) (api.User, error) {
		return l.deps.API.Register(ctx, username, password)
	}, func(u api.User, err error) {
		l.busy = false
		if err != nil {
			showError(l.msg, err)
			return
		}
		l.deps.Log.Info("registered", "user_id", u.ID)
		showInfo(l.msg, "Account "+u.Username+" created; press Login.")
	})
}

package dialog

import (
	"context"
	"fmt"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/pkg/browser"
)

// MCPAuthID is the identifier for the MCP authentication dialog.
const MCPAuthID = "mcp_auth"

// MCPAuthState represents the current state of the MCP auth flow.
type MCPAuthState int

const (
	MCPAuthStatePrompt MCPAuthState = iota
	MCPAuthStateAuthenticating
	MCPAuthStateSuccess
	MCPAuthStateError
)

// MCPAuth handles the MCP OAuth authentication dialog.
type MCPAuth struct {
	authBase

	pending   []mcptools.PendingAuthServer
	current   int
	state     MCPAuthState
	err       error
	authURLFn func(name string) string

	cancelAuth context.CancelFunc

	keyMap struct {
		Submit key.Binding
		Copy   key.Binding
		Skip   key.Binding
	}
}

var (
	_ Dialog      = (*MCPAuth)(nil)
	_ HoverDialog = (*MCPAuth)(nil)
)

// NewMCPAuth creates a new MCP authentication dialog.
func NewMCPAuth(com *common.Common, pending []mcptools.PendingAuthServer, authURLFn func(string) string) (*MCPAuth, tea.Cmd) {
	t := com.Styles
	m := &MCPAuth{
		authBase:  newAuthBase(com, t.Dialog.OAuth.Spinner),
		pending:   pending,
		state:     MCPAuthStatePrompt,
		authURLFn: authURLFn,
	}

	m.keyMap.Submit = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "open browser"),
	)
	m.keyMap.Copy = key.NewBinding(
		key.WithKeys("c", "u"),
		key.WithHelp("c", "copy url"),
	)
	m.keyMap.Skip = key.NewBinding(
		key.WithKeys("s"),
		key.WithHelp("s", "skip"),
	)

	// The prompt draws no spinner, so it does not tick until startAuth
	// begins authenticating.
	return m, nil
}

// ID implements Dialog.
func (m *MCPAuth) ID() string {
	return MCPAuthID
}

// CancelAuth cancels any in-progress authentication.
func (m *MCPAuth) CancelAuth() {
	if m.cancelAuth != nil {
		m.cancelAuth()
		m.cancelAuth = nil
	}
}

// HandleMsg processes messages and returns actions.
func (m *MCPAuth) HandleMsg(msg tea.Msg) Action {
	if press, handled := m.buttons.handle(msg); handled {
		if press == nil {
			return nil
		}
		msg = *press
	}
	switch msg := msg.(type) {
	case spinner.TickMsg:
		switch m.state {
		case MCPAuthStateAuthenticating:
			// Only this state draws the spinner; ticking elsewhere would
			// redraw the screen for nothing.
			return m.tickSpinner(msg)
		}

	case tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
		// Only the authorization link is live: the server's own address,
		// shown before, is not a page to visit.
		if m.link.clicked(msg) {
			return ActionCmd{m.openAuthURL()}
		}

	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, m.keyMap.Submit):
			switch m.state {
			case MCPAuthStatePrompt:
				return m.startAuth()
			case MCPAuthStateAuthenticating:
				return ActionCmd{m.openAuthURL()}
			case MCPAuthStateSuccess:
				return m.advance()
			}
		case key.Matches(msg, m.keyMap.Copy):
			// Copy whatever URL is available without opening a browser.
			// During authentication the authorization URL exists; during
			// prompt we fall back to the server URL. Starting the flow
			// (and opening the browser) is enter's job, not c's.
			if u := m.authURL(); u != "" {
				return ActionCmd{common.CopyToClipboard(u, "URL copied to clipboard")}
			}
			if u := m.currentServer().URL; u != "" {
				return ActionCmd{common.CopyToClipboard(u, "URL copied to clipboard")}
			}
		case key.Matches(msg, m.keyMap.Skip):
			switch {
			case m.state == MCPAuthStatePrompt,
				m.state == MCPAuthStateError && m.hasNext():
				return m.advance()
			}
		case key.Matches(msg, CloseKey):
			m.CancelAuth()
			return ActionClose{}
		}

	case ActionMCPAuthComplete:
		m.state = MCPAuthStateSuccess
		m.cancelAuth = nil
		return nil

	case ActionMCPAuthErrored:
		m.state = MCPAuthStateError
		m.err = msg.Error
		m.cancelAuth = nil
		return nil
	}
	return nil
}

func (m *MCPAuth) startAuth() Action {
	if m.current >= len(m.pending) {
		return ActionClose{}
	}
	m.state = MCPAuthStateAuthenticating
	m.err = nil
	name := m.pending[m.current].Name

	// Create a cancellable context owned by the dialog. The UI will
	// use this context for the auth call, and we cancel it if the
	// user closes the dialog or moves on.
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelAuth = cancel

	return ActionCmd{tea.Batch(
		m.spinner.Tick,
		func() tea.Msg {
			return ActionMCPAuthStarted{Name: name, Ctx: ctx}
		},
	)}
}

func (m *MCPAuth) advance() Action {
	m.CancelAuth()
	m.current++
	if m.current >= len(m.pending) {
		return ActionClose{}
	}
	m.state = MCPAuthStatePrompt
	m.err = nil
	return nil
}

func (m *MCPAuth) openAuthURL() tea.Cmd {
	u := m.authURL()
	return func() tea.Msg {
		if u != "" {
			_ = browser.OpenURL(u)
		}
		return nil
	}
}

// authURL returns the browser authorization URL for the current server,
// or empty if the flow has not produced one yet.
func (m *MCPAuth) authURL() string {
	if m.authURLFn == nil {
		return ""
	}
	return m.authURLFn(m.currentServer().Name)
}

// hasNext reports whether more servers are queued after the current one.
func (m *MCPAuth) hasNext() bool {
	return m.current+1 < len(m.pending)
}

func (m *MCPAuth) currentServer() mcptools.PendingAuthServer {
	if m.current < len(m.pending) {
		return m.pending[m.current]
	}
	return mcptools.PendingAuthServer{}
}

// Draw renders the dialog, sizing it to the available area so it never
// overflows a narrow terminal.
func (m *MCPAuth) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := m.com.Styles
	width, innerWidth := authWidths(t, area, authDialogMaxWidth)
	buttons := []dialogButton{}
	switch m.state {
	case MCPAuthStatePrompt:
		if m.current < len(m.pending) {
			buttons = append(buttons, dialogButton{"Open browser", tea.KeyEnter}, dialogButton{"Skip", 's'})
		}
	case MCPAuthStateAuthenticating:
		if m.authURL() != "" {
			buttons = append(buttons, dialogButton{"Open browser", tea.KeyEnter})
		}
	case MCPAuthStateSuccess:
		buttons = append(buttons, dialogButton{"Continue", tea.KeyEnter})
	}
	buttons = append(buttons, dialogButton{"Cancel", tea.KeyEscape})
	title, parts := m.title(), m.body(innerWidth)
	help := m.buttons.footer(t, innerWidth, area.Dy(), authWholeHeight(t, width, title, parts, false), &m.help, m, buttons...)
	view, _ := authFrame(t, width, area.Dy(), title, parts, help, false)
	box := authDraw(scr, area, view, nil, false)
	m.link.draw(scr, t, box, m.state == MCPAuthStateAuthenticating)
	m.buttons.place(t, box, view, false)
	return nil
}

// title names the server being signed in to and, with more than one
// queued, how far through the queue it is.
func (m *MCPAuth) title() string {
	title := fmt.Sprintf("Authenticate with %s", m.currentServer().Name)
	if len(m.pending) > 1 {
		title += fmt.Sprintf(" (%d/%d)", m.current+1, len(m.pending))
	}
	return title
}

// body renders the dialog's content for the current state, innerWidth
// cells wide.
func (m *MCPAuth) body(innerWidth int) []authPart {
	t := m.com.Styles
	server := m.currentServer()
	gap := authGapPart()

	// The URL alone, with no label: the title already says what it is.
	urlText := func(u string) authPart {
		return authClipPart(authLinkBlock(t, innerWidth, u, "mcp-oauth", ""))
	}

	switch m.state {
	case MCPAuthStatePrompt:
		return []authPart{gap, urlText(server.URL), gap}

	case MCPAuthStateAuthenticating:
		waiting := authSpinnerLine(t, m.spinner, innerWidth, "Waiting for authorization...")
		parts := []authPart{gap, authTextPart(waiting), gap}
		if u := m.authURL(); u != "" {
			parts = append(parts, urlText(u), gap)
		}
		return parts

	case MCPAuthStateSuccess:
		return authSuccessParts(t, innerWidth)

	case MCPAuthStateError:
		return authErrorParts(t, innerWidth, errText(m.err))

	default:
		return nil
	}
}

// FullHelp returns the full help view.
func (m *MCPAuth) FullHelp() [][]key.Binding {
	return [][]key.Binding{m.ShortHelp()}
}

// ShortHelp returns the short help view.
func (m *MCPAuth) ShortHelp() []key.Binding {
	switch m.state {
	case MCPAuthStatePrompt:
		// The main action and esc come first so a narrow help bar
		// truncates the optional hints rather than the way out.
		bindings := []key.Binding{m.keyMap.Submit, authEscKey(false)}
		if len(m.pending) > 1 {
			bindings = append(bindings, m.keyMap.Skip)
		}
		return append(bindings, m.keyMap.Copy)
	case MCPAuthStateAuthenticating:
		return []key.Binding{m.keyMap.Submit, authEscKey(false), m.keyMap.Copy}
	case MCPAuthStateSuccess:
		if !m.hasNext() {
			return []key.Binding{finishKey("finish")}
		}
		// Esc leaves the rest of the queue, so it is not the same as
		// moving on to the next server.
		return []key.Binding{
			key.NewBinding(
				key.WithKeys("enter", "ctrl+y"),
				key.WithHelp("enter", "next"),
			),
			authEscKey(true),
		}
	case MCPAuthStateError:
		if m.hasNext() {
			// Move on to the remaining servers instead of abandoning
			// the whole queue.
			return []key.Binding{m.keyMap.Skip, authEscKey(true)}
		}
		return []key.Binding{authEscKey(true)}
	default:
		return []key.Binding{authEscKey(false)}
	}
}

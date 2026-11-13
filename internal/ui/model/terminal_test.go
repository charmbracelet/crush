package model

import (
	"context"
	"errors"
	"image"
	"image/color"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/terminal"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

var errTestSpawn = errors.New("spawn failed")

func pubsubEventTerminalRequest(req terminal.Request) pubsub.Event[terminal.Request] {
	return pubsub.Event[terminal.Request]{Type: pubsub.CreatedEvent, Payload: req}
}

// runCmdSync executes a tea.Cmd (or batch) and collects the messages it
// produces, recursively unwrapping nested batches. Ancillary refresh
// commands that need more of the workspace than this minimal mock provides
// are skipped.
func runCmdSync(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := safeRunCmd(cmd)
	if batch, ok := msg.(tea.BatchMsg); ok {
		var msgs []tea.Msg
		for _, sub := range batch {
			if sub == nil {
				continue
			}
			msgs = append(msgs, runCmdSync(sub)...)
		}
		return msgs
	}
	if msg == nil {
		return nil
	}
	return []tea.Msg{msg}
}

func safeRunCmd(cmd tea.Cmd) (msg tea.Msg) {
	defer func() {
		if r := recover(); r != nil {
			msg = nil
		}
	}()
	return cmd()
}

// terminalTestWorkspace provides the few workspace methods the terminal
// flow touches.
type terminalTestWorkspace struct {
	workspace.Workspace

	persisted  *shellCommandRecord
	published  []pubsub.Event[message.Message]
	workingDir string
}

type shellCommandRecord struct {
	command  string
	output   string
	exitCode int
}

func (w *terminalTestWorkspace) WorkingDir() string { return w.workingDir }

func (w *terminalTestWorkspace) Config() *config.Config { return &config.Config{} }

func (w *terminalTestWorkspace) PersistShellCommand(_ context.Context, sessionID, command, output string, exitCode int) error {
	w.persisted = &shellCommandRecord{command: command, output: output, exitCode: exitCode}
	// Like the real workspace, storing the command publishes it back as a
	// new message in the session.
	w.published = append(w.published, pubsub.Event[message.Message]{
		Type: pubsub.CreatedEvent,
		Payload: message.Message{
			ID:        "stored-shell",
			Role:      message.User,
			SessionID: sessionID,
			Parts:     []message.ContentPart{message.ShellCommand{Command: command, Output: output, ExitCode: exitCode}},
		},
	})
	return nil
}

func (*terminalTestWorkspace) AgentIsReady() bool { return false }

func (*terminalTestWorkspace) AgentIsBusy() bool { return false }

func (*terminalTestWorkspace) PermissionSkipRequests() bool { return false }

// stopInteractiveSession ends a session and waits for its process to be
// reaped, so the working directory it held is released before Go removes
// the temporary directory: Windows locks a live process's directory.
func stopInteractiveSession(session *shell.InteractiveSession) {
	_ = session.Kill()
	select {
	case <-session.Done():
	case <-time.After(5 * time.Second):
	}
	_ = session.Close()
}

// drainInteractiveManager empties the global interactive session manager.
// Sessions it owns are global, so these tests must not run in parallel.
func drainInteractiveManager(t *testing.T) {
	t.Helper()

	mgr := shell.GetInteractiveSessionManager()
	for _, id := range mgr.List() {
		if session, ok := mgr.Get(id); ok {
			stopInteractiveSession(session)
		}
		mgr.Remove(id)
	}
}

func newTerminalTestUI(t *testing.T) (*UI, *terminalTestWorkspace) {
	t.Helper()

	drainInteractiveManager(t)

	u := newTestUI()
	u.dialog = dialog.NewOverlay()
	ws := &terminalTestWorkspace{workingDir: t.TempDir()}
	u.com.Workspace = ws
	return u, ws
}

// endDialogGrace moves the dialogs' and the open terminal's clocks past the
// input grace period they open with, so keys reach them without sleeping.
func endDialogGrace(u *UI) {
	later := func() time.Time { return time.Now().Add(time.Hour) }
	u.dialog.SetClock(later)
	if u.activeTerminal != nil {
		u.activeTerminal.view.SetClock(later)
	}
}

// requireLiveSession checks that the test's child is still running: the
// terminal drops its handover key once the command ends, so a dead child
// would otherwise surface as a puzzling handover failure.
func requireLiveSession(t *testing.T, session *shell.InteractiveSession) {
	t.Helper()
	require.False(t, session.Exited(), "the session's child exited early: %v", session.ExitErr())
}

func newAgentSession(t *testing.T, command string) *shell.InteractiveSession {
	t.Helper()

	session, err := shell.NewInteractiveSession(shell.InteractiveSessionOptions{
		Command:    command,
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	require.NoError(t, shell.GetInteractiveSessionManager().Register(session))
	t.Cleanup(func() {
		stopInteractiveSession(session)
		shell.GetInteractiveSessionManager().Remove(session.ID())
	})
	return session
}

func TestTerminalRequestAttachesPanelAndClosesOnExit(t *testing.T) {
	u, _ := newTerminalTestUI(t)
	session := newAgentSession(t, "printf 'flow-output\\n'")

	_, cmd := u.Update(pubsubEventTerminalRequest(terminal.Request{
		ID:         "req-1",
		ToolCallID: "call-1",
		Command:    "printf 'flow-output\\n'",
		WorkingDir: session.WorkingDir(),
		Session:    session,
	}))

	// The panel opens around the session that came with the request.
	require.NotNil(t, cmd)
	require.NotNil(t, u.activeTerminal)
	require.True(t, u.activeTerminal.agentStarted)

	// Drive the watcher until the session exits.
	watchCmd := u.watchTerminalSession(session)
	deadline := time.Now().Add(15 * time.Second)
	for {
		msg := watchCmd()
		if exitMsg, exited := msg.(dialog.TerminalExitMsg); exited {
			_, _ = u.Update(exitMsg)
			break
		}
		if outputMsg, output := msg.(dialog.TerminalOutputMsg); output {
			_, watchCmd = u.Update(outputMsg)
			require.True(t, time.Now().Before(deadline), "session did not exit in time")
			continue
		}
		require.True(t, time.Now().Before(deadline), "session did not exit in time")
	}

	require.Nil(t, u.activeTerminal)
}

func TestTerminalRequestIgnoredWhenPanelOpen(t *testing.T) {
	u, _ := newTerminalTestUI(t)
	first := newAgentSession(t, "sh -c 'printf first; sleep 30'")

	_, cmd := u.Update(pubsubEventTerminalRequest(terminal.Request{
		ID:      "req-1",
		Command: "sh -c 'printf first; sleep 30'",
		Session: first,
	}))
	_ = runCmdSync(cmd)
	require.NotNil(t, u.activeTerminal)
	require.Same(t, first, u.activeTerminal.session)
}

func TestUserInteractiveShellPersistsOnExit(t *testing.T) {
	needsPOSIXShell(t)

	u, ws := newTerminalTestUI(t)
	u.session = &session.Session{ID: "user-session"}

	session := newAgentSession(t, "printf 'user-shell\\n'")
	_, cmd := u.Update(terminalSessionMsg{Session: session, UserCommand: "printf 'user-shell\\n'"})
	_ = runCmdSync(cmd)
	require.NotNil(t, u.activeTerminal)
	require.False(t, u.activeTerminal.agentStarted)

	// The process exits; the panel resolves and the result is persisted
	// like a bang-mode command.
	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit")
	}

	_, done := u.Update(dialog.TerminalExitMsg{})
	_ = runCmdSync(done)
	require.Nil(t, u.activeTerminal)
	require.NotNil(t, ws.persisted, "user sessions are persisted")
	require.Equal(t, "printf 'user-shell\\n'", ws.persisted.command)
	require.Contains(t, ws.persisted.output, "user-shell")
}

// A user terminal's transcript shows live when it exits, so the stored copy
// published back must not show it again, whichever of the two lands first.
func TestUserInteractiveShellShowsOnceOnExit(t *testing.T) {
	needsPOSIXShell(t)

	for name, storedFirst := range map[string]bool{"stored first": true, "result first": false} {
		t.Run(name, func(t *testing.T) {
			u, ws := newTerminalTestUI(t)
			u.session = &session.Session{ID: "user-session"}

			session := newAgentSession(t, "printf 'user-shell\\n'")
			_, cmd := u.Update(terminalSessionMsg{Session: session, UserCommand: "printf 'user-shell\\n'"})
			_ = runCmdSync(cmd)
			select {
			case <-session.Done():
			case <-time.After(15 * time.Second):
				t.Fatal("session did not exit")
			}

			_, done := u.Update(dialog.TerminalExitMsg{})
			var result tea.Msg
			for _, msg := range runCmdSync(done) {
				if _, ok := msg.(shellResultMsg); ok {
					result = msg
				}
			}
			require.NotNil(t, result)
			require.Len(t, ws.published, 1)

			if storedFirst {
				u.Update(ws.published[0])
				u.Update(result)
			} else {
				u.Update(result)
				u.Update(ws.published[0])
			}

			var shells int
			for _, id := range transcriptIDs(u) {
				if _, ok := u.chat.MessageItem(id).(*chat.ShellItem); ok {
					shells++
				}
			}
			require.Equal(t, 1, shells, "the transcript shows once")
		})
	}
}

func TestPrivateShellIsNotPersisted(t *testing.T) {
	needsPOSIXShell(t)

	u, ws := newTerminalTestUI(t)
	u.session = &session.Session{ID: "user-session"}

	session, err := shell.NewInteractiveSession(shell.InteractiveSessionOptions{
		Command:    "printf 'secret\\n'",
		WorkingDir: t.TempDir(),
		Private:    true,
	})
	require.NoError(t, err)
	require.NoError(t, shell.GetInteractiveSessionManager().Register(session))
	t.Cleanup(func() { stopInteractiveSession(session) })

	_, cmd := u.Update(terminalSessionMsg{Session: session, UserCommand: "printf 'secret\\n'"})
	_ = runCmdSync(cmd)
	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit")
	}

	_, done := u.Update(dialog.TerminalExitMsg{})
	_ = runCmdSync(done)
	require.Nil(t, u.activeTerminal)
	require.Nil(t, ws.persisted, "a private terminal leaves nothing in the chat")
}

func TestTerminalSpawnErrorReportsInfo(t *testing.T) {
	u, _ := newTerminalTestUI(t)
	_, cmd := u.Update(terminalSpawnErrorMsg{Err: errTestSpawn})
	require.NotNil(t, cmd)
	_ = runCmdSync(cmd)
}

func TestTerminalDockPanelHeight(t *testing.T) {
	t.Parallel()

	// Plenty of room: the content height is capped at
	// terminalDockMaxContentRows and chrome is added on top.
	require.Equal(t, terminalDockMaxContentRows+terminalDockChrome, terminalDockPanelHeight(80))

	// Mid-size: the panel takes about half the column, never less than
	// the minimum emulator height.
	require.Equal(t, max(shell.MinInteractiveRows, 15/2-terminalDockChrome)+terminalDockChrome, terminalDockPanelHeight(15))

	// Too short: no room for a usable chat above the panel.
	require.Zero(t, terminalDockPanelHeight(terminalDockChrome+shell.MinInteractiveRows+terminalDockMinChatRows-1))
	require.NotZero(t, terminalDockPanelHeight(terminalDockChrome+shell.MinInteractiveRows+terminalDockMinChatRows))
}

func TestTerminalDocksIntoChatColumn(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.updateLayoutAndSize()
	fullMain := u.layout.main
	require.True(t, u.layout.terminal.Empty())

	// A live terminal session is docked; generateLayout only needs the
	// non-nil marker.
	u.activeTerminal = &activeTerminalSession{}
	u.updateLayoutAndSize()

	term := u.layout.terminal
	require.False(t, term.Empty())
	// The chat column keeps a usable slice above the panel.
	require.GreaterOrEqual(t, u.layout.main.Dy(), terminalDockMinChatRows)
	// With no pills below it, the panel takes the chat's bottom margin and
	// sits right above the editor.
	require.Equal(t, u.layout.editor.Min.Y, term.Max.Y)
	require.Equal(t, fullMain.Max.Y+1, term.Max.Y)
	require.Equal(t, fullMain.Min.Y, u.layout.main.Min.Y)
	require.Equal(t, fullMain.Min.X, term.Min.X)
	require.Equal(t, fullMain.Max.X, term.Max.X)
}

func TestTerminalKeepsMarginAbovePills(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.session = &session.Session{ID: "s1", Todos: []session.Todo{
		{Status: session.TodoStatusInProgress, Content: "do work"},
	}}
	u.activeTerminal = &activeTerminalSession{}
	u.updateLayoutAndSize()

	require.False(t, u.layout.terminal.Empty())
	require.False(t, u.layout.pills.Empty())
	require.Equal(t, u.layout.pills.Min.Y-1, u.layout.terminal.Max.Y,
		"the chat's bottom margin separates the panel from the pills")
}

func TestTerminalFallsBackWhenChatTooShort(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	// Shrink the window until the chat column cannot host the docked
	// panel and a usable chat.
	u.height = 12
	u.activeTerminal = &activeTerminalSession{}
	u.updateLayoutAndSize()

	require.True(t, u.layout.terminal.Empty(), "no room to dock: terminal must stay an overlay")
}

func TestTerminalDockContentRespectsMinInteractiveRows(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.activeTerminal = &activeTerminalSession{}
	u.updateLayoutAndSize()

	term := u.layout.terminal
	require.False(t, term.Empty())
	// The emulator always keeps at least MinInteractiveRows of content
	// inside the panel chrome.
	require.GreaterOrEqual(t, term.Dy()-terminalDockChrome, shell.MinInteractiveRows)
}

// newAttachedTerminalUI returns a chat UI with a docked interactive
// terminal around a live session.
func newAttachedTerminalUI(t *testing.T) (*UI, *shell.InteractiveSession) {
	return newTerminalUIOfKind(t, false, "sess-A")
}

// newAgentDrivenTerminalUI returns a chat UI with a docked terminal the
// agent owns: a read-only view the user cannot type into.
func newAgentDrivenTerminalUI(t *testing.T) (*UI, *shell.InteractiveSession) {
	return newTerminalUIOfKind(t, true, "sess-A")
}

func newTerminalUIOfKind(t *testing.T, agentDriven bool, chatSessionID string) (*UI, *shell.InteractiveSession) {
	t.Helper()

	u, _ := newTerminalTestUI(t)
	session := newAgentSession(t, "sh -c 'printf attached; sleep 30'")
	// The session watcher the attach returns is not run: it blocks until the
	// child draws or exits, and on a slow Windows runner that can be the end
	// of the sleep, leaving the test a dead session.
	_, _ = u.Update(pubsubEventTerminalRequest(terminal.Request{
		ID:          "req-" + t.Name(),
		ToolCallID:  "call-" + t.Name(),
		SessionID:   chatSessionID,
		Command:     "sh -c 'printf attached; sleep 30'",
		AgentDriven: agentDriven,
		Session:     session,
	}))
	require.NotNil(t, u.activeTerminal)
	require.Equal(t, chatSessionID, u.activeTerminal.chatSessionID)
	if !agentDriven {
		require.Equal(t, uiFocusTerminal, u.focus, "attaching a user-owned terminal focuses it")
	}
	return u, session
}

func TestTerminalTakesMouseInsidePanelOnly(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)
	term := u.layout.terminal
	require.False(t, term.Empty())

	// A click inside the panel is the terminal's, and focuses it.
	u.focus = uiFocusEditor
	require.True(t, u.terminalTakesMouse(image.Pt(term.Min.X+1, term.Min.Y+1), true))
	require.Equal(t, uiFocusTerminal, u.focus)

	// Hover inside the panel never steals focus.
	u.focus = uiFocusEditor
	require.True(t, u.terminalTakesMouse(image.Pt(term.Min.X+1, term.Min.Y+1), false))
	require.Equal(t, uiFocusEditor, u.focus)

	// Over the chat, the event falls through to the chat.
	require.False(t, u.terminalTakesMouse(image.Pt(u.layout.main.Min.X+1, u.layout.main.Min.Y+1), true))
}

func TestAgentDrivenTerminalIsReadOnly(t *testing.T) {
	u, session := newAgentDrivenTerminalUI(t)

	// Attaching leaves the current focus alone: the panel is a view.
	require.Equal(t, uiFocusEditor, u.focus)
	require.True(t, u.activeTerminal.agentStarted)

	// The session keeps its ghost fullscreen size, which is what the agent
	// reads, while the docked panel shows only a slice of it.
	cols, rows := u.terminalGhostSize()
	gotCols, gotRows := session.Size()
	require.Equal(t, cols, gotCols, "ghost fullscreen width")
	require.Equal(t, rows, gotRows, "ghost fullscreen height")
	require.Less(t, u.layout.terminal.Dy()-terminalDockChrome, rows,
		"the docked panel is a slice of the ghost screen")

	// The pane is focusable like a user-owned one: a click focuses it.
	u.focus = uiFocusEditor
	require.True(t, u.terminalTakesMouse(image.Pt(u.layout.terminal.Min.X+1, u.layout.terminal.Min.Y+1), true))
	require.Equal(t, uiFocusTerminal, u.focus)

	// Tab cycles editor -> terminal -> chat -> editor.
	u.focus = uiFocusEditor
	_ = u.cycleTerminalFocus()
	require.Equal(t, uiFocusTerminal, u.focus)
	_ = u.cycleTerminalFocus()
	require.Equal(t, uiFocusMain, u.focus)
	_ = u.cycleTerminalFocus()
	require.Equal(t, uiFocusEditor, u.focus)
}

// TestAgentDrivenTerminalCtrlFTogglesFullscreen checks that the focused
// agent-driven pane toggles fullscreen like a user-owned one.
func TestAgentDrivenTerminalCtrlFTogglesFullscreen(t *testing.T) {
	u, session := newAgentDrivenTerminalUI(t)
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.keyMap = DefaultKeyMap()

	endDialogGrace(u)

	// Focus the pane, then ctrl+f toggles fullscreen on and off.
	u.focusTerminal()

	u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	require.True(t, u.activeTerminal.fullscreen)
	require.True(t, u.layout.terminal.Empty(), "fullscreen is not docked")
	gotCols, gotRows := session.Size()
	require.Equal(t, u.width-dialog.TerminalFrameCols, gotCols, "fullscreen width")
	require.Equal(t, u.height-terminalFullWindowChrome, gotRows, "fullscreen height")

	u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	require.False(t, u.activeTerminal.fullscreen)
	require.False(t, u.layout.terminal.Empty())
	gotCols, gotRows = session.Size()
	ghostCols, ghostRows := u.terminalGhostSize()
	require.Equal(t, ghostCols, gotCols)
	require.Equal(t, ghostRows, gotRows)
}

// TestUserTerminalCtrlFStaysEditorKey checks that a user-owned terminal
// keeps ctrl+f as the editor's attachment key while the user is typing;
// only a focused terminal toggles fullscreen.
func TestUserTerminalCtrlFStaysEditorKey(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.keyMap = DefaultKeyMap()

	// The user tabbed away, through the chat, to the editor.
	_ = u.cycleTerminalFocus()
	_ = u.cycleTerminalFocus()
	require.Equal(t, uiFocusEditor, u.focus)

	u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	require.False(t, u.activeTerminal.fullscreen, "ctrl+f must stay the editor's attach key")
}

// TestNewSessionHidesTerminalKeepingProcess checks that starting a new
// session hides the terminal panel, while the process keeps running in the
// background. (Before, the panel was drawn fullscreen: with no chat area to
// dock into, the terminal took over the window.)
func TestNewSessionHidesTerminalKeepingProcess(t *testing.T) {
	needsPOSIXShell(t)

	u, term := newAttachedTerminalUI(t)
	u.session = &session.Session{ID: "sess-A"}
	u.header = newHeader(u.com)
	require.NotNil(t, u.activeTerminal)

	_ = runCmdSync(u.newSession())

	require.Nil(t, u.activeTerminal, "no terminal is shown on the landing state")
	require.Equal(t, uiLanding, u.state)
	require.Equal(t, uiFocusEditor, u.focus, "focus returns to the editor")

	require.NotNil(t, u.detachedTerminal, "the session is kept for later")
	require.Same(t, term, u.detachedTerminal.session)
	require.Equal(t, "sess-A", u.detachedTerminal.chatSessionID)
	require.False(t, term.Exited(), "the process keeps running")
}

// TestSessionSwitchHidesAndRestoresTerminal checks that the panel belongs to
// the chat session it was opened in: switching away hides it, coming back
// brings it back.
func TestSessionSwitchHidesAndRestoresTerminal(t *testing.T) {
	needsPOSIXShell(t)

	u, term := newAttachedTerminalUI(t)
	u.session = &session.Session{ID: "sess-A"}
	u.header = newHeader(u.com)

	// Switch to another chat session.
	_, _ = u.Update(loadSessionMsg{session: &session.Session{ID: "sess-B"}})
	require.Nil(t, u.activeTerminal, "the panel hides on the switch")
	require.NotNil(t, u.detachedTerminal)
	require.False(t, term.Exited(), "switching does not end the process")

	// Come back to the session that owns it.
	_, _ = u.Update(loadSessionMsg{session: &session.Session{ID: "sess-A"}})
	require.NotNil(t, u.activeTerminal, "the panel comes back")
	require.Same(t, term, u.activeTerminal.session, "the same process is shown")
	require.NotNil(t, u.activeTerminal)
	require.Nil(t, u.detachedTerminal)
}

// TestSessionSwitchRestoresFullscreen checks that the fullscreen view is
// restored along with the panel.
func TestSessionSwitchRestoresFullscreen(t *testing.T) {
	needsPOSIXShell(t)

	u, _ := newAgentDrivenTerminalUI(t)
	u.session = &session.Session{ID: "sess-A"}
	u.header = newHeader(u.com)

	u.focusTerminal()
	u.setTerminalFullscreen(true)
	require.True(t, u.activeTerminal.fullscreen)

	_, _ = u.Update(loadSessionMsg{session: &session.Session{ID: "sess-B"}})
	require.Nil(t, u.activeTerminal)

	_, _ = u.Update(loadSessionMsg{session: &session.Session{ID: "sess-A"}})
	require.NotNil(t, u.activeTerminal)
	require.True(t, u.activeTerminal.fullscreen, "the fullscreen view is restored")
}

// TestSessionSwitchDropsDeadTerminal checks that a terminal whose process
// ended while hidden is not restored, and is cleared so a new one can start.
func TestSessionSwitchDropsDeadTerminal(t *testing.T) {
	u, term := newAttachedTerminalUI(t)
	u.session = &session.Session{ID: "sess-A"}
	u.header = newHeader(u.com)

	_ = runCmdSync(u.detachTerminal())
	require.NoError(t, term.Kill())
	select {
	case <-term.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit in time")
	}

	_, _ = u.Update(loadSessionMsg{session: &session.Session{ID: "sess-A"}})
	require.Nil(t, u.activeTerminal, "a dead terminal is not restored")
	require.Nil(t, u.detachedTerminal)
	_, stillRegistered := shell.GetInteractiveSessionManager().Get(term.ID())
	require.False(t, stillRegistered, "the dead session is dropped from the manager")
}

// TestTerminalsDialogOpensHiddenTerminalsChat checks that picking a
// terminal hidden with another chat opens that chat, which shows it.
func TestTerminalsDialogOpensHiddenTerminalsChat(t *testing.T) {
	needsPOSIXShell(t)

	u, term := newAttachedTerminalUI(t)
	u.session = &session.Session{ID: "sess-A"}
	u.header = newHeader(u.com)
	_, _ = u.Update(loadSessionMsg{session: &session.Session{ID: "sess-B"}})
	require.NotNil(t, u.detachedTerminal)

	cmd := u.showTerminal(term)
	require.NotNil(t, cmd, "the chat the terminal belongs to is loaded")
	require.Nil(t, u.activeTerminal, "nothing shows until that chat is open")
}

// TestTerminalsDialogKillFreesHiddenSlot checks that ending a hidden
// terminal from the dialog lets a new one start.
func TestTerminalsDialogKillFreesHiddenSlot(t *testing.T) {
	needsPOSIXShell(t)

	u, term := newAttachedTerminalUI(t)
	u.session = &session.Session{ID: "sess-A"}
	u.header = newHeader(u.com)
	_, _ = u.Update(loadSessionMsg{session: &session.Session{ID: "sess-B"}})

	_ = runCmdSync(u.killTerminal(term))
	select {
	case <-term.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit in time")
	}

	require.Nil(t, u.detachedTerminal)
	_, active := shell.GetInteractiveSessionManager().Active()
	require.False(t, active, "the terminal slot is free again")
}

func TestAgentDrivenTerminalFullscreenAbsorbsKeys(t *testing.T) {
	u, _ := newAgentDrivenTerminalUI(t)

	// Fullscreen covers everything, so the terminal absorbs the keyboard
	// even though the agent owns the session.
	u.setTerminalFullscreen(true)
	require.Equal(t, uiFocusTerminal, u.focus)
	require.True(t, u.activeTerminal.fullscreen)

	_ = u.cycleTerminalFocus()
	require.False(t, u.activeTerminal.fullscreen)
	require.Equal(t, uiFocusMain, u.focus)
}

func TestTerminalTakesEverythingWhenFullscreen(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)

	u.setTerminalFullscreen(true)
	require.True(t, u.activeTerminal.fullscreen)
	require.True(t, u.layout.terminal.Empty(), "fullscreen covers the whole window")
	require.True(t, u.terminalTakesMouse(image.Pt(2, 2), true))
	require.Equal(t, uiFocusTerminal, u.focus, "fullscreen keeps the keyboard on the terminal")

	u.setTerminalFullscreen(false)
	require.False(t, u.activeTerminal.fullscreen)
	require.False(t, u.layout.terminal.Empty())
}

func TestTerminalFocusCycle(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)
	require.Equal(t, uiFocusTerminal, u.focus)

	// terminal -> chat
	_ = u.cycleTerminalFocus()
	require.Equal(t, uiFocusMain, u.focus)

	// chat -> editor
	_ = u.cycleTerminalFocus()
	require.Equal(t, uiFocusEditor, u.focus)

	// editor -> terminal
	_ = u.cycleTerminalFocus()
	require.Equal(t, uiFocusTerminal, u.focus)
}

func TestTerminalFullscreenDropsWhenCyclingAway(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)
	u.setTerminalFullscreen(true)

	_ = u.cycleTerminalFocus()
	require.False(t, u.activeTerminal.fullscreen, "leaving the terminal docks it again")
	require.Equal(t, uiFocusMain, u.focus)
}

func TestTerminalCloseReturnsEditorFocus(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)
	require.Equal(t, uiFocusTerminal, u.focus)

	_, cmd := u.Update(dialog.TerminalExitMsg{})
	_ = runCmdSync(cmd)
	require.Nil(t, u.activeTerminal)
	require.Equal(t, uiFocusEditor, u.focus, "closing hands focus back to the editor")
}

func TestTerminalFocusRoutesKeys(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.keyMap = DefaultKeyMap()

	// While the terminal holds focus, global shortcuts belong to the child
	// process, not the UI.
	require.Equal(t, uiFocusTerminal, u.focus)
	u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	require.False(t, u.status.ShowingAll(), "focused terminal swallows ctrl+g")

	// Tabbed away, the editor gets its keys back.
	_ = u.cycleTerminalFocus()
	_ = u.cycleTerminalFocus()
	require.Equal(t, uiFocusEditor, u.focus)
	u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	require.True(t, u.status.ShowingAll(), "tabbed away, ctrl+g reaches the UI again")
}

func TestDrawTerminalHintsReplacesEditor(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.dialog = dialog.NewOverlay()
	u.keyMap = DefaultKeyMap()
	u.activeTerminal = &activeTerminalSession{}
	u.focus = uiFocusTerminal
	u.updateLayoutAndSize()
	require.False(t, u.layout.terminal.Empty(), "a docked terminal leaves the editor visible")

	scr := uv.NewScreenBuffer(u.width, u.height)
	u.drawTerminalHints(scr, u.layout.editor)

	rendered := scr.Render()
	require.Contains(t, rendered, "quit")
	require.Contains(t, rendered, "fullscreen")
	// The blurred textarea prompt (the row of colons) is what the hints
	// replace.
	require.NotContains(t, rendered, ":::")
}

// needsPOSIXShell skips tests that drive a command through the interactive
// session: on Windows those run through cmd.exe, which has none of the
// tools these tests use (sh, stty, dd, od, seq, printf, read).
func needsPOSIXShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell; cmd.exe has no sh, stty, dd or od")
	}
}

// TestTerminalExitClosesPanelBehindAnotherDialog checks that the exit still
// closes the terminal when another dialog (a permission prompt, the command
// palette) is in front of it; otherwise the panel would stay open forever
// and block every later terminal.
func TestTerminalExitClosesPanelBehindAnotherDialog(t *testing.T) {
	needsPOSIXShell(t)

	u, _ := newTerminalTestUI(t)
	session := newAgentSession(t, "true")
	_, _ = u.Update(pubsubEventTerminalRequest(terminal.Request{Command: "true", Session: session, AgentDriven: true}))
	require.NotNil(t, u.activeTerminal)

	u.dialog.OpenDialog(dialog.NewQuit(u.com, 0))

	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit")
	}
	_, _ = u.Update(dialog.TerminalExitMsg{})

	require.Nil(t, u.activeTerminal)
	require.True(t, u.dialog.ContainsDialog(dialog.QuitID), "the dialog in front stays open")
}

// TestTerminalHandoverMovesTheKeyboard follows a terminal the agent owns
// as its keyboard changes hands: the agent hands it to the user, who gives
// it back with ctrl+t and later takes it over again.
func TestTerminalHandoverMovesTheKeyboard(t *testing.T) {
	u, session := newAgentDrivenTerminalUI(t)
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.keyMap = DefaultKeyMap()
	session.HandToAgent("sess-A")

	// The agent hands it over: the open panel turns interactive and takes
	// the keyboard.
	session.HandToUser()
	_, cmd := u.Update(pubsubEventTerminalRequest(terminal.Request{
		SessionID:   "sess-A",
		Description: "Type your password",
		Session:     session,
	}))
	var told bool
	for _, msg := range runCmdSync(cmd) {
		if info, ok := msg.(util.InfoMsg); ok && strings.Contains(info.Msg, "Type your password") {
			told = true
		}
	}
	require.True(t, told, "the user learns what the agent needs")
	require.False(t, u.activeTerminal.agentDriven)
	require.Equal(t, uiFocusTerminal, u.focus)

	endDialogGrace(u)
	requireLiveSession(t, session)

	ctrlT := tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl}
	u.handleKeyPressMsg(ctrlT)
	require.True(t, session.AgentDriven(), "ctrl+t gives the keyboard back")
	require.Equal(t, "sess-A", session.Owner())
	require.True(t, u.activeTerminal.agentDriven)
	require.Equal(t, uiFocusEditor, u.focus)

	u.focusTerminal()
	u.handleKeyPressMsg(ctrlT)
	require.False(t, session.AgentDriven(), "ctrl+t takes the keyboard from the agent")
	require.False(t, u.activeTerminal.agentDriven)
	require.Equal(t, uiFocusTerminal, u.focus)
}

// TestAgentTakesTheUsersTerminal checks the panel after the user let the
// agent take their own terminal.
func TestAgentTakesTheUsersTerminal(t *testing.T) {
	u, session := newAttachedTerminalUI(t)
	_, ok := u.frontTerminal().HandKey()
	require.False(t, ok, "the user's own terminal keeps ctrl+t for its programs")

	session.HandToAgent("sess-A")
	_, cmd := u.Update(pubsubEventTerminalRequest(terminal.Request{
		SessionID:   "sess-A",
		AgentDriven: true,
		Session:     session,
	}))
	_ = runCmdSync(cmd)
	require.True(t, u.activeTerminal.agentDriven)
	require.True(t, u.activeTerminal.agentStarted, "the agent reads it now; nothing is persisted on exit")
	require.Equal(t, uiFocusEditor, u.focus)
	requireLiveSession(t, session)
	_, ok = u.frontTerminal().HandKey()
	require.True(t, ok, "an agent-driven terminal offers ctrl+t to take it over")
}

// TestHandoverReachesHiddenTerminal checks that a handover for a terminal
// hidden with its chat session sticks until the panel comes back.
func TestHandoverReachesHiddenTerminal(t *testing.T) {
	u, session := newAgentDrivenTerminalUI(t)
	session.HandToAgent("sess-A")
	_ = u.detachTerminal()
	require.Nil(t, u.activeTerminal)

	session.HandToUser()
	_, cmd := u.Update(pubsubEventTerminalRequest(terminal.Request{SessionID: "sess-A", Session: session}))
	_ = runCmdSync(cmd)
	require.Nil(t, u.activeTerminal, "a hidden terminal stays hidden")
	require.False(t, u.detachedTerminal.agentDriven)

	_ = u.restoreDetachedTerminal("sess-A")
	require.False(t, u.activeTerminal.agentDriven, "it comes back in the user's hands")
}

// TestFullscreenTerminalKeepsCompactHeader checks that a terminal covering
// the window keeps the compact header above it, without the details
// keystroke the fullscreen view has no panel for.
func TestFullscreenTerminalKeepsCompactHeader(t *testing.T) {
	u, term := newAttachedTerminalUI(t)
	u.session = &session.Session{ID: "sess-A"}
	u.header = newHeader(u.com)
	u.setTerminalFullscreen(true)

	scr := uv.NewScreenBuffer(u.width, u.height)
	u.drawTerminal(scr)
	lines := strings.Split(ansi.Strip(scr.Render()), "\n")

	require.Contains(t, lines[0], "CRUSH", "the compact header sits on the top row")
	require.NotContains(t, lines[0], "ctrl+d", "the details keystroke is left out")
	require.True(t, strings.HasPrefix(lines[1], "╭"), "the terminal frame starts below the header")

	cols, rows := term.Size()
	require.Equal(t, u.width-dialog.TerminalFrameCols, cols)
	require.Equal(t, u.height-terminalFullWindowChrome, rows)
}

// TestTerminalOpensBeneathPendingPermission checks that a terminal opening
// while a permission prompt waits stays under it, so the prompt keeps the
// keyboard and the terminal takes it once the prompt is answered.
func TestTerminalOpensBeneathPendingPermission(t *testing.T) {
	for name, agentDriven := range map[string]bool{"user": false, "agent": true} {
		t.Run(name, func(t *testing.T) {
			u, _ := newTerminalTestUI(t)
			u.keyMap = DefaultKeyMap()
			u.dialog.OpenDialogWithGrace(dialog.NewPermissions(u.com, permission.PermissionRequest{
				ID: "perm-1", ToolCallID: "call-perm", ToolName: "bash",
			}))

			session := newAgentSession(t, "sh -c 'sleep 30'")
			_, _ = u.Update(pubsubEventTerminalRequest(terminal.Request{
				ID:          "req-perm",
				ToolCallID:  "call-term",
				Command:     "sh -c 'sleep 30'",
				AgentDriven: agentDriven,
				Session:     session,
			}))
			require.NotNil(t, u.activeTerminal)
			require.Nil(t, u.frontTerminal())
			require.False(t, u.terminalHasKeyboard())
			quit, _ := u.terminalHelpBindings()
			require.NotContains(t, u.ShortHelp(), quit, "help shows the prompt's keys, not the terminal's")

			// Tab belongs to the prompt, not the terminal focus ring.
			endDialogGrace(u)
			focus := u.focus
			u.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyTab})
			require.Equal(t, focus, u.focus, "tab reaches the prompt")

			u.dialog.CloseDialog(dialog.PermissionsID)
			require.NotNil(t, u.frontTerminal(), "the terminal takes the front once answered")
		})
	}
}

// TestBuriedTerminalDrawsBlurred checks that a focused terminal covered by a
// prompt drops its focused frame, since its keys now go to the prompt.
func TestBuriedTerminalDrawsBlurred(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)
	sty := u.com.Styles.Terminal
	borderAt := func() color.Color {
		scr := uv.NewScreenBuffer(u.width, u.height)
		u.drawLayers(scr, scr.Bounds())
		// The bottom corner, which a centered dialog leaves uncovered.
		return scr.CellAt(u.layout.terminal.Min.X, u.layout.terminal.Max.Y-1).Style.Fg
	}

	require.Equal(t, hexOf(sty.BorderFocused.GetBorderTopForeground()), hexOf(borderAt()), "the front terminal is focused")

	u.dialog.OpenDialog(dialog.NewPermissions(u.com, permission.PermissionRequest{ID: "perm-1", ToolName: "bash"}))
	require.Equal(t, hexOf(sty.Border.GetBorderTopForeground()), hexOf(borderAt()), "a buried terminal is blurred")
}

// TestDockedTerminalKeepsChatDrag checks that terminal output does not end a
// drag-selection in the chat beside the panel, which it never covers.
func TestDockedTerminalKeepsChatDrag(t *testing.T) {
	u, _ := newAgentDrivenTerminalUI(t)
	u.chat.mouseDown = true

	_, _ = u.Update(dialog.TerminalOutputMsg{})
	require.True(t, u.chat.mouseDown)
}

func TestReleaseOverTerminalEndsChatDrag(t *testing.T) {
	u, session := newEchoTerminalUI(t)
	u.attachments = attachments.New(nil, attachments.Keymap{})
	u.chat.SetMessages(frameTestItems("line")...)
	u.chat.ScrollToTop()
	main, in := u.layout.main, u.layout.terminal.Min.Add(image.Pt(3, 3))
	require.Greater(t, main.Dy(), 8, "the chat needs rows away from its edges")
	selection := func() [6]int {
		startItem, startLine, startCol, endItem, endLine, endCol := u.chat.getHighlightRange()
		return [6]int{startItem, startLine, startCol, endItem, endLine, endCol}
	}

	_, _ = u.Update(tea.MouseClickMsg{X: main.Min.X + 2, Y: main.Min.Y + 2, Button: tea.MouseLeft})
	_, _ = u.Update(tea.MouseMotionMsg{X: main.Min.X + 6, Y: main.Min.Y + 4, Button: tea.MouseLeft})
	require.True(t, u.chat.HasHighlight(), "dragging over the chat selects")
	selected := selection()
	_, _ = u.Update(tea.MouseMotionMsg{X: in.X, Y: in.Y, Button: tea.MouseLeft})

	_, cmd := u.Update(tea.MouseReleaseMsg{X: in.X, Y: in.Y, Button: tea.MouseLeft})
	release := regexp.MustCompile(`\[<0;\d+;\d+m`)
	require.Eventually(t, func() bool {
		return release.MatchString(session.ScreenText())
	}, 15*time.Second, 20*time.Millisecond, "the release still reaches the terminal")
	require.Contains(t, runCmdSync(cmd), tea.Msg(copyChatHighlightMsg{}), "the release copies the selection")
	require.Equal(t, selected, selection(), "the release keeps the selection it copies")

	_, _ = u.Update(tea.MouseMotionMsg{X: main.Min.X + 4, Y: main.Min.Y + 6})
	require.Equal(t, selected, selection(), "moving the bare pointer over the chat leaves the selection alone")
}

// newEchoTerminalUI returns a chat UI with a focused user terminal whose
// child asks for mouse reports and lets the tty echo whatever reaches it.
func newEchoTerminalUI(t *testing.T) (*UI, *shell.InteractiveSession) {
	t.Helper()
	needsPOSIXShell(t)

	const command = `sh -c 'printf "\033[?1003h\033[?1006hready"; cat'`
	u, _ := newTerminalTestUI(t)
	session := newAgentSession(t, command)
	_, _ = u.Update(pubsubEventTerminalRequest(terminal.Request{
		ID: "req-echo", SessionID: "sess-A", Command: command, Session: session,
	}))
	require.Equal(t, uiFocusTerminal, u.focus)
	endDialogGrace(u)
	require.Eventually(t, func() bool {
		return strings.Contains(session.ScreenText(), "ready")
	}, 15*time.Second, 20*time.Millisecond)
	// The panel maps pointer events through the content area it last drew.
	u.drawTerminal(uv.NewScreenBuffer(u.width, u.height))
	return u, session
}

func requireScreenCount(t *testing.T, session *shell.InteractiveSession, want string, n int, msg string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return strings.Count(session.ScreenText(), want) == n
	}, 15*time.Second, 20*time.Millisecond, msg)
}

func TestFocusedTerminalTakesPaste(t *testing.T) {
	u, session := newEchoTerminalUI(t)

	_, _ = u.Update(tea.PasteMsg{Content: "zzpasted"})
	requireScreenCount(t, session, "zzpasted", 1, "the paste reaches the child")
}

// TestTerminalForwardsPointerToChild checks that motion, release, and wheel
// events over the panel reach a child that asked for mouse reports, with one
// wheel report per coalesced sample.
func TestTerminalForwardsPointerToChild(t *testing.T) {
	u, session := newEchoTerminalUI(t)
	in := u.layout.terminal.Min.Add(image.Pt(3, 3))

	_, _ = u.Update(tea.MouseMotionMsg{X: in.X, Y: in.Y})
	requireScreenCount(t, session, "[<35;", 1, "motion reaches the child")

	_, _ = u.Update(tea.MouseReleaseMsg{X: in.X, Y: in.Y, Button: tea.MouseLeft})
	release := regexp.MustCompile(`\[<0;\d+;\d+m`)
	require.Eventually(t, func() bool {
		return release.MatchString(session.ScreenText())
	}, 15*time.Second, 20*time.Millisecond, "release reaches the child")

	_, _ = u.Update(common.CoalescedWheelMsg{
		Mouse:  tea.Mouse{X: in.X, Y: in.Y, Button: tea.MouseWheelDown},
		DeltaY: 3,
	})
	requireScreenCount(t, session, "[<65;", 3, "each wheel sample reaches the child")

	// A diagonal scroll coalesces both axes under the last sample's button;
	// each axis still reaches the child as itself.
	_, _ = u.Update(common.CoalescedWheelMsg{
		Mouse:  tea.Mouse{X: in.X, Y: in.Y, Button: tea.MouseWheelRight},
		DeltaX: 1,
		DeltaY: 2,
	})
	requireScreenCount(t, session, "[<65;", 5, "vertical samples stay vertical")
	requireScreenCount(t, session, "[<67;", 1, "horizontal samples stay horizontal")
}

func TestTerminalTakesWheelOverDetailsOverlay(t *testing.T) {
	u, session := newEchoTerminalUI(t)
	in := u.layout.terminal.Min.Add(image.Pt(3, 3))
	u.isCompact, u.detailsOpen = true, true
	u.detailsDrawn = u.layout.area

	_, _ = u.Update(common.CoalescedWheelMsg{
		Mouse:  tea.Mouse{X: in.X, Y: in.Y, Button: tea.MouseWheelDown},
		DeltaY: 1,
	})
	requireScreenCount(t, session, "[<65;", 1, "the wheel reaches the terminal")
}

func TestFullscreenTerminalTakesWheelOverInlineEditor(t *testing.T) {
	u, session := newEchoTerminalUI(t)
	u.activeInline = dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "answer", Type: question.TypeFreeText, Text: "Answer",
		Description: strings.Repeat("Question context.  \n", 40),
	}}})
	u.header = newHeader(u.com)
	u.setTerminalFullscreen(true)
	u.updateLayoutAndSize()
	u.drawTerminal(uv.NewScreenBuffer(u.width, u.height))
	at := u.layout.editor.Min.Add(image.Pt(1, 1))
	require.True(t, at.In(u.layout.editor), "the inline form must have an editor area")

	_, _ = u.Update(common.CoalescedWheelMsg{
		Mouse:  tea.Mouse{X: at.X, Y: at.Y, Button: tea.MouseWheelDown},
		DeltaY: 1,
	})
	requireScreenCount(t, session, "[<65;", 1, "the wheel reaches the terminal over the hidden form")
}

func TestShortWindowTerminalTakesPointerOverHiddenViews(t *testing.T) {
	u, session := newEchoTerminalUI(t)
	u.activeInline = dialog.NewQuestionForm(u.com.Styles, question.Request{Questions: []question.Question{{
		ID: "answer", Type: question.TypeFreeText, Text: "Answer",
	}}})
	u.header = newHeader(u.com)
	u.height = 16
	u.updateLayoutAndSize()
	require.False(t, u.activeTerminal.fullscreen)
	require.True(t, u.layout.terminal.Empty(), "the window must be too short to dock the terminal")
	u.drawTerminal(uv.NewScreenBuffer(u.width, u.height))

	hidden := []struct {
		name string
		area image.Rectangle
	}{{"chat", u.layout.main}, {"form", u.layout.editor}}
	for i, view := range hidden {
		at := view.area.Min.Add(image.Pt(1, 1))
		require.True(t, at.In(view.area), "the %s must have an area", view.name)

		_, _ = u.Update(tea.MouseClickMsg{X: at.X, Y: at.Y, Button: tea.MouseLeft})
		requireScreenCount(t, session, "[<0;", i+1, "a click over the hidden "+view.name+" reaches the terminal")
		_, _ = u.Update(common.CoalescedWheelMsg{
			Mouse:  tea.Mouse{X: at.X, Y: at.Y, Button: tea.MouseWheelDown},
			DeltaY: 1,
		})
		requireScreenCount(t, session, "[<65;", i+1, "the wheel over the hidden "+view.name+" reaches the terminal")
	}
}

// TestScrollbarDragKeepsPointerOverTerminal checks that a conversation
// scrollbar drag keeps the pointer when it crosses the docked terminal,
// which otherwise takes the motion and release over its panel.
func TestScrollbarDragKeepsPointerOverTerminal(t *testing.T) {
	u, _ := newEchoTerminalUI(t)
	u.chat.SetMessages(frameTestItems("message")...)
	u.chat.ScrollToTop()
	x, top := u.layout.main.Max.X-1, u.layout.main.Min.Y
	u.Update(tea.MouseClickMsg(tea.Mouse{X: x, Y: top, Button: tea.MouseLeft}))
	require.True(t, u.chat.scrollbarMouse.Dragging(), "the press grabs the thumb")
	require.Zero(t, u.chat.Offset())

	in := u.layout.terminal.Min.Add(image.Pt(3, 3))
	u.Update(tea.MouseMotionMsg(tea.Mouse{X: in.X, Y: in.Y, Button: tea.MouseLeft}))
	require.Positive(t, u.chat.Offset(), "the drag follows the pointer over the terminal")
	u.Update(tea.MouseReleaseMsg(tea.Mouse{X: in.X, Y: in.Y, Button: tea.MouseLeft}))
	require.False(t, u.chat.scrollbarMouse.Dragging(), "a release over the terminal ends the drag")
}

// TestTerminalClearsControlHover checks that moving onto the terminal, which
// sits right above the pills, drops the hover of the control the pointer left.
func TestTerminalClearsControlHover(t *testing.T) {
	u, _ := newEchoTerminalUI(t)
	u.chromeMouse.hovered = chromePillsToggle
	in := u.layout.terminal.Min.Add(image.Pt(3, 3))

	_, _ = u.Update(tea.MouseMotionMsg{X: in.X, Y: in.Y})
	require.Equal(t, chromeNone, u.chromeMouse.hovered)
}

// TestSessionSidebarSharesPointerWithTerminal checks that moving from the
// session sidebar's edge into the docked terminal beside it drops the edge's
// hover, and that dragging the edge keeps the pointer over the terminal.
func TestSessionSidebarSharesPointerWithTerminal(t *testing.T) {
	u, _ := newAttachedTerminalUI(t)
	edge := image.Pt(u.layout.sessions.Max.X-1, u.layout.terminal.Min.Y+3)
	in := u.layout.terminal.Min.Add(image.Pt(20, 3))
	require.True(t, u.sessionDividerAt(edge.X, edge.Y))

	_, _ = u.Update(tea.MouseMotionMsg{X: edge.X, Y: edge.Y})
	require.True(t, u.sessions.hovered)
	_, _ = u.Update(tea.MouseMotionMsg{X: in.X, Y: in.Y})
	require.False(t, u.sessions.hovered, "the terminal takes the hover")

	width := u.layout.sessions.Dx()
	_, _ = u.Update(tea.MouseClickMsg{X: edge.X, Y: edge.Y, Button: tea.MouseLeft})
	_, _ = u.Update(tea.MouseMotionMsg{X: in.X, Y: in.Y, Button: tea.MouseLeft})
	require.Greater(t, u.layout.sessions.Dx(), width, "the drag follows the pointer over the terminal")
	_, _ = u.Update(tea.MouseReleaseMsg{X: in.X, Y: in.Y, Button: tea.MouseLeft})
	require.False(t, u.sessions.dragging)
}

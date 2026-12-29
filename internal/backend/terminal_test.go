package backend

import (
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/terminal"
	"github.com/stretchr/testify/require"
)

func TestTerminalClientRouting(t *testing.T) {
	t.Parallel()

	ws := &Workspace{clients: map[string]*clientState{
		// An editor plugin that follows the session sorts first, but it
		// cannot open terminals.
		"0-editor":   {streams: 1, currentSessionID: "chat"},
		"b-viewer":   {streams: 1, terminalStreams: 1, currentSessionID: "chat"},
		"a-viewer":   {streams: 1, terminalStreams: 1, currentSessionID: "chat"},
		"elsewhere":  {streams: 1, terminalStreams: 1, currentSessionID: "other"},
		"held":       {currentSessionID: "chat"},
		"pinned-off": {streams: 1, terminalStreams: 1, currentSessionID: "other"},
	}}

	got, err := ws.terminalClient("chat", "")
	require.NoError(t, err)
	require.Equal(t, "a-viewer", got, "a TUI viewing the session, picked stably")

	got, err = ws.terminalClient("chat", "pinned-off")
	require.NoError(t, err)
	require.Equal(t, "pinned-off", got, "the client that runs the session's terminals keeps them")

	got, err = ws.terminalClient("chat", "held")
	require.NoError(t, err)
	require.Equal(t, "a-viewer", got, "a client without a live stream cannot run calls")

	got, err = ws.terminalClient("chat", "0-editor")
	require.NoError(t, err)
	require.Equal(t, "a-viewer", got, "a client that hosts no terminals is never picked")

	_, err = ws.terminalClient("nobody", "")
	require.ErrorIs(t, err, terminal.ErrUnavailable)
}

func TestTerminalClientRoutingWithViewers(t *testing.T) {
	t.Parallel()

	ws := &Workspace{clients: map[string]*clientState{
		// A phone answers password prompts but asks the server to run
		// the terminals, so it is never routed a call.
		"0-phone": {streams: 1, terminalStreams: 1, viewStreams: 1, currentSessionID: "chat"},
		"tui":     {streams: 1, terminalStreams: 1, currentSessionID: "chat"},
	}}

	got, err := ws.terminalClient("chat", "")
	require.NoError(t, err)
	require.Equal(t, "tui", got, "a TUI viewing the session keeps running its terminals")

	got, err = ws.terminalClient("other", "")
	require.NoError(t, err)
	require.Equal(t, terminal.Here, got, "with no TUI on the session, the server runs them for the viewer")

	got, err = ws.terminalClient("chat", "0-phone")
	require.NoError(t, err)
	require.Equal(t, "tui", got, "a viewer is not pinned as a host")

	delete(ws.clients, "0-phone")
	_, err = ws.terminalClient("other", "")
	require.ErrorIs(t, err, terminal.ErrUnavailable, "nobody could see a terminal run here")
}

// TestTerminalClientRoutingWithEditor guards an editor that runs a thread's
// commands in its own terminals: a phone on the same workspace must not
// move the thread's terminals to the server, where the editor cannot show
// them.
func TestTerminalClientRoutingWithEditor(t *testing.T) {
	t.Parallel()

	ws := &Workspace{clients: map[string]*clientState{
		"phone":  {streams: 1, terminalStreams: 1, viewStreams: 1},
		"editor": {streams: 1},
	}}
	// The hosts of sessions are shared by the whole process.
	thread := t.Name()
	host := func(ops ...string) {
		tools.SetHost(thread, &hostProxy{ws: ws, sessionID: thread, clientID: "editor", ops: ops})
	}
	t.Cleanup(func() { tools.SetHost(thread, nil) })

	host("read", "write", "run")
	_, err := ws.terminalClient(thread, "")
	require.ErrorIs(t, err, terminal.ErrUnavailable, "the thread's commands belong in the editor")
	got, err := ws.terminalClient("chat", "")
	require.NoError(t, err)
	require.Equal(t, terminal.Here, got, "other sessions are not the editor's")

	host("read", "write")
	got, err = ws.terminalClient(thread, "")
	require.NoError(t, err)
	require.Equal(t, terminal.Here, got, "an editor that runs no commands has no terminal to keep")

	host("run")
	ws.clients["tui"] = &clientState{streams: 1, terminalStreams: 1, currentSessionID: thread}
	got, err = ws.terminalClient(thread, "")
	require.NoError(t, err)
	require.Equal(t, "tui", got, "a TUI viewing the thread runs its terminals, as without a phone")

	delete(ws.clients, "tui")
	delete(ws.clients, "editor")
	got, err = ws.terminalClient(thread, "")
	require.NoError(t, err)
	require.Equal(t, terminal.Here, got, "an editor that left runs nothing any more")
}

// TestTerminalClientRoutingToUsersTerminal guards a terminal the user opened
// on the server from a phone while a TUI views the same session: the agent has
// to find it, unless it is private.
func TestTerminalClientRoutingToUsersTerminal(t *testing.T) {
	t.Parallel()

	for private, want := range map[bool]string{false: terminal.Here, true: "tui"} {
		session, err := shell.NewInteractiveSession(shell.InteractiveSessionOptions{
			WorkingDir: t.TempDir(), UserChat: "chat", Private: private,
		})
		require.NoError(t, err)
		ws := &Workspace{
			clients: map[string]*clientState{
				"tui": {streams: 1, terminalStreams: 1, currentSessionID: "chat"},
			},
			terminals: map[string]*hostedTerminal{
				"001": {session: session, req: terminal.Request{SessionID: "chat"}},
			},
		}
		for _, preferred := range []string{"", "tui"} {
			got, err := ws.terminalClient("chat", preferred)
			require.NoError(t, err)
			require.Equal(t, want, got, "private: %t, served last by %q", private, preferred)
		}

		require.NoError(t, session.Kill())
		waitDone(t, session)
		got, err := ws.terminalClient("chat", "")
		require.NoError(t, err)
		require.Equal(t, "tui", got, "it ended")
	}
}

func TestTerminalViewersMakeTerminalsAvailable(t *testing.T) {
	t.Parallel()

	b, _ := newTestBackend(t)
	ws, _ := insertTestWorkspace(t, b, t.TempDir())
	ws.App = &app.App{Terminal: terminal.NewService()}
	ws.clients["phone"] = &clientState{streams: 1}

	b.AttachTerminalViewer(ws.ID, "phone")
	require.True(t, ws.Terminal.Available())
	b.DetachTerminalViewer(ws.ID, "phone")
	require.False(t, ws.Terminal.Available())

	b.AttachTerminalViewer(ws.ID, "phone")
	ws.clientsMu.Lock()
	forgetClient(ws, "phone", ws.clients["phone"])
	ws.clientsMu.Unlock()
	require.False(t, ws.Terminal.Available(), "a viewer that is gone shows nothing")
}

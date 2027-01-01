package backend

import (
	"context"
	"encoding/json/jsontext"
	"image/color"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTerminalSpans(t *testing.T) {
	t.Parallel()

	red := uv.Style{Fg: ansi.Red, Attrs: uv.AttrBold}
	row := []uv.Cell{
		{Content: "o", Width: 1, Style: red},
		{Content: "k", Width: 1, Style: red},
		{Content: " ", Width: 1},
		{Content: "界", Width: 2},
		{Width: 0},
		{Content: "", Width: 1},
		{Content: " ", Width: 1},
	}
	require.Equal(t, []proto.TerminalSpan{
		{Text: "ok", Fg: "1", Bold: true},
		{Text: " 界"},
	}, terminalSpans(row), "trailing blanks are left out and wide characters keep one cell")

	require.Equal(t, []proto.TerminalSpan{}, terminalSpans(make([]uv.Cell, 4)))
	require.Equal(t, []proto.TerminalSpan{{Text: "  ", Bg: "4"}}, terminalSpans([]uv.Cell{
		{Content: " ", Width: 1, Style: uv.Style{Bg: ansi.Blue}},
		{Content: " ", Width: 1, Style: uv.Style{Bg: ansi.Blue}},
	}), "a colored blank shows")
}

func TestTerminalColor(t *testing.T) {
	t.Parallel()

	require.Empty(t, terminalColor(nil))
	require.Equal(t, "9", terminalColor(ansi.BrightRed))
	require.Equal(t, "208", terminalColor(ansi.IndexedColor(208)))
	require.Equal(t, "#ff8000", terminalColor(color.RGBA{R: 0xff, G: 0x80, A: 0xff}))
}

// hostedWorkspace returns a workspace of b whose app opens terminals for an
// attached viewer.
func hostedWorkspace(t *testing.T, b *Backend, linger time.Duration) *Workspace {
	t.Helper()
	ws, _ := insertTestWorkspace(t, b, t.TempDir())
	ws.terminalLinger = linger
	ws.App = &app.App{Terminal: terminal.NewService()}
	ws.ctx, ws.cancel = context.WithCancel(t.Context())
	t.Cleanup(ws.cancel)
	ws.clients["phone"] = &clientState{streams: 1}
	b.AttachTerminalViewer(ws.ID, "phone")
	ws.hostTerminals()
	return ws
}

func startHosted(t *testing.T, ws *Workspace, command string, agentDriven bool) *shell.InteractiveSession {
	t.Helper()
	session, err := shell.NewInteractiveSession(shell.InteractiveSessionOptions{
		Command:     command,
		WorkingDir:  t.TempDir(),
		Cols:        40,
		Rows:        10,
		Owner:       "chat",
		AgentDriven: agentDriven,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = session.Kill()
		select {
		case <-session.Done():
		case <-time.After(5 * time.Second):
		}
		_ = session.Close()
	})
	_, err = ws.Terminal.Show(t.Context(), terminal.Request{
		SessionID:   "chat",
		ToolCallID:  "call-1",
		Command:     command,
		Description: "Log in",
		AgentDriven: agentDriven,
		Session:     session,
	})
	require.NoError(t, err)
	return session
}

// screenText joins a screen's rows as plain text.
func screenText(screen proto.TerminalScreen) string {
	var b strings.Builder
	for _, line := range screen.Lines {
		for _, span := range line {
			b.WriteString(span.Text)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// waitScreen follows the terminal's screen until it holds text.
func waitScreen(t *testing.T, b *Backend, ws *Workspace, id, text string) proto.TerminalScreen {
	t.Helper()
	var screen proto.TerminalScreen
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var err error
		screen, err = b.TerminalScreen(t.Context(), ws.ID, id, screen.Version, time.Second)
		require.NoError(t, err)
		if strings.Contains(screenText(screen), text) {
			return screen
		}
	}
	t.Fatalf("the screen never showed %q:\n%s", text, screenText(screen))
	return screen
}

func TestHostedTerminalIsShownAndTypedInto(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("reads a line with sh")
	}

	b, _ := newTestBackend(t)
	ws := hostedWorkspace(t, b, 0)
	events := ws.terminalBroker().Subscribe(t.Context())
	session := startHosted(t, ws, `printf 'name? '; read name; printf 'hi %s\n' "$name"; sleep 30`, false)
	id := session.ID()

	created := nextTerminalEvent(t, events)
	require.Equal(t, pubsub.CreatedEvent, created.Type)
	require.Equal(t, id, created.Payload.ID)
	require.Equal(t, "chat", created.Payload.SessionID)
	require.Equal(t, "Log in", created.Payload.Description)
	require.True(t, created.Payload.UserControlled)

	listed, err := b.ListTerminals(ws.ID)
	require.NoError(t, err)
	require.Len(t, listed, 1)

	screen := waitScreen(t, b, ws, id, "name?")
	require.Equal(t, 40, screen.Cols)
	require.Equal(t, 10, screen.Rows)

	require.ErrorIs(t, b.TerminalInput(ws.ID, id, proto.TerminalInput{Text: "ada", Keys: []string{"no-such-key"}}), ErrInvalidTerminal)
	require.NoError(t, b.TerminalInput(ws.ID, id, proto.TerminalInput{Text: "ada", Keys: []string{"enter"}}))
	waitScreen(t, b, ws, id, "hi ada")

	require.NoError(t, b.ResizeTerminal(ws.ID, id, proto.TerminalResize{Cols: 60, Rows: 12}))
	screen, err = b.TerminalScreen(t.Context(), ws.ID, id, 0, 0)
	require.NoError(t, err)
	require.Equal(t, 60, screen.Cols)
	require.ErrorIs(t, b.ResizeTerminal(ws.ID, id, proto.TerminalResize{Cols: 1, Rows: 1}), ErrInvalidTerminal)

	require.NoError(t, b.ControlTerminal(ws.ID, id, proto.TerminalControl{Action: proto.TerminalControlAgent}))
	handed := nextTerminalEvent(t, events)
	require.Equal(t, pubsub.UpdatedEvent, handed.Type)
	require.False(t, handed.Payload.UserControlled)
	require.ErrorIs(t, b.TerminalInput(ws.ID, id, proto.TerminalInput{Text: "x"}), ErrAgentHoldsKeyboard)

	require.NoError(t, b.ControlTerminal(ws.ID, id, proto.TerminalControl{Action: proto.TerminalControlKill}))
	for {
		ev := nextTerminalEvent(t, events)
		if ev.Payload.Exited {
			break
		}
	}

	_, err = b.TerminalScreen(t.Context(), ws.ID, "missing", 0, 0)
	require.ErrorIs(t, err, ErrTerminalNotFound)
	require.ErrorIs(t, b.ControlTerminal(ws.ID, id, proto.TerminalControl{Action: "dance"}), ErrInvalidTerminal)
}

func TestHostedTerminalIsForgottenAfterItEnds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	t.Parallel()

	b, _ := newTestBackend(t)
	ws := hostedWorkspace(t, b, 10*time.Millisecond)
	events := ws.terminalBroker().Subscribe(t.Context())
	session := startHosted(t, ws, "true", true)

	for {
		ev := nextTerminalEvent(t, events)
		if ev.Type == pubsub.DeletedEvent {
			require.Equal(t, session.ID(), ev.Payload.ID)
			require.True(t, ev.Payload.Exited)
			break
		}
	}
	listed, err := b.ListTerminals(ws.ID)
	require.NoError(t, err)
	require.Empty(t, listed)
}

// TestHostedTerminalIsFollowedOnce guards against another watcher for each
// time the agent asks to show a terminal, which it does whenever it hands
// it over or takes it back: the watchers would share the session's change
// signals, and a viewer hear of only some of its changes.
func TestHostedTerminalIsFollowedOnce(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("reads lines with sh")
	}

	b, _ := newTestBackend(t)
	ws := hostedWorkspace(t, b, 0)
	events := ws.terminalBroker().Subscribe(t.Context())
	session := startHosted(t, ws, `stty -echo; while read -r line; do echo "got $line"; done`, true)
	require.Equal(t, pubsub.CreatedEvent, nextTerminalEvent(t, events).Type)

	for _, req := range []terminal.Request{
		{ToolCallID: "handover", Description: "Enter the code"},
		{ToolCallID: "take", AgentDriven: true},
		{ToolCallID: "handover-2", Description: "Enter the next code"},
	} {
		if req.AgentDriven {
			session.HandToAgent("chat")
		} else {
			session.HandToUser()
		}
		showAgain(t, ws, session, req)
		// The keyboard changing hands is announced too, on its own.
		var ev pubsub.Event[proto.Terminal]
		for ev.Payload.ToolCallID != req.ToolCallID {
			ev = nextTerminalEvent(t, events)
			require.Equal(t, pubsub.UpdatedEvent, ev.Type, "it is the same terminal")
		}
		require.Equal(t, req.Description, ev.Payload.Description)
		require.Equal(t, !req.AgentDriven, ev.Payload.UserControlled)
	}
	listed, err := b.ListTerminals(ws.ID)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, "handover-2", listed[0].ToolCallID)

	var screen proto.TerminalScreen
	for i := range 6 {
		line := strconv.Itoa(i)
		require.NoError(t, b.TerminalInput(ws.ID, session.ID(), proto.TerminalInput{Text: line, Keys: []string{"enter"}}))
		for !strings.Contains(screenText(screen), "got "+line) {
			next, err := b.TerminalScreen(t.Context(), ws.ID, session.ID(), screen.Version, 10*time.Second)
			require.NoError(t, err)
			require.Greater(t, next.Version, screen.Version, "nobody heard of the answer to line %s", line)
			screen = next
		}
	}
}

// TestHostedTerminalShownAgainAfterItEnded covers a program that ends while
// the agent hands it over: it stays the same terminal, and is forgotten once.
func TestHostedTerminalShownAgainAfterItEnded(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}

	b, _ := newTestBackend(t)
	ws := hostedWorkspace(t, b, 2*time.Second)
	events := ws.terminalBroker().Subscribe(t.Context())
	session := startHosted(t, ws, "exit 3", true)
	// It may be over already as it is announced, which is not yet the event
	// that says so.
	for ev := nextTerminalEvent(t, events); ev.Type == pubsub.CreatedEvent || !ev.Payload.Exited; {
		ev = nextTerminalEvent(t, events)
	}

	showAgain(t, ws, session, terminal.Request{ToolCallID: "handover"})
	shown := nextTerminalEvent(t, events)
	require.Equal(t, pubsub.UpdatedEvent, shown.Type)
	require.Equal(t, "handover", shown.Payload.ToolCallID)
	require.True(t, shown.Payload.Exited)
	require.Equal(t, 3, shown.Payload.ExitCode)

	require.Equal(t, pubsub.DeletedEvent, nextTerminalEvent(t, events).Type)
	listed, err := b.ListTerminals(ws.ID)
	require.NoError(t, err)
	require.Empty(t, listed)
	select {
	case ev := <-events:
		t.Fatalf("a forgotten terminal was announced again: %+v", ev)
	case <-time.After(500 * time.Millisecond):
	}
}

// TestHostedTerminalHandoverDuringOutput guards against missing that the
// keyboard changed hands while the watcher is busy with the program's
// output.
func TestHostedTerminalHandoverDuringOutput(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}

	b, _ := newTestBackend(t)
	ws := hostedWorkspace(t, b, 0)
	events := ws.terminalBroker().Subscribe(t.Context())
	session := startHosted(t, ws, `while :; do echo tick; sleep 0.01; done`, true)
	require.Equal(t, pubsub.CreatedEvent, nextTerminalEvent(t, events).Type)

	// Holds the watcher up at some output, until more waits for it.
	hosted, err := b.hostedTerminal(ws.ID, session.ID())
	require.NoError(t, err)
	hosted.mu.Lock()
	busy := func() bool { return len(session.Dirty()) == 1 }
	held := assert.Eventually(t, busy, 10*time.Second, 20*time.Millisecond)
	err = b.ControlTerminal(ws.ID, session.ID(), proto.TerminalControl{Action: proto.TerminalControlUser})
	hosted.mu.Unlock()
	require.True(t, held, "the program printed nothing")
	require.NoError(t, err)
	require.True(t, nextTerminalEvent(t, events).Payload.UserControlled)
}

// TestClosedWorkspaceEndsHostedTerminals covers a program still running when
// its workspace closes, whichever way that happens.
func TestClosedWorkspaceEndsHostedTerminals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	for name, leave := range map[string]func(b *Backend, workspaceID, clientID string) error{
		"deleted": func(b *Backend, workspaceID, clientID string) error {
			err := b.DeleteWorkspace(workspaceID, clientID)
			b.DetachClient(workspaceID, clientID)
			return err
		},
		"last client gone": func(b *Backend, workspaceID, clientID string) error {
			b.SetDetachGrace(time.Millisecond)
			b.DetachClient(workspaceID, clientID)
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, ws := newProviderWorkspace(t, "http://127.0.0.1:1")
			phone := attachViewer(t, b, ws)
			session := openTerminal(t, ws, "chat", "sleep 30")

			require.NoError(t, leave(b, ws.ID, phone))
			waitDone(t, session)
			_, running := shell.GetInteractiveSessionManager().Active()
			require.False(t, running, "a session of another workspace could not open a terminal")
		})
	}
}

// TestUsersTerminalAndTheAgent checks what the agent may do with a terminal
// the user opened. As in the TUI, it can read one that is not private, and
// drive it once the user agreed. The chat then keeps nothing of it.
func TestUsersTerminalAndTheAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	b, ws := newProviderWorkspace(t, "http://127.0.0.1:1")
	attachViewer(t, b, ws)
	chat, err := b.CreateSession(t.Context(), ws.ID, "chat")
	require.NoError(t, err)
	open := func(command string, private bool) *shell.InteractiveSession {
		t.Helper()
		opened, err := b.OpenTerminal(t.Context(), ws.ID, proto.TerminalOpen{SessionID: chat.ID, Command: command, Private: private})
		require.NoError(t, err)
		session, ok := shell.GetInteractiveSessionManager().Get(opened.ID)
		require.True(t, ok)
		return session
	}
	// ask has the agent of a chat use its terminal tool, which gets every
	// permission it asks for.
	require.NoError(t, b.SetPermissionMode(ws.ID, permission.PermissionModeYolo))
	tool := tools.NewTerminalTool(ws.Permissions, ws.Terminal, ws.Path, t.TempDir(), nil, nil)
	ask := func(chat, input string) string {
		t.Helper()
		ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, chat)
		resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call", Name: tools.TerminalToolName, Input: jsontext.Value(input)})
		// A refusal is an error result, whose text is what the model reads.
		if len(resp.Parts) == 0 {
			require.NoError(t, err)
		}
		var text strings.Builder
		for _, part := range resp.Parts {
			if part.Kind == fantasy.PartText {
				text.WriteString(part.Text)
			}
		}
		return text.String()
	}

	events := ws.terminalBroker().Subscribe(t.Context())
	users := open(`printf 'code? '; read code; echo "got $code"`, false)
	created := nextTerminalEvent(t, events)
	require.Equal(t, pubsub.CreatedEvent, created.Type)
	require.Equal(t, users.ID(), created.Payload.ID)
	require.True(t, created.Payload.UserOpened)
	require.True(t, created.Payload.UserControlled)
	require.Contains(t, ask(chat.ID, `{"action":"read","wait_for":"code?"}`), "The user holds the keyboard")
	require.Contains(t, ask(chat.ID, `{"action":"write","text":"1234"}`), "belongs to the user")
	require.Contains(t, ask(chat.ID, `{"action":"kill"}`), "belongs to the user")
	require.Contains(t, ask("other", `{"action":"read"}`), "no terminal session is running")
	require.Contains(t, ask("other", `{"action":"start","command":"true"}`), "from another chat")

	require.Contains(t, ask(chat.ID, `{"action":"take"}`), "You now hold the keyboard")
	listed, err := b.ListTerminals(ws.ID)
	require.NoError(t, err)
	require.True(t, listed[0].UserOpened)
	require.False(t, listed[0].UserControlled)
	require.ErrorIs(t, b.TerminalInput(ws.ID, users.ID(), proto.TerminalInput{Text: "x"}), ErrAgentHoldsKeyboard)
	require.Contains(t, ask(chat.ID, `{"action":"write","text":"1234","keys":["enter"]}`), "got 1234")
	waitDone(t, users)

	private := open(`printf 'secret? '; read secret`, true)
	waitScreen(t, b, ws, private.ID(), "secret?")
	require.NotContains(t, ask(chat.ID, `{"action":"read"}`), "secret?")
	require.Contains(t, ask(chat.ID, `{"action":"read","session_id":"`+private.ID()+`"}`), "not found")
	require.Contains(t, ask(chat.ID, `{"action":"start","command":"true"}`), "private terminal")
	require.ErrorIs(t, b.ControlTerminal(ws.ID, private.ID(), proto.TerminalControl{Action: proto.TerminalControlAgent}), ErrInvalidTerminal)
	require.NoError(t, b.ControlTerminal(ws.ID, private.ID(), proto.TerminalControl{Action: proto.TerminalControlKill}))
	waitDone(t, private)

	// The user may also hand their terminal over without being asked.
	handed := open("read line", false)
	require.NoError(t, b.ControlTerminal(ws.ID, handed.ID(), proto.TerminalControl{Action: proto.TerminalControlAgent}))
	require.Contains(t, ask(chat.ID, `{"action":"write","keys":["enter"]}`), "Sent")
	waitDone(t, handed)

	waitDone(t, open("echo mine; exit 2", false))
	var messages []message.Message
	require.Eventually(t, func() bool {
		messages, err = ws.Messages.List(t.Context(), chat.ID)
		return err == nil && len(messages) > 0
	}, 10*time.Second, 20*time.Millisecond)
	require.Len(t, messages, 1, "only what the user did in the open and on their own is kept")
	require.Equal(t, []message.ShellCommand{{Command: "echo mine; exit 2", Output: "mine", ExitCode: 2}}, messages[0].ShellCommands())
}

// TestUsersTerminalIsNotLeftRunning covers a terminal the user left open when
// its session or workspace goes away: that does not wait for the program, nor
// leave it running, as no other terminal could then open.
func TestUsersTerminalIsNotLeftRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	for name, leave := range map[string]func(b *Backend, workspaceID, sessionID, clientID string) error{
		"session deleted": func(b *Backend, workspaceID, sessionID, _ string) error {
			return b.DeleteSession(context.Background(), workspaceID, sessionID)
		},
		"workspace deleted": func(b *Backend, workspaceID, _, clientID string) error {
			err := b.DeleteWorkspace(workspaceID, clientID)
			b.DetachClient(workspaceID, clientID)
			return err
		},
		"server stopped": func(b *Backend, _, _, _ string) error {
			return b.ShutdownWorkspaces(context.Background())
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, ws := newProviderWorkspace(t, "http://127.0.0.1:1")
			phone := attachViewer(t, b, ws)
			chat, err := b.CreateSession(t.Context(), ws.ID, "chat")
			require.NoError(t, err)
			opened, err := b.OpenTerminal(t.Context(), ws.ID, proto.TerminalOpen{SessionID: chat.ID, Command: "sleep 30"})
			require.NoError(t, err)
			session, ok := shell.GetInteractiveSessionManager().Get(opened.ID)
			require.True(t, ok)

			start := time.Now()
			require.NoError(t, leave(b, ws.ID, chat.ID, phone))
			require.Less(t, time.Since(start), 10*time.Second)
			waitDone(t, session)
			_, running := shell.GetInteractiveSessionManager().Active()
			require.False(t, running)
			listed, err := b.ListTerminals(ws.ID)
			require.Empty(t, listed)
			if name != "session deleted" {
				require.ErrorIs(t, err, ErrWorkspaceNotFound)
				_, err = b.OpenTerminal(t.Context(), ws.ID, proto.TerminalOpen{SessionID: chat.ID})
				require.ErrorIs(t, err, ErrWorkspaceNotFound)
			}
		})
	}
}

// attachViewer attaches the client that opened ws as one that shows
// terminals but cannot run them.
func attachViewer(t *testing.T, b *Backend, ws *Workspace) (clientID string) {
	t.Helper()
	for clientID = range ws.clients {
	}
	require.NoError(t, b.AttachClient(ws.ID, clientID))
	t.Cleanup(func() { b.DetachClient(ws.ID, clientID) })
	b.AttachTerminalViewer(ws.ID, clientID)
	return clientID
}

// openTerminal opens a terminal as the agent's terminal tool does: through the
// manager, which lets one run at a time in the whole process. Tests that use
// it must not run in parallel.
func openTerminal(t *testing.T, ws *Workspace, chat, command string) *shell.InteractiveSession {
	t.Helper()
	manager := shell.GetInteractiveSessionManager()
	session, err := manager.Start(shell.InteractiveSessionOptions{
		Command:     command,
		WorkingDir:  t.TempDir(),
		Owner:       chat,
		AgentDriven: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		manager.KillOwned(func(owner string) bool { return owner == chat })
		waitDone(t, session)
	})
	_, err = ws.Terminal.Show(t.Context(), terminal.Request{SessionID: chat, Command: command, AgentDriven: true, Session: session})
	require.NoError(t, err)
	return session
}

func waitDone(t *testing.T, session *shell.InteractiveSession) {
	t.Helper()
	select {
	case <-session.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the program is still running")
	}
}

// showAgain asks to show a session that is open already, as the agent's
// terminal tool does when the keyboard changes hands.
func showAgain(t *testing.T, ws *Workspace, session *shell.InteractiveSession, req terminal.Request) {
	t.Helper()
	req.SessionID = "chat"
	req.Session = session
	_, err := ws.Terminal.Show(t.Context(), req)
	require.NoError(t, err)
}

func nextTerminalEvent(t *testing.T, events <-chan pubsub.Event[proto.Terminal]) pubsub.Event[proto.Terminal] {
	t.Helper()
	select {
	case ev := <-events:
		return ev
	case <-time.After(10 * time.Second):
		t.Fatal("no terminal event")
		return pubsub.Event[proto.Terminal]{}
	}
}

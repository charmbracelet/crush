package backend

import (
	"context"
	"image/color"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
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

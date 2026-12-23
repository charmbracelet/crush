package backend

import (
	"runtime"
	"slices"
	"strconv"
	"testing"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// TestHostedTerminalHistory follows a terminal of 40 by 10 cells whose program
// waits for a line before each step.
func TestHostedTerminalHistory(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("runs a script with sh")
	}

	b, _ := newTestBackend(t)
	ws := hostedWorkspace(t, b, 0)
	events := ws.terminalBroker().Subscribe(t.Context())
	session := startHosted(t, ws, `stty -echo; next() { printf "$1"; read line; }
		next 'first'
		printf '\n\033[1;31mred\033[0m 日本語 %055d\n' 7; for i in $(seq 100); do echo $i; done; next 'counted'
		next '\033[?1049h\033[Hfull'
		next '\033[?1049lback'
		next '\033[H\033[2J\033[3Jcleared'
		seq 20; exit`, false)
	id := session.ID()
	nextTerminalEvent(t, events)

	// check waits until the screen shows text, and returns the lines above it.
	check := func(text string) [][]proto.TerminalSpan {
		t.Helper()
		screen := waitScreen(t, b, ws, id, text)
		history, err := b.TerminalHistory(ws.ID, id)
		require.NoError(t, err)
		require.Equal(t, screen.Cols, history.Cols)
		require.Len(t, history.Lines, screen.Scrollback+screen.Rows)
		require.Equal(t, screen.Lines, history.Lines[screen.Scrollback:])
		return history.Lines[:screen.Scrollback]
	}
	next := func() {
		t.Helper()
		require.NoError(t, b.TerminalInput(ws.ID, id, proto.TerminalInput{Keys: []string{"enter"}}))
	}

	require.Empty(t, check("first"))
	next()
	above := check("counted")
	zeros := "0000000000000000000000000000"
	require.Equal(t, [][]proto.TerminalSpan{
		{{Text: "first"}},
		{{Text: "red", Fg: "1", Bold: true}, {Text: " 日本語 " + zeros + "0"}},
		{{Text: zeros[:25] + "7"}},
		{{Text: "1"}},
	}, above[:4])
	require.Equal(t, []proto.TerminalSpan{{Text: "91"}}, above[len(above)-1])

	// A smaller terminal has more lines above its screen, a larger one takes
	// them back, and what the lines say stays the same.
	for _, size := range []proto.TerminalResize{{Cols: 20, Rows: 5}, {Cols: 90, Rows: 40}, {Cols: 40, Rows: 10}} {
		require.NoError(t, b.ResizeTerminal(ws.ID, id, size))
		resized := check("counted")
		i := slices.IndexFunc(resized, func(line []proto.TerminalSpan) bool { return len(line) == 1 && line[0].Text == "1" })
		require.Positive(t, i)
		for n, line := range resized[i:] {
			require.Equal(t, []proto.TerminalSpan{{Text: strconv.Itoa(n + 1)}}, line)
		}
	}
	require.Equal(t, above, check("counted"))

	next()
	require.Empty(t, check("full"), "a full-screen program has just its screen")
	next()
	require.Equal(t, above, check("back"))
	next()
	require.Empty(t, check("cleared"))

	// It can be read whoever has the keyboard, and after the program ended.
	next()
	<-session.Done()
	above = check("20")
	require.Equal(t, []proto.TerminalSpan{{Text: "cleared1"}}, above[0])
	require.NoError(t, b.ControlTerminal(ws.ID, id, proto.TerminalControl{Action: proto.TerminalControlAgent}))
	require.Equal(t, above, check("20"))

	_, err := b.TerminalHistory(ws.ID, "missing")
	require.ErrorIs(t, err, ErrTerminalNotFound)
	_, err = b.TerminalHistory("missing", id)
	require.ErrorIs(t, err, ErrWorkspaceNotFound)
}

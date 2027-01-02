package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// TestHostedTerminalMouse covers a program that asks for more and more of the
// mouse, as clients see it and send it in JSON.
func TestHostedTerminalMouse(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("reads what arrives with stty and dd")
	}

	b, _ := newTestBackend(t)
	ws := hostedWorkspace(t, b, 0)
	events := ws.terminalBroker().Subscribe(t.Context())
	// Each step sets or resets modes, and then shows the next bytes that
	// arrive.
	step := func(name, modes string, length int) string {
		return fmt.Sprintf(`printf '%s%s '; dd bs=1 count=%d 2>/dev/null | cat -v; echo; `, modes, name, length)
	}
	clicks := "^[[<0;13;4M^[[<0;13;4m^[[<81;40;1M"
	drag, motion := "^[[<0;13;4M^[[<36;1;10M", "a^M^[[<35;15;4M"
	wheel := "^[[B"
	arrive := func(shown string) int { return len(shown) - strings.Count(shown, "^") }
	session := startHosted(t, ws, "stty raw -echo opost; "+
		step("one", "", 1)+
		step("two", `\033[?1006h\033[?1000h`, arrive(clicks))+
		step("three", `\033[?1002h`, arrive(drag))+
		step("four", `\033[?1003h`, arrive(motion))+
		step("five", `\033[?1003l`, 1)+
		step("six", `\033c`, 1)+
		step("full", `\033[?1007h\033[?1049h`, arrive(wheel))+
		`printf '\033[?1049l'; `+
		`printf seven; dd bs=1 count=1 of=/dev/null 2>/dev/null; printf '\033[?1000h'; sleep 30`, false)
	id := session.ID()
	nextTerminalEvent(t, events)
	send := func(input string) error {
		var in proto.TerminalInput
		require.NoError(t, json.Unmarshal([]byte(input), &in))
		return b.TerminalInput(ws.ID, id, in)
	}
	requireMouse := func(shown, want string) {
		t.Helper()
		data, err := json.Marshal(waitScreen(t, b, ws, id, shown))
		require.NoError(t, err)
		var screen map[string]any
		require.NoError(t, json.Unmarshal(data, &screen))
		if want == "" {
			require.NotContains(t, screen, "mouse")
		} else {
			require.Equal(t, want, screen["mouse"])
		}
	}

	// A program that wants no mouse gets none.
	requireMouse("one", "")
	require.NoError(t, send(`{"mouse": [{"action": "click", "button": "left", "x": 1, "y": 1}]}`))
	require.NoError(t, send(`{"text": "a"}`))
	waitScreen(t, b, ws, id, "one a")

	requireMouse("two", "click")
	for _, wrong := range []string{
		`{"action": "press", "button": "left", "x": 1, "y": 1}`,
		`{"action": "click", "button": "thumb", "x": 1, "y": 1}`,
		`{"action": "click", "x": 1, "y": 1}`,
		`{"action": "wheel", "button": "left", "x": 1, "y": 1}`,
	} {
		require.ErrorIs(t, send(`{"text": "x", "mouse": [{"action": "click", "button": "left", "x": 1, "y": 1}, `+wrong+`]}`), ErrInvalidTerminal)
	}
	// It did not ask for movement. The last one is far outside of the screen,
	// which has 40 columns.
	require.NoError(t, send(`{"mouse": [
		{"action": "click", "button": "left", "x": 12, "y": 3},
		{"action": "motion", "button": "left", "x": 12, "y": 3},
		{"action": "release", "button": "left", "x": 12, "y": 3},
		{"action": "wheel", "button": "wheeldown", "x": 400, "y": -5, "ctrl": true}
	]}`))
	waitScreen(t, b, ws, id, "two "+clicks)

	requireMouse("three", "drag")
	start := time.Now()
	require.NoError(t, send(`{"mouse": [
		{"action": "click", "button": "left", "x": 12, "y": 3},
		{"action": "motion", "button": "left", "x": -1, "y": 10, "shift": true}
	]}`))
	require.GreaterOrEqual(t, time.Since(start), mouseGap, "the program can't tell where the drag began")
	waitScreen(t, b, ws, id, "three "+drag)

	requireMouse("four", "motion")
	require.NoError(t, send(`{"text": "a", "keys": ["enter"], "mouse": [{"action": "motion", "x": 14, "y": 3}]}`))
	waitScreen(t, b, ws, id, "four "+motion)

	requireMouse("five", "drag")
	require.NoError(t, send(`{"text": "a"}`))
	requireMouse("six", "")
	require.NoError(t, send(`{"text": "a"}`))

	// A full-screen program can want just the wheel, as arrow keys.
	requireMouse("full", "wheel")
	require.NoError(t, send(`{"mouse": [{"action": "wheel", "button": "wheeldown", "x": 1, "y": 1}]}`))

	// Who waits for a change hears of the mouse, although nothing is drawn.
	screen := waitScreen(t, b, ws, id, "seven")
	require.NoError(t, send(`{"text": "a"}`))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for screen.Mouse == "" {
		var err error
		screen, err = b.TerminalScreen(ctx, ws.ID, id, screen.Version, time.Minute)
		require.NoError(t, err)
	}
	require.Equal(t, "click", screen.Mouse)

	require.NoError(t, b.ControlTerminal(ws.ID, id, proto.TerminalControl{Action: proto.TerminalControlAgent}))
	require.ErrorIs(t, send(`{"mouse": [{"action": "click", "button": "left", "x": 1, "y": 1}]}`), ErrAgentHoldsKeyboard)

	// Nobody wants the mouse any more when the program is over.
	require.NoError(t, b.ControlTerminal(ws.ID, id, proto.TerminalControl{Action: proto.TerminalControlKill}))
	<-session.Done()
	requireMouse("seven", "")
}

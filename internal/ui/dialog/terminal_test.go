package dialog

import (
	"image"
	"image/color"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func uvScreenBuffer(width, height int) uv.ScreenBuffer {
	return uv.NewScreenBuffer(width, height)
}

func newTerminalPanelForTest(t *testing.T, command string) (*TerminalPanel, *shell.InteractiveSession) {
	t.Helper()
	return newTerminalPanelForTestOptions(t, command, TerminalPanelOptions{Command: command})
}

func newTerminalPanelForTestOptions(t *testing.T, command string, opts TerminalPanelOptions) (*TerminalPanel, *shell.InteractiveSession) {
	t.Helper()
	return newSizedTerminalPanelForTest(t, command, 40, 10, opts)
}

// newSizedTerminalPanelForTest creates a panel around a session with an
// explicit emulator size.
func newSizedTerminalPanelForTest(t *testing.T, command string, cols, rows int, opts TerminalPanelOptions) (*TerminalPanel, *shell.InteractiveSession) {
	t.Helper()

	session, err := shell.NewInteractiveSession(shell.InteractiveSessionOptions{
		Command:    command,
		WorkingDir: t.TempDir(),
		Cols:       cols,
		Rows:       rows,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		stopTestSession(session)
	})

	s := styles.CharmtonePantera()
	dialog := NewTerminalPanel(&common.Common{Styles: &s}, session, opts)
	// Past the input grace period, so tests can type right away.
	dialog.SetClock(func() time.Time { return time.Now().Add(time.Hour) })
	return dialog, session
}

func TestTerminalPanelAbsorbsInputWhileOpening(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTest(t, "sleep 5")
	// The panel maps pointer events through the content area it last drew.
	dialog.Draw(uv.NewScreenBuffer(60, 20), image.Rect(0, 0, 60, 20))
	for name, msg := range map[string]tea.Msg{
		"key":     tea.KeyPressMsg{Code: 'x'},
		"paste":   tea.PasteMsg{Content: "rm x\n"},
		"click":   tea.MouseClickMsg{X: 5, Y: 5, Button: tea.MouseLeft},
		"release": tea.MouseReleaseMsg{X: 5, Y: 5, Button: tea.MouseLeft},
	} {
		now := time.Unix(1000, 0)
		dialog.SetClock(func() time.Time { return now })
		dialog.grace.start(now)
		require.Nil(t, dialog.HandleMsg(msg), "a %s as it opens is absorbed", name)
		now = now.Add(graceMaxDelay)
		require.IsType(t, ActionTerminalInput{}, dialog.HandleMsg(msg), name)
	}
}

func TestTerminalPanelSession(t *testing.T) {
	t.Parallel()

	dialog, session := newTerminalPanelForTest(t, "printf hi")
	require.Same(t, session, dialog.Session())
	require.Equal(t, "printf hi", dialog.Command())
}

func TestTerminalPanelForwardsKeysAsInput(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTest(t, "sleep 5")

	action := dialog.HandleMsg(tea.KeyPressMsg{Code: 'a', Text: "a"})
	input, ok := action.(ActionTerminalInput)
	require.True(t, ok, "regular keys become terminal input, got %T", action)
	require.NotNil(t, input.Apply)

	action = dialog.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	_, ok = action.(ActionTerminalInput)
	require.True(t, ok, "escape is passed through to the child, got %T", action)

	action = dialog.HandleMsg(tea.PasteMsg{Content: "pasted"})
	_, ok = action.(ActionTerminalInput)
	require.True(t, ok, "paste becomes terminal input, got %T", action)
}

func TestTerminalPanelCloseKeyKills(t *testing.T) {
	t.Parallel()

	dialog, session := newTerminalPanelForTest(t, "sleep 60")

	action := dialog.HandleMsg(tea.KeyPressMsg{Code: 'q', Mod: tea.ModCtrl})
	_, ok := action.(ActionTerminalKill)
	require.True(t, ok, "ctrl+q should ask to terminate, got %T", action)
	require.False(t, session.Exited(), "the panel must not kill the session itself")
}

func TestTerminalPanelFullscreenKeyToggles(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTest(t, "sleep 5")

	action := dialog.HandleMsg(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	_, ok := action.(ActionTerminalFullscreen)
	require.True(t, ok, "ctrl+f should ask to toggle fullscreen, got %T", action)
}

func TestTerminalPanelHeaderShowsNoKeybinds(t *testing.T) {
	t.Parallel()

	dialog, session := newTerminalPanelForTest(t, "sleep 5")
	scr, _ := drawTerminal(t, dialog, 80, 24)
	rendered := scr.Render()
	// Keybinds live in the status bar and editor hint row, not on the
	// panel.
	require.NotContains(t, rendered, "ctrl+q")
	require.NotContains(t, rendered, "ctrl+f")

	// A child title replaces the command label, and Windows' ConPTY
	// announces cmd.exe's path as one at an arbitrary moment after start.
	// The title is read after drawing: none then means none while drawing.
	if title := session.Title(); title != "" {
		require.True(t, strings.Contains(rendered, "$ sleep 5") || strings.Contains(rendered, title),
			"the header shows the command or the child's title")
		return
	}
	require.Contains(t, rendered, "$ sleep 5", "the command shows behind a prompt")
}

func TestTerminalPanelHeaderNamesBareShell(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTestOptions(t, "sleep 5", TerminalPanelOptions{})
	require.True(t, strings.HasPrefix(dialog.renderHeader(80), dialog.com.Styles.Terminal.Header.Render("$ "+shell.InteractiveShellName())),
		"a bare shell is labelled with the shell's name")
}

func TestTerminalPanelHeaderFitsNarrowPanel(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTest(t, "a-very-long-command-name-here")

	// Status chip and hints must not wrap the header on narrow panels.
	for _, width := range []int{10, 20, 40, 80} {
		require.LessOrEqual(t, lipgloss.Width(dialog.renderHeader(width)), width,
			"header must fit a %d-column panel", width)
	}
}

func TestTerminalPanelStatusChip(t *testing.T) {
	t.Parallel()

	dialog, session := newTerminalPanelForTest(t, "printf 'status-done\\n'")
	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit in time")
	}

	scr, _ := drawTerminal(t, dialog, 80, 24)
	require.Contains(t, scr.Render(), "exited", "an exited session is labelled")
}

func TestTerminalPanelOwnsLabel(t *testing.T) {
	t.Parallel()

	// A terminal the agent drives is labelled "agent"; one the user works
	// in says "user" even when the agent opened it.
	agent, _ := newTerminalPanelForTestOptions(t, "sleep 30", TerminalPanelOptions{
		Command:     "sleep 30",
		AgentDriven: true,
	})
	scr, _ := drawTerminal(t, agent, 80, 24)
	rendered := scr.Render()
	require.Contains(t, rendered, "agent", "an agent-driven session is labelled")
	require.Contains(t, rendered, "running")

	sty := agent.com.Styles.Terminal
	require.Contains(t, rendered, sty.Running.Render("●")+" "+sty.RunningLabel.Render("running"),
		"the running label is a darker green than its dot")

	user, _ := newTerminalPanelForTestOptions(t, "sleep 30", TerminalPanelOptions{Command: "sleep 30"})
	scr, _ = drawTerminal(t, user, 80, 24)
	require.Contains(t, scr.Render(), "user", "a user-owned session is labelled")
}

func TestTerminalPanelAgentDrivenRefusesInput(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTestOptions(t, "sleep 30", TerminalPanelOptions{
		Command:     "sleep 30",
		AgentDriven: true,
	})

	// Typing, pasting, and mouse input never reach a command the agent is
	// driving.
	action := dialog.HandleMsg(tea.KeyPressMsg{Code: 'a', Text: "a"})
	require.Nil(t, action, "keys must be refused on an agent-driven terminal")
	require.Nil(t, dialog.HandleMsg(tea.PasteMsg{Content: "pasted"}))
	require.Nil(t, dialog.HandleMsg(tea.MouseClickMsg{}))
	require.Nil(t, dialog.HandleMsg(tea.MouseMotionMsg{}))

	// The escape hatches still work.
	action = dialog.HandleMsg(tea.KeyPressMsg{Code: 'q', Mod: tea.ModCtrl})
	require.IsType(t, ActionTerminalKill{}, action)
	action = dialog.HandleMsg(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	require.IsType(t, ActionTerminalFullscreen{}, action)
}

// TestTerminalPanelViewKeyHelp checks both terminal kinds expose the same
// ctrl+f fullscreen hint: an agent-driven pane is toggled, not cycled.
func TestTerminalPanelViewKeyHelp(t *testing.T) {
	t.Parallel()

	for _, opts := range []TerminalPanelOptions{
		{Command: "sleep 30", AgentDriven: true},
		{Command: "sleep 30"},
	} {
		dialog, _ := newTerminalPanelForTestOptions(t, "sleep 30", opts)
		_, full := dialog.Keys()
		require.Equal(t, "fullscreen", full.Help().Desc)
	}
}

func TestTerminalPanelAgentDrivenReadonlyHint(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTestOptions(t, "sleep 30", TerminalPanelOptions{
		Command:     "sleep 30",
		AgentDriven: true,
	})

	scr, _ := drawTerminal(t, dialog, 100, 24)
	require.Contains(t, scr.Render(), "agent")
}

func TestTerminalPanelResolvesThemedColors(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	// The child paints a letter with the basic ANSI red code. The host
	// terminal's palette must not decide that color: it has to resolve
	// through the theme's palette so the embedded terminal matches the
	// rest of Crush.
	dialog, session := newTerminalPanelForTest(t, "sh -c 'printf \"\\033[31mR\\033[0m\"; sleep 5'")
	select {
	case <-session.Dirty():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not produce output in time")
	}

	scr := uvScreenBuffer(80, 24)
	dialog.Draw(scr, image.Rect(0, 0, 80, 24))

	// Emulator content starts inside the frame and its padding, below the
	// header row.
	cell := scr.CellAt(2, 2)
	require.NotNil(t, cell)
	require.Equal(t, "R", cell.Content)
	require.Equal(t, styles.CharmtonePantera().ANSI[1], cell.Style.Fg,
		"ANSI red must resolve through the theme palette")
}

func TestTerminalPanelExitCompletes(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	dialog, session := newTerminalPanelForTest(t, "printf 'hello-terminal\\n'")

	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit in time")
	}

	action := dialog.HandleMsg(TerminalExitMsg{})
	complete, ok := action.(ActionTerminalComplete)
	require.True(t, ok, "exit should complete the session, got %T", action)
	require.Contains(t, complete.Result.Output, "hello-terminal")
	require.Equal(t, 0, complete.Result.ExitCode)
	require.False(t, complete.Result.Terminated)
}

func TestTerminalPanelTerminatedResult(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTest(t, "printf bye")

	// The user closed the terminal before the command exited.
	dialog.HandleMsg(tea.KeyPressMsg{Code: 'q', Mod: tea.ModCtrl})

	action := dialog.HandleMsg(TerminalExitMsg{})
	complete, ok := action.(ActionTerminalComplete)
	require.True(t, ok)
	require.True(t, complete.Result.Terminated)
}

func TestTerminalPanelOutputMsgIsNilAction(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTest(t, "sleep 5")
	require.Nil(t, dialog.HandleMsg(TerminalOutputMsg{}))
}

func TestTerminalPanelMouseTranslation(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTest(t, "sleep 5")

	scr, area := drawTerminal(t, dialog, 100, 30)
	require.False(t, dialog.contentRect.Empty())

	// Click inside the content area becomes input.
	inside := tea.MouseClickMsg(tea.Mouse{
		X:      dialog.contentRect.Min.X + 2,
		Y:      dialog.contentRect.Min.Y + 2,
		Button: tea.MouseLeft,
	})
	_, ok := dialog.HandleMsg(inside).(ActionTerminalInput)
	require.True(t, ok, "click inside content should become input")

	// A click on the frame is dropped.
	outside := tea.MouseClickMsg(tea.Mouse{X: 0, Y: 0, Button: tea.MouseLeft})
	require.Nil(t, dialog.HandleMsg(outside))

	_ = scr
	_ = area
}

func TestTerminalPanelDraw(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	dialog, session := newTerminalPanelForTest(t, "printf 'drawn-output\\n'")

	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit in time")
	}

	scr, _ := drawTerminal(t, dialog, 100, 30)
	rendered := scr.Render()

	require.Contains(t, rendered, "printf", "command should be drawn")
	require.Contains(t, rendered, "drawn-output", "emulator content should be drawn")
	require.NotContains(t, rendered, "ctrl+q", "keybinds are not drawn on the panel")
}

func TestTerminalPanelTooSmall(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTest(t, "sleep 5")

	scr := uvScreenBuffer(30, 6)
	dialog.Draw(scr, image.Rect(0, 0, 30, 6))
	require.Contains(t, scr.Render(), "terminal too small")
}

func TestTerminalPanelResizesSessionToContentArea(t *testing.T) {
	t.Parallel()

	dialog, session := newTerminalPanelForTest(t, "sleep 5")

	drawTerminal(t, dialog, 80, 24)

	cols, rows := session.Size()
	require.Equal(t, 76, cols, "width minus frame and padding")
	require.Equal(t, 21, rows, "height minus frame and header")
}

func TestTerminalPanelPadsContent(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	dialog, session := newTerminalPanelForTest(t, "printf 'P'; sleep 5")
	require.Eventually(t, func() bool {
		return strings.Contains(session.ScreenText(), "P")
	}, 15*time.Second, 20*time.Millisecond)

	scr, _ := drawTerminal(t, dialog, 80, 24)
	require.Equal(t, " ", scr.CellAt(1, 1).Content, "the header keeps a blank column after the frame")
	require.Equal(t, " ", scr.CellAt(1, 2).Content, "the output keeps a blank column after the frame")
	require.Equal(t, "P", scr.CellAt(2, 2).Content)
	require.Equal(t, " ", scr.CellAt(78, 2).Content, "the output keeps a blank column before the frame")
}

func TestTerminalPanelFocusedBorderUsesPrimary(t *testing.T) {
	t.Parallel()

	dialog, _ := newTerminalPanelForTest(t, "sleep 5")
	sty := dialog.com.Styles.Terminal

	dialog.SetFocused(true)
	scr, _ := drawTerminal(t, dialog, 80, 24)
	require.Equal(t, rgba(sty.BorderFocused.GetBorderTopForeground()), rgba(scr.CellAt(0, 0).Style.Fg),
		"a focused terminal frames itself in the primary color")

	dialog.SetFocused(false)
	scr, _ = drawTerminal(t, dialog, 80, 24)
	require.Equal(t, rgba(sty.Border.GetBorderTopForeground()), rgba(scr.CellAt(0, 0).Style.Fg),
		"a blurred terminal keeps the subtle frame")
}

func rgba(c color.Color) [4]uint32 {
	r, g, b, a := c.RGBA()
	return [4]uint32{r, g, b, a}
}

func TestTerminalPanelGhostFullscreen(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	// An agent-driven session keeps its full logical size — the ghost
	// fullscreen the agent reads — while the panel shows the bottom slice.
	dialog, session := newSizedTerminalPanelForTest(t,
		"sh -c 'seq -w 1 20; sleep 30'", 40, 20,
		TerminalPanelOptions{Command: "sh -c 'seq -w 1 20; sleep 30'", AgentDriven: true})

	require.Eventually(t, func() bool {
		return strings.Contains(session.ScreenText(), "20")
	}, 15*time.Second, 20*time.Millisecond)

	scr, _ := drawTerminal(t, dialog, 30, 12)
	rendered := ansi.Strip(scr.Render())

	cols, rows := session.Size()
	require.Equal(t, 40, cols, "the logical width is kept")
	require.Equal(t, 20, rows, "the logical height is kept")

	require.Contains(t, rendered, "03", "the top of the screen is visible")
	require.NotContains(t, rendered, "19", "the bottom of the screen is cropped")
	require.NotContains(t, rendered, "01", "scrolled-off content is cropped")
}

func drawTerminal(t *testing.T, dialog *TerminalPanel, width, height int) (uv.ScreenBuffer, image.Rectangle) {
	t.Helper()

	scr := uvScreenBuffer(width, height)
	area := image.Rect(0, 0, width, height)
	dialog.Draw(scr, area)
	return scr, area
}

func TestTerminalPanelCursorVisibility(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	dialog, session := newTerminalPanelForTest(t, `printf '\033[?25l hidden\033[?25h\n'`)
	dialog.SetFocused(true)

	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit in time")
	}

	// The child left the cursor visible again.
	_, area := drawTerminal(t, dialog, 80, 24)
	cur := dialog.Draw(mustScreen(t), area)
	require.NotNil(t, cur, "cursor should be shown when the child shows it")
}

func TestTerminalPanelCursorHiddenWhenChildHides(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	dialog, session := newTerminalPanelForTest(t, `printf '\033[?25l hidden\n'`)
	dialog.SetFocused(true)

	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit in time")
	}

	_, area := drawTerminal(t, dialog, 80, 24)
	cur := dialog.Draw(mustScreen(t), area)
	require.Nil(t, cur, "cursor must be hidden when the child hides it")
}

func TestTerminalPanelUnfocusedHidesCursor(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	dialog, session := newTerminalPanelForTest(t, `printf '\033[?25l hidden\033[?25h\n'`)

	select {
	case <-session.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit in time")
	}

	dialog.SetFocused(true)
	scrFocused := uvScreenBuffer(80, 24)
	require.NotNil(t, dialog.Draw(scrFocused, image.Rect(0, 0, 80, 24)),
		"a focused terminal shows the real cursor")

	// Blurred: no host cursor and no painted caret either.
	dialog.SetFocused(false)
	scr := uvScreenBuffer(80, 24)
	require.Nil(t, dialog.Draw(scr, image.Rect(0, 0, 80, 24)))
	for y := 2; y < 23; y++ {
		for x := 2; x < 78; x++ {
			require.Equal(t, scrFocused.CellAt(x, y), scr.CellAt(x, y),
				"the blurred panel paints no caret at %d,%d", x, y)
		}
	}
}

func mustScreen(t *testing.T) uv.ScreenBuffer {
	t.Helper()
	return uv.NewScreenBuffer(80, 24)
}

// stopTestSession ends a session and waits for its process to be reaped, so
// the working directory it held is released before Go removes the temporary
// directory: a live process keeps its directory locked on Windows.
func stopTestSession(session *shell.InteractiveSession) {
	_ = session.Kill()
	select {
	case <-session.Done():
	case <-time.After(5 * time.Second):
	}
	_ = session.Close()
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

// TestTerminalPanelHandKey checks ctrl+t on a terminal the agent owns:
// it takes the keyboard from the agent, and gives it back. The user's own
// terminals pass the key to their programs.
func TestTerminalPanelHandKey(t *testing.T) {
	t.Parallel()

	dialog, session := newTerminalPanelForTestOptions(t, "sleep 30", TerminalPanelOptions{
		Command:     "sleep 30",
		AgentDriven: true,
	})
	ctrlT := tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl}

	_, ok := dialog.HandKey()
	require.False(t, ok, "the user's own terminal keeps ctrl+t")
	require.Nil(t, dialog.HandleMsg(ctrlT), "a read-only view refuses the key like any other")

	session.HandToAgent("chat")
	hand, ok := dialog.HandKey()
	require.True(t, ok)
	require.Equal(t, "take over", hand.Help().Desc)
	require.Equal(t, ActionTerminalHandover{ToAgent: false}, dialog.HandleMsg(ctrlT))

	dialog.SetAgentDriven(false)
	hand, _ = dialog.HandKey()
	require.Equal(t, "give to agent", hand.Help().Desc)
	require.Equal(t, ActionTerminalHandover{ToAgent: true}, dialog.HandleMsg(ctrlT))
	require.IsType(t, ActionTerminalInput{}, dialog.HandleMsg(tea.KeyPressMsg{Code: 'a', Text: "a"}),
		"the user types into the terminal they hold")
}

func TestTerminalPanelLinksBareURLs(t *testing.T) {
	t.Parallel()
	needsPOSIXShell(t)

	long := "https://accounts.google.com/o/oauth2/auth?response_type=code&client_id=32555940559.apps"
	tests := []struct {
		name, command string
		cols, rows    int
		want          string
		count         int
	}{
		{
			"bare", `printf 'see https://example.com/path today\n'`, 40, 10,
			"\x1b]8;;https://example.com/path\ahttps://example.com/path\x1b]8;;\a", 1,
		},
		{
			"trailing punctuation", `printf 'visit https://example.com.\n'`, 40, 10,
			"\x1b]8;;https://example.com\ahttps://example.com.\x1b]8;;\a", 1,
		},
		{"wrapped left alone", `printf '` + long + `\n'`, 36, 7, "\x1b]8;;", 0},
		{"edge not joined", `printf 'https://example.com/abcdefghijklmnopqrst\nnext\n'`, 40, 10, "\x1b]8;;", 0},
		{
			"box border", `printf '\342\224\202https://example.com/x\342\224\202\n'`, 40, 10,
			"\x1b]8;;https://example.com/x\ahttps://example.com/x\x1b]8;;\a", 1,
		},
		{
			"child link kept", `printf '\033]8;;https://a.test\ahttps://a.test\033]8;;\a\n'`, 40, 10,
			"\x1b]8;;https://a.test\a", 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dialog, session := newSizedTerminalPanelForTest(t, tc.command, tc.cols, tc.rows, TerminalPanelOptions{Command: "printf"})
			select {
			case <-session.Done():
			case <-time.After(15 * time.Second):
				t.Fatal("session did not exit in time")
			}
			scr, _ := drawTerminal(t, dialog, tc.cols+TerminalFrameCols, tc.rows+3)
			require.Equal(t, tc.count, strings.Count(scr.Render(), tc.want))
		})
	}
}

// TestTerminalPanelDrawsOneMoment guards the frames drawn while a program
// prints as fast as it can: each shows the screen as it was at one moment,
// and does not wait for the program's output cell by cell.
func TestTerminalPanelDrawsOneMoment(t *testing.T) {
	t.Parallel()

	needsPOSIXShell(t)

	const width, height = 24, 20
	panel, session := newSizedTerminalPanelForTest(t, "seq -f %.0f 1000000 99999999", width-TerminalFrameCols, height-3, TerminalPanelOptions{})
	require.Eventually(t, func() bool {
		return strings.Contains(session.ScreenText(), "\n")
	}, 15*time.Second, time.Millisecond)
	for range 50 {
		time.Sleep(5 * time.Millisecond)
		scr, _ := drawTerminal(t, panel, width, height)
		var numbers []int
		for _, row := range strings.Split(ansi.Strip(scr.Render()), "\n") {
			// The last line may not be complete yet.
			if n, err := strconv.Atoi(strings.Trim(row, " │")); err == nil && n >= 1000000 {
				numbers = append(numbers, n)
			}
		}
		require.NotEmpty(t, numbers)
		for i := 1; i < len(numbers); i++ {
			require.Equal(t, numbers[i-1]+1, numbers[i], "the frame mixes two moments: %v", numbers)
		}
	}
}

package dialog

import (
	"cmp"
	"fmt"
	"image/color"
	"math"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/cvt"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// TerminalHandKey moves the keyboard of a terminal the agent owns between
// the user and the agent.
const TerminalHandKey = "ctrl+t"

// TerminalOutputMsg signals that the embedded terminal changed and should
// repaint.
type TerminalOutputMsg struct{}

// TerminalExitMsg signals that the embedded terminal's process exited.
type TerminalExitMsg struct{}

// Terminal panel layout constants.
const (
	// terminalHeaderLines is the number of lines the header occupies inside
	// the frame.
	terminalHeaderLines = 1
	// terminalPaddingCols is the blank column kept on each side between
	// the frame and the header and output.
	terminalPaddingCols = 1
	// TerminalFrameCols is the width the frame and its padding take from
	// the panel, leaving the rest to the emulator.
	TerminalFrameCols = 2 + 2*terminalPaddingCols
	// terminalMinCols/terminalMinRows is the smallest area where the
	// panel still renders its content instead of a "too small" notice.
	terminalMinCols = shell.MinInteractiveCols + TerminalFrameCols
	terminalMinRows = shell.MinInteractiveRows + 3
)

// TerminalPanelOptions configures a terminal panel.
type TerminalPanelOptions struct {
	// Command is displayed in the header; for a bare interactive shell
	// pass the user's shell path.
	Command string
	// AgentDriven marks sessions the agent owns and drives itself: the
	// header names the agent as owner, and user keystrokes and mouse events
	// are refused so the panel is a read-only view of the agent's work.
	AgentDriven bool
}

// TerminalPanel embeds a live PTY session and forwards all input to it.
// The model owns the session lifecycle; the panel only forwards input and
// paints the emulator.
type TerminalPanel struct {
	com         *common.Common
	session     *shell.InteractiveSession
	command     string
	agentDriven bool
	terminated  bool
	focused     bool
	contentRect uv.Rectangle
	closeKey    key.Binding
	fullKey     key.Binding
	handKey     key.Binding
	now         func() time.Time
	// grace keeps keys typed into the previous view out of the child.
	grace inputGrace
}

// NewTerminalPanel creates an interactive terminal panel around an
// already-running session.
func NewTerminalPanel(com *common.Common, session *shell.InteractiveSession, opts TerminalPanelOptions) *TerminalPanel {
	t := &TerminalPanel{
		com:         com,
		session:     session,
		command:     opts.Command,
		agentDriven: opts.AgentDriven,
		now:         time.Now,
	}
	t.grace.start(t.now())
	t.closeKey = key.NewBinding(
		key.WithKeys("ctrl+q"),
		key.WithHelp("ctrl+q", "quit"),
	)
	// A user-owned terminal only toggles fullscreen; an agent-driven one
	// does too, it is just read-only for typing.
	t.fullKey = key.NewBinding(
		key.WithKeys("ctrl+f"),
		key.WithHelp("ctrl+f", "fullscreen"),
	)
	// Moves the keyboard of a terminal the agent owns between the user and
	// the agent. The user's own terminals keep the key for their programs:
	// the agent asks for those through a permission prompt instead.
	t.handKey = key.NewBinding(
		key.WithKeys(TerminalHandKey),
		key.WithHelp(TerminalHandKey, "give to agent"),
	)
	t.applyTheme()
	return t
}

// applyTheme points the emulator at the theme palette so child output is
// legible on the themed background instead of the host terminal's.
func (t *TerminalPanel) applyTheme() {
	sty := t.com.Styles
	emu := t.session.Emulator()
	emu.SetForegroundColor(sty.Terminal.Fg)
	emu.SetBackgroundColor(sty.Terminal.Bg)
	emu.SetCursorColor(sty.Terminal.Cursor)
	// The session keeps the palette too, so OSC 104 can restore it when a
	// program resets colors it changed.
	t.session.SetPalette(sty.ANSI)
	for i, c := range sty.ANSI {
		emu.SetIndexedColor(i, c)
	}
}

// SetClock replaces the clock the input grace period reads, so tests can
// move past the grace period without sleeping through it.
func (t *TerminalPanel) SetClock(now func() time.Time) {
	t.now = now
}

// Session returns the underlying interactive session.
func (t *TerminalPanel) Session() *shell.InteractiveSession { return t.session }

// Command returns the command displayed in the header.
func (t *TerminalPanel) Command() string { return t.command }

// Keys returns the terminal's own key bindings so the host UI can match
// them and show them in its hints.
func (t *TerminalPanel) Keys() (close, fullscreen key.Binding) {
	return t.closeKey, t.fullKey
}

// HandKey returns the binding that moves the keyboard between the user and
// the agent, labeled for the direction it moves it now. ok is false when it
// does not apply: the terminal is the user's own, or its command ended.
func (t *TerminalPanel) HandKey() (binding key.Binding, ok bool) {
	if t.session.Owner() == "" || t.session.Exited() {
		return key.Binding{}, false
	}
	binding = t.handKey
	if t.agentDriven {
		binding.SetHelp(TerminalHandKey, "take over")
	}
	return binding, true
}

// SetAgentDriven switches the panel between the agent's read-only view and
// the user's interactive one after the keyboard changed hands.
func (t *TerminalPanel) SetAgentDriven(agentDriven bool) {
	t.agentDriven = agentDriven
}

// HandleMsg turns input and session events into terminal actions.
func (t *TerminalPanel) HandleMsg(msg tea.Msg) Action {
	switch msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg, tea.MouseClickMsg, tea.MouseReleaseMsg:
		if t.grace.absorb(t.now()) {
			return nil
		}
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if key.Matches(msg, t.closeKey) {
			t.terminated = true
			return ActionTerminalKill{}
		}
		if key.Matches(msg, t.fullKey) {
			return ActionTerminalFullscreen{}
		}
		if hand, ok := t.HandKey(); ok && key.Matches(msg, hand) {
			return ActionTerminalHandover{ToAgent: !t.agentDriven}
		}
		// Agent-driven sessions are read-only for the user: their keys must
		// not reach a command the agent is driving. The agent's write tool
		// bypasses the panel entirely.
		if t.agentDriven {
			return nil
		}
		return ActionTerminalInput{Apply: func() {
			// Queued without blocking, so a wedged child drops the key
			// instead of hanging the UI goroutine.
			_ = t.session.TrySendKey(uv.KeyPressEvent(uv.Key(msg)))
		}}

	case tea.PasteMsg:
		if t.agentDriven {
			return nil
		}
		content := msg.Content
		return ActionTerminalInput{Apply: func() {
			// Paste is mode-aware: bracketed paste markers are added when
			// the child enabled them.
			_ = t.session.TryPaste(content)
		}}

	case tea.MouseClickMsg:
		if t.agentDriven {
			return nil
		}
		m, ok := t.translateMouse(uv.Mouse(msg))
		if !ok {
			return nil
		}
		return ActionTerminalInput{Apply: func() {
			_ = t.session.TrySendMouse(uv.MouseClickEvent(m))
		}}

	case tea.MouseReleaseMsg:
		if t.agentDriven {
			return nil
		}
		m, ok := t.translateMouse(uv.Mouse(msg))
		if !ok {
			return nil
		}
		return ActionTerminalInput{Apply: func() {
			_ = t.session.TrySendMouse(uv.MouseReleaseEvent(m))
		}}

	case common.CoalescedWheelMsg:
		if t.agentDriven {
			return nil
		}
		m, ok := t.translateMouse(uv.Mouse(msg.Mouse))
		if !ok {
			return nil
		}
		// The input filter folds one wheel sample into each unit of delta,
		// per axis; replay them so the child scrolls as far as the user did.
		return ActionTerminalInput{Apply: func() {
			t.replayWheel(m, msg.DeltaY, uv.MouseWheelUp, uv.MouseWheelDown)
			t.replayWheel(m, msg.DeltaX, uv.MouseWheelLeft, uv.MouseWheelRight)
		}}

	case tea.MouseMotionMsg:
		if t.agentDriven {
			return nil
		}
		m, ok := t.translateMouse(uv.Mouse(msg))
		if !ok {
			return nil
		}
		return ActionTerminalInput{Apply: func() {
			_ = t.session.TrySendMouse(uv.MouseMotionEvent(m))
		}}

	case TerminalExitMsg:
		return ActionTerminalComplete{Result: t.result()}
	}

	return nil
}

// replayWheel sends one wheel event per unit of delta, using neg or pos by
// its sign.
func (t *TerminalPanel) replayWheel(m uv.Mouse, delta float64, neg, pos uv.MouseButton) {
	m.Button = pos
	if delta < 0 {
		m.Button = neg
	}
	for range int(math.Abs(delta)) {
		_ = t.session.TrySendMouse(uv.MouseWheelEvent(m))
	}
}

// translateMouse maps a window-level mouse event onto the emulator's
// content area, dropping events outside it.
func (t *TerminalPanel) translateMouse(m uv.Mouse) (uv.Mouse, bool) {
	if !uv.Pos(m.X, m.Y).In(t.contentRect) {
		return uv.Mouse{}, false
	}
	// Map onto the logical screen, not the panel slice, so events land
	// where the child expects them.
	m.X = m.X - t.contentRect.Min.X
	m.Y = m.Y - t.contentRect.Min.Y
	return m, true
}

// TerminalResult is the final transcript of an interactive session.
type TerminalResult struct {
	Output     string
	ExitCode   int
	WorkingDir string
	Terminated bool
}

// result builds the outcome for the finished session.
func (t *TerminalPanel) result() TerminalResult {
	return TerminalResult{
		Output:     t.session.CaptureText(),
		ExitCode:   t.session.ExitCode(),
		WorkingDir: t.session.WorkingDir(),
		Terminated: t.terminated,
	}
}

// Draw paints a framed box with a header row and the live emulator below
// into area.
func (t *TerminalPanel) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	sty := t.com.Styles

	if area.Dx() < terminalMinCols || area.Dy() < terminalMinRows {
		view := sty.Terminal.TooSmall.Render("terminal too small")
		DrawCenter(scr, area, view)
		return nil
	}

	contentWidth := area.Dx() - TerminalFrameCols
	contentHeight := area.Dy() - 2 - terminalHeaderLines

	// A user-owned terminal must match the panel exactly so what the user
	// types lands where they see it. An agent-driven session keeps its own
	// logical size (the ghost fullscreen the host UI maintains) and the
	// panel shows a slice of it.
	if !t.agentDriven {
		if cols, rows := t.session.Size(); cols != contentWidth || rows != contentHeight {
			t.session.Resize(contentWidth, contentHeight)
		}
	}

	header := t.renderHeader(contentWidth)

	border := sty.Terminal.Border
	if t.focused {
		border = sty.Terminal.BorderFocused
	}
	box := border.
		Padding(0, terminalPaddingCols).
		Width(area.Dx()).
		Height(area.Dy()).
		Render(header)
	uv.NewStyledString(box).Draw(scr, area)

	t.contentRect = uv.Rect(area.Min.X+1+terminalPaddingCols, area.Min.Y+1+terminalHeaderLines, contentWidth, contentHeight)
	t.paintEmulator(scr)

	// Only the focused terminal shows a cursor; a blurred one hides it so
	// the caret never suggests typing would land there.
	if !t.focused {
		return nil
	}
	return t.cursor()
}

// paintEmulator paints the panel from the session's emulator. The session
// can be logically larger than the panel: agent-driven terminals run at the
// full-window "ghost fullscreen" size so the agent reads the whole screen,
// while the panel shows the top slice of it. Cells carrying ANSI color
// codes are resolved through the emulator's palette; cvt leaves those as
// indices, and the host terminal would paint them with its own palette
// instead of the theme's.
func (t *TerminalPanel) paintEmulator(scr uv.Screen) {
	emu := t.session.Emulator()
	area := t.contentRect
	fg := emu.ForegroundColor()
	bg := emu.BackgroundColor()

	// Top-left aligned: programs draw from the top-left corner, so the
	// first rows and columns of the logical screen fill the panel. Rows
	// beyond the logical screen height paint as blanks.
	cols, rows := area.Dx(), area.Dy()
	cells := make([]*uv.Cell, 0, cols*rows)
	t.session.View(func() {
		for y := range rows {
			for x := range cols {
				cells = append(cells, t.panelCell(emu, fg, bg, x, y))
			}
		}
	})
	linkifyCells(cells, cols)
	for i, c := range cells {
		scr.SetCell(area.Min.X+i%cols, area.Min.Y+i/cols, c)
	}
}

// panelCell copies one emulator cell for the panel, substituting the
// emulator's default colors and resolving its ANSI color indices through
// the palette.
func (t *TerminalPanel) panelCell(emu *cvt.SafeEmulator, fg, bg color.Color, x, y int) *uv.Cell {
	var cell *uv.Cell
	if src := emu.CellAt(x, y); src != nil {
		cell = src.Clone()
		if cell.Style.Fg == nil {
			cell.Style.Fg = fg
		}
		if cell.Style.Bg == nil {
			cell.Style.Bg = bg
		}
	} else {
		cell = uv.EmptyCell.Clone()
		cell.Style.Fg = fg
		cell.Style.Bg = bg
	}

	if resolved, ok := resolveIndexed(cell.Style.Fg, emu); ok {
		cell.Style.Fg = resolved
	}
	if resolved, ok := resolveIndexed(cell.Style.Bg, emu); ok {
		cell.Style.Bg = resolved
	}
	return cell
}

// viewOffset maps an emulator cell coordinate onto the panel, clipped to
// the visible slice. ok is false when the position lies outside it.
func (t *TerminalPanel) viewOffset(x, y int) (int, int, bool) {
	if x < 0 || y < 0 || x >= t.contentRect.Dx() || y >= t.contentRect.Dy() {
		return 0, 0, false
	}
	return t.contentRect.Min.X + x, t.contentRect.Min.Y + y, true
}

// focused reports whether the terminal currently owns the keyboard. The
// host UI sets it before each draw.
func (t *TerminalPanel) SetFocused(focused bool) {
	// Tell the child when it gains or loses focus, so programs that listen
	// for focus events (tmux, editors) see the pane come and go.
	if focused {
		t.session.Focus()
	} else {
		t.session.Blur()
	}
	t.focused = focused
}

// resolveIndexed maps a cell color that names an ANSI color slot onto the
// emulator's palette. True colors and unset colors report false, and so does
// a slot whose palette entry is the plain indexed color every terminal
// starts with.
func resolveIndexed(c color.Color, emu *cvt.SafeEmulator) (color.Color, bool) {
	var index int
	switch c := c.(type) {
	case ansi.BasicColor:
		index = int(c)
	case ansi.IndexedColor:
		index = int(c)
	default:
		return nil, false
	}

	resolved := emu.IndexedColor(index)
	if resolved == nil || resolved == c {
		return nil, false
	}
	return resolved, true
}

// renderHeader builds the one-line header: the child's title (or the
// command) on the left, then the live status chip on the right. Keybinds
// live in the status bar and the editor hint row instead of on the panel.
func (t *TerminalPanel) renderHeader(width int) string {
	sty := t.com.Styles

	status := t.renderStatus()

	// Programs set their own titles (nvim, tmux, shells); when one does,
	// that is a better label than the raw command.
	label := "$ " + cmp.Or(t.command, shell.InteractiveShellName())
	if title := t.session.Title(); title != "" {
		label = title
	}

	commandWidth := max(width-lipgloss.Width(status)-2, 1)
	left := sty.Terminal.Header.Render(ansi.Truncate(label, commandWidth, "…"))

	pad := max(width-lipgloss.Width(left)-lipgloss.Width(status), 0)
	// The status chip can outgrow a narrow panel; keep the header to a
	// single row so the frame height stays predictable.
	return ansi.Truncate(left+strings.Repeat(" ", pad)+status, width, "…")
}

// renderStatus builds the live status chip shown on the right: who owns the
// session and whether the command is still running. The emulator below
// shows the activity itself; the chip makes it clear at a glance who is
// driving and that work is happening.
func (t *TerminalPanel) renderStatus() string {
	sty := t.com.Styles

	owner := sty.Terminal.Owner.Render("user")
	switch {
	case t.agentDriven:
		owner = sty.Terminal.Owner.Render("agent")
	case t.session.Private():
		owner = sty.Terminal.Owner.Render("private")
	}

	state := sty.Terminal.Running.Render("●") + " " + sty.Terminal.RunningLabel.Render("running")
	if t.session.Exited() {
		state = sty.Terminal.Exited.Render(fmt.Sprintf("exited %d", t.session.ExitCode()))
	}

	// A full-screen program is drawing; say so, since the panel then shows
	// a frame rather than a transcript.
	if t.session.InAltScreen() {
		state = sty.Terminal.Hint.Render("TUI") + " " + state
	}
	return owner + " " + state + " "
}

// cursor returns the emulator cursor, mapped through the visible slice;
// it returns nil when the child hid its cursor or when it sits outside the
// slice: showing a phantom cursor somewhere else on screen would only
// confuse.
func (t *TerminalPanel) cursor() *tea.Cursor {
	emu := t.session.Emulator()
	if emu.CursorHidden() {
		return nil
	}

	style, blink := emu.CursorStyle()
	pos := emu.CursorPosition()
	sx, sy, ok := t.viewOffset(pos.X, pos.Y)
	if !ok {
		return nil
	}

	return &tea.Cursor{
		Position: tea.Position{X: sx, Y: sy},
		Color:    t.com.Styles.Terminal.Cursor,
		Shape:    cursorShape(style),
		Blink:    blink,
	}
}

// cursorShape maps an emulator cursor style onto Bubble Tea's.
func cursorShape(style cvt.CursorStyle) tea.CursorShape {
	switch style {
	case cvt.CursorUnderline:
		return tea.CursorUnderline
	case cvt.CursorBar:
		return tea.CursorBar
	default:
		return tea.CursorBlock
	}
}

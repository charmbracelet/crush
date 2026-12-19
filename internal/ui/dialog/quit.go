package dialog

import (
	"fmt"
	"image"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	uv "github.com/charmbracelet/ultraviolet"
)

// QuitID is the identifier for the quit dialog.
const QuitID = "quit"

// Dialog content lines.
const (
	quitQuestion    = "Are you sure you want to quit?"
	quitHintLineOne = "To quit without confirmation"
	quitHintLineTwo = "press ctrl+c twice."
)

// Quit represents a confirmation dialog for quitting the application.
type Quit struct {
	com        *common.Common
	selectedNo bool               // true if "No" button is selected
	pressed    common.ButtonPress // the button a held press began on
	compositor *lipgloss.Compositor
	hoverX     int
	hoverY     int
	// runningSubAgents is how many detached subagents are still working.
	// They die with the process, so quitting throws their work away.
	runningSubAgents int
	keyMap           struct {
		LeftRight,
		EnterSpace,
		Yes,
		No,
		Tab,
		Close,
		Quit key.Binding
	}
}

var _ Dialog = (*Quit)(nil)

// NewQuit creates a new quit confirmation dialog.
func NewQuit(com *common.Common, runningSubAgents int) *Quit {
	q := &Quit{
		com:              com,
		selectedNo:       true,
		runningSubAgents: runningSubAgents,
	}
	q.keyMap.LeftRight = key.NewBinding(
		key.WithKeys("left", "right"),
		key.WithHelp("←/→", "switch options"),
	)
	q.keyMap.EnterSpace = key.NewBinding(
		key.WithKeys("enter", " ", "space"),
		key.WithHelp("enter/space", "confirm"),
	)
	q.keyMap.Yes = key.NewBinding(
		key.WithKeys("y", "Y", "ctrl+c"),
		key.WithHelp("y/Y/ctrl+c", "yes"),
	)
	q.keyMap.No = key.NewBinding(
		key.WithKeys("n", "N"),
		key.WithHelp("n/N", "no"),
	)
	q.keyMap.Tab = key.NewBinding(
		key.WithKeys("tab"),
		key.WithHelp("tab", "switch options"),
	)
	q.keyMap.Close = CloseKey
	q.keyMap.Quit = key.NewBinding(
		key.WithKeys("ctrl+c"),
		key.WithHelp("ctrl+c", "quit"),
	)
	return q
}

// ID implements [Model].
func (*Quit) ID() string {
	return QuitID
}

// HandleMsg implements [Model].
func (q *Quit) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case tea.MouseMotionMsg:
		q.pressed.Point(common.HitButtonIndex(q.compositor, msg.X, msg.Y))
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			q.pressed.Press(common.HitButtonIndex(q.compositor, msg.X, msg.Y))
		}
	case tea.MouseReleaseMsg:
		return q.handleMouseRelease(msg)
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, q.keyMap.Quit):
			return ActionQuit{}
		case key.Matches(msg, q.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, q.keyMap.LeftRight, q.keyMap.Tab):
			q.selectedNo = !q.selectedNo
		case key.Matches(msg, q.keyMap.EnterSpace):
			if !q.selectedNo {
				return ActionQuit{}
			}
			return ActionClose{}
		case key.Matches(msg, q.keyMap.Yes):
			return ActionQuit{}
		case key.Matches(msg, q.keyMap.No, q.keyMap.Close):
			return ActionClose{}
		}
	}

	return nil
}

// handleMouseRelease activates the button a left press on it is released
// over.
func (q *Quit) handleMouseRelease(msg tea.MouseReleaseMsg) Action {
	switch q.pressed.Release(msg.Button, common.HitButtonIndex(q.compositor, msg.X, msg.Y)) {
	case 0: // "Yep!"
		return ActionQuit{}
	case 1: // "Nope"
		return ActionClose{}
	}
	return nil
}

// Draw implements [Dialog].
func (q *Quit) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	var (
		baseStyle    = q.com.Styles.Dialog.Quit.Content
		hintStyle    = q.com.Styles.Dialog.Quit.Hint
		warningStyle = q.com.Styles.Dialog.Quit.Warning
	)
	buttonOpts := []common.ButtonOpts{
		{Text: "Yep!", Selected: !q.selectedNo, Padding: 3},
		{Text: "Nope", Selected: q.selectedNo, Padding: 3},
	}
	if hovered := common.HitButtonIndex(q.compositor, q.hoverX, q.hoverY); hovered >= 0 {
		buttonOpts[hovered].Hovered = true
	}
	if pressed := q.pressed.Lit(); pressed >= 0 {
		buttonOpts[pressed].Pressed = true
	}
	buttonViews := make([]string, len(buttonOpts))
	for i, o := range buttonOpts {
		buttonViews[i] = common.Button(q.com.Styles, o)
	}
	buttons := strings.Join(buttonViews, " ")
	buttonsWidth := lipgloss.Width(buttons)

	// Quitting cuts off any subagent mid-turn, so say how many are running.
	var warningText string
	if q.runningSubAgents > 0 {
		noun := "subagents are"
		if q.runningSubAgents == 1 {
			noun = "subagent is"
		}
		warningText = fmt.Sprintf("%d %s still running and will be cut off.", q.runningSubAgents, noun)
	}

	// render builds the dialog body with its text wrapped to textWidth
	// around the given button row, and returns the index of the content
	// line holding the buttons. Wrapping keeps the lines off the border on
	// a small terminal instead of pushing the dialog and its buttons
	// off-screen, and each wrapped line is centered like the rest of the
	// dialog rather than hanging off the left. The button row is blank
	// while measuring: the buttons are painted as layers on top of it so
	// their bounds double as mouse hit regions. shed drops parts for a
	// short terminal: 1 drops the hints, 2 also the blank rows.
	render := func(textWidth int, buttonRow string, shed int) (string, int) {
		wrap := func(s string) string {
			wrapped := balancedWrap(s, textWidth)
			return lipgloss.NewStyle().Width(lipgloss.Width(wrapped)).Align(lipgloss.Center).Render(wrapped)
		}
		var blank []string
		if shed < 2 {
			blank = []string{""}
		}
		lines := []string{wrap(quitQuestion)}
		if warningText != "" {
			lines = append(append(lines, blank...), warningStyle.Render(wrap(warningText)))
		}
		lines = append(lines, blank...)
		buttonLine := blockHeight(strings.Join(lines, "\n"))
		lines = append(lines, buttonRow)
		if shed < 1 {
			lines = append(lines,
				"",
				hintStyle.Render(wrap(quitHintLineOne)),
				hintStyle.Render(wrap(keyhint.Label(quitHintLineTwo))),
			)
		}
		return baseStyle.Render(lipgloss.JoinVertical(lipgloss.Center, lines...)), buttonLine
	}

	// Wrap inside the frame's padding first. That costs lines; when it
	// makes the dialog taller than the screen, wrap to the border instead.
	frameStyle := q.com.Styles.Dialog.Quit.Frame
	blankRow := strings.Repeat(" ", buttonsWidth)
	textWidth := max(buttonsWidth, area.Dx()-frameStyle.GetHorizontalFrameSize()-baseStyle.GetHorizontalFrameSize())
	content, buttonLine := render(textWidth, blankRow, 0)
	if lipgloss.Height(content)+frameStyle.GetVerticalFrameSize() > area.Dy() {
		textWidth = max(buttonsWidth, area.Dx()-frameStyle.GetHorizontalBorderSize()-baseStyle.GetHorizontalFrameSize())
		content, buttonLine = render(textWidth, blankRow, 0)
	}
	// Still too tall without the padding: drop the hints, then the blank
	// rows, before the border is clipped.
	shed := 0
	for shed < 2 && lipgloss.Height(content)+frameStyle.GetVerticalBorderSize() > area.Dy() {
		shed++
		content, buttonLine = render(textWidth, blankRow, shed)
	}

	// Drop whichever padding the measured content leaves no room for.
	if area.Dx()-frameStyle.GetHorizontalBorderSize() < lipgloss.Width(content)+frameStyle.GetHorizontalPadding() {
		frameStyle = frameStyle.PaddingLeft(0).PaddingRight(0)
	}
	if area.Dy()-frameStyle.GetVerticalBorderSize() < lipgloss.Height(content)+frameStyle.GetVerticalPadding() {
		frameStyle = frameStyle.PaddingTop(0).PaddingBottom(0)
	}
	view := frameStyle.Render(content)

	width, height := lipgloss.Size(view)
	width = min(width, area.Dx())
	height = min(height, area.Dy())
	center := common.CenterRect(area, width, height)

	// Offset the content by every frame the two styles add around it.
	contentX := center.Min.X +
		baseStyle.GetMarginLeft() + baseStyle.GetBorderLeftSize() + baseStyle.GetPaddingLeft() +
		frameStyle.GetMarginLeft() + frameStyle.GetBorderLeftSize() + frameStyle.GetPaddingLeft()
	contentY := center.Min.Y +
		baseStyle.GetMarginTop() + baseStyle.GetBorderTopSize() + baseStyle.GetPaddingTop() +
		frameStyle.GetMarginTop() + frameStyle.GetBorderTopSize() + frameStyle.GetPaddingTop()
	// The buttons row is centered within the rendered content, exactly like
	// lipgloss.JoinVertical centers it: the inner width excludes the
	// content frame, and an odd gap rounds the left padding up.
	innerWidth := lipgloss.Width(content) - baseStyle.GetHorizontalFrameSize()
	buttonsX := contentX + (innerWidth-buttonsWidth+1)/2
	buttonsY := contentY + buttonLine

	q.compositor = nil
	buttonsRect := image.Rect(buttonsX, buttonsY, buttonsX+buttonsWidth, buttonsY+1)
	if buttonsRect.In(center) {
		DrawCenter(scr, area, view)
		q.compositor = drawButtons(scr, buttonsX, buttonsY, buttonViews)
	} else {
		// The buttons don't fit on screen as layers, so render them inline
		// as part of the content instead: the user always sees them.
		inline, _ := render(textWidth, buttons, shed)
		DrawCenter(scr, area, frameStyle.Render(inline))
	}
	return nil
}

// Hover implements [HoverDialog]: the button under the pointer lights up.
func (q *Quit) Hover(x, y int) bool {
	was := common.HitButtonIndex(q.compositor, q.hoverX, q.hoverY)
	q.hoverX, q.hoverY = x, y
	return common.HitButtonIndex(q.compositor, x, y) != was
}

// drawButtons paints the buttons as layers at the given position and returns
// a compositor whose layer bounds serve as mouse hit regions.
func drawButtons(scr uv.Screen, x, y int, views []string) *lipgloss.Compositor {
	layers := make([]*lipgloss.Layer, len(views))
	bx := x
	for i, v := range views {
		layers[i] = lipgloss.NewLayer(v).X(bx).Y(y).ID(fmt.Sprintf("btn_%d", i))
		bx += lipgloss.Width(v) + 1 // one cell between buttons
	}
	compositor := lipgloss.NewCompositor(layers...)
	compositor.Draw(scr, scr.Bounds())
	return compositor
}

// ShortHelp implements [help.KeyMap].
func (q *Quit) ShortHelp() []key.Binding {
	return []key.Binding{
		q.keyMap.LeftRight,
		q.keyMap.EnterSpace,
	}
}

// FullHelp implements [help.KeyMap].
func (q *Quit) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{q.keyMap.LeftRight, q.keyMap.EnterSpace, q.keyMap.Yes, q.keyMap.No},
		{q.keyMap.Tab, q.keyMap.Close},
	}
}

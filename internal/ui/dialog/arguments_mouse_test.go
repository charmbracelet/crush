package dialog

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func mouseArguments() *Arguments {
	s := styles.CharmtonePantera()
	args := make([]commands.Argument, 15)
	for i := range args {
		args[i] = commands.Argument{ID: fmt.Sprint(i), Title: fmt.Sprintf("Field %d", i)}
	}
	return NewArguments(&common.Common{Styles: &s}, "Arguments", "Description", args, ActionRunCustomCommand{})
}

func TestArgumentsMouseClickFocusesPaintedField(t *testing.T) {
	t.Parallel()
	a := mouseArguments()
	area := image.Rect(3, 2, 83, 32)
	line := func(y int) string { return strings.Split(ansi.Strip(drawScreen(a, area).Render()), "\n")[y] }
	scr := drawScreen(a, area)
	// Each field's input sits on the line below its label.
	label := paintedTextPoint(t, scr, "Field 1")
	input := image.Pt(label.X, label.Y+1)
	a.HandleMsg(clickAt(input))
	a.HandleMsg(keyMsg('x'))
	require.Contains(t, line(input.Y), "x", "a click on a field's input focuses it")
	// Labels are not part of the field.
	a.HandleMsg(clickAt(paintedTextPoint(t, drawScreen(a, area), "Field 2")))
	a.HandleMsg(keyMsg('y'))
	require.Contains(t, line(input.Y), "xy", "a click on a label leaves the focus")
}

func TestArgumentsWheelStaysScrolledPastFocusedField(t *testing.T) {
	t.Parallel()
	a := mouseArguments()
	area := image.Rect(3, 2, 83, 24)
	scr := drawScreen(a, area)
	point := paintedTextPoint(t, scr, "Field 0")
	a.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: point.X, Y: point.Y}, DeltaY: 6})
	scrolled := drawScreen(a, area)
	require.NotContains(t, ansi.Strip(scrolled.Render()), "Field 1", "wheeling past the focused field must not snap back")
	label := paintedTextPoint(t, scrolled, "Field 3")
	input := image.Pt(label.X, label.Y+1)
	a.HandleMsg(clickAt(input))
	a.HandleMsg(keyMsg('z'))
	line := strings.Split(ansi.Strip(drawScreen(a, area).Render()), "\n")[input.Y]
	require.Contains(t, line, "z", "clicking a field revealed by wheeling focuses it")
}

package model

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestTerminalFocusReturnsToDialogs checks that a dialog that stopped taking
// clicks when the terminal lost focus takes them again once it regains focus.
func TestTerminalFocusReturnsToDialogs(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	q := dialog.NewQuit(u.com, 0)
	u.dialog = dialog.NewOverlay(q)
	area := uv.Rect(0, 0, 100, 40)
	draw := func() string {
		scr := uv.NewScreenBuffer(area.Dx(), area.Dy())
		u.dialog.Draw(scr, area)
		return ansi.Strip(scr.Render())
	}
	var yep image.Point
	painted := false
	for y, line := range strings.Split(draw(), "\n") {
		if before, _, ok := strings.Cut(line, "Yep!"); ok {
			yep = image.Pt(ansi.StringWidth(before), y)
			painted = true
		}
	}
	require.True(t, painted, "the quit buttons are painted")
	click := func() dialog.Action {
		if act := q.HandleMsg(tea.MouseClickMsg{X: yep.X, Y: yep.Y, Button: tea.MouseLeft}); act != nil {
			return act
		}
		return q.HandleMsg(tea.MouseReleaseMsg{X: yep.X, Y: yep.Y, Button: tea.MouseLeft})
	}
	u.Update(tea.BlurMsg{})
	draw()
	require.Nil(t, click(), "buttons take no clicks while the terminal is unfocused")
	u.Update(tea.FocusMsg{})
	draw()
	require.IsType(t, dialog.ActionQuit{}, click())
}

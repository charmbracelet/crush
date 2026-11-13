package model

import (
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
	var yep tea.MouseClickMsg
	painted := false
	for y, line := range strings.Split(draw(), "\n") {
		if before, _, ok := strings.Cut(line, "Yep!"); ok {
			yep = tea.MouseClickMsg{X: ansi.StringWidth(before), Y: y, Button: tea.MouseLeft}
			painted = true
		}
	}
	require.True(t, painted, "the quit buttons are painted")
	u.Update(tea.BlurMsg{})
	draw()
	require.Nil(t, q.HandleMsg(yep), "buttons take no clicks while the terminal is unfocused")
	u.Update(tea.FocusMsg{})
	draw()
	require.IsType(t, dialog.ActionQuit{}, q.HandleMsg(yep))
}

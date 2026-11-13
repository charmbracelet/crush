package dialog

import (
	"image"
	"image/color"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

// TestCustomModalSelectionPaint checks that the keyboard selection fills
// the whole auth card in the accent, not just its text.
func TestCustomModalSelectionPaint(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	accent := sty.Dialog.SelectedItem
	area := image.Rect(0, 0, 100, 40)
	requireAccentRun := func(t *testing.T, scr uv.ScreenBuffer, left, right, y int) {
		t.Helper()
		for x := left; x <= right; x++ {
			require.Equal(t, color.RGBAModel.Convert(accent.GetBackground()), color.RGBAModel.Convert(scr.CellAt(x, y).Style.Bg), "selection background at %d", x)
		}
	}
	t.Run("auth card", func(t *testing.T) {
		t.Parallel()
		m := newTestAuthMethod()
		m.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
		scr := drawScreen(m, area)
		requirePickerPaint(t, scr, "API Key", accent)
		label := paintedTextPoint(t, scr, "API Key")
		left, right := label.X, label.X
		for scr.CellAt(left, label.Y).Content != "│" {
			left--
		}
		for scr.CellAt(right, label.Y).Content != "│" {
			right++
		}
		requireAccentRun(t, scr, left, right, label.Y)
		require.Equal(t, color.RGBAModel.Convert(accent.GetForeground()), color.RGBAModel.Convert(scr.CellAt(left, label.Y).Style.Fg), "the card border")
	})
}

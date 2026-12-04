package dialog

import (
	"image"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func newTestQuit() *Quit {
	sty := styles.CharmtonePantera()
	return NewQuit(&common.Common{Styles: &sty}, 0)
}

var quitArea = image.Rect(0, 0, 100, 40)

func drawQuit(t *testing.T, q *Quit) uv.ScreenBuffer {
	t.Helper()
	scr := uv.NewScreenBuffer(quitArea.Dx(), quitArea.Dy())
	q.Draw(scr, quitArea)
	return scr
}

// screenText flattens the screen buffer into newline-separated rows.
func screenText(scr uv.ScreenBuffer) string {
	bounds := scr.Bounds()
	rows := make([]string, bounds.Dy())
	for y := range bounds.Dy() {
		var b strings.Builder
		for x := range bounds.Dx() {
			if cell := scr.CellAt(x, y); cell != nil {
				b.WriteString(cell.Content)
			}
		}
		rows[y] = b.String()
	}
	return strings.Join(rows, "\n")
}

func TestQuitMouseClickActivatesButton(t *testing.T) {
	t.Parallel()

	// Each button acts on one click, whichever one the keyboard selected.
	for _, keys := range [][]tea.Msg{nil, {tea.KeyPressMsg{Code: tea.KeyRight}}} {
		q := newTestQuit()
		for _, key := range keys {
			q.HandleMsg(key)
		}
		screen := drawScreen(q, quitArea)
		require.IsType(t, ActionQuit{}, clickDialog(q, paintedTextPoint(t, screen, "Yep!")))
		require.IsType(t, ActionClose{}, clickDialog(q, paintedTextPoint(t, screen, "Nope")))
	}
}

// A button acts when the press that began on it is released over it, so
// sliding off a pressed button, or typing or pasting while holding it,
// cancels it.
func TestButtonsActOnReleaseOverThePressedButton(t *testing.T) {
	t.Parallel()

	q := newTestQuit()
	screen := drawScreen(q, quitArea)
	yep, nope := paintedTextPoint(t, screen, "Yep!"), paintedTextPoint(t, screen, "Nope")

	require.Nil(t, q.HandleMsg(clickAt(yep)), "a press alone must not act")
	require.Nil(t, q.HandleMsg(releaseAt(nope)), "releasing over another button cancels")
	require.Nil(t, q.HandleMsg(releaseAt(yep)), "a release without its press acts on nothing")

	require.Nil(t, q.HandleMsg(clickAt(yep)))
	require.Nil(t, q.HandleMsg(tea.PasteMsg{Content: "y"}))
	require.Nil(t, q.HandleMsg(releaseAt(yep)), "a paste drops the held press")

	require.Nil(t, q.HandleMsg(clickAt(yep)))
	require.IsType(t, ActionQuit{}, q.HandleMsg(releaseAt(yep)))
}

func TestQuitMouseClickIgnoresNonButtonAndNonLeftClicks(t *testing.T) {
	t.Parallel()

	q := newTestQuit()
	yep := paintedTextPoint(t, drawScreen(q, quitArea), "Yep!")

	require.Nil(t, clickDialog(q, image.Pt(0, 0)))
	require.True(t, q.selectedNo)

	require.Nil(t, q.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: yep.X, Y: yep.Y, Button: tea.MouseRight})))
	require.Nil(t, q.HandleMsg(tea.MouseReleaseMsg(tea.Mouse{X: yep.X, Y: yep.Y, Button: tea.MouseRight})))
	require.True(t, q.selectedNo)
}

func TestQuitMouseButtonsRenderInlineWhenTheyDontFit(t *testing.T) {
	t.Parallel()

	q := newTestQuit()
	fitted := paintedTextPoint(t, drawScreen(q, quitArea), "Yep!")
	// The text wraps to the area, but the button row plus the border needs
	// 23 columns, so at 20 the dialog cannot fit.
	small := drawScreen(q, image.Rect(0, 0, 20, 20))

	// The dialog does not fit, so the buttons fall back to inline
	// rendering: they stay visible, but neither they nor the buttons of
	// the earlier, larger draw take clicks.
	require.Contains(t, ansi.Strip(small.Render()), "Nope")
	for _, point := range []image.Point{paintedTextPoint(t, small, "Yep!"), fitted} {
		require.Nil(t, clickDialog(q, point))
	}
	require.IsType(t, ActionClose{}, q.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
}

func TestQuitMouseHoverHighlightsButton(t *testing.T) {
	t.Parallel()

	q := newTestQuit()
	yep := paintedTextPoint(t, drawScreen(q, quitArea), "Yep!")

	require.Nil(t, q.HandleMsg(motionAt(yep)))
	background := func() color.Color {
		return color.RGBAModel.Convert(drawScreen(q, quitArea).CellAt(yep.X, yep.Y).Style.Bg)
	}
	require.Equal(t, color.RGBAModel.Convert(q.com.Styles.Button.Hovered.GetBackground()), background())

	// Moving away clears the highlight, and Enter keeps the safe default.
	require.Nil(t, q.HandleMsg(tea.MouseMotionMsg(tea.Mouse{X: 0, Y: 0})))
	require.Equal(t, color.RGBAModel.Convert(q.com.Styles.Button.Blurred.GetBackground()), background())
	require.Nil(t, q.HandleMsg(motionAt(yep)))
	require.IsType(t, ActionClose{}, q.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
}

func TestQuitMarksOverlayAsHoverable(t *testing.T) {
	t.Parallel()

	overlay := NewOverlay()
	require.False(t, overlay.HandlesHover(), "empty overlay must not request hover events")

	overlay.OpenDialog(newTestQuit())
	require.True(t, overlay.HandlesHover(), "quit dialog needs all-motion mouse reporting")
}

// TestQuitMouseReturnsWhenExposed checks that the buttons take clicks again
// from the first draw after the dialog covering them closes or falls behind.
func TestQuitMouseReturnsWhenExposed(t *testing.T) {
	t.Parallel()
	for _, bringToFront := range []bool{false, true} {
		q := newTestQuit()
		o := NewOverlay(q)
		yep := paintedTextPoint(t, drawScreen(q, quitArea), "Yep!")
		o.OpenDialog(&stubDialog{id: "cover"})
		drawScreen(o, quitArea)
		require.Nil(t, clickDialog(q, yep), "a covered dialog takes no clicks")
		if bringToFront {
			o.BringToFront(q.ID())
		} else {
			o.CloseFrontDialog()
		}
		require.Nil(t, clickOverlay(o, yep), "exposing a dialog does not rearm stale buttons")
		drawScreen(o, quitArea)
		require.IsType(t, ActionQuit{}, clickOverlay(o, yep))
	}
}

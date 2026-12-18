package dialog

import (
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

func newTestQuit() *Quit {
	sty := styles.CharmtonePantera()
	return NewQuit(&common.Common{Styles: &sty}, 0)
}

func drawQuit(t *testing.T, q *Quit) uv.ScreenBuffer {
	t.Helper()
	scr := uv.NewScreenBuffer(100, 40)
	q.Draw(scr, image.Rect(0, 0, 100, 40))
	return scr
}

// quitButtonPoint returns a point at the center of the given button layer.
func quitButtonPoint(t *testing.T, q *Quit, index int) (int, int) {
	t.Helper()
	require.NotNil(t, q.compositor, "expected button layers to be drawn")
	layer := q.compositor.GetLayer(fmt.Sprintf("btn_%d", index))
	require.NotNil(t, layer)
	return layer.GetX() + layer.Width()/2, layer.GetY()
}

func TestQuitMousePaintsButtonsAtHitRegions(t *testing.T) {
	t.Parallel()

	q := newTestQuit()
	scr := drawQuit(t, q)

	// The layer bounds are where the buttons are actually painted, so the
	// labels must be visible inside them.
	for i, label := range []string{"Yep!", "Nope"} {
		layer := q.compositor.GetLayer(fmt.Sprintf("btn_%d", i))
		var got string
		for x := layer.GetX(); x < layer.GetX()+layer.Width(); x++ {
			got += scr.CellAt(x, layer.GetY()).Content
		}
		require.Contains(t, got, label)
	}
}

// A click on Yep! quits once released over it, though Nope is selected.
func TestQuitMouseClickYepQuits(t *testing.T) {
	t.Parallel()

	q := newTestQuit()
	drawQuit(t, q)
	require.True(t, q.selectedNo, "Nope must be selected by default")

	x, y := quitButtonPoint(t, q, 0)
	nx, ny := quitButtonPoint(t, q, 1)
	require.Nil(t, q.HandleMsg(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}), "a press acts on nothing yet")
	require.Nil(t, q.HandleMsg(tea.MouseReleaseMsg{X: nx, Y: ny, Button: tea.MouseLeft}),
		"letting go off the button pressed acts on nothing")
	require.IsType(t, ActionQuit{}, clickRelease(q, x, y))
}

// A click on Nope closes the dialog, whichever button is selected.
func TestQuitMouseClickNope(t *testing.T) {
	t.Parallel()

	for _, selectedNo := range []bool{true, false} {
		q := newTestQuit()
		drawQuit(t, q)
		q.selectedNo = selectedNo
		x, y := quitButtonPoint(t, q, 1)
		require.IsType(t, ActionClose{}, clickRelease(q, x, y))
	}
}

func TestQuitMouseClickIgnoresNonButtonAndNonLeftClicks(t *testing.T) {
	t.Parallel()

	q := newTestQuit()
	drawQuit(t, q)

	require.Nil(t, clickRelease(q, 0, 0))
	require.True(t, q.selectedNo)

	x, y := quitButtonPoint(t, q, 0)
	right := tea.Mouse{X: x, Y: y, Button: tea.MouseRight}
	require.Nil(t, q.HandleMsg(tea.MouseClickMsg(right)))
	require.Nil(t, q.HandleMsg(tea.MouseReleaseMsg(right)))
	require.True(t, q.selectedNo)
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

func TestQuitMouseButtonsRenderInlineWhenTheyDontFit(t *testing.T) {
	t.Parallel()

	q := newTestQuit()
	// The text wraps to the area, but the button row plus the border needs
	// 23 columns, so at 20 the dialog cannot fit.
	scr := uv.NewScreenBuffer(20, 20)
	q.Draw(scr, image.Rect(0, 0, 20, 20))

	// The dialog does not fit, so the buttons fall back to inline
	// rendering: they stay visible, but are not clickable.
	require.Nil(t, q.compositor)
	text := screenText(scr)
	require.Contains(t, text, "Yep!")
	require.Contains(t, text, "Nope")
	require.Nil(t, q.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: 1, Y: 1, Button: tea.MouseLeft})))
	require.True(t, q.selectedNo)
}

// TestQuitMouseButtonsAlignWithCenteredRow guards the layer positions: the
// buttons are centered by lipgloss.JoinVertical, and the hit layers must start
// exactly where that centering paints them. Being off by one cell steals the
// single space separating the two buttons, so they appear to touch.
func TestQuitMouseButtonsAlignWithCenteredRow(t *testing.T) {
	t.Parallel()

	q := newTestQuit()
	scr := drawQuit(t, q)

	layer := q.compositor.GetLayer("btn_0")
	require.NotNil(t, layer)

	// Find the frame's left border on the button row, then the content
	// origin just inside it.
	frame := q.com.Styles.Dialog.Quit.Frame
	borderX := -1
	for x := range 100 {
		if cell := scr.CellAt(x, layer.GetY()); cell != nil && cell.Content == "│" {
			borderX = x
			break
		}
	}
	require.NotEqual(t, -1, borderX, "expected a frame border on the button row")
	contentX := borderX + frame.GetBorderLeftSize() + frame.GetPaddingLeft()

	// Rebuild the row the way Draw does to learn where the centering puts
	// it, then require the layers to sit there.
	buttons := common.ButtonGroup(q.com.Styles, []common.ButtonOpts{
		{Text: "Yep!", Selected: true, Padding: 3},
		{Text: "Nope", Padding: 3},
	}, " ")
	joined := lipgloss.JoinVertical(
		lipgloss.Center,
		quitQuestion,
		"",
		buttons,
		"",
		q.com.Styles.Dialog.Quit.Hint.Render(quitHintLineOne),
		q.com.Styles.Dialog.Quit.Hint.Render(quitHintLineTwo),
	)
	wantX := contentX + strings.Index(strings.Split(joined, "\n")[2], buttons)

	require.Equal(t, wantX, layer.GetX())
}

func TestQuitMouseHoverHighlightsButton(t *testing.T) {
	t.Parallel()

	q := newTestQuit()
	drawQuit(t, q)

	x, y := quitButtonPoint(t, q, 0)
	require.Nil(t, q.HandleMsg(tea.MouseMotionMsg(tea.Mouse{X: x, Y: y})))
	drawQuit(t, q)

	layer := q.compositor.GetLayer("btn_0")
	hovered := common.Button(q.com.Styles, common.ButtonOpts{Text: "Yep!", Hovered: true, Padding: 3})
	require.Equal(t, hovered, layer.GetContent())

	// Moving away clears the highlight.
	require.Nil(t, q.HandleMsg(tea.MouseMotionMsg(tea.Mouse{X: 0, Y: 0})))
	drawQuit(t, q)
	layer = q.compositor.GetLayer("btn_0")
	plain := common.Button(q.com.Styles, common.ButtonOpts{Text: "Yep!", Padding: 3})
	require.Equal(t, plain, layer.GetContent())
}

func TestQuitHoverReportsButtonChanges(t *testing.T) {
	t.Parallel()

	overlay := NewOverlay()
	require.False(t, overlay.Hover(0, 0), "nothing lights up without a dialog")

	q := newTestQuit()
	overlay.OpenDialog(q)
	drawQuit(t, q)
	x, y := quitButtonPoint(t, q, 0)
	require.True(t, overlay.Hover(x, y), "the pointer onto a button lights it")
	require.False(t, overlay.Hover(x+1, y), "moving along the button changes nothing")
	require.True(t, overlay.Hover(0, 0), "moving off the button puts it out")
	require.False(t, overlay.Hover(1, 0), "moving over nothing changes nothing")
}

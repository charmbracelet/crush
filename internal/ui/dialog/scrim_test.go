package dialog

import (
	"image"
	"image/color"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/lucasb-eyer/go-colorful"
	"github.com/stretchr/testify/require"
)

// paintingDialog paints one styled row at its own row offset, so the
// test can tell scrimmed cells from the top dialog's crisp ones.
type paintingDialog struct {
	stubDialog
	text  string
	row   int
	style lipgloss.Style
}

func (p *paintingDialog) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	rect := image.Rect(area.Min.X, area.Min.Y+p.row, area.Min.X+len(p.text), area.Min.Y+p.row+1)
	uv.NewStyledString(p.style.Render(p.text)).Draw(scr, rect)
	return nil
}

// paintScene writes text in a known color at row y of scr.
func paintScene(t *testing.T, scr uv.Screen, text string, y int, c color.Color) {
	t.Helper()
	st := lipgloss.NewStyle().Foreground(c)
	uv.NewStyledString(st.Render(text)).Draw(scr, image.Rect(0, y, len(text), y+1))
}

func cellColor(t *testing.T, scr uv.Screen, x, y int) colorful.Color {
	t.Helper()
	buf, ok := scr.(uv.ScreenBuffer)
	require.True(t, ok)
	cell := buf.CellAt(x, y)
	require.NotNil(t, cell)
	require.NotNil(t, cell.Style.Fg, "the cell must carry a painted color")
	c, ok := colorful.MakeColor(cell.Style.Fg)
	require.True(t, ok)
	return c
}

// TestScrimDimsSceneButNotTopDialog verifies the scrim pushes the scene
// toward the background while the focused dialog keeps its own colors.
func TestScrimDimsSceneButNotTopDialog(t *testing.T) {
	t.Parallel()

	const base = "#161513"
	baseC := mustColor(base)
	sceneC := mustColor("#FF0000")

	scr := uv.NewScreenBuffer(20, 5)
	paintScene(t, scr, "scene", 4, lipgloss.Color("#FF0000"))
	sceneBefore := cellColor(t, scr, 0, 4)

	dialogStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#00FF00"))
	o := NewOverlay(&paintingDialog{
		stubDialog: stubDialog{id: "top"},
		text:       "dialog",
		row:        0,
		style:      dialogStyle,
	})
	o.Draw(scr, scr.Bounds(), lipgloss.Color(base))

	sceneAfter := cellColor(t, scr, 0, 4)
	require.Less(t, sceneAfter.DistanceRgb(baseC), sceneBefore.DistanceRgb(baseC),
		"the scene must move toward the background")
	require.InDelta(t, sceneC.DistanceRgb(baseC), sceneBefore.DistanceRgb(baseC), 0.001,
		"the scene must have started at its own color")

	// The top dialog draws after the scrim, so its colors survive.
	dialogAfter := cellColor(t, scr, 0, 0)
	require.InDelta(t, 0, dialogAfter.DistanceRgb(mustColor("#00FF00")), 0.001,
		"the focused dialog must keep its crisp colors")
}

// TestScrimSkipsLowerDialogs verifies dialogs below the top one are
// pushed back with the scene rather than drawn crisply over it.
func TestScrimSkipsLowerDialogs(t *testing.T) {
	t.Parallel()

	const base = "#161513"
	baseC := mustColor(base)

	scr := uv.NewScreenBuffer(20, 6)
	lowerStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#FF0000"))
	o := NewOverlay(
		&paintingDialog{stubDialog: stubDialog{id: "lower"}, text: "lower", row: 0, style: lowerStyle},
		&paintingDialog{stubDialog: stubDialog{id: "top"}, text: "top", row: 3, style: lipgloss.NewStyle().Foreground(lipgloss.Color("#00FF00"))},
	)
	o.Draw(scr, scr.Bounds(), lipgloss.Color(base))

	lower := cellColor(t, scr, 0, 0)
	require.Less(t, lower.DistanceRgb(baseC), mustColor("#FF0000").DistanceRgb(baseC),
		"a dialog below the top one must be scrimmed with the scene")

	top := cellColor(t, scr, 0, 3)
	require.InDelta(t, 0, top.DistanceRgb(mustColor("#00FF00")), 0.001,
		"the focused dialog must keep its crisp colors")
}

// TestNoScrimWithoutDialogs verifies the scene is untouched when nothing
// is open: the scrim belongs to a dialog, not to the app.
func TestNoScrimWithoutDialogs(t *testing.T) {
	t.Parallel()

	scr := uv.NewScreenBuffer(20, 3)
	paintScene(t, scr, "scene", 0, lipgloss.Color("#FF0000"))
	before := cellColor(t, scr, 0, 0)

	o := NewOverlay()
	require.Nil(t, o.Draw(scr, scr.Bounds(), lipgloss.Color("#161513")))

	require.InDelta(t, before.DistanceRgb(mustColor("#FF0000")), cellColor(t, scr, 0, 0).DistanceRgb(mustColor("#FF0000")), 0.001,
		"an empty overlay must leave the scene alone")
}

func mustColor(hex string) colorful.Color {
	c, ok := colorful.MakeColor(lipgloss.Color(hex))
	if !ok {
		panic("bad color: " + hex)
	}
	return c
}

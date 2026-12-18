package dialog

import (
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// paintedTextPoint finds text independently of the component's hit geometry.
// clickRelease presses the left button at x, y over d and lets go there,
// and returns what letting go does.
func clickRelease(d interface{ HandleMsg(tea.Msg) Action }, x, y int) Action {
	d.HandleMsg(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	return d.HandleMsg(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
}

func paintedTextPoint(t *testing.T, screen uv.ScreenBuffer, text string) image.Point {
	t.Helper()
	for y, line := range strings.Split(ansi.Strip(screen.Render()), "\n") {
		if before, _, ok := strings.Cut(line, text); ok {
			return image.Pt(ansi.StringWidth(before), y)
		}
	}
	t.Fatalf("Text %q not visible in:\n%s", text, screen.Render())
	return image.Point{}
}

// release lets go of the left button at x, y.
func release(x, y int) tea.MouseReleaseMsg {
	return tea.MouseReleaseMsg(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft})
}

// drawScreen draws a dialog or inline editor into a fresh screen that ends
// where area does.
func drawScreen(d interface {
	Draw(uv.Screen, uv.Rectangle) *tea.Cursor
}, area image.Rectangle,
) uv.ScreenBuffer {
	scr := uv.NewScreenBuffer(max(1, area.Max.X), max(1, area.Max.Y))
	d.Draw(scr, area)
	return scr
}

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

// motionAt is a pointer move with no button held.
func motionAt(point image.Point) tea.MouseMotionMsg {
	return tea.MouseMotionMsg{X: point.X, Y: point.Y}
}

// clickAt is a left click.
func clickAt(point image.Point) tea.MouseClickMsg {
	return tea.MouseClickMsg{X: point.X, Y: point.Y, Button: tea.MouseLeft}
}

// releaseAt is a left release.
func releaseAt(point image.Point) tea.MouseReleaseMsg {
	return tea.MouseReleaseMsg{X: point.X, Y: point.Y, Button: tea.MouseLeft}
}

// clickDialog sends a left press and release at point to d.
func clickDialog(d Dialog, point image.Point) Action {
	if act := d.HandleMsg(clickAt(point)); act != nil {
		return act
	}
	return d.HandleMsg(releaseAt(point))
}

// clickOverlay sends a left press and release at point to o.
func clickOverlay(o *Overlay, point image.Point) tea.Msg {
	if msg := o.Update(clickAt(point)); msg != nil {
		return msg
	}
	return o.Update(releaseAt(point))
}

package dialog

import (
	"image"
	"image/color"

	"github.com/charmbracelet/ultraviolet"
	"github.com/lucasb-eyer/go-colorful"
)

// scrimDim is how far the scene moves toward the background when a
// dialog is open: 0 leaves the scene untouched, 1 flattens it to the
// background. This value reads as "pushed back" while keeping the scene
// legible.
const scrimDim = 0.6

// scrimScreen blends every painted cell in area toward base, so the
// scene under a dialog reads as one surface behind glass. Only colors
// move; the text stays put, so a dimmed scene is still readable. Cells
// the terminal paints itself carry no colors (transparent mode) and are
// left alone.
func scrimScreen(scr uv.Screen, area image.Rectangle, base color.Color) {
	buf, ok := scr.(uv.ScreenBuffer)
	if !ok || base == nil || scrimDim <= 0 {
		return
	}
	baseC, ok := colorful.MakeColor(base)
	if !ok {
		return
	}
	area = area.Intersect(buf.Bounds())
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			cell := buf.CellAt(x, y)
			if cell == nil {
				continue
			}
			cell.Style.Fg = blendToward(cell.Style.Fg, baseC)
			cell.Style.Bg = blendToward(cell.Style.Bg, baseC)
			cell.Style.UnderlineColor = blendToward(cell.Style.UnderlineColor, baseC)
			// The scene's glyphs go too: a scrim is a dimmed wash, not
			// live text bleeding through the panel drawn on top. Write
			// a real space (not an empty cell): uv emits no character
			// for empty cells, which would leave the old glyphs on a
			// terminal and in captures, and lose leading padding too.
			cell.Content = " "
		}
	}
}

// blendToward moves c toward base by scrimDim. Nil colors (terminal
// defaults) and unparseable ones are returned unchanged.
func blendToward(c color.Color, base colorful.Color) color.Color {
	if c == nil {
		return nil
	}
	cc, ok := colorful.MakeColor(c)
	if !ok {
		return c
	}
	return cc.BlendRgb(base, scrimDim).Clamped()
}

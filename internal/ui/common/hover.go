package common

import (
	"image"
	"image/color"

	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// PaintHover lights rect under the pointer after the rest is drawn: a
// shaded background and bold text over whatever the cells already show, so
// the pointer never changes what a row means. Painting cells leaves render
// caches alone, so a moving pointer costs the same however long a list is.
func PaintHover(scr uv.Screen, t *styles.Styles, rect image.Rectangle) {
	paintLit(scr, rect, t.HoverColor)
}

// PaintPress lights rect while a press held on it is still over it, like
// PaintHover but one step further, so a release there visibly acts.
func PaintPress(scr uv.Screen, t *styles.Styles, rect image.Rectangle) {
	paintLit(scr, rect, t.PressColor)
}

// PaintPointer lights what the pointer is over: pressed, the control a held
// press began on while the pointer is still over it, and hovered, the one
// under the pointer moving with no button down. Either may be empty. A
// control both hovered and pressed, as right after a press, shows pressed.
func PaintPointer(scr uv.Screen, t *styles.Styles, hovered, pressed image.Rectangle) {
	if hovered != pressed {
		PaintHover(scr, t, hovered)
	}
	PaintPress(scr, t, pressed)
}

// paintLit sets each cell of rect in bold on its background as lit returns
// it.
func paintLit(scr uv.Screen, rect image.Rectangle, lit func(color.Color) color.Color) {
	rect = rect.Intersect(scr.Bounds())
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			// Skip the cells a wide character spans after its first:
			// setting one would blank the character.
			cell := scr.CellAt(x, y)
			if cell == nil || cell.Width == 0 {
				continue
			}
			c := *cell
			c.Style.Bg = lit(c.Style.Bg)
			c.Style.Attrs |= uv.AttrBold
			scr.SetCell(x, y, &c)
		}
	}
}

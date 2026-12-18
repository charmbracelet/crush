package common

import (
	"image"

	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// PaintHover lights rect under the pointer after the rest is drawn: a
// lighter background and bold text over whatever the cells already show, so
// the pointer never changes what a row means. Painting cells leaves render
// caches alone, so a moving pointer costs the same however long a list is.
func PaintHover(scr uv.Screen, t *styles.Styles, rect image.Rectangle) {
	rect = rect.Intersect(scr.Bounds())
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			// Skip the cells a wide character spans after its first:
			// setting one would blank the character.
			cell := scr.CellAt(x, y)
			if cell == nil || cell.Width == 0 {
				continue
			}
			lit := *cell
			lit.Style.Bg = t.HoverColor(lit.Style.Bg)
			lit.Style.Attrs |= uv.AttrBold
			scr.SetCell(x, y, &lit)
		}
	}
}

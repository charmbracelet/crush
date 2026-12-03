package common

import (
	"image/color"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// PaintBackground fills every cell of content that has no explicit background
// with bg, leaving cells that already carry one untouched.
//
// Lip Gloss paints a surface's background once, at the outermost render. A
// nested render (glamour markdown, an icon style, a tool body) ends in an SGR
// reset, and everything after that reset falls back to the terminal's default
// background. On a raised surface, where the surface color differs from the
// terminal default, this punches visible holes through the surface. Repainting
// the assembled surface closes them without having to teach every nested style
// about the surface it happens to sit on.
func PaintBackground(content string, bg color.Color) string {
	if content == "" || bg == nil {
		return content
	}

	lines := strings.Split(content, "\n")
	width := 0
	for _, line := range lines {
		width = max(width, ansi.StringWidth(line))
	}
	if width <= 0 {
		return content
	}

	buf := uv.NewScreenBuffer(width, len(lines))
	buf.Method = ansi.GraphemeWidth
	uv.NewStyledString(content).Draw(&buf, buf.Bounds())
	for y := range lines {
		for x := range width {
			cell := buf.CellAt(x, y)
			// Width-zero cells are continuation columns of a wide
			// grapheme; painting them would add a phantom cell.
			if cell == nil || cell.Width == 0 || cell.Style.Bg != nil {
				continue
			}
			cell.Style.Bg = bg
		}
	}
	return buf.Render()
}

package dialog

import (
	"cmp"
	"strings"

	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
)

// linkifyCells links bare URLs in a row-major grid of cols-wide rows, so they
// stay clickable when the child prints them without OSC 8. Each row links on
// its own: the emulator does not record which rows soft-wrapped, so a URL
// that reaches the right edge is left alone rather than linked to a target
// that may be cut short or run into the next line.
func linkifyCells(cells []*uv.Cell, cols int) {
	// text is the grid as one string; owner maps each byte to its cell, nil
	// for row breaks.
	var text strings.Builder
	owner := make([]*uv.Cell, 0, len(cells))
	for i, c := range cells {
		if i > 0 && i%cols == 0 {
			text.WriteByte('\n')
			owner = append(owner, nil)
		}
		if c.Width == 0 {
			continue
		}
		content := cmp.Or(c.Content, " ")
		text.WriteString(content)
		for range len(content) {
			owner = append(owner, c)
		}
	}

	s := text.String()
	for i := 0; ; {
		start, end, target, ok := common.NextURL(s, i)
		if !ok {
			return
		}
		atEdge := end == len(s) || s[end] == '\n'
		if !atEdge && !hasLink(owner[start:end]) {
			for _, c := range owner[start:end] {
				c.Link = uv.Link{URL: target}
			}
		}
		i = end
	}
}

// hasLink reports whether the child already linked any of cells itself.
func hasLink(cells []*uv.Cell) bool {
	for _, c := range cells {
		if c != nil && c.Link.URL != "" {
			return true
		}
	}
	return false
}

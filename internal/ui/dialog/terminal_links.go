package dialog

import (
	"cmp"
	"strings"

	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
)

// linkifyCells links bare URLs in a row-major grid of cols-wide rows, so they
// stay clickable when the child prints them without OSC 8. Rows join into one
// line when wrapped is true, so a URL broken at the right edge links whole.
func linkifyCells(cells []*uv.Cell, cols int, wrapped bool) {
	// text is the grid as one string; owner maps each byte to its cell, nil
	// for row breaks.
	var text strings.Builder
	owner := make([]*uv.Cell, 0, len(cells))
	for i, c := range cells {
		if i > 0 && i%cols == 0 && !wrapped {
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
		if !hasLink(owner[start:end]) {
			for _, c := range owner[start:end] {
				if c != nil {
					c.Link = uv.Link{URL: target}
				}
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

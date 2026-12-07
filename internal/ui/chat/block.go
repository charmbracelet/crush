package chat

import (
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
)

// Block is the reusable raised surface shared by message chrome and tool
// panels: one heavy left rule over a single raised fill, with the chrome's
// padding and a caller-supplied width.
type Block struct {
	// Chrome carries the surface fill, border geometry, padding, and the
	// current state's rule color.
	Chrome lipgloss.Style
	// Body is rendered by the caller at InnerWidth.
	Body string
}

// InnerWidth returns the width available to Body for a block of width.
func (b Block) InnerWidth(width int) int {
	return max(0, width-b.Chrome.GetHorizontalFrameSize())
}

// Render draws the block at width, painting the surface behind every cell.
func (b Block) Render(width int) string {
	if width <= 0 {
		return ""
	}
	rendered := b.Chrome.Width(width).Render(b.Body)
	return common.PaintBackground(rendered, b.Chrome.GetBackground())
}

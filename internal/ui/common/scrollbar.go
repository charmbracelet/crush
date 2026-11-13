package common

import (
	"strings"

	"github.com/charmbracelet/crush/internal/ui/styles"
)

// Scrollbar renders a vertical scrollbar based on content and viewport size.
// Returns an empty string if content fits within viewport (no scrolling needed).
func Scrollbar(s *styles.Styles, height, contentSize, viewportSize, offset int) string {
	return NewScrollbarGeometry(height, contentSize, viewportSize, offset).Render(s, ScrollbarNone)
}

// ScrollbarPart identifies the part under the pointer.
type ScrollbarPart uint8

const (
	ScrollbarNone ScrollbarPart = iota
	ScrollbarTrack
	ScrollbarThumb
)

// ScrollbarGeometry shares the same row mapping for drawing and interaction.
// The zero value represents a hidden scrollbar.
type ScrollbarGeometry struct {
	Height     int
	ThumbStart int
	ThumbSize  int
	maxOffset  int
}

// NewScrollbarGeometry calculates a scrollbar in local row coordinates.
func NewScrollbarGeometry(height, contentSize, viewportSize, offset int) ScrollbarGeometry {
	if height <= 0 || viewportSize <= 0 || contentSize <= viewportSize {
		return ScrollbarGeometry{}
	}
	g := ScrollbarGeometry{
		Height:    height,
		ThumbSize: max(1, height*viewportSize/contentSize),
		maxOffset: contentSize - viewportSize,
	}
	g.ThumbStart = min(g.maxOffset, max(0, offset)) * (height - g.ThumbSize) / g.maxOffset
	return g
}

// Hit returns the part at row, or ScrollbarNone outside the scrollbar.
func (g ScrollbarGeometry) Hit(row int) ScrollbarPart {
	if row < 0 || row >= g.Height {
		return ScrollbarNone
	}
	if row >= g.ThumbStart && row < g.ThumbStart+g.ThumbSize {
		return ScrollbarThumb
	}
	return ScrollbarTrack
}

// OffsetAt maps a desired thumb start to a content offset, clamped at both ends.
func (g ScrollbarGeometry) OffsetAt(row int) int {
	travel := g.Height - g.ThumbSize
	if travel <= 0 {
		return 0
	}
	// Round upward to invert the integer division used by ThumbStart.
	return (min(travel, max(0, row))*g.maxOffset + travel - 1) / travel
}

// Render draws the scrollbar, highlighting only the hovered part.
func (g ScrollbarGeometry) Render(s *styles.Styles, hovered ScrollbarPart) string {
	thumb, track := s.Dialog.ScrollbarThumb, s.Dialog.ScrollbarTrack
	switch hovered {
	case ScrollbarThumb:
		thumb = s.Dialog.ScrollbarThumbHovered
	case ScrollbarTrack:
		track = s.Dialog.ScrollbarTrackHovered
	}
	// Build the scrollbar.
	var sb strings.Builder
	for i := range g.Height {
		if i > 0 {
			sb.WriteString("\n")
		}
		if g.Hit(i) == ScrollbarThumb {
			sb.WriteString(thumb.Render(styles.ScrollbarThumb))
		} else {
			sb.WriteString(track.Render(styles.ScrollbarTrack))
		}
	}

	return sb.String()
}

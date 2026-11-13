package common

import (
	"image"

	tea "charm.land/bubbletea/v2"
)

// ScrollbarInteraction tracks hover and pointer capture independently of a
// viewport's content, visibility policy, and scroll implementation.
type ScrollbarInteraction struct {
	hovered  ScrollbarPart
	onColumn bool
	hoverRow int
	dragging bool
	grabRow  int
	lastRow  int
}

// Hovered returns the highlighted scrollbar part.
func (s *ScrollbarInteraction) Hovered() ScrollbarPart { return s.hovered }

// Dragging reports whether the scrollbar owns the current mouse gesture.
func (s *ScrollbarInteraction) Dragging() bool { return s.dragging }

// Nearby reports whether the pointer is over the scrollbar or its two left
// neighbors within the viewport. Other components' drags do not reveal it.
func (s *ScrollbarInteraction) Nearby(mouse tea.Mouse, viewport image.Rectangle) bool {
	return (mouse.Button == tea.MouseNone || s.dragging) &&
		mouse.X >= max(viewport.Min.X, viewport.Max.X-3) && mouse.X < viewport.Max.X &&
		mouse.Y >= viewport.Min.Y && mouse.Y < viewport.Max.Y
}

// Reset releases capture and clears hover when a viewport is interrupted.
func (s *ScrollbarInteraction) Reset() { *s = ScrollbarInteraction{} }

// Refresh follows geometry changes beneath a stationary pointer. It reports
// whether the highlighted part changed.
func (s *ScrollbarInteraction) Refresh(g ScrollbarGeometry) bool {
	part := ScrollbarNone
	if s.dragging {
		part = ScrollbarThumb
	} else if s.onColumn {
		part = g.Hit(s.hoverRow)
	}
	changed := part != s.hovered
	s.hovered = part
	return changed
}

// HandleMouse handles a gesture against geometry positioned at column and top.
// A returned scroll offset is meaningful only when scroll is true. Capture
// continues outside the scrollbar until the left button is released.
func (s *ScrollbarInteraction) HandleMouse(msg tea.MouseMsg, g ScrollbarGeometry, column, top int) (offset int, scroll, handled bool) {
	if g.Height == 0 {
		s.Reset()
		return 0, false, false
	}
	mouse := msg.Mouse()
	row := mouse.Y - top
	s.onColumn, s.hoverRow = mouse.X == column, row
	part := ScrollbarNone
	if s.onColumn {
		part = g.Hit(row)
	}
	switch msg.(type) {
	case tea.MouseClickMsg:
		if mouse.Button == tea.MouseLeft && part == ScrollbarNone {
			if s.dragging {
				s.dragging = false
				s.hovered = ScrollbarNone
			}
			return 0, false, false
		}
		if mouse.Button != tea.MouseLeft {
			return 0, false, part != ScrollbarNone || s.dragging
		}
		if part == ScrollbarTrack {
			offset, scroll = g.OffsetAt(row-g.ThumbSize/2), true
			g.ThumbStart = offset * (g.Height - g.ThumbSize) / g.maxOffset
		}
		s.dragging = true
		s.grabRow = min(g.ThumbSize-1, max(0, row-g.ThumbStart))
		s.lastRow = row
		s.hovered = ScrollbarThumb
	case tea.MouseMotionMsg:
		if s.dragging && mouse.Button != tea.MouseLeft {
			// A release outside the terminal can be lost; motion without
			// the left button held ends capture instead of sticking.
			s.dragging = false
		}
		if s.dragging {
			if row != s.lastRow {
				offset, scroll = g.OffsetAt(row-s.grabRow), true
				s.lastRow = row
			}
		} else if mouse.Button != tea.MouseNone {
			// A selection drag crossing the bar must remain a selection.
			s.hovered = ScrollbarNone
			return 0, false, false
		}
		s.Refresh(g)
	case tea.MouseReleaseMsg:
		if mouse.Button != tea.MouseLeft || !s.dragging {
			return 0, false, false
		}
		s.dragging = false
		s.hovered = part
		return 0, false, true
	}
	return offset, scroll, part != ScrollbarNone || s.dragging
}

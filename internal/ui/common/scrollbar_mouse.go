package common

import (
	"image"

	tea "charm.land/bubbletea/v2"
)

// ScrollbarInteraction tracks hover and pointer capture independently of a
// viewport's content, visibility policy, and scroll implementation.
type ScrollbarInteraction struct {
	// LeftGripOnly omits the right grip cell for scrollbars flush against a
	// border whose grip widens only into the content on the left.
	LeftGripOnly bool
	hovered      ScrollbarPart
	// pointer is the last pointer position relative to the scrollbar's
	// column and top. It is meaningful only while tracked is true.
	pointer  image.Point
	tracked  bool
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

// Gripped reports whether the thumb is drawn as a grip: while the pointer
// is anywhere on the scrollbar, and throughout a drag.
func (s *ScrollbarInteraction) Gripped() bool {
	return s.hovered != ScrollbarNone || s.dragging
}

// Reaches reports whether a pointer in column x can touch a scrollbar drawn
// in column: its own column, the grip beside the thumb, or anywhere during
// a drag.
func (s *ScrollbarInteraction) Reaches(x, column int) bool {
	dx := x - column
	return dx == 0 || s.dragging || s.Gripped() && (dx == -1 || (!s.LeftGripOnly && dx == 1))
}

// partAt returns the part under a pointer relative to the scrollbar. A
// gripped thumb is one cell wider on each side (or only on the left when
// LeftGripOnly is set), and those cells stay part of the thumb so the
// pointer can wobble without losing it.
func (s *ScrollbarInteraction) partAt(g ScrollbarGeometry, pointer image.Point) ScrollbarPart {
	part := g.Hit(pointer.Y)
	switch {
	case pointer.X == 0:
		return part
	case (pointer.X == -1 || (!s.LeftGripOnly && pointer.X == 1)) && s.Gripped() && part == ScrollbarThumb:
		return ScrollbarThumb
	}
	return ScrollbarNone
}

// Reset releases capture and clears hover when a viewport is interrupted.
func (s *ScrollbarInteraction) Reset() { *s = ScrollbarInteraction{LeftGripOnly: s.LeftGripOnly} }

// Refresh follows geometry changes beneath a stationary pointer. It reports
// whether the highlighted part changed.
func (s *ScrollbarInteraction) Refresh(g ScrollbarGeometry) bool {
	part := ScrollbarNone
	if s.dragging {
		part = ScrollbarThumb
	} else if s.tracked {
		part = s.partAt(g, s.pointer)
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
	s.pointer, s.tracked = image.Pt(mouse.X-column, mouse.Y-top), true
	row := s.pointer.Y
	part := s.partAt(g, s.pointer)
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

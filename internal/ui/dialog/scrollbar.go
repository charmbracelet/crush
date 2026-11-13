package dialog

import (
	"image"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// Scrollbar connects shared pointer gestures to a dialog's drawn coordinates.
// The dialog remains responsible for applying offsets and keyboard navigation.
type scrollbar struct {
	mouse    common.ScrollbarInteraction
	geometry common.ScrollbarGeometry
	position image.Point
	scrolled bool
	// content is the drawn area the wheel scrolls, beside this scrollbar.
	content image.Rectangle
}

// wheelOver reports whether wheel input points at the scrollable content or
// its scrollbar. Wheel input elsewhere in a dialog leaves the content still.
func (s *scrollbar) wheelOver(msg common.CoalescedWheelMsg) bool {
	point := image.Pt(msg.Mouse.X, msg.Mouse.Y)
	column := image.Rect(s.position.X, s.position.Y, s.position.X+1, s.position.Y+s.geometry.Height)
	return (msg.DeltaX != 0 || msg.DeltaY != 0) && (point.In(s.content) || point.In(column))
}

func (s *scrollbar) HandlesHover() bool { return s.geometry.Height > 0 }

func (s *scrollbar) handleMsg(msg tea.Msg) (offset int, scroll, handled bool) {
	switch msg.(type) {
	case tea.BlurMsg, tea.WindowSizeMsg:
		s.mouse.Reset()
		s.content = image.Rectangle{}
	case tea.KeyPressMsg:
		s.scrolled = false
		s.mouse.Reset()
	case tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg:
		if mouse, ok := msg.(tea.MouseMsg); ok {
			offset, scroll, handled = s.mouse.HandleMouse(mouse, s.geometry, s.position.X, s.position.Y)
			if scroll {
				s.scrolled = true
			}
		}
	}
	return offset, scroll, handled
}

func (s *scrollbar) render(t *styles.Styles, height, content, viewport, offset int) string {
	geometry := common.NewScrollbarGeometry(height, content, viewport, offset)
	if s.geometry.Height != geometry.Height {
		s.mouse.Reset()
	}
	s.geometry = geometry
	s.mouse.Refresh(geometry)
	return geometry.Render(t, s.mouse.Hovered())
}

func (s *scrollbar) join(t *styles.Styles, view string, height, content, viewport, offset int) string {
	if bar := s.render(t, height, content, viewport, offset); bar != "" {
		return lipgloss.JoinHorizontal(lipgloss.Top, view, bar)
	}
	return view
}

func (s *scrollbar) place(column, top int) {
	position := image.Pt(column, top)
	if s.position != position {
		s.mouse.Reset()
		s.position = position
	}
}

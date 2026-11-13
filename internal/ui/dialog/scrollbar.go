package dialog

import (
	"image"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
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
	// styles are the ones the scrollbar last rendered with, for its grip.
	styles *styles.Styles
}

// gripPainter is a dialog whose scrollbar thumb turns into a grip under the
// pointer. The overlay paints the grip after the dialog's frame.
type gripPainter interface {
	paintGrip(scr uv.Screen)
}

// paintGrip draws the thumb as a grip while the pointer is on the bar. Scrollbars sit against their
// dialog's border, so the grip widens only into the content on the left.
func (s *scrollbar) paintGrip(scr uv.Screen) {
	if s.styles == nil || !s.mouse.Gripped() {
		return
	}
	clip := image.Rect(s.position.X-1, s.position.Y, s.position.X+1, s.position.Y+s.geometry.Height)
	s.geometry.DrawGrip(s.styles, scr, clip, s.position.X, s.position.Y)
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
	s.mouse.LeftGripOnly = true
	switch msg.(type) {
	case tea.BlurMsg, tea.WindowSizeMsg:
		s.mouse.Reset()
		s.geometry = common.ScrollbarGeometry{}
		s.content = image.Rectangle{}
	case tea.KeyPressMsg, tea.PasteMsg:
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
	s.mouse.LeftGripOnly = true
	geometry := common.NewScrollbarGeometry(height, content, viewport, offset)
	if s.geometry.Height != geometry.Height {
		s.mouse.Reset()
	}
	s.geometry = geometry
	s.styles = t
	s.mouse.Refresh(geometry)
	return geometry.Render(t, s.mouse.Hovered())
}

func (s *scrollbar) join(t *styles.Styles, view string, height, content, viewport, offset int) string {
	if bar := s.render(t, height, content, viewport, offset); bar != "" {
		return lipgloss.JoinHorizontal(lipgloss.Top, view, bar)
	}
	return view
}

func (s *scrollbar) draw(t *styles.Styles, scr uv.Screen, area uv.Rectangle, content, offset int) {
	s.place(area.Max.X-1, area.Min.Y)
	bar := s.render(t, area.Dy(), content, area.Dy(), offset)
	if bar != "" {
		uv.NewStyledString(bar).Draw(scr, image.Rect(area.Max.X-1, area.Min.Y, area.Max.X, area.Max.Y))
		s.paintGrip(scr)
	}
}

func (s *scrollbar) place(column, top int) {
	position := image.Pt(column, top)
	if s.position != position {
		s.mouse.Reset()
		s.position = position
	}
}

// placeScrollbar places s beside the last content part, using the same
// title, gap, and frame measurements as Render. Pickers use
// pickerFrame.placeScrollbar instead.
func (rc *RenderContext) placeScrollbar(s *scrollbar, area uv.Rectangle, view string) {
	width, height := lipgloss.Size(view)
	bounds := common.CenterRect(area, min(width, area.Dx()), min(height, area.Dy()))
	frame := rc.ViewStyle
	if rc.IsOnboarding {
		bounds = common.BottomLeftRect(area, min(width, area.Dx()), min(height, area.Dy()))
		frame = lipgloss.NewStyle()
	}
	x := bounds.Min.X + frame.GetMarginLeft() + frame.GetBorderLeftSize() + frame.GetPaddingLeft()
	y := bounds.Min.Y + frame.GetMarginTop() + frame.GetBorderTopSize() + frame.GetPaddingTop()
	if rc.Title != "" {
		y += titleContentHeight + rc.TitleStyle.GetVerticalFrameSize() + rc.Gap
	}
	for i, part := range rc.Parts {
		if i == len(rc.Parts)-1 {
			w, h := lipgloss.Size(part)
			s.place(x+w-1, y)
			s.content = image.Rect(x, y, x+w, y+h).Intersect(bounds).Intersect(area)
			return
		}
		y += lipgloss.Height(part) + rc.Gap
	}
}

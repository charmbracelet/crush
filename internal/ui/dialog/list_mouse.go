package dialog

import (
	"image"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// hoverPointer tracks the pointer for the desktop hover model shared by
// modal lists, rows and cards: hover paints what is under the pointer
// without moving the cursor, a click acts on what it lands on, and only
// keys move the cursor that Enter acts on.
type hoverPointer struct {
	at image.Point
	// shown is whether the hover under the pointer is painted. Keys hide
	// it until the pointer moves again, so it never competes with keyboard
	// navigation, and a held button means a drag rather than a hover.
	shown bool
	// blurred is whether the control is covered or the terminal lacks focus,
	// so draws do not rearm hit targets until a focused draw follows.
	blurred bool
}

// track follows the pointer. It reports a left click, which the caller
// resolves against the control under the pointer.
func (p *hoverPointer) track(msg tea.Msg) (click bool) {
	switch msg := msg.(type) {
	case tea.MouseMotionMsg:
		p.at, p.shown = image.Pt(msg.X, msg.Y), msg.Button == tea.MouseNone
	case tea.MouseClickMsg:
		p.at = image.Pt(msg.X, msg.Y)
		return msg.Button == tea.MouseLeft
	case common.CoalescedWheelMsg:
		// Content scrolls beneath a still pointer, which then hovers
		// whatever row arrives under it.
		p.at = image.Pt(msg.Mouse.X, msg.Mouse.Y)
	case tea.KeyPressMsg, tea.PasteMsg, tea.WindowSizeMsg:
		p.shown = false
	case tea.BlurMsg:
		p.shown = false
		p.blurred = true
	case tea.FocusMsg:
		p.blurred = false
	}
	return false
}

// hover follows a pointer that the UI reports by position rather than by
// message, as it does for inline prompts. Drawing resolves what is under
// it, so content that scrolls beneath a still pointer hovers whatever
// arrives there.
func (p *hoverPointer) hover(x, y int) {
	p.track(tea.MouseMotionMsg{X: x, Y: y})
}

// paintHover repaints rect after the dialog is drawn: a lighter background
// and bold text, whatever the row's own colors are, so the pointer never
// changes what a row means. Painting cells leaves row render caches alone,
// so a moving pointer costs the same however long the list is.
func paintHover(scr uv.Screen, t *styles.Styles, rect image.Rectangle) {
	rect = rect.Intersect(scr.Bounds())
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			cell := scr.CellAt(x, y)
			if cell == nil {
				continue
			}
			painted := *cell
			painted.Style.Bg = t.HoverColor(painted.Style.Bg)
			painted.Style.Attrs |= uv.AttrBold
			scr.SetCell(x, y, &painted)
		}
	}
}

// listMouse is the shared pointer state of the modal pickers built on
// [list.List].
type listMouse struct {
	hoverPointer
	// origin is the screen cell of the list's first visible row, and
	// bounds is the drawn part of the list that takes the pointer.
	origin image.Point
	bounds image.Rectangle
	radios image.Rectangle
}

// track follows the pointer and forgets row targets the next draw replaces.
func (m *listMouse) track(msg tea.Msg) (click bool) {
	switch msg.(type) {
	case tea.BlurMsg, tea.FocusMsg, tea.WindowSizeMsg:
		m.bounds, m.radios = image.Rectangle{}, image.Rectangle{}
	}
	return m.hoverPointer.track(msg)
}

// handle follows the pointer and reports whether a click landed on a row.
// That row becomes the cursor, so the caller activates it like Enter.
func (m *listMouse) handle(msg tea.Msg, l *list.List) bool {
	if !m.track(msg) {
		return false
	}
	index := m.rowAt(l)
	if index < 0 {
		return false
	}
	l.SetSelected(index)
	return true
}

// rowAt returns the selectable row drawn under the pointer, or -1.
func (m *listMouse) rowAt(l *list.List) int {
	if !m.at.In(m.bounds) {
		return -1
	}
	index, _ := l.ItemIndexAtPosition(m.at.X-m.origin.X, m.at.Y-m.origin.Y)
	if _, ok := l.ItemAt(index).(ListItem); !ok {
		return -1
	}
	return index
}

// paint draws the hover over every drawn line of the row under the
// pointer.
func (m *listMouse) paint(scr uv.Screen, t *styles.Styles, l *list.List) {
	if !m.shown {
		return
	}
	index := m.rowAt(l)
	if index < 0 {
		return
	}
	lineIndex := func(y int) int {
		i, _ := l.ItemIndexAtPosition(0, y-m.origin.Y)
		return i
	}
	top, bottom := m.at.Y, m.at.Y+1
	for top > m.bounds.Min.Y && lineIndex(top-1) == index {
		top--
	}
	for bottom < m.bounds.Max.Y && lineIndex(bottom) == index {
		bottom++
	}
	paintHover(scr, t, image.Rect(m.bounds.Min.X, top, m.bounds.Max.X, bottom))
}

// place measures where f drew l and the title info in view, drawn into area.
func (m *listMouse) place(f *pickerFrame, area uv.Rectangle, view string, l *list.List) {
	if m.blurred {
		m.bounds, m.radios = image.Rectangle{}, image.Rectangle{}
		return
	}
	origin, rows := f.listArea(area, view)
	m.origin = origin
	m.bounds = image.Rect(origin.X, origin.Y, origin.X+l.Width(), origin.Y+l.Height()).Intersect(rows)
	m.radios = image.Rectangle{}
	if f.Title == "" {
		return
	}
	dialog, frame := f.dialogArea(area, view)
	contentWidth := f.Width - frame.GetHorizontalFrameSize() - f.TitleStyle.GetHorizontalFrameSize()
	infoWidth := lipgloss.Width(f.TitleInfo)
	if infoWidth == 0 || lipgloss.Width(f.Title)+1+infoWidth > contentWidth {
		return
	}
	x := dialog.Min.X + frame.GetMarginLeft() + frame.GetBorderLeftSize() + frame.GetPaddingLeft() +
		f.TitleStyle.GetMarginLeft() + f.TitleStyle.GetBorderLeftSize() + f.TitleStyle.GetPaddingLeft() + contentWidth - infoWidth
	y := dialog.Min.Y + frame.GetMarginTop() + frame.GetBorderTopSize() + frame.GetPaddingTop() +
		f.TitleStyle.GetMarginTop() + f.TitleStyle.GetBorderTopSize() + f.TitleStyle.GetPaddingTop()
	m.radios = image.Rect(x, y, x+infoWidth, y+1).Intersect(area)
}

package dialog

import (
	"image"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// pointerList is a list a picker pointer can light, select and scroll.
type pointerList interface {
	TotalHeight() int
	Offset() int
	Width() int
	Height() int
	ScrollBy(lines int)
	ItemIndexAtPosition(x, y int) (itemIdx int, itemY int)
	ItemAt(index int) list.Item
	SetSelected(index int)
	Focus()
}

// rowWindow is a list for the pointer over a dialog that draws its rows
// itself, one line each: count rows, height of them shown from *top, each
// width columns wide, *selected the selected one.
type rowWindow struct {
	top, selected        *int
	count, width, height int
}

func (w rowWindow) TotalHeight() int { return w.count }
func (w rowWindow) Offset() int      { return min(*w.top, max(0, w.count-w.height)) }
func (w rowWindow) Width() int       { return w.width }
func (w rowWindow) Height() int      { return w.height }
func (w rowWindow) ScrollBy(lines int) {
	*w.top = min(max(w.Offset()+lines, 0), max(0, w.count-w.height))
}
func (w rowWindow) SetSelected(i int)      { *w.selected = i }
func (w rowWindow) Focus()                 {}
func (w rowWindow) ItemAt(i int) list.Item { return windowRow(i) }

func (w rowWindow) ItemIndexAtPosition(_, y int) (int, int) {
	if i := w.Offset() + y; y >= 0 && y < w.height && i < w.count {
		return i, 0
	}
	return -1, 0
}

// windowRow is a row of a [rowWindow], any of which a click selects.
type windowRow int

func (windowRow) Render(int) string { return "" }
func (windowRow) Version() uint64   { return 0 }
func (windowRow) SetFocused(bool)   {}

// pickerPointer is the pointer over a picker: the row it lights and the
// scrollbar it lights and drags. A click outside the dialog stands for esc,
// and a click on a row for enter on it, so the picker acts on them as on
// its keys.
type pickerPointer struct {
	x, y int             // The pointer on the screen.
	box  image.Rectangle // The dialog on the screen.
	rows image.Rectangle // The list on the screen, its scrollbar included.
	lit  int             // The list row drawn lit, counted from 1; 0 for none.
	bar  common.ScrollBar

	// pressed is the row a held press began on.
	pressed common.ButtonPress

	// shown is whether the pointer lights the row under it: set when it
	// moves with no button down, and cleared while a button is held, which
	// makes a drag rather than a hover.
	shown bool

	// scrolled is whether the pointer scrolled the list, which pickers that
	// keep their selection in view on every draw then stop doing.
	scrolled bool

	// off, when set, reports whether the list ignores the pointer, as while
	// the picker asks to confirm something about its selection.
	off func() bool
	// input, when set, reports whether row i holds a text input being
	// edited, which the pointer leaves unlit.
	input func(i int) bool
}

// place records where f drew view into area.
func (p *pickerPointer) place(f *pickerFrame, area uv.Rectangle, view string) {
	p.box = f.dialogArea(area, view)
	p.rows = f.listArea(area, view)
}

// hover follows the pointer moving to x, y with no button down, and reports
// whether that changes how the picker showing l is drawn.
func (p *pickerPointer) hover(l pointerList, x, y int) bool {
	p.x, p.y, p.shown = x, y, true
	bar := p.bar.Hover(p.onBar(l))
	return p.litRow(l) != p.lit || bar
}

// update follows a mouse message over the picker showing l and returns the
// key it stands for, if any.
func (p *pickerPointer) update(l pointerList, msg tea.Msg) (tea.KeyPressMsg, bool) {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		p.x, p.y = msg.X, msg.Y
		return p.click(l, msg.Button)
	case tea.MouseMotionMsg:
		p.x, p.y = msg.X, msg.Y
		if msg.Button != tea.MouseNone {
			p.shown = false
		}
		if p.bar.Dragging() {
			p.scrollTo(l, p.bar.Drag(p.y-p.rows.Min.Y))
		}
		p.pressed.Point(p.itemAt(l))
	case tea.MouseReleaseMsg:
		p.x, p.y = msg.X, msg.Y
		if p.bar.Release(msg.Button, p.onBar(l)) {
			break
		}
		if idx := p.pressed.Release(msg.Button, p.itemAt(l)); idx >= 0 {
			l.Focus()
			l.SetSelected(idx)
			return tea.KeyPressMsg{Code: tea.KeyEnter}, true
		}
	case common.CoalescedWheelMsg:
		p.x, p.y = msg.Mouse.X, msg.Mouse.Y
		if image.Pt(p.x, p.y).In(p.box) && !p.isOff() {
			l.ScrollBy(int(msg.DeltaY))
			p.scrolled = true
		}
	}
	return tea.KeyPressMsg{}, false
}

// click handles a press of button at the pointer: outside the dialog it
// stands for esc, on the scrollbar it grabs the thumb, and on a row it
// holds the press, whose release over the row selects it and stands for
// enter. The UI drops the second press of a double click, so that press
// cannot act on what the first one opened. While the list ignores the
// pointer, a click anywhere does nothing, since esc would then throw away
// a typed name or answer a question.
func (p *pickerPointer) click(l pointerList, button tea.MouseButton) (tea.KeyPressMsg, bool) {
	switch {
	case button != tea.MouseLeft || p.isOff():
		return tea.KeyPressMsg{}, false
	case !image.Pt(p.x, p.y).In(p.box):
		return tea.KeyPressMsg{Code: tea.KeyEscape}, true
	case p.onBar(l):
		p.scrollTo(l, p.bar.Press(p.y-p.rows.Min.Y, l.Offset(), l.TotalHeight(), l.Height()))
		return tea.KeyPressMsg{}, false
	}
	p.pressed.Press(p.itemAt(l))
	return tea.KeyPressMsg{}, false
}

// scrollTo scrolls l to show its content from line top.
func (p *pickerPointer) scrollTo(l pointerList, top int) {
	if d := top - l.Offset(); d != 0 {
		l.ScrollBy(d)
		p.scrolled = true
	}
}

// isOff reports whether the list ignores the pointer.
func (p *pickerPointer) isOff() bool {
	return p.off != nil && p.off()
}

// onBar reports whether the pointer is on the scrollbar of l, its grip
// included.
func (p *pickerPointer) onBar(l pointerList) bool {
	return !p.isOff() && p.y >= p.rows.Min.Y && p.y < p.rows.Max.Y &&
		p.bar.Reaches(p.x-(p.rows.Min.X+l.Width()), p.y-p.rows.Min.Y) &&
		l.TotalHeight() > l.Height()
}

// itemAt returns the index of the row of l under the pointer that a click
// selects, or -1.
func (p *pickerPointer) itemAt(l pointerList) int {
	if p.isOff() ||
		p.x < p.rows.Min.X || p.x >= p.rows.Min.X+l.Width() ||
		p.y < p.rows.Min.Y || p.y >= p.rows.Max.Y {
		return -1
	}
	idx, _ := l.ItemIndexAtPosition(p.x-p.rows.Min.X, p.y-p.rows.Min.Y)
	if idx < 0 {
		return -1
	}
	if _, ok := l.ItemAt(idx).(list.Focusable); !ok {
		return -1
	}
	return idx
}

// litRow returns the row of l to draw lit, counted from 1, or 0: the row
// under the pointer, unless it holds a text input being edited, a button
// is held, the thumb is dragged or the pointer is on its grip.
func (p *pickerPointer) litRow(l pointerList) int {
	idx := p.itemAt(l)
	if idx < 0 || !p.shown || p.bar.Dragging() || p.input != nil && p.input(idx) || p.onBar(l) {
		return 0
	}
	return p.y - p.rows.Min.Y + 1
}

// paint lights the row of l under the pointer on scr, where the picker is
// already drawn, every line of it, and records which row it lit. The row
// a held press began on shows pressed while the pointer is still on it,
// unless it holds a text input being edited. A lit scrollbar thumb widens
// into its grip.
func (p *pickerPointer) paint(scr uv.Screen, t *styles.Styles, l pointerList) {
	p.paintRow(scr, t, l)
	p.bar.PaintGrip(scr, t, image.Pt(p.rows.Min.X+l.Width(), p.rows.Min.Y))
}

// paintRow lights the row of l under the pointer, or the one pressed, for
// paint.
func (p *pickerPointer) paintRow(scr uv.Screen, t *styles.Styles, l pointerList) {
	p.lit = p.litRow(l)
	idx := p.itemAt(l)
	pressed := idx >= 0 && idx == p.pressed.Lit() && (p.input == nil || !p.input(idx))
	if p.lit == 0 && !pressed {
		return
	}
	at := func(y int) int {
		i, _ := l.ItemIndexAtPosition(0, y-p.rows.Min.Y)
		return i
	}
	top, bottom := p.y, p.y+1
	for top > p.rows.Min.Y && at(top-1) == idx {
		top--
	}
	for bottom < p.rows.Max.Y && at(bottom) == idx {
		bottom++
	}
	row := image.Rect(p.rows.Min.X, top, p.rows.Min.X+l.Width(), bottom)
	if pressed {
		common.PaintPress(scr, t, row)
		return
	}
	common.PaintHover(scr, t, row)
}

// titleRadios are the radio options a dialog's title line ends with: the
// pointer lights the one under it, unless it is the one picked, and a
// click picks it.
type titleRadios struct {
	// cols are each option's columns in the radios as last rendered, width
	// columns in all, and spans each option on the screen as last drawn.
	cols    [][2]int
	width   int
	spans   []image.Rectangle
	x, y    int // where the pointer last was
	pressed common.ButtonPress
}

// render joins the options' views with sep.
func (r *titleRadios) render(views []string, sep string) string {
	r.cols = r.cols[:0]
	var b strings.Builder
	x := 0
	for i, v := range views {
		if i > 0 {
			b.WriteString(sep)
			x += lipgloss.Width(sep)
		}
		b.WriteString(v)
		r.cols = append(r.cols, [2]int{x, x + lipgloss.Width(v)})
		x += lipgloss.Width(v)
	}
	r.width = x
	return b.String()
}

// place records where the radios were drawn, ending the title line of rc
// drawn in box. Radios that would do nothing are left alone: live is
// false.
func (r *titleRadios) place(rc *RenderContext, box image.Rectangle, live bool) {
	r.spans = r.spans[:0]
	end, ok := rc.titleInfoEnd(box)
	if !ok || !live {
		return
	}
	for _, c := range r.cols {
		x := end.X - r.width
		r.spans = append(r.spans, image.Rect(x+c[0], end.Y, x+c[1], end.Y+1).Intersect(box))
	}
}

// paint lights the option under the pointer on scr, where the radios are
// already drawn, and the one a held press began on while the pointer is
// still on it, unless it is picked.
func (r *titleRadios) paint(scr uv.Screen, t *styles.Styles, picked int) {
	var hovered, pressed image.Rectangle
	if i := r.lit(picked); i >= 0 {
		hovered = r.spans[i]
	}
	if i := r.pressed.Lit(); i >= 0 && i != picked && i < len(r.spans) {
		pressed = r.spans[i]
	}
	common.PaintPointer(scr, t, hovered, pressed)
}

// at returns the option at x, y, or -1.
func (r *titleRadios) at(x, y int) int {
	p := image.Pt(x, y)
	for i, s := range r.spans {
		if p.In(s) {
			return i
		}
	}
	return -1
}

// lit returns the option under the pointer unless it is picked, or -1.
func (r *titleRadios) lit(picked int) int {
	if i := r.at(r.x, r.y); i != picked {
		return i
	}
	return -1
}

// hover follows the pointer to x, y and reports whether that lights an
// option or puts one out.
func (r *titleRadios) hover(x, y, picked int) bool {
	was := r.lit(picked)
	r.x, r.y = x, y
	return r.lit(picked) != was
}

// clicked follows a press, held motion or release of the pointer, and
// returns the option msg picks, or -1: one a left press on it is released
// over.
func (r *titleRadios) clicked(msg tea.Msg) int {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			r.pressed.Press(r.at(msg.X, msg.Y))
		}
	case tea.MouseMotionMsg:
		r.pressed.Point(r.at(msg.X, msg.Y))
	case tea.MouseReleaseMsg:
		return r.pressed.Release(msg.Button, r.at(msg.X, msg.Y))
	}
	return -1
}

// viewBar is the scrollbar beside a view a dialog scrolls itself, and the
// pointer on it.
type viewBar struct {
	common.ScrollBar
	// area is the bar on the screen as last drawn; empty while the view
	// fits and shows none.
	area image.Rectangle
	// view is what the bar scrolls on the screen as last drawn.
	view image.Rectangle
}

// on reports whether x, y is on the bar, its grip included.
func (b *viewBar) on(x, y int) bool {
	return !b.area.Empty() && y >= b.area.Min.Y && y < b.area.Max.Y &&
		b.Reaches(x-b.area.Min.X, y-b.area.Min.Y)
}

// paintGrip widens the bar's lit thumb on scr into its grip.
func (b *viewBar) paintGrip(scr uv.Screen, t *styles.Styles) {
	if !b.area.Empty() {
		b.PaintGrip(scr, t, b.area.Min)
	}
}

// wheelOver reports whether a wheel turned at x, y scrolls the view: it
// does over the view and over its bar.
func (b *viewBar) wheelOver(x, y int) bool {
	return image.Pt(x, y).In(b.view) || b.on(x, y)
}

// hover follows the pointer moving to x, y with no button down, and
// reports whether that changed how the bar is drawn.
func (b *viewBar) hover(x, y int) bool { return b.Hover(b.on(x, y)) }

// update follows a press, drag or release of the pointer for a view total
// rows tall shown from row top, and returns the top to show and whether
// the bar took msg.
func (b *viewBar) update(msg tea.Msg, top, total int) (int, bool) {
	height := b.area.Dy()
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft && b.on(msg.X, msg.Y) {
			return b.Press(msg.Y-b.area.Min.Y, top, total, height), true
		}
	case tea.MouseMotionMsg:
		if b.Dragging() {
			b.Place(top, total, height)
			return b.Drag(msg.Y - b.area.Min.Y), true
		}
	case tea.MouseReleaseMsg:
		return top, b.Release(msg.Button, b.on(msg.X, msg.Y))
	}
	return top, false
}

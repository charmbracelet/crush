package dialog

import (
	"image"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// pickerDoubleClickThreshold is how soon a second click on a row has to
// follow the first to act on it.
const pickerDoubleClickThreshold = 400 * time.Millisecond

// pointerList is a list a picker pointer can light, select and scroll.
type pointerList interface {
	TotalHeight() int
	Offset() int
	Width() int
	Height() int
	ScrollBy(lines int)
	ItemIndexAtPosition(x, y int) (itemIdx int, itemY int)
	ItemAt(index int) list.Item
	Selected() int
	SetSelected(index int)
	Focus()
	Focused() bool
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
func (w rowWindow) Selected() int          { return *w.selected }
func (w rowWindow) SetSelected(i int)      { *w.selected = i }
func (w rowWindow) Focus()                 {}
func (w rowWindow) Focused() bool          { return true }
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

// pickerPointer is the pointer over a picker: the row it lights, the
// scrollbar it lights and drags, and the click a second one makes a double
// click. A click outside the dialog stands for esc, and a double click on a
// row for enter, so the picker acts on them as on its keys.
type pickerPointer struct {
	x, y int             // The pointer on the screen.
	box  image.Rectangle // The dialog on the screen.
	rows image.Rectangle // The list on the screen, its scrollbar included.
	lit  int             // The list row drawn lit, counted from 1; 0 for none.
	bar  common.ScrollBar

	clicked   list.Item // The row the last click selected.
	clickedAt time.Time

	// scrolled is whether the pointer scrolled the list, which pickers that
	// keep their selection in view on every draw then stop doing.
	scrolled bool

	// off, when set, reports whether the list ignores the pointer, as while
	// the picker asks to confirm something about its selection.
	off func() bool
}

// place records where f drew view into area.
func (p *pickerPointer) place(f *pickerFrame, area uv.Rectangle, view string) {
	p.box = f.dialogArea(area, view)
	p.rows = f.listArea(area, view)
}

// hover follows the pointer moving to x, y with no button down, and reports
// whether that changes how the picker showing l is drawn.
func (p *pickerPointer) hover(l pointerList, x, y int) bool {
	p.x, p.y = x, y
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
		if p.bar.Dragging() {
			p.scrollTo(l, p.bar.Drag(p.y-p.rows.Min.Y))
		}
	case tea.MouseReleaseMsg:
		p.x, p.y = msg.X, msg.Y
		p.bar.Release(msg.Button, p.onBar(l))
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
// selects it, or stands for enter when it repeats a click on the row.
func (p *pickerPointer) click(l pointerList, button tea.MouseButton) (tea.KeyPressMsg, bool) {
	switch {
	case button != tea.MouseLeft:
		return tea.KeyPressMsg{}, false
	case !image.Pt(p.x, p.y).In(p.box):
		p.clicked = nil
		return tea.KeyPressMsg{Code: tea.KeyEscape}, true
	case p.onBar(l):
		p.scrollTo(l, p.bar.Press(p.y-p.rows.Min.Y, l.Offset(), l.TotalHeight(), l.Height()))
		return tea.KeyPressMsg{}, false
	}
	idx := p.itemAt(l)
	if idx < 0 {
		p.clicked = nil
		return tea.KeyPressMsg{}, false
	}
	item, now := l.ItemAt(idx), time.Now()
	l.Focus()
	l.SetSelected(idx)
	if item == p.clicked && now.Sub(p.clickedAt) <= pickerDoubleClickThreshold {
		p.clicked = nil
		return tea.KeyPressMsg{Code: tea.KeyEnter}, true
	}
	p.clicked, p.clickedAt = item, now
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

// onBar reports whether the pointer is on the scrollbar of l.
func (p *pickerPointer) onBar(l pointerList) bool {
	return !p.isOff() && l.TotalHeight() > l.Height() && p.x == p.rows.Min.X+l.Width() &&
		p.y >= p.rows.Min.Y && p.y < p.rows.Max.Y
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
// under the pointer, unless it is drawn selected or the thumb is dragged.
func (p *pickerPointer) litRow(l pointerList) int {
	idx := p.itemAt(l)
	if idx < 0 || p.bar.Dragging() || l.Focused() && idx == l.Selected() {
		return 0
	}
	return p.y - p.rows.Min.Y + 1
}

// lightRow lays the background of st under row n of s, counted from 0, again
// after every reset in it so that its styled spans keep it.
func lightRow(s string, n int, st lipgloss.Style) string {
	on, _, ok := strings.Cut(st.Render("x"), "x")
	if !ok || on == "" {
		return s
	}
	start := 0
	for range n {
		i := strings.IndexByte(s[start:], '\n')
		if i < 0 {
			return s
		}
		start += i + 1
	}
	end := len(s)
	if i := strings.IndexByte(s[start:], '\n'); i >= 0 {
		end = start + i
	}
	row := strings.ReplaceAll(s[start:end], "\x1b[0m", "\x1b[0m"+on)
	row = strings.ReplaceAll(row, "\x1b[m", "\x1b[m"+on)
	return s[:start] + on + row + "\x1b[0m" + s[end:]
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

// render joins the options' views with sep, the one under the pointer lit
// in st unless it is picked.
func (r *titleRadios) render(views []string, picked int, sep string, st lipgloss.Style) string {
	r.cols = r.cols[:0]
	lit := r.lit(picked)
	var b strings.Builder
	x := 0
	for i, v := range views {
		if i > 0 {
			b.WriteString(sep)
			x += lipgloss.Width(sep)
		}
		if i == lit {
			v = lightRow(v, 0, st)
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

// clicked follows a press or release of the pointer, and returns the
// option msg picks, or -1: one a left press on it is released over.
func (r *titleRadios) clicked(msg tea.Msg) int {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			r.pressed.Press(r.at(msg.X, msg.Y))
		}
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
}

// on reports whether x, y is on the bar.
func (b *viewBar) on(x, y int) bool { return image.Pt(x, y).In(b.area) }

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

// spotsIn returns where each of views shows in block, relative to its top
// left, as laid out by joining and aligning them; one wrapped over lines,
// as on a narrow screen, gets none.
func spotsIn(block string, views []string) []image.Rectangle {
	spots := make([]image.Rectangle, len(views))
	for y, line := range strings.Split(block, "\n") {
		for i, v := range views {
			if at := strings.Index(line, v); at >= 0 && v != "" {
				x := ansi.StringWidth(line[:at])
				spots[i] = image.Rect(x, y, x+ansi.StringWidth(v), y+1)
			}
		}
	}
	return spots
}

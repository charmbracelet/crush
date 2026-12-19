package common

import (
	"image"
	"image/color"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// ScrollThumb is the row and the size of the thumb of a scrollbar height
// rows tall, for content total rows tall shown from row top.
func ScrollThumb(top, total, height int) (pos, size int) {
	if height <= 0 || total <= height {
		return 0, max(height, 0)
	}
	size = max((height*height+total/2)/total, 1)
	space, maxTop := height-size, total-height
	switch {
	case top <= 0 || space == 0:
		return 0, size
	case top >= maxTop:
		return space, size
	}
	pos = (top*space + maxTop/2) / maxTop
	if space > 1 {
		// Only the start and the end of the content put the thumb at the
		// ends.
		pos = min(max(pos, 1), space-1)
	}
	return pos, size
}

// ScrollBar is a vertical scrollbar and the pointer on it. The thumb lights
// up while the pointer is over the bar, and widens into a grip one column
// to its left, and to its right when GripsRight is set, so it reads as a
// handle and the pointer can stray off it without losing it. A press on
// the thumb grabs it, one on the track brings the thumb's middle there,
// and a drag moves the view as much as the thumb. Rows are counted from
// the top of the bar; the tops it gives are the first row of the content
// shown, between 0 and total-height.
type ScrollBar struct {
	// GripsRight is whether the grip also widens into the column right of
	// the bar, which must be blank, as beside the chat. Elsewhere a frame
	// or the screen's edge sits there.
	GripsRight bool

	hover, drag        bool
	top, total, height int
	pos, size          int // The thumb, as last drawn or pressed.
	grab               int // The row of the thumb the drag holds it by.
	from, fromY        int // The view's top, and the pointer's row, as the drag began.
}

// Scrollbar draws a scrollbar the pointer is not on; see [ScrollBar.View].
func Scrollbar(s *styles.Styles, height, total, top int) string {
	var b ScrollBar
	return b.View(s, height, total, top)
}

// View draws the bar height rows tall, one glyph a row, for content total
// rows tall shown from row top, or "" when the content fits.
func (b *ScrollBar) View(s *styles.Styles, height, total, top int) string {
	return b.ViewOn(s, nil, height, total, top)
}

// ViewOn draws the bar like [ScrollBar.View], on background bg, or on none
// when bg is nil. It records where it drew the thumb, for the grip.
func (b *ScrollBar) ViewOn(s *styles.Styles, bg color.Color, height, total, top int) string {
	if height <= 0 || total <= height {
		b.pos, b.size = 0, 0
		return ""
	}
	b.Place(top, total, height)
	pos, size := b.pos, b.size
	thumbStyle, glyph := s.Dialog.ScrollbarThumb, styles.ScrollbarThumb
	// The pointer never takes the accent. A drag is a held press, so it
	// lights the thumb a step past hover.
	switch {
	case b.drag:
		thumbStyle, glyph = s.Dialog.ScrollbarPress, styles.ScrollbarLit
	case b.hover:
		thumbStyle, glyph = s.Dialog.ScrollbarHover, styles.ScrollbarLit
	}
	trackStyle := s.Dialog.ScrollbarTrack
	if bg != nil {
		thumbStyle, trackStyle = thumbStyle.Background(bg), trackStyle.Background(bg)
	}
	thumb, track := thumbStyle.Render(glyph), trackStyle.Render(styles.ScrollbarTrack)
	var sb strings.Builder
	for i := range height {
		if i > 0 {
			sb.WriteByte('\n')
		}
		if i >= pos && i < pos+size {
			sb.WriteString(thumb)
		} else {
			sb.WriteString(track)
		}
	}
	return sb.String()
}

// PaintGrip widens the lit thumb of the bar, drawn with its top row at at
// on scr, into a grip: the cells beside it show the edge of a thumb, over
// their own background, in the thumb's colour.
func (b *ScrollBar) PaintGrip(scr uv.Screen, s *styles.Styles, at image.Point) {
	if !b.hover && !b.drag {
		return
	}
	fg := s.Dialog.ScrollbarHover.GetForeground()
	if b.drag {
		fg = s.Dialog.ScrollbarPress.GetForeground()
	}
	for y := at.Y + b.pos; y < at.Y+b.pos+b.size; y++ {
		paintGripCell(scr, at.X-1, y, styles.ScrollbarGripLeft, fg)
		if b.GripsRight {
			paintGripCell(scr, at.X+1, y, styles.ScrollbarGripRight, fg)
		}
	}
}

// paintGripCell draws glyph in fg at x, y of scr over the background there.
func paintGripCell(scr uv.Screen, x, y int, glyph string, fg color.Color) {
	if !image.Pt(x, y).In(scr.Bounds()) {
		return
	}
	style := uv.Style{Fg: fg}
	if cell := scr.CellAt(x, y); cell != nil {
		style.Bg = cell.Style.Bg
	}
	scr.SetCell(x, y, &uv.Cell{Content: glyph, Width: 1, Style: style})
}

// Reaches reports whether the pointer dx columns right of the bar, at row
// y of it, is on it: anywhere in the bar's own column, and beside the
// thumb where its grip widens it while lit. The caller checks that y is
// within the bar.
func (b *ScrollBar) Reaches(dx, y int) bool {
	if dx == 0 {
		return true
	}
	beside := dx == -1 || dx == 1 && b.GripsRight
	return beside && (b.hover || b.drag) && y >= b.pos && y < b.pos+b.size
}

// Hover follows the pointer moving with no button down: the bar lights up
// while on is set, and a drag whose release went elsewhere ends. It
// reports whether that changed how the bar is drawn.
func (b *ScrollBar) Hover(on bool) bool {
	changed := on != b.hover || b.drag
	b.hover, b.drag = on, false
	return changed
}

// Hovered reports whether the pointer is over the bar.
func (b *ScrollBar) Hovered() bool { return b.hover }

// Press starts a drag at row y of a bar height rows tall, for content total
// rows tall shown from top, and returns the top to show after the press.
func (b *ScrollBar) Press(y, top, total, height int) int {
	b.Place(top, total, height)
	b.grab, b.from, b.fromY = y-b.pos, top, y
	if b.grab < 0 || b.grab >= b.size {
		b.grab = b.size / 2
		b.from = b.topAt(y - b.grab)
	}
	b.drag, b.hover = true, true
	return b.from
}

// Drag returns the top to show for the pointer at row y of the bar during a
// drag: moved from where the drag began by as much as the thumb moved, so
// that grabbing the thumb does not move it to the start of its row; at an
// end of the track, the end of the content.
func (b *ScrollBar) Drag(y int) int {
	space, maxTop := b.height-b.size, b.total-b.height
	switch pos := y - b.grab; {
	case y == b.fromY || space <= 0:
		return b.from
	case pos <= 0:
		return 0
	case pos >= space:
		return maxTop
	}
	return min(max(b.from+(y-b.fromY)*maxTop/space, 0), maxTop)
}

// Place follows content that grew or shrank during a drag, so that it
// still ends at the end of the track.
func (b *ScrollBar) Place(top, total, height int) {
	b.top, b.total, b.height = top, total, height
	b.pos, b.size = ScrollThumb(top, total, height)
}

// Dragging reports whether a drag is going on.
func (b *ScrollBar) Dragging() bool { return b.drag }

// Release ends the drag on a release of button, with the bar lit while on
// is set, and reports whether it ended one. Only the left button drags, so
// a release of another leaves the drag going; one that names no button, as
// older mouse encodings send for every button, ends it.
func (b *ScrollBar) Release(button tea.MouseButton, on bool) bool {
	if button != tea.MouseLeft && button != tea.MouseNone {
		return false
	}
	was := b.drag
	b.drag, b.hover = false, on
	return was
}

// topAt is the top that puts the thumb at row pos.
func (b *ScrollBar) topAt(pos int) int {
	space := b.height - b.size
	if space <= 0 {
		return 0
	}
	pos = min(max(pos, 0), space)
	return (pos*(b.total-b.height) + space/2) / space
}

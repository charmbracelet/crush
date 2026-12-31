package nodes

import (
	"cmp"
	"image/color"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	uv "github.com/charmbracelet/ultraviolet"
)

// Sides of a frame, in the order of the pad and margin options.
const (
	top = iota
	right
	bottom
	left
)

// look is what a node passes on to the nodes in it.
type look struct {
	ink
	// cut is where text that is too long is cut, "" if it wraps.
	cut string
	// selected is set in a selected row. Text colors are not meant for its
	// background, so they do not count there.
	selected bool
	// visible is how many lines of a node have to be right, from its first.
	// Nobody sees what is beyond, only that there is more. It is 0 if all of
	// them have to, since the place of something else depends on how many
	// there are.
	visible int
	// tight means that a node may get fewer lines than what is in it needs.
	tight bool
}

// showing returns the look for something of which so many lines are visible.
func (l *look) showing(lines int) *look {
	out := *l
	out.visible = lines
	return &out
}

// look returns the look of n inside of something that looks like from.
func (r *renderer) look(n *lua.Node, from *look) *look {
	if len(n.Props) == 0 {
		return from
	}
	l := *from
	if n.Props["bg"] != nil {
		l.selected = false // Its colors are meant for each other.
	}
	for name, value := range n.Props {
		on, isFlag := value.(bool)
		text, _ := value.(string)
		switch name {
		case "fg":
			if !l.selected {
				l.Fg = cmp.Or(r.color(text), l.Fg)
			}
		case "bg":
			l.Bg = cmp.Or(r.color(text), l.Bg)
		case "link":
			l.link = linkTo(text)
		case "wrap":
			l.cut = text
			if isFlag && !on {
				l.cut = "end"
			}
		case "underline":
			l.Underline = uv.UnderlineNone
			if on {
				l.Underline = uv.UnderlineSingle
			}
		default:
			if bit := attributes[name]; bit != 0 && isFlag {
				l.Attrs &^= bit
				if on {
					l.Attrs |= bit
				}
			}
		}
	}
	return &l
}

// attributes are the options that a terminal knows as such.
var attributes = map[string]uint8{
	"bold":    uv.AttrBold,
	"italic":  uv.AttrItalic,
	"faint":   uv.AttrFaint,
	"reverse": uv.AttrReverse,
	"strike":  uv.AttrStrikethrough,
}

// styled returns the look with the colors and weight of a style of the theme.
func (l *look) styled(s lipgloss.Style) *look {
	out := *l
	if c := s.GetForeground(); c != (lipgloss.NoColor{}) {
		out.Fg = c
	}
	if c := s.GetBackground(); c != (lipgloss.NoColor{}) {
		out.Bg = c
	}
	if s.GetBold() {
		out.Attrs |= uv.AttrBold
	}
	return &out
}

// selected returns the look in a selected row, as in Crush's lists.
func (r *renderer) selected(l *look) *look {
	l = l.styled(r.t.Dialog.SelectedItem)
	l.selected = true
	return l
}

// body is what a block has inside of its frame.
type body interface {
	// widths returns the least columns the body can do with and the most
	// it has a use for.
	widths() (least, most int)
	// fit lays the body out in width columns and returns how many lines
	// that takes. height is how many there are, 0 if that is open.
	fit(width, height int) int
	// settle tells the body how many lines it got.
	settle(height int)
	// draw draws line y into cells, one for each column.
	draw(cells uv.Line, y int)
}

// block is a node on its way to the screen: a body in a frame of padding, a
// border and a margin.
type block struct {
	body body

	// width and height are what the plugin asked for: a number of cells,
	// a percentage as a string, or nil.
	width, height any
	// grow is the block's share of what is left over next to its
	// neighbors.
	grow float64
	// fillsRow lets the block grow in a row unless it has a width, but not
	// in a col.
	fillsRow bool
	// hugs keeps the block to the size of its content where others fill
	// the place they get.
	hugs   bool
	valign string

	margin, pad [4]int
	fill        color.Color
	border      *lipgloss.Border
	edge        ink
	title       label
	footer      label

	measured    bool // least and most are known
	least, most int  // what widths returns
	shown       bool // it has at least a column
	lines       int  // the height, frame included
	content     int  // the height of the body
	drop        int  // the empty lines above it
}

// label is a text in the border of a block.
type label struct {
	text  line
	align string
}

// aroundLabel is the least that is next to a label: a space on either side,
// and then some border.
const aroundLabel = 6

// framed puts the frame that n asks for around a body.
func (r *renderer) framed(n *lua.Node, l *look, body body) *block {
	b := &block{
		body:   body,
		width:  n.Props["width"],
		height: n.Props["height"],
		grow:   shares(n),
		valign: n.Str("valign"),
		border: borders[n.Str("border")],
	}
	b.margin, _ = n.Props["margin"].([4]int)
	b.pad, _ = n.Props["pad"].([4]int)
	b.fill = r.color(n.Str("bg"))
	b.edge = ink{Style: uv.Style{Bg: l.Bg}}
	b.edge.Fg = r.color(n.Str("border_fg"))
	if b.edge.Fg == nil {
		b.edge.Fg = r.t.Pills.Focused.GetBorderTopForeground()
	}
	return b
}

// borders are the values of the border option.
var borders = func() map[string]*lipgloss.Border {
	all := make(map[string]*lipgloss.Border)
	for name, border := range map[string]lipgloss.Border{
		"rounded": lipgloss.RoundedBorder(),
		"normal":  lipgloss.NormalBorder(),
		"thick":   lipgloss.ThickBorder(),
		"double":  lipgloss.DoubleBorder(),
		"block":   lipgloss.BlockBorder(),
		"hidden":  lipgloss.HiddenBorder(),
	} {
		all[name] = &border
	}
	return all
}()

// widths returns the least columns the block can do with and the most it has a
// use for, frame included. All that is in it counts, which can take a while, so
// don't ask unless the layout depends on it, and only before fit.
func (b *block) widths() (least, most int) {
	if b.measured {
		return b.least, b.most
	}
	b.measured = true
	b.least, b.most = b.body.widths()
	b.least += b.columns()
	b.most += b.columns()
	for _, l := range []label{b.title, b.footer} {
		if len(l.text) > 0 {
			b.most = max(b.most, l.text.width()+aroundLabel+b.outside())
		}
	}
	if n, ok := b.width.(float64); ok {
		b.most = whole(n) + b.outside()
		b.least = min(b.least, b.most)
	}
	return b.least, b.most
}

// columns is how many columns the frame takes, and rows how many lines.
func (b *block) columns() int { return b.outside() + b.pad[left] + b.pad[right] + b.edges() }

func (b *block) rows() int {
	return b.margin[top] + b.margin[bottom] + b.pad[top] + b.pad[bottom] + b.edges()
}

// outside is how many columns the margin takes. A width includes the rest of
// the frame.
func (b *block) outside() int { return b.margin[left] + b.margin[right] }

func (b *block) edges() int {
	if b.border == nil {
		return 0
	}
	return 2
}

func (b *block) fit(width, height int) int {
	b.lines, b.shown = 0, width > 0
	if !b.shown {
		return 0
	}
	// In a place that is too narrow, what is inside comes first.
	if width <= b.outside() {
		b.margin[left], b.margin[right] = 0, 0
	}
	if width-b.outside() <= 2 {
		b.border = nil
	}
	if width <= b.columns() {
		b.pad[left], b.pad[right] = 0, 0
	}
	outside := b.margin[top] + b.margin[bottom]
	asked, fixed := resolve(b.height, height)
	if fixed {
		height = asked + outside
	}
	inside := 0
	if height > 0 {
		inside = max(height-b.rows(), 1)
	}
	b.content = b.body.fit(max(width-b.columns(), 0), inside)
	b.lines = b.content + b.rows()
	if fixed {
		b.lines = asked + outside
	}
	return b.lines
}

func (b *block) settle(height int) {
	b.lines = height
	if !b.shown {
		return
	}
	if height <= b.rows() {
		b.pad[top], b.pad[bottom] = 0, 0
	}
	if height <= b.rows() {
		b.margin[top], b.margin[bottom] = 0, 0
	}
	room := max(height-b.rows(), 0)
	if b.valign != "" && b.content < room {
		b.drop = offset(b.valign, room-b.content)
		room = b.content
	}
	b.content = room
	b.body.settle(room)
}

func (b *block) draw(cells uv.Line, y int) {
	y -= b.margin[top]
	last := b.lines - b.margin[top] - b.margin[bottom] - 1
	if !b.shown || y < 0 || y > last {
		return
	}
	cells = cells[b.margin[left] : len(cells)-b.margin[right]]
	if b.fill != nil {
		for i := range cells {
			cells[i] = uv.Cell{Content: " ", Width: 1, Style: uv.Style{Bg: b.fill}}
		}
	}
	if b.border != nil {
		switch y {
		case 0:
			b.title.draw(cells, &b.edge, b.border.TopLeft, b.border.Top, b.border.TopRight)
			return
		case last:
			b.footer.draw(cells, &b.edge, b.border.BottomLeft, b.border.Bottom, b.border.BottomRight)
			return
		}
		b.edge.put(cells, 0, b.border.Left)
		b.edge.put(cells, len(cells)-1, b.border.Right)
		cells = cells[1 : len(cells)-1]
		y--
	}
	y -= b.pad[top] + b.drop
	if y >= 0 && y < b.content {
		b.body.draw(cells[b.pad[left]:len(cells)-b.pad[right]], y)
	}
}

// draw draws the upper or lower border with the label in it.
func (l label) draw(cells uv.Line, edge *ink, left, middle, right string) {
	for x := range cells {
		edge.put(cells, x, middle)
	}
	edge.put(cells, 0, left)
	edge.put(cells, len(cells)-1, right)
	if text := l.text; len(text) > 0 && len(cells) > aroundLabel {
		text = text.cut(len(cells)-aroundLabel, "")
		width := text.width()
		cells = cells[2+offset(l.align, len(cells)-aroundLabel-width):]
		edge.put(cells, 0, " ")
		text.draw(cells[1:])
		edge.put(cells, width+1, " ")
	}
}

// put draws a character that is one column wide.
func (in *ink) put(cells uv.Line, x int, text string) {
	cells.Set(x, &uv.Cell{Content: text, Width: 1, Style: in.Style, Link: in.link})
}

// offset is where something starts that has room to spare.
func offset(align string, room int) int {
	switch align {
	case "center":
		return room / 2
	case "end", "right", "bottom":
		return room
	}
	return 0
}

// resolve returns the cells that a plugin asked for with a width or height.
// ok is false if it did not, or if it is a share of something that is open.
func resolve(size any, all int) (n int, ok bool) {
	switch size := size.(type) {
	case float64:
		return whole(size), true
	case string:
		percent, err := strconv.ParseFloat(strings.TrimSuffix(size, "%"), 64)
		if err == nil && all > 0 && percent >= 0 && percent <= 100 {
			return int(math.Round(float64(all) * percent / 100)), true
		}
	}
	return 0, false
}

// whole returns a number that a plugin gave as a size that can be drawn.
func whole(n float64) int {
	if n > 0 { // which NaN is not
		return int(min(n, maxSize))
	}
	return 0
}

// shares returns how much a node grows next to its neighbors.
func shares(n *lua.Node) float64 {
	fallback := 0.0
	if n.Kind == "spacer" {
		fallback = 1
	}
	if grow := n.Num("grow", fallback); grow > 0 {
		return min(grow, maxSize)
	}
	return 0
}

// stretches reports whether something in a node gets another place if the node
// gets more lines than it needs, as it does next to a taller one in a row.
func stretches(n *lua.Node) bool {
	row, option := n.Kind == "row" || n.Kind == "cells", "justify"
	if row {
		option = "align"
	}
	if n.Props["valign"] != nil || n.Props[option] != nil {
		return true
	}
	return slices.ContainsFunc(n.Children, func(c *lua.Node) bool {
		return c != nil && (!row && shares(c) > 0 || stretches(c))
	})
}

// stack is a body of blocks that are below each other or, as a row, next to
// each other.
type stack struct {
	blocks  []*block
	row     bool
	gap     int
	align   string
	justify string
	// split divides the width of a row among its blocks. Nil does it by
	// what they ask for.
	split func(width int) []int
	// scrolls keeps the blocks at their height when there is not enough
	// room, and shows the part around the one with the index focus.
	scrolls bool
	focus   int

	// build makes the ith block, for a stack in which they are nil until
	// somebody needs them. It returns nil when the budget is used up.
	build func(i int) *block
	// measure returns the widths of a block that is not made yet, if it can
	// tell.
	measure func(i int) (least, most int, ok bool)
	// grow is the largest share that one of the blocks has, made or not.
	grow float64
	// visible and tight are those of the [look].
	visible int
	tight   bool

	wide   []int // the width of each block
	at     []int // where it starts, along the stack
	shift  []int // and across
	scroll int
}

func (s *stack) block(i int) *block {
	if s.blocks[i] == nil {
		s.blocks[i] = s.build(i)
	}
	return s.blocks[i]
}

func (s *stack) widths() (least, most int) {
	for i := range s.blocks {
		var l, m int
		known := false
		if s.blocks[i] == nil && s.measure != nil {
			l, m, known = s.measure(i)
		}
		if !known {
			b := s.block(i)
			if b == nil {
				break
			}
			l, m = b.widths()
		}
		if s.row {
			least += l
			most += m
		} else {
			least = max(least, l)
			most = max(most, m)
		}
	}
	if s.row {
		gaps := s.gap * max(len(s.blocks)-1, 0)
		least += gaps
		most += gaps
	}
	return least, most
}

// fit leaves out the blocks of a col that nobody can see, except for one that
// says that there are more.
func (s *stack) fit(width, height int) int {
	s.wide = make([]int, len(s.blocks))
	s.shift = make([]int, len(s.blocks))
	if s.row {
		return s.fitRow(width, height)
	}
	lines := 0
	// fit goes from the ith block forth or back, and returns where it ended.
	fit := func(i, step int) int {
		for seen := 0; i >= 0 && i < len(s.blocks) && (s.visible == 0 || seen <= s.visible); i += step {
			b := s.block(i)
			if b == nil {
				break
			}
			w := width
			if n, ok := resolve(b.width, width); ok {
				w = min(n+b.outside(), width)
			} else if b.hugs || s.align != "" && s.align != "stretch" {
				_, most := b.widths()
				w = min(most, width)
			}
			s.wide[i] = w
			s.shift[i] = offset(s.align, width-w)
			n := b.fit(w, height)
			lines += n
			if s.tight && !s.scrolls {
				n = min(n, 1) // Each may get no more than that.
			}
			seen += n
		}
		return i
	}
	start := 0
	if s.scrolls && s.tight && s.focus > 0 && s.focus < len(s.blocks) && s.block(s.focus) != nil {
		start = s.focus // What is around it shows.
	}
	end := fit(start, 1)
	start = fit(start-1, -1) + 1
	s.blocks, s.wide, s.shift = s.blocks[start:end], s.wide[start:end], s.shift[start:end]
	s.at = make([]int, len(s.blocks))
	s.focus -= start
	return lines + s.gap*max(len(s.blocks)-1, 0)
}

func (s *stack) fitRow(width, height int) int {
	s.at = make([]int, len(s.blocks))
	var sizes []int
	if s.split != nil {
		sizes = slices.Clone(s.split(width))
		for i, room := 0, width; i < len(sizes); i++ {
			sizes[i] = max(min(sizes[i], room), 0)
			room -= sizes[i] + s.gap
		}
	} else {
		wants := make([]want, len(s.blocks))
		for i, b := range s.blocks {
			least, most := b.widths()
			wants[i] = want{least, most, b.grow}
			if n, ok := resolve(b.width, width); ok {
				wants[i] = wants[i].sized(n + b.outside())
			} else if b.grow == 0 && b.fillsRow {
				wants[i].grow = 1
			}
		}
		sizes = share(width, s.gap, wants)
	}
	s.wide = sizes
	s.place(sizes, width)
	lines := 0
	for i, b := range s.blocks {
		lines = max(lines, b.fit(sizes[i], height))
	}
	return lines
}

// place sets where blocks of the given sizes start along the stack.
func (s *stack) place(sizes []int, room int) {
	shown := 0
	for _, size := range sizes {
		room -= size
		if size > 0 {
			shown++
		}
	}
	room = max(room-s.gap*max(shown-1, 0), 0)
	at, before := offset(s.justify, room), 0
	for i, size := range sizes {
		s.at[i] = at
		if s.justify == "between" && shown > 1 {
			s.at[i] += room * min(before, shown-1) / (shown - 1)
		}
		if size > 0 {
			at += size + s.gap
			before++
		}
	}
}

func (s *stack) settle(height int) {
	if s.row {
		for i, b := range s.blocks {
			lines := height
			if b.hugs || b.height != nil || s.align != "" && s.align != "stretch" {
				lines = min(b.lines, height)
			}
			s.shift[i] = offset(s.align, height-lines)
			b.settle(lines)
		}
		return
	}
	sizes := make([]int, len(s.blocks))
	wants := make([]want, len(s.blocks))
	all := s.gap * max(len(s.blocks)-1, 0)
	for i, b := range s.blocks {
		sizes[i] = b.lines
		wants[i] = want{b.lines, b.lines, b.grow}
		all += b.lines
	}
	if all > height && !s.scrolls {
		for i := range wants {
			wants[i].least = min(wants[i].most, 1)
		}
	}
	if all != height && !s.scrolls {
		sizes = share(height, s.gap, wants)
	}
	s.place(sizes, height)
	for i, b := range s.blocks {
		b.settle(sizes[i])
	}
	if s.scrolls && s.focus >= 0 && s.focus < len(s.blocks) {
		middle := s.at[s.focus] + sizes[s.focus]/2 - height/2
		s.scroll = max(min(middle, all-height), 0)
	}
}

func (s *stack) draw(line uv.Line, y int) {
	if s.row {
		for i, b := range s.blocks {
			if b.shown {
				b.draw(line[s.at[i]:s.at[i]+s.wide[i]], y-s.shift[i])
			}
		}
		return
	}
	y += s.scroll
	if i := sort.SearchInts(s.at, y+1) - 1; i >= 0 {
		s.blocks[i].draw(line[s.shift[i]:s.shift[i]+s.wide[i]], y-s.at[i])
	}
}

// want is what one of several neighbors asks for: the least it can do with
// and the most it has a use for. One that grows takes any amount.
type want struct {
	least, most int
	grow        float64
}

// sized returns what one asks for that has been given a size.
func (w want) sized(n int) want {
	w.least, w.most = min(w.least, n), n
	if w.grow > 0 {
		w.least = n
	}
	return w
}

// share divides size cells among neighbors with gaps between them. Each gets
// the most it has a use for, and those that grow get what is left. When
// there is not enough, the largest give way first.
func share(size, gap int, wants []want) []int {
	sizes := make([]int, len(wants))
	// Where there is not even a cell for each, the last ones are left out,
	// which leaves the gaps before them too.
	n, needed := 0, -gap
	for ; n < len(wants); n++ {
		if needed += gap + min(wants[n].most, 1); needed > size {
			break
		}
	}
	wants = wants[:n]
	size -= gap * max(n-1, 0)

	least, all := 0, 0
	var growing []int
	for i, w := range wants {
		sizes[i] = w.most
		if w.grow > 0 {
			sizes[i] = w.least
			growing = append(growing, i)
		}
		least += min(w.least, sizes[i])
		all += sizes[i]
	}
	if all <= size {
		grow(sizes, size-all, wants, growing)
		return sizes
	}

	// limited is what each gets if nobody gets more than limit, except for
	// what they need if there is enough for that.
	limited := func(i, limit int) int {
		if least <= size {
			limit = max(limit, wants[i].least)
		}
		return min(sizes[i], limit)
	}
	limit := sort.Search(size+1, func(limit int) bool {
		sum := 0
		for i := range wants {
			sum += limited(i, limit)
		}
		return sum > size
	}) - 1
	rest := size
	for i := range wants {
		rest -= limited(i, limit)
	}
	for i := range wants {
		n := limited(i, limit)
		if more := limited(i, limit+1); rest > 0 && more > n {
			n = more
			rest--
		}
		sizes[i] = n
	}
	return sizes
}

// grow adds left cells to the sizes with the given indexes, so that they
// come out in proportion to their shares.
func grow(sizes []int, left int, wants []want, growing []int) {
	shares := 0.0
	for _, i := range growing {
		left += sizes[i]
		shares += wants[i].grow
	}
	// One that needs more than its share gets that, and the others divide
	// what remains.
	slices.SortStableFunc(growing, func(i, j int) int {
		return cmp.Compare(float64(sizes[j])*wants[i].grow, float64(sizes[i])*wants[j].grow)
	})
	for n, i := range growing {
		part := left
		if n < len(growing)-1 {
			part = int(math.Round(float64(left) * wants[i].grow / shares))
		}
		sizes[i] = max(sizes[i], part)
		left = max(left-sizes[i], 0)
		shares -= wants[i].grow
	}
}

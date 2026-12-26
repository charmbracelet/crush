package nodes

import (
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	uv "github.com/charmbracelet/ultraviolet"
)

// table is a body of rows whose cells form columns, with a header above them
// if the columns have titles. The rows scroll, the header stays.
type table struct {
	rows    *stack
	header  *block
	columns []column
	gap     int // between columns
	inset   int // on either side of a row

	// border draws a line around all cells, nil for none.
	border *lipgloss.Border
	edge   ink
	rule   ink // below the header if there is no border

	sizes  []int // the width of each column
	above  int   // the lines above the rows, with the header
	below  int   // and below them
	height int
}

// column is what the cells of a column have in common.
type column struct {
	node        *lua.Node // the options, nil for a column without
	least, most int
}

func (r *renderer) table(n *lua.Node, l *look) *block {
	l = l.unwrapped(n)
	t := &table{gap: whole(n.Num("gap", 2)), border: borders[n.Str("border")]}
	if t.border != nil {
		t.gap, t.inset = 1, 1
		t.above, t.below = 1, 1
	} else if n.Props["selected"] != nil {
		// The color of the selected row begins before its text, as in
		// Crush's lists.
		t.inset = 1
	}
	titled := false
	titles := &lua.Node{Kind: "cells"}
	options, _ := n.Props["columns"].([]*lua.Node)
	for _, o := range options {
		if o == nil {
			continue
		}
		title, _ := o.Props["title"].(*lua.Node)
		titled = titled || title != nil
		titles.Children = append(titles.Children, title)
		t.columns = append(t.columns, column{node: o})
	}
	rows := children(n)
	for _, row := range rows {
		for len(t.columns) < len(row.Children) {
			t.columns = append(t.columns, column{})
		}
	}
	if len(t.columns) == 0 {
		return r.framed(n, l, empty())
	}

	// A row is as tall as its tallest cell, which decides where the others are
	// and how far the table scrolls.
	inside := l.showing(0)
	if titled {
		look := inside.styled(r.t.Resource.Name)
		r.measureCells(t, titles, look, true)
		t.header = r.cells(t, titles, look, true)
	}
	selected, focus := r.selected(inside), whole(n.Num("selected", 0))-1
	lookOf := func(i int) (l *look, plain bool) {
		if i == focus {
			return selected, true
		}
		return inside, false
	}
	// All cells count for the widths, or the columns would move when the table
	// scrolls. But some of the budget is left for those that show.
	end := r.budget / 2
	for i, row := range rows {
		if r.budget <= end || r.scan <= 0 {
			break
		}
		look, plain := lookOf(i)
		r.measureCells(t, row, look, plain)
	}
	t.rows = r.stacked(len(rows), l, func(i int) *block {
		look, plain := lookOf(i)
		b := r.cells(t, rows[i], look, plain)
		if plain {
			b.fill = look.Bg
		}
		return b
	})
	t.rows.scrolls, t.rows.focus = true, focus

	b := r.framed(n, l, t)
	t.edge, t.rule = b.edge, l.styled(r.t.Section.Line).ink
	if t.border != nil {
		b.border, b.hugs = nil, true
	}
	return b
}

// cell returns what a row has in a column, and how it looks there. The header
// and the selected row look the same whatever the row and its columns say,
// which plain means.
func (r *renderer) cell(t *table, row *lua.Node, column int, l *look, plain bool) (*lua.Node, *look) {
	if options := t.columns[column].node; options != nil && !plain {
		l = r.look(options, l)
	}
	if column < len(row.Children) && row.Children[column] != nil {
		return row.Children[column], l
	}
	return &lua.Node{Kind: "text"}, l
}

// measureCells has the columns ask for what the cells of a row need.
func (r *renderer) measureCells(t *table, row *lua.Node, l *look, plain bool) {
	if !plain {
		l = r.look(row, l)
	}
	for i := range t.columns {
		cell, look := r.cell(t, row, i, l, plain)
		least, most, ok := r.measure(cell, look)
		if !ok {
			least, most = r.block(cell, look).widths()
		}
		if t.border != nil {
			least, most = least+2, most+2
		}
		c := &t.columns[i]
		c.least, c.most = max(c.least, least), max(c.most, most)
	}
}

// cells returns a row of the table.
func (r *renderer) cells(t *table, row *lua.Node, l *look, plain bool) *block {
	if !plain {
		l = r.look(row, l)
	}
	s := &stack{row: true, gap: t.gap, split: func(int) []int { return t.sizes }}
	for i, c := range t.columns {
		align := ""
		if c.node != nil {
			align = c.node.Str("align")
		}
		b := r.block(r.cell(t, row, i, l, plain))
		if text, ok := b.body.(*sheet); ok && text.align == "" {
			text.align = align
		}
		b = &block{body: &stack{blocks: []*block{b}, align: align}}
		if t.border != nil {
			b.pad = [4]int{0, 1, 0, 1}
		}
		s.blocks = append(s.blocks, b)
	}
	b := r.framed(row, l, s)
	b.pad[left] += t.inset
	b.pad[right] += t.inset
	return b
}

// wants returns what the columns ask for in a table with room for so many
// cells, 0 if that is open.
func (t *table) wants(room int) []want {
	wants := make([]want, len(t.columns))
	for i, c := range t.columns {
		wants[i] = want{c.least, c.most, 0}
		if c.node == nil {
			continue
		}
		wants[i].grow = shares(c.node)
		if n, ok := resolve(c.node.Props["width"], room); ok {
			if t.border != nil {
				n += 2
			}
			wants[i] = wants[i].sized(n)
		}
	}
	return wants
}

func (t *table) widths() (least, most int) {
	least = 2*t.inset + t.gap*max(len(t.columns)-1, 0)
	most = least
	for _, w := range t.wants(0) {
		least += w.least
		most += w.most
	}
	return least, most
}

func (t *table) fit(width, _ int) int {
	room := width - 2*t.inset
	wants := t.wants(room)
	if t.border != nil {
		// The border goes around all of the width, so something has to
		// fill it.
		all, grows := t.gap*(len(wants)-1), false
		for _, w := range wants {
			all += w.most
			grows = grows || w.grow > 0
		}
		for i := range wants {
			if all <= room && !grows {
				wants[i].least, wants[i].grow = wants[i].most, 1
			}
		}
	}
	t.sizes = share(room, t.gap, wants)
	if t.header != nil {
		t.above += t.header.fit(width, 0) + 1
	}
	return t.above + t.rows.fit(width, 0) + t.below
}

func (t *table) settle(height int) {
	t.height = height
	if t.header != nil {
		t.header.settle(t.header.lines)
	}
	t.rows.settle(max(height-t.above-t.below, 0))
}

func (t *table) draw(line uv.Line, y int) {
	border := t.border
	switch {
	case border != nil && y == 0:
		t.grid(line, border.TopLeft, border.Top, border.MiddleTop, border.TopRight)
	case border != nil && y == t.height-1:
		t.grid(line, border.BottomLeft, border.Bottom, border.MiddleBottom, border.BottomRight)
	case border != nil && y == t.above-1:
		t.grid(line, border.MiddleLeft, border.Top, border.Middle, border.MiddleRight)
	case y == t.above-1:
		repeat(len(line), "─", &t.rule).draw(line)
	default:
		if y < t.above {
			t.header.draw(line, y-(t.above-1-t.header.lines))
		} else {
			t.rows.draw(line, y-t.above)
		}
		if border != nil {
			t.grid(line, border.Left, "", border.Left, border.Right)
		}
	}
}

// grid draws a line of the border: what is on the left, between two columns
// and on the right, and what fills the rest, if anything.
func (t *table) grid(line uv.Line, left, fill, middle, right string) {
	for x := range line {
		if fill != "" {
			t.edge.put(line, x, fill)
		}
	}
	put := func(x int, text string) {
		in := t.edge
		if x < len(line) && line[x].Style.Bg != nil {
			in.Bg = line[x].Style.Bg // of a selected row
		}
		in.put(line, x, text)
	}
	put(0, left)
	x := 1
	for _, size := range t.sizes {
		if size == 0 {
			continue
		}
		if x > 1 {
			put(x-1, middle)
		}
		x += size + 1
	}
	put(len(line)-1, right)
}

// list is a col of items with a mark before each.
func (r *renderer) list(n *lua.Node, l *look) *stack {
	bullet := "•"
	if own, ok := n.Props["bullet"].(string); ok {
		bullet = own
	}
	after, numbered := strings.CutPrefix(bullet, "1")
	items := children(n)
	// A list in a list goes with the item before it and has no number.
	numbers, last := make([]int, len(items)), 0
	for i, item := range items {
		if item.Kind != "list" {
			last++
			numbers[i] = last
		}
	}
	mark := func(number int, in *ink) line {
		switch {
		case number == 0:
			return nil
		case numbered:
			return r.read(nil, strconv.Itoa(number)+after, in, noEscapes)[0]
		}
		return r.read(nil, bullet, in, noEscapes)[0]
	}
	in := &l.styled(r.t.Resource.Name).ink
	wide, around := mark(last, in).width(), 0 // No number is wider than the last.
	if wide > 0 {
		around = wide + 1
	}
	selects := n.Props["selected"] != nil
	if selects {
		around += 2
	}

	focus := whole(n.Num("selected", 0)) - 1
	inside := l.showing(0) // How tall they are decides how far it scrolls.
	s := r.stacked(len(items), l, func(i int) *block {
		look, in := inside, in
		if i == focus {
			look = r.selected(inside)
			in = &look.ink
		}
		row := &stack{row: true, gap: 1}
		if wide > 0 {
			mark := mark(numbers[i], in)
			row.blocks = append(row.blocks, &block{body: &sheet{
				least: wide, most: wide, align: "end", write: func(int, int) []line { return []line{mark} },
			}})
		}
		row.blocks = append(row.blocks, &block{grow: 1, body: &stack{blocks: []*block{r.block(items[i], look)}}})
		b := &block{body: row}
		if i == focus {
			b.fill = look.Bg
		}
		if selects {
			b.pad = [4]int{0, 1, 0, 1}
		}
		return b
	})
	s.measure = func(i int) (least, most int, ok bool) {
		least, most, ok = r.measure(items[i], inside)
		return least + around, most + around, ok
	}
	s.gap, s.scrolls, s.focus = whole(n.Num("gap", 0)), true, focus
	return s
}

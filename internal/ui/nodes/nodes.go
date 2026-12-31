// Package nodes draws what Lua plugins describe with crush.ui.
//
// A tree of nodes becomes lines in three steps. First each node turns into a
// block, which knows how narrow and how wide it can be. Then widths go down
// the tree and heights come back up ([block.fit]), and what is left over or
// missing in height goes down again ([block.settle]). Last, every line of the
// screen is a row of cells that the blocks draw into, each only into the part
// that is its own ([block.draw]). So whatever a plugin comes up with, a block
// can't draw outside of its place, and no style outlives its line.
//
// Plugins like to show all they have, such as a log of ten thousand lines. So
// a [stack] only makes the blocks that can be seen, and only works out how wide
// a block wants to be if that matters.
package nodes

import (
	"cmp"
	"image/color"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	// maxSize is the most columns and lines a drawing can have. Views that
	// scroll draw all of their content at once.
	maxSize = 10_000

	// The UI waits for a drawing, so there is a limit to the work that one
	// can be, counted in characters. It is far beyond what anybody can see,
	// and what comes after it is left out.
	maxWork   = 1 << 21
	nodeWork  = 20
	blendWork = 5 // for a column of a gradient
	pixelWork = 4 // for a cell of a picture
	imageWork = 10_000

	// maxBytes is where a drawing ends that is long and has a color for
	// every character.
	maxBytes = 8 << 20
)

// Render lays node out in width by height cells and returns the lines, none
// wider than width. With a height of 0 it takes as many lines as it needs.
// With one it takes no more than that, and all of them if something in it
// grows.
func Render(t *styles.Styles, node *lua.Node, width, height int) string {
	return newRenderer(t, time.Now()).render(node, width, height)
}

// RenderSnug is Render for a place that is as wide as what is in it. No
// background or border goes on to width there.
func RenderSnug(t *styles.Styles, node *lua.Node, width, height int) string {
	r := newRenderer(t, time.Now())
	r.snug = true
	return r.render(node, width, height)
}

// Height returns how many lines [Render] takes with a height of 0, but no more
// than visible.
func Height(t *styles.Styles, node *lua.Node, width, visible int) int {
	r := newRenderer(t, time.Now())
	r.visible = visible
	_, lines := r.layout(node, width, 0)
	return lines
}

// renderer makes one drawing.
type renderer struct {
	t   *styles.Styles
	now time.Time
	// height is that of the whole drawing, 0 if it is open.
	height int
	// visible is how many of its first lines anyone can see, 0 for all.
	visible int
	snug    bool // see RenderSnug
	// moves is set when something was drawn that depends on now.
	moves bool

	work   int // maxWork, or less in tests
	budget int // what is left of it
	paint  int // what is left of it for charts and pictures
	scan   int // what is left of it for texts that are only measured
	rich   int // what is left of maxRich

	colors    map[string]color.Color
	languages map[string]string
}

func newRenderer(t *styles.Styles, now time.Time) *renderer {
	return &renderer{
		t: t, now: now, work: maxWork, rich: maxRich,
		colors: make(map[string]color.Color), languages: make(map[string]string),
	}
}

func (r *renderer) render(node *lua.Node, width, height int) string {
	root, lines := r.layout(node, width, height)
	if lines == 0 {
		return ""
	}
	width = min(width, maxSize)
	var s strings.Builder
	cells := uv.NewLine(width)
	for y := range lines {
		if s.Len() > maxBytes {
			break
		}
		if y > 0 {
			s.WriteByte('\n')
			for x := range cells {
				cells[x] = uv.EmptyCell
			}
		}
		root.draw(cells, y)
		end := width
		for end > 0 && isBlank(&cells[end-1]) {
			end--
		}
		s.WriteString(cells[:end].Render())
	}
	return s.String()
}

// layout gives everything in node its place and returns how many lines there
// are to draw.
func (r *renderer) layout(node *lua.Node, width, height int) (root *stack, lines int) {
	if node == nil || width <= 0 {
		return nil, 0
	}
	width, height = min(width, maxSize), min(max(height, 0), maxSize)
	r.height, r.budget, r.paint, r.scan = height, r.work, r.work, r.work
	b := r.block(node, &look{
		ink:     ink{Style: uv.Style{Fg: r.color("fg_base")}},
		visible: cmp.Or(r.visible, height),
		tight:   height > 0,
	})
	if inside, ok := b.body.(*stack); ok && !inside.row {
		// A col grows if there is something in it that can use the room.
		b.grow = max(b.grow, inside.grow)
	}
	b.hugs = b.hugs || r.snug
	// Most elements are only made or written now that their size is known.
	r.budget = r.work
	root = &stack{blocks: []*block{b}}
	lines = root.fit(width, height)
	if height > 0 && (b.grow > 0 || lines > height) {
		lines = height
	}
	lines = min(lines, maxSize)
	root.settle(lines)
	if r.visible > 0 {
		lines = min(lines, r.visible)
	}
	return root, lines
}

// isBlank reports whether a cell looks like one that nothing was drawn to.
func isBlank(c *uv.Cell) bool {
	const visible = uv.AttrReverse | uv.AttrStrikethrough
	return c.Content == " " && c.Style.Bg == nil && c.Style.Attrs&visible == 0 && c.Style.Underline == uv.UnderlineNone
}

// color returns the color that an option names, nil if it names none.
func (r *renderer) color(name string) color.Color {
	c, ok := r.colors[name]
	if ok || name == "" {
		return c
	}
	switch {
	case name[0] == '#':
		// Pictures have many of these, so spare them the search for a
		// name.
		c = lipgloss.Color(name)
	case name[0] >= '0' && name[0] <= '9':
		c = r.themed(r.t.Tokens.Color(name))
	default:
		c = r.t.Tokens.Color(name)
	}
	if c == (lipgloss.NoColor{}) {
		c = nil
	}
	r.colors[name] = c
	return c
}

// themed returns the theme's version of the 16 colors that every terminal
// has its own idea of, as everywhere in Crush, and any other color as it is.
func (r *renderer) themed(c color.Color) color.Color {
	switch v := c.(type) {
	case ansi.BasicColor:
		return r.t.ANSI[v&15]
	case ansi.IndexedColor:
		if v < 16 {
			return r.t.ANSI[v]
		}
	}
	return c
}

// block turns a node into a block. from is what the node is inside of.
func (r *renderer) block(n *lua.Node, from *look) *block {
	r.budget -= nodeWork
	l := r.look(n, from)
	if height, ok := n.Props["height"].(float64); ok && l.visible > 0 {
		// What is in it shares these lines, however many of them show.
		l = l.showing(max(l.visible, whole(height)))
		l.tight = true
	}
	switch n.Kind {
	case "text":
		return r.framed(n, l, r.text(n, l))
	case "row":
		return r.framed(n, l, r.row(n, l))
	case "box":
		return r.box(n, l)
	case "spacer":
		return r.framed(n, l, empty())
	case "rule":
		return r.rule(n, l)
	case "markdown":
		return r.framed(n, l, r.markdown(n, l))
	case "code":
		return r.framed(n, l, r.code(n, l))
	case "diff":
		return r.framed(n, l, r.diff(n, l))
	case "table":
		return r.table(n, l)
	case "list":
		return r.framed(n, l, r.list(n, l))
	case "progress":
		return r.progress(n, l, from)
	case "sparkline":
		return r.framed(n, l, r.sparkline(n, l))
	case "spinner":
		return r.framed(n, l, r.spinner(n, l))
	case "badge":
		return r.badge(n, l)
	case "keys":
		return r.framed(n, l, r.keys(n, l))
	case "gradient":
		return r.framed(n, l, r.gradient(n, l))
	case "pixels":
		return r.framed(n, l, r.pixels(n, l))
	case "image":
		return r.framed(n, l, r.image(n, l))
	}
	return r.framed(n, l, r.col(n, l))
}

// Block draws a view and keeps the result until there is something new to
// draw: the view's nodes, the size, the theme, or the next frame of a
// spinner.
type Block struct {
	view *lua.View
	snug bool
	// Visible is how many of its first lines anyone can see if it is drawn
	// with a height of 0, or 0 for all. The others take no time.
	Visible int

	node          *lua.Node
	tokens        *styles.Tokens
	width, height int
	visible       int
	frame         int64
	moves         bool
	out           string

	waiting atomic.Bool // a frame has been asked for
}

// NewBlock returns a block that draws view, as [RenderSnug] does if it is
// snug.
func NewBlock(view *lua.View, snug bool) *Block { return &Block{view: view, snug: snug} }

// Render draws the view as [Render] does. It is "" while the plugin has not
// drawn anything yet, or if it has nothing to show.
//
// For as long as it is called for a view with a spinner, it asks the UI for
// the next frame of that by itself.
func (b *Block) Render(t *styles.Styles, width, height int) string {
	now := time.Now()
	frame := now.UnixNano() / int64(spinnerFrame)
	node := b.view.Node(width, height)
	if node != b.node || t.Tokens != b.tokens || width != b.width || height != b.height || b.Visible != b.visible || b.moves && frame != b.frame {
		b.node, b.tokens, b.width, b.height, b.visible, b.frame = node, t.Tokens, width, height, b.Visible, frame
		r := newRenderer(t, now)
		r.snug = b.snug
		if height == 0 {
			r.visible = b.Visible
		}
		b.out = r.render(node, width, height)
		b.moves = r.moves
	}
	if b.moves && b.waiting.CompareAndSwap(false, true) {
		// All spinners change at the same time, so that several of them
		// take one frame. In a view that takes long to draw they turn
		// slower, as the UI has other things to do.
		next := time.Duration((frame+1)*int64(spinnerFrame) - now.UnixNano())
		next = max(next, min(10*time.Since(now), time.Second))
		time.AfterFunc(next, func() {
			b.waiting.Store(false)
			b.view.Redraw()
		})
	}
	return b.out
}

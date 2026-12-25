package nodes

import (
	"image"
	"image/color"
	"math"
	"slices"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/disintegration/imaging"
)

// children returns what is in a node. A single text may be the node's own.
func children(n *lua.Node) []*lua.Node {
	if len(n.Children) == 0 && n.Text != "" {
		return []*lua.Node{{Kind: "text", Text: n.Text}}
	}
	if slices.Contains(n.Children, nil) {
		return slices.DeleteFunc(slices.Clone(n.Children), func(c *lua.Node) bool { return c == nil })
	}
	return n.Children
}

// stacked returns a stack of n blocks that are made once somebody needs them.
func (r *renderer) stacked(n int, l *look, build func(i int) *block) *stack {
	return &stack{blocks: make([]*block, n), visible: l.visible, tight: l.tight, build: func(i int) *block {
		if r.budget <= 0 {
			return nil
		}
		return build(i)
	}}
}

func (r *renderer) col(n *lua.Node, l *look) *stack {
	items := children(n)
	s := r.stacked(len(items), l, func(i int) *block { return r.block(items[i], l) })
	s.measure = func(i int) (least, most int, ok bool) { return r.measure(items[i], l) }
	s.gap, s.align, s.justify = whole(n.Num("gap", 0)), n.Str("align"), n.Str("justify")
	for _, item := range items {
		s.grow = max(s.grow, shares(item))
	}
	return s
}

func (r *renderer) row(n *lua.Node, l *look) body {
	if l.visible > 0 && !l.tight && stretches(n) {
		// The tallest of them decides where the others are.
		l = l.showing(0)
	}
	s := r.col(n, l)
	s.row = true
	for i := range s.blocks {
		if s.block(i) == nil {
			s.blocks = s.blocks[:i]
			break
		}
	}
	if n.Bool("wrap") {
		return &flow{all: *s}
	}
	return s
}

// flow is a row that goes on in a new line when it is full.
type flow struct {
	stack // of the rows
	all   stack
}

func (f *flow) widths() (least, most int) {
	_, most = f.all.widths()
	for _, b := range f.all.blocks {
		own, _ := b.widths()
		least = max(least, own)
	}
	return least, most
}

func (f *flow) fit(width, height int) int {
	var row *stack
	used := 0
	for _, b := range f.all.blocks {
		_, wide := b.widths()
		if n, ok := resolve(b.width, width); ok {
			wide = n + b.outside()
		}
		if row == nil || used+f.all.gap+wide > width {
			next := f.all
			next.blocks = nil
			row, used = &next, -f.all.gap
			f.blocks = append(f.blocks, &block{body: row})
		}
		row.blocks = append(row.blocks, b)
		used += f.all.gap + wide
	}
	return f.stack.fit(width, height)
}

// box is a col with a border.
func (r *renderer) box(n *lua.Node, l *look) *block {
	b := r.framed(n, l, r.col(n, l))
	if n.Props["border"] == nil {
		b.border = borders["rounded"]
	}
	if n.Props["pad"] == nil {
		b.pad = [4]int{0, 1, 0, 1}
	}
	b.title = r.label(n.Props["title"], l, n.Str("title_align"))
	b.footer = r.label(n.Props["footer"], l.styled(r.t.Resource.Name), "end")
	return b
}

func (r *renderer) label(value any, l *look, align string) label {
	n, ok := value.(*lua.Node)
	if !ok || n == nil {
		return label{}
	}
	if own := n.Str("align"); own != "" {
		align = own
	}
	return label{r.inline(n, l), align}
}

// inline returns the first line of a text.
func (r *renderer) inline(value any, l *look) line {
	if n, ok := value.(*lua.Node); ok && n != nil {
		return r.flow(nil, n, r.look(n, l), noEscapes)[0]
	}
	return nil
}

// repeat returns a line of n times the same character.
func repeat(n int, text string, in *ink) line {
	l := make(line, max(n, 0))
	for i := range l {
		l[i] = glyph{text, 1, in}
	}
	return l
}

// rule is a line across, as Crush has above its lists.
func (r *renderer) rule(n *lua.Node, l *look) *block {
	title := r.inline(n.Props["title"], l.styled(r.t.Section.Title))
	stroke := &l.styled(r.t.Section.Line).ink
	if n.Props["fg"] != nil {
		stroke = &l.ink
	}
	b := r.framed(n, l, &sheet{
		least: 1,
		most:  title.width() + 4,
		write: func(width, _ int) []line {
			title := title.cut(width, "")
			if len(title) == 0 {
				return []line{repeat(width, "─", stroke)}
			}
			space := glyph{" ", 1, stroke}
			room := width - title.width()
			before := offset(n.Str("align"), room)
			var out line
			if before > 0 {
				out = append(repeat(before-1, "─", stroke), space)
			}
			out = append(out, title...)
			if after := room - before; after > 0 {
				out = append(append(out, space), repeat(after-1, "─", stroke)...)
			}
			return []line{out}
		},
	})
	b.fillsRow = true
	return b
}

// progress is a bar with a label after it.
func (r *renderer) progress(n *lua.Node, l, from *look) *block {
	value := min(max(n.Num("value", 0), 0), 1)
	label := r.inline(n.Props["label"], from)
	done := &l.styled(lipgloss.NewStyle().Foreground(r.color("primary"))).ink
	if n.Props["fg"] != nil {
		done = &l.ink
	}
	rest := &l.styled(r.t.Section.Line).ink
	var stops []color.Color
	if names, ok := n.Props["gradient"].([]string); ok {
		stops = []color.Color{r.t.WorkingGradFromColor, r.t.WorkingGradToColor}
		if len(names) > 0 {
			stops = nil
			for _, name := range names {
				stops = append(stops, r.color(name))
			}
		}
	}
	taken := 0
	if len(label) > 0 {
		taken = label.width() + 1
	}
	b := r.framed(n, l, &sheet{
		least: taken + 4,
		most:  taken + 20,
		write: func(width, _ int) []line {
			if width <= taken {
				return []line{label.cut(width, "")}
			}
			bar := width - taken
			out := repeat(bar, "━", rest)
			// Half a cell is the smallest step.
			halves := int(math.Round(value * float64(bar) * 2))
			inks := r.ramp(bar, done, stops)
			for i := range (halves + 1) / 2 {
				out[i].ink = inks[i]
			}
			if halves%2 == 1 {
				out[halves/2].text = "╸"
			}
			if len(label) > 0 {
				out = append(append(out, glyph{" ", 1, rest}), label...)
			}
			return []line{out}
		},
	})
	b.fillsRow = true
	return b
}

// ramp returns the inks for n columns that go through the colors. Without
// colors they are all base.
func (r *renderer) ramp(n int, base *ink, stops []color.Color) []*ink {
	inks := make([]*ink, n)
	var blend []color.Color
	if len(stops) > 0 && r.paint > 0 {
		r.paint -= n * blendWork
		blend = lipgloss.Blend1D(n, slices.Clone(stops)...)
	}
	for i := range inks {
		inks[i] = base
		if i < len(blend) && blend[i] != nil {
			in := *base
			in.Fg = blend[i]
			inks[i] = &in
		}
	}
	return inks
}

// gradient is text that goes from one color to another, as Crush's titles.
func (r *renderer) gradient(n *lua.Node, l *look) *sheet {
	stops := []color.Color{r.t.Dialog.TitleGradFromColor, r.t.Dialog.TitleGradToColor}
	for i, name := range []string{"from", "to"} {
		if c := r.color(n.Str(name)); c != nil {
			stops[i] = c
		}
	}
	s := r.text(n, l.showing(0)) // The longest line has all of the colors.
	write := s.write
	s.write = func(width, height int) []line {
		lines := write(width, height)
		widest := 0
		for _, line := range lines {
			widest = max(widest, line.width())
		}
		// By column rather than by letter, which keeps drawings made of
		// several lines in one piece.
		inks := r.ramp(widest, &l.ink, stops)
		for i, line := range lines {
			column := 0
			lines[i] = slices.Clone(line)
			for j, g := range line {
				lines[i][j].ink = inks[column]
				column += g.width
			}
		}
		return lines
	}
	return s
}

// bars are the ways to fill a cell from below.
var bars = []string{" ", "▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}

// sparkline is a bar for each of the last values.
func (r *renderer) sparkline(n *lua.Node, l *look) *sheet {
	values, _ := n.Props["values"].([]float64)
	in := &l.styled(lipgloss.NewStyle().Foreground(r.color("primary"))).ink
	if n.Props["fg"] != nil {
		in = &l.ink
	}
	return &sheet{
		least: min(len(values), 1),
		most:  min(len(values), maxSize),
		align: n.Str("align"),
		write: func(width, height int) []line {
			if len(values) == 0 {
				return nil
			}
			if _, asked := n.Props["height"]; !asked {
				height = 1
			}
			shown := values[max(len(values)-width, 0):]
			low := n.Num("min", min(slices.Min(shown), 0))
			high := n.Num("max", max(slices.Max(shown), low))
			// The height may be any number that a plugin gave.
			lines := make([]line, max(min(height, r.paint/len(shown)), 1))
			r.paint -= len(lines) * len(shown)
			for i := range lines {
				lines[i] = repeat(len(shown), bars[0], in)
			}
			steps := float64(len(lines)*(len(bars)-1) - 1)
			for x, v := range shown {
				// Even the lowest value shows that it is there.
				level := 1
				if high > low {
					level += int(math.Round(min(max((v-low)/(high-low), 0), 1) * steps))
				}
				for i := range lines {
					below := (len(lines) - 1 - i) * (len(bars) - 1)
					lines[i][x].text = bars[min(max(level-below, 0), len(bars)-1)]
				}
			}
			return lines
		},
	}
}

// spinnerFrame is how long a frame of a spinner lasts. It is that of the
// ones in Crush's sidebar, so they turn together.
var spinnerFrame = 2 * anim.FrameInterval()

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// maxSpinner is the widest animation. Its frames are all made in advance.
const maxSpinner = 40

// spinner is a sign that something is going on: a turning dot or, with a
// size, the animation Crush has while it is thinking.
func (r *renderer) spinner(n *lua.Node, l *look) *sheet {
	r.moves = true
	var out line
	if size := min(whole(n.Num("size", 0)), maxSpinner); size > 0 {
		r.budget -= size * blendWork
		a := anim.New(anim.Settings{
			ID:          "plugin",
			Size:        size,
			GradColorA:  r.t.WorkingGradFromColor,
			GradColorB:  r.t.WorkingGradToColor,
			CycleColors: true,
			Fixed:       true,
		})
		// It fades in at first, which is over after that many frames.
		const start = 20
		for range start + r.now.UnixNano()/int64(anim.FrameInterval())%int64(2*size) {
			a.Advance()
		}
		out = r.read(nil, a.Render(), &l.ink, allEscapes)[0]
	} else {
		frame := r.now.UnixNano() / int64(spinnerFrame) % int64(len(spinnerFrames))
		in := &l.styled(r.t.Pills.TodoSpinner).ink
		if n.Props["fg"] != nil {
			in = &l.ink
		}
		out = line{{spinnerFrames[frame], 1, in}}
	}
	least := out.width()
	if label := r.inline(n.Props["label"], l); len(label) > 0 {
		out = append(append(out, glyph{" ", 1, &l.ink}), label...)
	}
	return &sheet{least: least, most: out.width(), align: n.Str("align"), write: func(width, _ int) []line {
		return []line{out.cut(width, "")}
	}}
}

// badge is a short text on a color.
func (r *renderer) badge(n *lua.Node, from *look) *block {
	l := from.styled(r.t.Dialog.SelectedItem)
	if fill := r.color(n.Str("bg")); fill != nil {
		l.Fg, l.Bg = r.t.Tokens.Ink(fill), fill
	}
	if n.Props["fg"] != nil {
		l.Fg = from.Fg
	}
	if n.Props["bold"] == nil {
		l.Attrs |= uv.AttrBold
	}
	if n.Props["wrap"] == nil {
		l.cut = "end"
	}
	b := r.framed(n, l, r.text(n, l))
	b.fill, b.hugs = l.Bg, true
	if n.Props["pad"] == nil {
		b.pad = [4]int{0, 1, 0, 1}
	}
	return b
}

// keys is a line of key hints, as below Crush's dialogs.
func (r *renderer) keys(n *lua.Node, l *look) *sheet {
	key, action := &l.styled(r.t.Help.ShortKey).ink, &l.styled(r.t.Help.ShortDesc).ink
	between := &l.styled(r.t.Help.ShortSeparator).ink
	pairs, _ := n.Props["keys"].([][2]string)
	if len(pairs) == 0 {
		return empty()
	}
	hints := make([]line, len(pairs))
	all := 0
	for i, pair := range pairs {
		if i > 0 {
			hints[i] = line{{" ", 1, between}, {"•", 1, between}, {" ", 1, between}}
		}
		hints[i] = append(hints[i], r.read(nil, keyhint.Label(pair[0]), key, noEscapes)[0]...)
		hints[i] = append(hints[i], glyph{" ", 1, action})
		hints[i] = append(hints[i], r.read(nil, pair[1], action, noEscapes)[0]...)
		all += hints[i].width()
	}
	return &sheet{least: min(all, 1), most: all, align: n.Str("align"), write: func(width, _ int) []line {
		var out line
		for i, hint := range hints {
			room := width - out.width() - hint.width()
			// A hint shows as a whole, and leaves room to say that there
			// are more.
			if room < 0 || room < 2 && i < len(hints)-1 && all > width {
				if i == 0 {
					return []line{hint.cut(width, "")}
				}
				out = append(out, glyph{" ", 1, between}, glyph{"…", 1, between})
				break
			}
			out = append(out, hint...)
		}
		return []line{out.cut(width, "")}
	}}
}

// pixels is a picture that the plugin made.
func (r *renderer) pixels(n *lua.Node, l *look) *sheet {
	rows, _ := n.Props["pixels"].([][]string)
	width := 0
	for _, row := range rows {
		width = max(width, len(row))
	}
	s := &sheet{least: width, most: width, align: n.Str("align")}
	s.write = func(columns, _ int) []line {
		return r.mosaic(min(width, columns), len(rows), l, func(x, y int) color.Color {
			if x >= len(rows[y]) {
				return nil
			}
			return r.color(rows[y][x])
		})
	}
	return s
}

// mosaic draws pixels, two in a cell, one above the other. A pixel without a
// color shows what is behind.
func (r *renderer) mosaic(width, height int, l *look, at func(x, y int) color.Color) []line {
	var lines []line
	for y := 0; y < height && r.paint > 0 && len(lines) < maxSize; y += 2 {
		row, inks := make(line, width), make([]ink, width)
		for x := range row {
			upper, lower := at(x, y), color.Color(nil)
			if y+1 < height {
				lower = at(x, y+1)
			}
			inks[x] = l.ink
			row[x] = glyph{" ", 1, &inks[x]}
			switch {
			case upper == lower && upper != nil:
				inks[x].Bg = upper
			case upper != nil:
				row[x].text = "▀"
				inks[x].Fg = upper
				if lower != nil {
					inks[x].Bg = lower
				}
			case lower != nil:
				row[x].text = "▄"
				inks[x].Fg = lower
			}
		}
		r.paint -= width * pixelWork
		lines = append(lines, row)
	}
	return lines
}

// imageLines is the most lines of an image that no size was asked for.
const imageLines = 20

// image is an image file in as many pixels as there is room for.
func (r *renderer) image(n *lua.Node, l *look) *sheet {
	picture, ok := n.Props["picture"].(image.Image)
	if !ok {
		reason := &lua.Node{Kind: "text", Text: n.Text}
		return r.text(reason, l.styled(r.t.Tool.StateCancelled))
	}
	r.budget -= imageWork
	size := picture.Bounds().Size()
	wide, high := n.Props["width"] != nil, n.Props["height"] != nil
	// scaled returns the size in pixels that fits into so many columns and
	// lines. Only one that is asked for makes a small image larger.
	scaled := func(width, height int) (int, int) {
		switch {
		case wide && !high:
			height = maxSize
		case !high || height == 0:
			height = imageLines
		}
		scale := min(float64(width)/float64(size.X), float64(2*height)/float64(size.Y))
		if !wide && !high {
			scale = min(scale, 1)
		}
		return max(int(math.Round(float64(size.X)*scale)), 1), max(int(math.Round(float64(size.Y)*scale)), 1)
	}
	most, _ := scaled(maxSize, whole(n.Num("height", 0)))
	return &sheet{least: 1, most: min(most, maxSize), align: n.Str("align"), write: func(width, height int) []line {
		w, h := scaled(width, height)
		filter := imaging.Box
		if w > size.X {
			filter = imaging.NearestNeighbor
		}
		small := imaging.Resize(picture, w, h, filter)
		behind := l.Bg
		if behind == nil {
			behind = r.t.Background
		}
		return r.mosaic(w, h, l, func(x, y int) color.Color {
			c := small.NRGBAAt(x, y)
			if c.A == 0 {
				return nil
			}
			return blend(c, behind)
		})
	}}
}

// blend returns the color of a pixel, which may be transparent, in front of
// another color.
func blend(c color.NRGBA, behind color.Color) color.Color {
	b := color.RGBAModel.Convert(behind).(color.RGBA)
	mix := func(front, back uint8) uint8 {
		return uint8((int(front)*int(c.A) + int(back)*(255-int(c.A))) / 255)
	}
	return color.RGBA{mix(c.R, b.R), mix(c.G, b.G), mix(c.B, b.B), 255}
}

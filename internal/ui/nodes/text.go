package nodes

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/crush/internal/lua"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/text/unicode/norm"
)

// tabWidth is what a tab counts for, as in Crush's own code views.
const tabWidth = 4

// ink is how a character looks.
type ink struct {
	uv.Style
	link uv.Link
}

// glyph is a character as the user sees it, which may be several runes, and
// the columns it takes, at least one.
type glyph struct {
	text  string
	width int
	ink   *ink
}

func (g glyph) isSpace() bool {
	if g.text == " " {
		return true
	}
	r, _ := utf8.DecodeRuneInString(g.text)
	return r > ' ' && r != '\u00a0' && r != '\u202f' && unicode.IsSpace(r)
}

func (g glyph) isLetter() bool {
	r, _ := utf8.DecodeRuneInString(g.text)
	return unicode.IsLetter(r)
}

// line is a line of text without anything in it that a terminal acts on.
type line []glyph

func (l line) width() int {
	width := 0
	for _, g := range l {
		width += g.width
	}
	return width
}

// draw puts the line into cells, up to their end.
func (l line) draw(cells uv.Line) {
	x := 0
	for _, g := range l {
		if x >= len(cells) {
			return
		}
		cells.Set(x, &uv.Cell{Content: g.text, Width: g.width, Style: g.ink.Style, Link: g.ink.link})
		x += g.width
	}
}

// head returns how many of the first glyphs fit in width columns.
func (l line) head(width int) int {
	for i, g := range l {
		if width -= g.width; width < 0 {
			return i
		}
	}
	return len(l)
}

// cut shortens the line to width columns with an ellipsis at the given
// place: "start", "middle", or else the end.
func (l line) cut(width int, where string) line {
	if l.head(width) == len(l) {
		return l
	}
	before, after := 0, width-1
	switch where {
	case "start":
	case "middle":
		before, after = width/2, (width-1)/2
	default:
		return l.dotted(width, l[l.head(width-1)].ink)
	}
	i, j := l.head(before), len(l)
	for j > i && after >= l[j-1].width {
		j--
		after -= l[j].width
	}
	return append(l[:i].dotted(width, l[i].ink), l[j:]...)
}

// dotted ends what fits of the line in an ellipsis.
func (l line) dotted(width int, in *ink) line {
	l = l[:l.head(width-1)]
	for len(l) > 0 && (l[len(l)-1].isSpace() || l[len(l)-1].text == "…") {
		l = l[:len(l)-1]
	}
	return append(l[:len(l):len(l)], glyph{"…", 1, in})
}

// breaksAfter reports whether a new line may start after the ith glyph.
func (l line) breaksAfter(i int) bool {
	if i+1 == len(l) || l[i].isSpace() {
		return true
	}
	if l[i].text == "-" {
		// In a word such as "well-known", but not in "--flag" or "-1".
		return i > 0 && l[i-1].isLetter() && l[i+1].isLetter()
	}
	// Ideographs and emoji are words of their own.
	next, _ := utf8.DecodeRuneInString(l[i+1].text)
	return (l[i].width > 1 || l[i+1].width > 1) && !unicode.IsPunct(next)
}

// wrap breaks the line into lines of at most width columns, between words
// where it can. Spaces at a break disappear. If there would be more lines
// than limit, unless that is 0, the last of them is cut.
func (l line) wrap(width, limit int) []line {
	if l.head(width) == len(l) {
		return []line{l}
	}
	var out []line
	add := func(l line) { out = append(out, l[:l.head(width)]) }
	// The line that begins at start may end at end if the one after it
	// begins at next, the last break so far.
	start, end, next, used := 0, 0, 0, 0
	inText := false // past the indentation, which is no place to break at
	for i, g := range l {
		if g.isSpace() {
			if inText {
				if !l[i-1].isSpace() {
					end = i
				}
				next = i + 1
			}
			used += g.width
			continue
		}
		if used+g.width > width && i > start {
			if len(out)+1 == limit {
				return append(out, l[start:].cut(width, ""))
			}
			if next <= start {
				end, next = i, i
			}
			add(l[start:end])
			start, used = next, l[next:i].width()
		}
		used += g.width
		inText = true
		if l.breaksAfter(i) {
			end, next = i+1, i+1
		}
	}
	add(l[start:])
	return out
}

// longestWord returns the columns of the longest part that does not break.
func (l line) longestWord() int {
	longest, word := 0, 0
	for i, g := range l {
		if g.isSpace() {
			word = 0
			continue
		}
		word += g.width
		longest = max(longest, word)
		if l.breaksAfter(i) {
			word = 0
		}
	}
	return longest
}

// escapes says which escape sequences in a text count. The rest are dropped.
type escapes int

const (
	noEscapes escapes = iota
	// colorEscapes is for the output of programs.
	colorEscapes
	// allEscapes is for what Crush's own renderers made: colors and links.
	allEscapes
)

// read adds text to lines, the first of it to the last line. Nothing that a
// terminal would act on gets through.
func (r *renderer) read(lines []line, text string, base *ink, keep escapes) []line {
	text = strings.ToValidUTF8(text, "\ufffd")
	var last line
	if len(lines) > 0 {
		last = lines[len(lines)-1]
		lines = lines[:len(lines)-1]
	}
	// However long a text is, it leaves something for those after it.
	end := r.budget / 2
	// All lines share one piece of memory. No text has more glyphs than
	// bytes, tabs aside.
	page := append(make(line, 0, len(last)+max(min(len(text), r.budget-end), 0)), last...)
	start, column := 0, last.width()

	current := base
	var style uv.Style
	var link uv.Link
	rewind := false
	for i := 0; i < len(text) && r.budget > end; {
		c := text[i]
		switch {
		case c == '\n':
			lines = append(lines, page[start:len(page):len(page)])
			start, column, rewind = len(page), 0, false
			r.budget--
			i++
			continue
		case c == '\r':
			rewind = true
			i++
			continue
		case c == ansi.ESC:
			n, changed := readEscape(text[i:], keep, &style, &link)
			if changed {
				current = r.over(base, style, link)
			}
			i += n
			continue
		case c < ' ' && c != '\t' || c == ansi.DEL:
			i++
			continue
		}
		if rewind {
			// Programs go back to the start of a line to write over it.
			page, column, rewind = page[:start], 0, false
		}
		g := glyph{ink: current}
		n := 1
		switch {
		case c == '\t':
			g.text, g.width = " ", 1
			for range tabWidth - 1 - column%tabWidth {
				page = append(page, g)
				column++
				r.budget--
			}
		case c < utf8.RuneSelf && (i+1 == len(text) || text[i+1] < utf8.RuneSelf):
			g.text, g.width = text[i:i+1], 1
		default:
			g.text, g.width, n = character(text[i:])
		}
		if g.width > 0 {
			page = append(page, g)
			column += g.width
			r.budget--
		}
		i += n
	}
	return append(lines, page[start:len(page):len(page)])
}

// character returns the first character of s as it can be shown, its width,
// which is 0 if it does not show, and its length in s.
//
// Terminals and libraries disagree about the width of characters made of
// several runes, such as emoji joined to families: most of Crush measures
// the character, but the screen it draws on adds up the runes. A character
// they disagree on would push what follows it out of place, so it is reduced
// to one they agree on.
func character(s string) (text string, width, size int) {
	text, width = ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
	size = len(text)
	first, n := utf8.DecodeRuneInString(text)
	if n == size || width == 0 || width == ansi.WcWidth.StringWidth(text) {
		return text, width, size
	}
	// Asking for the colorful form of a symbol makes it wider in theory.
	text = norm.NFC.String(strings.ReplaceAll(text, "\ufe0f", ""))
	width = ansi.GraphemeWidth.StringWidth(text)
	sum := ansi.WcWidth.StringWidth(text)
	if width != sum && ansi.WcWidth.StringWidth(string(first)) == 2 {
		return string(first), 2, size
	}
	// The marks of some scripts have a width of their own. They are part
	// of the word, so leave room for them.
	return text, max(width, sum), size
}

// readEscape reads the escape sequence at the start of s into style and link
// and returns its length, and whether it changed them.
func readEscape(s string, keep escapes, style *uv.Style, link *uv.Link) (size int, changed bool) {
	p := ansi.GetParser()
	defer ansi.PutParser(p)
	seq, _, size, state := ansi.DecodeSequence(s, ansi.NormalState, p)
	switch {
	case state != ansi.NormalState:
		// One that never ends must not hide the lines after it.
		if end := strings.IndexByte(seq, '\n'); end > 0 {
			size = end
		}
	case keep >= colorEscapes && ansi.HasCsiPrefix(seq) && p.Command() == 'm':
		uv.ReadStyle(p.Params(), style)
		return size, true
	case keep == allEscapes && ansi.HasOscPrefix(seq) && p.Command() == 8:
		uv.ReadLink(p.Data(), link)
		return size, true
	}
	return max(size, 1), false
}

// over returns base with the style and link that escape sequences set.
func (r *renderer) over(base *ink, style uv.Style, link uv.Link) *ink {
	out := *base
	if style.Fg != nil {
		out.Fg = r.themed(style.Fg)
	}
	if style.Bg != nil {
		out.Bg = r.themed(style.Bg)
	}
	const blinking = uv.AttrBlink | uv.AttrRapidBlink | uv.AttrConceal
	out.Attrs |= style.Attrs &^ blinking
	if style.Underline != uv.UnderlineNone {
		out.Underline, out.UnderlineColor = style.Underline, style.UnderlineColor
	}
	if link.URL != "" {
		out.link = linkTo(link.URL)
	}
	return &out
}

// maxLink is the longest link that terminals take.
const maxLink = 2_000

// linkTo returns a link as terminals take it, which is in ASCII.
func linkTo(url string) uv.Link {
	if len(url) > maxLink {
		return uv.Link{}
	}
	var b strings.Builder
	for _, c := range []byte(url) {
		switch {
		case c > ' ' && c < ansi.DEL:
			b.WriteByte(c)
		case c == ' ' || c >= utf8.RuneSelf:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return uv.Link{URL: b.String()}
}

// clean returns text without anything a terminal acts on, and tabs as
// spaces, for renderers that would pass it on.
func (r *renderer) clean(text string) string {
	if strings.IndexFunc(text, func(c rune) bool { return c != '\n' && (c < ' ' || c >= ansi.DEL) }) < 0 {
		return text
	}
	var b strings.Builder
	for i, l := range r.read(nil, text, nil, noEscapes) {
		if i > 0 {
			b.WriteByte('\n')
		}
		for _, g := range l {
			b.WriteString(g.text)
		}
	}
	return b.String()
}

// sheet is a body of text. It is written anew for the width it gets.
type sheet struct {
	least, most int
	// measure returns these for a text that was not read to its end.
	measure func() (least, most int)
	write   func(width, height int) []line
	align   string
	// more is how the ellipsis looks that says that the text goes on, nil
	// for none.
	more *ink

	lines []line
	width int
}

// empty returns a body without content.
func empty() *sheet { return &sheet{write: func(int, int) []line { return nil }} }

func (s *sheet) widths() (least, most int) {
	if s.measure != nil {
		return s.measure()
	}
	return s.least, s.most
}

func (s *sheet) fit(width, height int) int {
	s.width = width
	s.lines = s.write(width, height)
	return len(s.lines)
}

func (s *sheet) settle(height int) {
	if s.more != nil && 0 < height && height < len(s.lines) {
		s.lines[height-1] = s.lines[height-1].dotted(s.width, s.more)
	}
}

func (s *sheet) draw(cells uv.Line, y int) {
	if y >= len(s.lines) {
		return
	}
	l := s.lines[y]
	l.draw(cells[max(offset(s.align, len(cells)-l.width()), 0):])
}

// text is the body of a node with text that flows.
func (r *renderer) text(n *lua.Node, l *look) *sheet {
	lines := r.flow(nil, n, l, noEscapes)
	s := &sheet{align: n.Str("align"), more: &l.ink}
	for _, line := range lines {
		s.most = max(s.most, line.width())
		if l.cut == "" {
			s.least = max(s.least, line.longestWord())
		}
	}
	s.least = min(max(s.least, 1), s.most, longWord)
	if r.height == 0 && l.visible > 0 && len(lines) >= l.visible {
		// There may be more of it than was read.
		s.measure = func() (least, most int) { return r.wholeWidths(n, l) }
	}
	s.write = func(width, height int) []line {
		if height == 0 && l.visible > 0 {
			height = l.visible + 1 // Nobody sees how the last one ends.
		}
		out := make([]line, 0, len(lines))
		for _, line := range lines {
			switch {
			case height > 0 && len(out) == height:
				// There is more, but no room for it.
				out[height-1] = out[height-1].dotted(width, &l.ink)
				return out
			case l.cut != "":
				out = append(out, line.cut(width, l.cut))
			default:
				out = append(out, line.wrap(width, max(height-len(out), 0))...)
			}
		}
		return out
	}
	return s
}

// longWord is how much room a word can ask for before it is broken instead.
const longWord = 12

// wholeWidths returns the widths of a text to its end.
func (r *renderer) wholeWidths(n *lua.Node, l *look) (least, most int) {
	if len(n.Children) == 0 && !n.Bool("ansi") {
		if least, most, ok := r.plainWidths(n.Text, l); ok {
			return least, most
		}
	}
	return r.text(n, l.showing(0)).widths()
}

// measure returns the widths of the block of a node if it is just a text, as
// most of the items of long lists and tables are.
func (r *renderer) measure(n *lua.Node, l *look) (least, most int, ok bool) {
	if n.Kind != "text" || len(n.Children) > 0 {
		return 0, 0, false
	}
	for _, option := range []string{"ansi", "border", "margin", "pad", "width"} {
		if n.Props[option] != nil {
			return 0, 0, false
		}
	}
	return r.plainWidths(firstLines(n.Text, r.height), r.look(n, l))
}

// plainWidths returns the widths that a text in ASCII has as a [sheet] without
// making one, which takes much longer.
func (r *renderer) plainWidths(text string, l *look) (least, most int, ok bool) {
	if r.scan <= 0 {
		return 0, 0, true // Far more than anyone can see was measured.
	}
	r.scan -= 1 + len(text)/16
	isLetter := func(i int) bool {
		return i >= 0 && i < len(text) && (text[i]|0x20) >= 'a' && (text[i]|0x20) <= 'z'
	}
	column, word := 0, 0
	for i := range len(text) {
		c := text[i]
		switch {
		case c == '\n':
			column, word = 0, 0
			continue
		case c < ' ' || c > '~':
			return 0, 0, false
		case c == ' ':
			word = 0
		default:
			word++
		}
		column++
		least, most = max(least, word), max(most, column)
		if c == '-' && isLetter(i-1) && isLetter(i+1) {
			word = 0 // See breaksAfter.
		}
	}
	if l.cut != "" {
		least = 0
	}
	return min(max(least, 1), most, longWord), most, true
}

// start returns as much of a text as can be seen, and a line more.
func (l *look) start(text string) string {
	start := firstLines(text, l.visible)
	for _, escape := range []string{"\x1b]", "\x1bP", "\x1bX", "\x1b^", "\x1b_"} {
		if strings.Contains(start, escape) {
			return text // These can go on for lines, so where they end matters.
		}
	}
	return start
}

// flow reads the text of a node and of the texts in it as one paragraph.
func (r *renderer) flow(lines []line, n *lua.Node, l *look, keep escapes) []line {
	if n.Bool("ansi") {
		keep = colorEscapes
	}
	top := lines == nil
	lines = r.read(lines, l.start(firstLines(n.Text, r.height)), &l.ink, keep)
	for _, child := range n.Children {
		if child != nil {
			lines = r.flow(lines, child, r.look(child, l), keep)
		}
	}
	// The end of the last line does not start another one.
	if last := len(lines) - 1; top && last > 0 && len(lines[last]) == 0 {
		lines = lines[:last]
	}
	return lines
}

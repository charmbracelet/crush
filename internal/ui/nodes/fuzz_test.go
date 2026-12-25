package nodes

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

const somePatch = "diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1,2 +1,2 @@ func x\n a\n-b\n+c\n\n"

// FuzzRender draws random trees and checks what Render promises, whatever is
// in them.
func FuzzRender(f *testing.F) {
	for seed := range uint64(100) {
		f.Add(seed, uint8(seed*7), uint8(seed%40))
	}
	f.Fuzz(func(t *testing.T, seed uint64, width, height uint8) {
		height %= 50 // Most of what goes wrong does when there is no room.
		g := generator{rand.New(rand.NewPCG(seed, 1))}
		n := g.node(g.IntN(6))
		start := time.Now()
		r := newRenderer(&theme, start)
		if g.IntN(2) == 0 {
			// Few trees here are large enough to come near the limits.
			r.work, r.rich = g.IntN(3_000), pick(g, 0, 100, 1_000)
		}
		out := r.render(n, int(width), int(height))
		require.Less(t, time.Since(start), 30*time.Second)
		requireContained(t, out, int(width), int(height))
		requireSameLook(t, n, int(width), max(int(height), 1), seed%2 == 0)
	})
}

// What nobody can see is left out, which must not make a difference to what
// they do see.
func TestLeavingOutWhatNobodySees(t *testing.T) {
	t.Parallel()
	for seed := range uint64(400) {
		g := generator{rand.New(rand.NewPCG(seed, 2))}
		n := g.node(g.IntN(4))
		g.lengthen(n)
		requireSameLook(t, n, g.IntN(120), 1+g.IntN(40), seed%3 == 0)
	}
}

// Here the place or the width of what shows depends on what does not.
func TestWhatNobodySeesCounts(t *testing.T) {
	t.Parallel()
	const long = `
		local function long(n, text)
			local lines = {}
			for i = 1, n do lines[i] = text .. i end
			return lines
		end
		return `
	for name, source := range map[string]string{
		"next to a taller one":   `ui.row { ui.list(long(30, "line ")), ui.col { "top", ui.spacer(), "middle", ui.spacer(), "end" } }`,
		"centered in a row":      `ui.row({ ui.list(long(30, "line ")), "middle" }, { align = "center" })`,
		"cell of a table":        `ui.table { { table.concat(long(30, "line "), "\n"), ui.text("last", { valign = "end" }) } }`,
		"in a box with a height": `ui.box({ ui.text(table.concat(long(12, "line "), "\n")) }, { height = 30, valign = "center" })`,
		"list with a height":     `ui.col { "top", ui.list(long(50, "line "), { selected = 40, height = 9 }), "end" }`,
		"tall selected item":     `ui.list({ "one", ui.col(long(40, "line ")), "three" }, { selected = 2 })`,
		"widest item":            `ui.row { ui.list { "a", "b", "c", "d", "e", "the last one is the widest" }, ui.text("next", { grow = 1 }) }`,
		"longest word":           `ui.row { ui.col(long(30, "a well-known word ")), ui.text("several more words next to it") }`,
		"line numbers":           `ui.row { ui.code(table.concat(long(120, "line "), "\n"), { line = 1 }), "next" }`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			n := luatest.Node(t, 40, 0, long+source)
			for lines := 1; lines <= 20; lines++ {
				for _, width := range []int{12, 25, 60} {
					requireSameLook(t, n, width, lines, lines%2 == 0)
				}
			}
		})
	}
}

// A text that is only measured has the same widths as one that is drawn.
func TestPlainWidths(t *testing.T) {
	t.Parallel()
	g := generator{rand.New(rand.NewPCG(1, 1))}
	for range 1_000 {
		var text strings.Builder
		for range g.IntN(12) {
			text.WriteString(pick(g, "a", "word", "Long", "somewhat longer", "-", "--", " ", "  ", "\n", "1", ".", "x_y"))
		}
		for _, cut := range []string{"", "end"} {
			r, l := newRenderer(&theme, someTime), &look{cut: cut}
			r.budget, r.scan = r.work, r.work
			least, most, ok := r.plainWidths(text.String(), l)
			require.True(t, ok)
			drawn := r.text(&lua.Node{Kind: "text", Text: text.String()}, l)
			require.Equal(t, []int{drawn.least, drawn.most}, []int{least, most}, "%q", text.String())
		}
	}
}

// requireSameLook draws a node with and without leaving something out: into so
// many lines, and into a place of any height of which so many can be seen.
func requireSameLook(t testing.TB, n *lua.Node, width, lines int, snug bool) {
	t.Helper()
	draw := func(height, visible int) string {
		r := newRenderer(&theme, someTime)
		r.snug, r.visible = snug, visible
		return r.render(n, width, height)
	}
	const all = 1 << 20
	size := fmt.Sprintf("%d by %d", width, lines)
	require.Equal(t, draw(lines, all), draw(lines, 0), size)

	if Height(&theme, n, width, all) > 1_000 {
		return // Drawing all of it takes long.
	}
	whole := strings.Split(draw(0, 0), "\n")
	seen := whole[:min(lines, len(whole))]
	require.Equal(t, strings.Join(seen, "\n"), draw(0, lines), size)
	if !snug {
		require.Equal(t, len(seen), max(Height(&theme, n, width, lines), 1), size)
	}
}

// requireContained checks that lines stay in their place and leave nothing
// behind: no style, no link, and nothing else that a terminal acts on.
func requireContained(t testing.TB, out string, width, height int) {
	t.Helper()
	lines := strings.Split(out, "\n")
	if height > 0 {
		require.LessOrEqual(t, len(lines), height)
	}
	p := ansi.NewParser()
	for _, line := range lines {
		require.True(t, utf8.ValidString(line), "%q", line)
		require.LessOrEqual(t, ansi.StringWidth(line), width, "%q", line)
		require.LessOrEqual(t, ansi.StringWidthWc(line), width, "%q", line)
		require.True(t, uv.IndependentLine(ansi.WcWidth, line, false), "%q", line)
		for rest := line; rest != ""; {
			seq, columns, n, _ := ansi.DecodeSequence(rest, ansi.NormalState, p)
			style := ansi.HasCsiPrefix(seq) && p.Command() == 'm'
			link := ansi.HasOscPrefix(seq) && p.Command() == 8
			first, _ := utf8.DecodeRuneInString(seq)
			accent := unicode.Is(unicode.M, first)
			require.True(t, columns > 0 || style || link || accent, "%q in %q", seq, line)
			rest = rest[n:]
		}
	}
}

// generator makes trees that no sane plugin would.
type generator struct{ *rand.Rand }

func pick[T any](g generator, values ...T) T { return values[g.IntN(len(values))] }

var allKinds = []string{
	"text", "row", "col", "box", "spacer", "rule", "markdown", "code", "diff", "table", "list", "progress",
	"sparkline", "spinner", "badge", "keys", "gradient", "pixels", "image", "column", "cells", "unheard of",
}

func (g generator) text() string {
	parts := []string{
		"", " ", "word", "some more words", strings.Repeat("long", 30), "\n", "\n\n\n", "\t", "a\tb", "\r", "a\rb\r\n",
		"\x1b", "\x1b[", "\x1b[31m", "\x1b[1;4;7;48;5;3mred", "\x1b[m", "\x1b[2J\x1b[H", "\x1b[?25l", "\x1b[38;2;1;2;3m",
		"\x1b]0;title\x07", "\x1b]8;;https://charm.land\x07link", "\x1b]52;c;x", "\x1bP1;2q", "\x1b_G\x1b\\", "\x9b31m",
		"\u009b31m", "\x00\x07\x08\x7f", "\xff\xfe", "\xe4\xbd", "한글", "漢字、かな。", "👨\u200d👩\u200d👧", "👍🏽", "⚠️", "🇩🇪🇩", "1️⃣",
		"e\u0301", "\u0301", "\u200b", "\u202eabc", "\ufeff", "नमस्ते", "\u1112\u1161\u11ab", "─│╭", "\u3000", "\u00a0\ufe0e",
		"# Title\n\n- a\n- b\n", "| a | b |\n|---|--:|\n| 1 | 2 |\n", "```go\nfunc main() {}\n```\n", "> quote\n\n---\n", "[l](http://x)",
		somePatch, "@@ -1 +1 @@\n", "+++ x\n", "if x := f(); x != nil { return \"\\n\" } // c\n",
	}
	var b strings.Builder
	for range pick(g, 0, 1, 2, 3, 30) {
		b.WriteString(pick(g, parts...))
	}
	return b.String()
}

func (g generator) number() float64 {
	return pick(g, 0, 1, 2, 3, 7, 20, 1000, 9_999, -1, 0.5, 1e18, -1e18, math.NaN(), math.Inf(1), math.Inf(-1))
}

func (g generator) color() string {
	return pick(g, "", "primary", "success", "#fff", "#12ab9F", "3", "200", "charple", "#nope", "nope")
}

// prop returns a value for an option, now and then of the wrong type.
func (g generator) prop(name string) any {
	if g.IntN(20) == 0 {
		return pick[any](g, nil, true, "x", 3.0, []any{1.0}, map[string]any{}, (*lua.Node)(nil), [][]string(nil))
	}
	switch name {
	case "fg", "bg", "border_fg", "from", "to":
		return g.color()
	case "link", "lang", "old", "new", "path", "bullet":
		return g.text()
	case "width", "height":
		return pick[any](g, g.number(), g.number(), "50%", "100%", "0%", "x%", "")
	case "pad", "margin":
		side := func() int { return pick(g, 0, 0, 1, 2, 30, 10_000) }
		return [4]int{side(), side(), side(), side()}
	case "align", "valign", "justify", "title_align":
		return pick(g, "start", "center", "end", "stretch", "between", "right", "?")
	case "border":
		return pick(g, "rounded", "normal", "thick", "double", "block", "hidden", "none", "?")
	case "wrap":
		return pick[any](g, true, false, "start", "middle", "end")
	case "layout":
		return pick(g, "unified", "split")
	case "title", "label", "footer":
		return g.leaf("text")
	case "gradient":
		return []string{g.color(), g.color()}[:g.IntN(3)]
	case "columns":
		var columns []*lua.Node
		for range g.IntN(5) {
			columns = append(columns, g.leaf("column"))
		}
		return columns
	case "values":
		values := make([]float64, g.IntN(50))
		for i := range values {
			values[i] = g.number()
		}
		return values
	case "keys":
		return [][2]string{{g.text(), g.text()}, {"enter", "run"}, {g.text(), ""}}[:g.IntN(4)]
	case "pixels":
		pixels := make([][]string, g.IntN(9))
		for i := range pixels {
			for range g.IntN(30) {
				pixels[i] = append(pixels[i], g.color())
			}
		}
		return pixels
	case "picture":
		img := image.NewNRGBA(image.Rect(0, 0, 1+g.IntN(50), 1+g.IntN(50)))
		for i := range img.Pix {
			img.Pix[i] = uint8(g.Uint32())
		}
		img.Set(0, 0, color.Transparent)
		return img
	case "gap", "size", "line", "selected", "grow", "value", "min", "max":
		return g.number()
	}
	return g.IntN(2) == 0
}

var allProps = []string{
	"fg", "bg", "bold", "italic", "underline", "strike", "faint", "reverse", "link", "width", "height", "align",
	"valign", "pad", "margin", "border", "border_fg", "wrap", "grow", "gap", "justify", "title", "title_align", "footer",
	"ansi", "lang", "line", "old", "new", "path", "layout", "columns", "selected", "bullet", "value", "label", "gradient",
	"min", "max", "size", "from", "to", "values", "keys", "pixels", "picture",
}

func (g generator) leaf(kind string) *lua.Node {
	n := &lua.Node{Kind: kind, Text: g.text(), Props: map[string]any{}}
	if kind == "diff" && g.IntN(2) == 0 {
		n.Text = strings.Repeat(somePatch, 1+g.IntN(3))
	}
	for range g.IntN(6) {
		name := pick(g, allProps...)
		n.Props[name] = g.prop(name)
	}
	return n
}

// lengthen adds to the lists, tables and such in a tree, so that they are
// longer than any screen.
func (g generator) lengthen(n *lua.Node) {
	for _, c := range n.Children {
		if c != nil {
			g.lengthen(c)
		}
	}
	if n.Text != "" && g.IntN(4) == 0 {
		n.Text = strings.Repeat(n.Text+"\n", 1+g.IntN(60))
	}
	if !slices.Contains([]string{"row", "col", "box", "table", "list"}, n.Kind) || g.IntN(3) == 0 {
		return
	}
	for range g.IntN(80) {
		item := g.leaf("text")
		if g.IntN(4) == 0 {
			item = g.leaf(pick(g, allKinds...))
		}
		if n.Kind == "table" {
			item = &lua.Node{Kind: "cells", Children: []*lua.Node{item, g.leaf("text")}}
		}
		n.Children = append(n.Children, item)
	}
	if g.IntN(2) == 0 {
		n.Props["selected"] = float64(g.IntN(len(n.Children) + 2))
	}
}

func (g generator) node(depth int) *lua.Node {
	n := g.leaf(pick(g, allKinds...))
	for _, name := range []string{"values", "keys", "pixels", "picture", "columns"} {
		if g.IntN(4) > 0 {
			n.Props[name] = g.prop(name)
		}
	}
	if depth > 0 {
		for range g.IntN(6) {
			n.Children = append(n.Children, g.node(depth-1))
		}
		if g.IntN(20) == 0 {
			n.Children = append(n.Children, nil)
		}
	}
	return n
}

package nodes

import (
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/stretchr/testify/require"
)

var theme = styles.CharmtonePantera()

// someTime is when the spinners in tests are drawn.
var someTime = time.Unix(1_800_000_000, 0)

// draw draws what a Lua expression evaluates to, in which ui is crush.ui.
func draw(t testing.TB, width, height int, source string) string {
	t.Helper()
	node := luatest.Node(t, width, height, "return "+source)
	out := newRenderer(&theme, someTime).render(node, width, height)
	requireContained(t, out, width, height)
	return out
}

func plain(t testing.TB, width, height int, source string) string {
	t.Helper()
	return ansi.Strip(draw(t, width, height, source))
}

type example struct {
	width, height int
	source        string
}

// Each element in the ways it can be used. The golden files show the source
// and what comes of it.
func TestElements(t *testing.T) {
	t.Parallel()
	const long = `"The quick brown fox jumps over the lazy dog"`
	const rows = `{ { "api", "running", "3m" }, { "web-frontend", "failed", "10m" }, { "worker", nil, "8s" } }`
	const patch = "diff --git a/a.txt b/a.txt\\nindex 1..2 100644\\n--- a/a.txt\\n+++ b/a.txt\\n@@ -8,2 +8,2 @@ x\\n one\\n-two\\n+2\\n" +
		"diff --git a/b.txt b/b.txt\\nnew file mode 100644\\n--- /dev/null\\n+++ b/b.txt\\n@@ -0,0 +1 @@\\n+new\\n"
	for name, examples := range map[string][]example{
		"text": {
			{20, 0, `ui.text(` + long + `)`},
			{20, 0, `ui.text(` + long + `, { wrap = false })`},
			{20, 0, `ui.text(` + long + `, { wrap = "start" })`},
			{20, 0, `ui.text(` + long + `, { wrap = "middle" })`},
			{20, 0, `ui.text(` + long + `, { height = 2 })`},
			{20, 0, `ui.text(` + long + `, { align = "center" })`},
			{20, 0, `ui.text(` + long + `, { align = "end", width = 12 })`},
			{20, 0, `ui.text { "Built in ", ui.text("3s", { bold = true }), ", ", { "never mind" } and nil, "twice as fast as before" }`},
			{12, 0, `ui.text("a well-known --flag, and averyveryverylongword")`},
			{12, 0, `ui.text("    indented text keeps its place")`},
			{12, 0, `ui.text("漢字とかなの長い文章、です。")`},
			{30, 0, `ui.text("tabs\tand\ttabs\nlines\n\nand one at the end\n")`},
			{30, 0, `ui.text(12.5)`},
			{30, 0, `{ "a view may be", nil, false, "a list", 3 }`},
		},
		"row": {
			{20, 0, `ui.row { "a", "b", "c" }`},
			{20, 0, `ui.row({ "a", "b", "c" }, { gap = 2 })`},
			{20, 0, `ui.row { "a", ui.spacer(), "b" }`},
			{20, 0, `ui.row { "a", "b", "c", justify = "between" }`},
			{20, 0, `ui.row { "a", "b", "c", justify = "center", gap = 1 }`},
			{20, 0, `ui.row { "a", "b", "c", justify = "end" }`},
			{20, 0, `ui.row { ui.box({ "1" }, { grow = 1 }), ui.box({ "2", "2" }, { grow = 2 }) }`},
			{20, 0, `ui.row { ui.box { "1", width = "50%" }, ui.box { "2", width = "50%" } }`},
			{20, 0, `ui.row { "id", ` + long + `, "3s", gap = 1 }`},
			{20, 0, `ui.row { ui.text(` + long + `, { wrap = false }), "3s", gap = 1 }`},
			{20, 0, `ui.row { "a", ui.col { "1", "2", "3" }, "b", align = "center" }`},
			{20, 0, `ui.row { "a", ui.col { "1", "2", "3" }, "b", align = "end" }`},
			{20, 0, `ui.row { "one", "two", "three", "four", "five", wrap = true, gap = 1 }`},
			{4, 0, `ui.row { "a", "b", "c", "d", "e", gap = 1 }`},
		},
		"col": {
			{20, 0, `ui.col { "a", "b", gap = 1 }`},
			{20, 0, `ui.col { "a", "longer", "c", align = "center" }`},
			{20, 0, `ui.col { "a", "longer", "c", align = "end" }`},
			{20, 0, `ui.col { ui.box { "half" , width = "50%" }, ui.box { "all" } }`},
			{20, 5, `ui.col { "header", ui.spacer(), "footer" }`},
			{20, 5, `ui.col { "header", ui.box({ "1", "2", "3", "4", "5" }, { grow = 1 }), "footer" }`},
			{20, 5, `ui.col { "header", ` + long + ` .. ` + long + `, "footer" }`},
			{20, 5, `ui.col { "a", "b", justify = "end", height = "100%" }`},
			{20, 3, `ui.col { "a", "b", "c", "d", gap = 1 }`},
		},
		"box": {
			{20, 0, `ui.box { "text" }`},
			{20, 0, `ui.box({ "text" }, { title = "Title", footer = "1 of 2" })`},
			{20, 0, `ui.box({ "text" }, { title = "Title", title_align = "center", border = "double" })`},
			{20, 0, `ui.box({ "text" }, { title = "Title", title_align = "end", border = "thick" })`},
			{20, 0, `ui.box({ "text" }, { title = "A title that is too long", border = "normal" })`},
			{20, 0, `ui.box({ "text" }, { border = "block" })`},
			{20, 0, `ui.box({ "text" }, { border = "hidden" })`},
			{20, 0, `ui.box({ "text" }, { border = "none" })`},
			{20, 0, `ui.box({ "text" }, { pad = 1, margin = { 0, 2 } })`},
			{20, 0, `ui.box { ui.box { ui.box { "nested" } } }`},
			{20, 0, `ui.box({ "text" }, { width = 10, height = 5, valign = "center", align = "center" })`},
			{20, 0, `ui.text("text", { border = "rounded" })`},
			{7, 0, `ui.box { ui.box { ui.box { "nested" } } }`},
			{2, 0, `ui.box { "text" }`},
		},
		"rule": {
			{20, 0, `ui.rule()`},
			{20, 0, `ui.rule("Files")`},
			{20, 0, `ui.rule { title = "Files", align = "center" }`},
			{20, 0, `ui.rule("Files", { align = "end" })`},
			{20, 0, `ui.rule("A title that is too long")`},
			{20, 0, `ui.row { "a", ui.rule(), "b", gap = 1 }`},
		},
		"markdown": {
			{40, 0, `ui.markdown("# Title\n\nSome *text* with [a link](https://charm.land).\n\n- one\n- two\n")`},
			{40, 0, `ui.box { ui.markdown("| a | b |\n|---|--:|\n| 1 | 2 |") }`},
			{40, 0, `ui.markdown("")`},
		},
		"code": {
			{30, 0, `ui.code("func main() {\n\tprintln(\"hello\", \"world\")\n}\n", { lang = "go" })`},
			{30, 0, `ui.code("func main() {\n\tprintln(\"hello\", \"world\")\n}\n", { lang = "go", line = 9 })`},
			{30, 0, `ui.code("\none two three four five six seven eight\n\nend", { line = 1, wrap = true })`},
			{30, 0, `ui.code("no such language", { lang = "klingon" })`},
		},
		"diff": {
			{40, 0, `ui.diff { old = "a\nb\nc\n", new = "a\nB\nc\n", path = "x.txt" }`},
			{70, 0, `ui.diff { old = "a\nb\nc\n", new = "a\nB\nc\n", path = "x.txt", layout = "split" }`},
			{40, 0, `ui.diff("` + patch + `")`},
			{40, 0, `ui.diff("not a diff")`},
			{40, 0, `ui.diff { old = "same", new = "same" }`},
		},
		"table": {
			{40, 0, `ui.table(` + rows + `)`},
			{40, 0, `ui.table(` + rows + `, { columns = { "Name", "Status", { "Age", align = "end" } } })`},
			{40, 0, `ui.table(` + rows + `, { columns = { "Name", { "Status", grow = 1 }, { title = "Age", width = 5 } } })`},
			{40, 0, `ui.table(` + rows + `, { columns = { "Name", "Status", "Age" }, border = "rounded" })`},
			{40, 0, `ui.table(` + rows + `, { columns = { "Name", "Status", "Age" }, border = "normal", width = 40 })`},
			{40, 0, `ui.table(` + rows + `, { columns = { "Name", "Status", "Age" }, selected = 2 })`},
			{20, 0, `ui.table(` + rows + `, { columns = { "Name", "Status", "Age" } })`},
			{20, 0, `ui.table(` + rows + `, { columns = { "Name", "Status", "Age" }, wrap = true })`},
			{30, 0, `ui.table { { "one", ui.col { "a", "b" } }, { ui.badge("x"), ui.progress(0.5) }, columns = { "k", "v" } }`},
			{30, 0, `ui.table({}, { columns = { "Name", "Status" } })`},
			{30, 0, `ui.table {}`},
			{30, 5, `(function() local r = {} for i = 1, 20 do r[i] = { i, "row " .. i } end return ui.table(r, { columns = { "#", "Name" }, selected = 12 }) end)()`},
		},
		"list": {
			{20, 0, `ui.list { "one", "a longer item that wraps", "three" }`},
			{20, 0, `ui.list({ "one", "two", "three" }, { bullet = "1.", selected = 2 })`},
			{20, 0, `ui.list({ "one", "two", nil, "four" }, { bullet = "->", gap = 1 })`},
			{20, 0, `ui.list({ "one", "two" }, { bullet = "" })`},
			{20, 0, `ui.list { "one", ui.list { "nested", "list" }, ui.box { "box" } }`},
			{20, 0, `(function() local l = {} for i = 1, 11 do l[i] = "item" end return ui.list(l, { bullet = "1)" }) end)()`},
			{20, 5, `(function() local l = {} for i = 1, 50 do l[i] = "item " .. i end return ui.list(l, { selected = 30 }) end)()`},
			{20, 0, `ui.list {}`},
		},
		"progress": {
			{20, 0, `ui.progress(0)`},
			{20, 0, `ui.progress(0.33)`},
			{20, 0, `ui.progress(1)`},
			{20, 0, `ui.progress(17)`},
			{20, 0, `ui.progress({ value = 0.5, label = "50%" })`},
			{20, 0, `ui.progress(0.5, { width = 10, gradient = true })`},
			{20, 0, `ui.row { "a", ui.progress(0.5), "b", gap = 1 }`},
			{5, 0, `ui.progress(0.5, { label = "a label that is too long" })`},
		},
		"sparkline": {
			{20, 0, `ui.sparkline { 0, 1, 2, 3, 4, 5, 6, 7, 8 }`},
			{20, 0, `ui.sparkline({ 0, 1, 2, 3, 4, 5, 6, 7, 8 }, { height = 3 })`},
			{5, 0, `ui.sparkline { 0, 1, 2, 3, 4, 5, 6, 7, 8 }`},
			{20, 0, `ui.sparkline { -2, -1, 0, 1, 2 }`},
			{20, 0, `ui.sparkline({ 2, 4, 6 }, { min = 0, max = 8 })`},
			{20, 0, `ui.sparkline { 3, 3, 3 }`},
			{20, 0, `ui.sparkline { 0, 0, 0 }`},
			{20, 0, `ui.sparkline {}`},
		},
		"spinner": {
			{20, 0, `ui.spinner()`},
			{20, 0, `ui.spinner("Working")`},
			{20, 0, `ui.spinner("Working", { size = 5 })`},
		},
		"badge": {
			{20, 0, `ui.badge("NEW")`},
			{20, 0, `ui.row { ui.badge("A"), ui.badge("B"), gap = 1 }`},
			{5, 0, `ui.badge("too long")`},
		},
		"keys": {
			{40, 0, `ui.keys { { "enter", "run" }, { "esc", "close" } }`},
			{17, 0, `ui.keys { { "enter", "run" }, { "esc", "close" } }`},
			{12, 0, `ui.keys { { "enter", "run" }, { "esc", "close" } }`},
			{5, 0, `ui.keys { { "enter", "run" }, { "esc", "close" } }`},
			{40, 0, `ui.keys {}`},
		},
		"gradient": {
			{20, 0, `ui.gradient("Crush")`},
			{20, 0, `ui.gradient(` + long + `, { from = "success", to = "error" })`},
		},
		"pixels": {
			{20, 0, `ui.pixels { { "red" and 1, 1, 1 }, { 1, nil, 1 }, { 1, 1, 1 } }`},
			{2, 0, `ui.pixels { { 1, 1, 1 }, { 1, 2, 1 } }`},
			{20, 0, `ui.pixels {}`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var b strings.Builder
			for _, e := range examples {
				size := fmt.Sprint(e.width)
				if e.height > 0 {
					size += fmt.Sprintf("x%d", e.height)
				}
				fmt.Fprintf(&b, "%s  -- %s\n%s\n\n", e.source, size, plain(t, e.width, e.height, e.source))
			}
			golden.RequireEqual(t, b.String())
		})
	}
}

// Colors, attributes and links, with the escape codes.
func TestStyles(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for _, source := range []string{
		`ui.text("plain")`,
		`ui.text("all of it", { fg = "primary", bg = "#102030", bold = true, italic = true, underline = true, strike = true, faint = true, reverse = true })`,
		`ui.col({ "inherits", ui.text("or not", { bold = false, fg = 3 }), ui.text("wide") }, { bold = true, fg = 212, bg = "charple" })`,
		`ui.box({ "in a box", ui.text("own color", { bg = "success", fg = "bg_base" }) }, { bg = "bg_less_visible", border_fg = "error", title = "Title" })`,
		`ui.text { "see ", ui.text("the docs", { link = "https://charm.land/a b?x=ü" }) }`,
		`ui.text("\27[31mred\27[1;44m bold on blue\27[m plain \27[38;5;200m200\27[38;2;1;2;3mrgb\27[5;8m\27[2J\27[10;10H.", { ansi = true })`,
		`ui.text("\27[31mred\27[m is not kept by itself")`,
		`ui.list({ "one", ui.text("two", { fg = "error" }) }, { selected = 2 })`,
		`ui.table({ { "a", "b" } }, { columns = { "A", { "B", fg = "success" } }, border = "rounded", selected = 1 })`,
		`ui.row { ui.badge("A"), ui.badge("B", { bg = "success" }), ui.badge("C", { bg = "#222222", bold = false }), ui.badge("D", { fg = "error" }) }`,
		`ui.progress(0.5, { gradient = { "#000000", "#ffffff" }, label = "50%", width = 9 })`,
		`ui.gradient("Crush\nCrushed", { from = "#000000", to = "#ffffff" })`,
		`ui.pixels { { "#ff0000", "#ff0000", "#ff0000", false }, { "#ff0000", "#00ff00", nil, "#0000ff" } }`,
		`ui.keys { { "enter", "run" }, { "esc", "close" } }`,
		`ui.rule("Title", { fg = "primary" })`,
		`ui.code("return 1", { lang = "go", line = 1 })`,
	} {
		fmt.Fprintf(&b, "%s\n%s\n\n", source, draw(t, 30, 0, source))
	}
	golden.RequireEqual(t, b.String())
}

// The names of the colors have to be written down in the lua package, which
// can't import the styles.
func TestThemeColorsAreThoseOfTheTheme(t *testing.T) {
	t.Parallel()
	var names []string
	for _, field := range styles.PaletteFields() {
		names = append(names, field.Name)
	}
	require.ElementsMatch(t, names, lua.ThemeColors)
}

// In a given height the parts that can't shrink stay, down to nothing.
func TestHeight(t *testing.T) {
	t.Parallel()
	const app = `ui.col { "header", ui.box({ ui.list { "1", "2", "3", "4", "5", "6" } }, { grow = 1 }), "footer" }`
	for height := 1; height <= 12; height++ {
		lines := strings.Split(plain(t, 20, height, app), "\n")
		require.Len(t, lines, height)
		require.Equal(t, "header", lines[0])
		if height >= 3 {
			require.Equal(t, "footer", lines[height-1])
		}
	}
	// Without anything that grows it is only as high as it has to be.
	require.Equal(t, "a\nb", plain(t, 20, 9, `{ "a", "b" }`))
	require.Equal(t, 9, strings.Count(plain(t, 20, 9, `ui.box({ "a" }, { grow = 1 })`), "\n")+1)
	require.Equal(t, 4, strings.Count(plain(t, 20, 8, `ui.box({ "a" }, { height = "50%" })`), "\n")+1)
}

// The screen adds up the widths of runes, which is not what most of Crush
// does. The right border must be in place for both.
func TestSnug(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`return ui.text(" N ", { bg = "primary" })`:                      " N ",
		`return ui.box("web")`:                                           "╭─────╮\n│ web │\n╰─────╯",
		`return ui.row { "a", ui.spacer(), ui.text("b", { grow = 1 }) }`: "ab",
		`return { ui.text("one", { bg = "info" }), "three" }`:            "one  \nthree",
		`return ui.text(("long"):rep(9), { bg = "info", wrap = false })`: "longlonglonglonglon…",
		`return ui.text("half", { bg = "info", width = "50%" })`:         "half      ",
	} {
		drawn := RenderSnug(&theme, luatest.Node(t, 20, 0, source), 20, 0)
		require.Equal(t, want, ansi.Strip(drawn), source)
	}
}

func TestWideCharacters(t *testing.T) {
	t.Parallel()
	out := plain(t, 20, 0, `ui.box { "plain", "⚠️ careful", "👨‍👩‍👧 👍🏽", "漢字かな", "한글 한", "नमस्ते", "1️⃣ ✔️ é", "🇩🇪" }`)
	for line := range strings.SplitSeq(out, "\n") {
		require.Equal(t, 20, ansi.StringWidthWc(line), "%q", line)
		require.LessOrEqual(t, ansi.StringWidth(line), 20, "%q", line)
	}
	require.Contains(t, out, "नमस्ते")
	require.Contains(t, out, "\ud55c", "composed, so that it is one character everywhere")
}

// Whatever a plugin hands to the functions, they return an error or something
// that can be drawn.
func TestOddValues(t *testing.T) {
	t.Parallel()
	// At load rather than in a view, which has less time.
	m := luatest.Load(t, `
		local ui = crush.ui
		local odd = { true, 0, -1, 0.5, 1e300, 0/0, 1/0, "", "x", "50%", "\0\27[31m\27[2J\255\r\t", ("long "):rep(1000),
			{}, { 1, "a", {} }, { { 1, 2 }, { "a", { "b" } } }, { [1000] = "far" }, { [1e9] = "too far" }, print, ui.text("node"), ui.row { "a", "b" } }
		local elements = { "text", "row", "col", "box", "spacer", "rule", "markdown", "code", "diff", "table", "list", "progress", "sparkline",
			"spinner", "badge", "keys", "gradient", "pixels", "image" }
		local options = { "gap", "justify", "title", "title_align", "footer", "ansi", "lang", "line", "old", "new", "path", "layout", "columns",
			"selected", "bullet", "value", "label", "gradient", "min", "max", "size", "from", "to" }
		local styles = { "fg", "bg", "bold", "link", "width", "height", "align", "valign", "pad", "margin", "border", "border_fg", "wrap", "grow" }
		drawn = {}
		local errors = {}
		local function try(name, ...)
			local ok, result = pcall(ui[name], ...)
			if ok then
				drawn[#drawn + 1] = result
			else
				assert(type(result) == "string" and result:find("crush.ui." .. name, 1, true), result)
				errors[#errors + 1] = result
			end
		end
		for _, name in ipairs(elements) do
			crush.sleep(0) -- Without a pause, this takes a slow machine longer than code may run.
			try(name)
			for _, value in ipairs(odd) do
				try(name, value)
				for _, option in ipairs(options) do try(name, "x", { [option] = value }) end
			end
		end
		for _, value in ipairs(odd) do
			for _, option in ipairs(styles) do try("box", "x", { [option] = value }) end
		end
		assert(#errors > 100 and #drawn > 100)`, nil)
	view, err := m.NewTestView("test", "drawn")
	require.NoError(t, err)
	for _, child := range view.Node(7, 3).Children {
		requireContained(t, Render(&theme, child, 7, 3), 7, 3)
	}
}

func TestBlock(t *testing.T) {
	// Themes of the user come before those of Crush.
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	fake := &luatest.Fake{}
	m := luatest.Load(t, `
		local n = 0
		crush.on("count.up", function() n = n + 1 end)
		function view(w, h) return crush.ui.text(n .. " in " .. w .. "x" .. h) end
	`, fake)
	view, err := m.NewTestView("test", "view")
	require.NoError(t, err)
	b := NewBlock(view, false)
	require.Empty(t, b.Render(&theme, 20, 5), "it must not wait for the plugin")
	shows := func(want string, width, height int) {
		t.Helper()
		require.Eventually(t, func() bool { return ansi.Strip(b.Render(&theme, width, height)) == want }, 30*time.Second, time.Millisecond)
	}
	shows("0 in 20x5", 20, 5)
	m.Emit(t.Context(), "count.up", "", nil)
	shows("1 in 20x5", 20, 5)
	shows("1 in 9x2", 9, 2)

	other, err := styles.LoadTheme("gruvbox-dark")
	require.NoError(t, err)
	before := b.Render(&theme, 9, 2)
	require.NotEqual(t, before, b.Render(&other, 9, 2))
	require.Equal(t, before, b.Render(&theme, 9, 2))

	shows("1 in\n4x0", 4, 0)
	b.Visible = 1
	shows("1 in", 4, 0)
	shows("1 in\n4x2", 4, 2)
}

// A spinner turns although the plugin does nothing, for as long as somebody
// looks.
func TestBlockAsksForTheNextFrame(t *testing.T) {
	t.Parallel()
	fake := &luatest.Fake{}
	m := luatest.Load(t, `view = crush.ui.row { crush.ui.spinner("Working") }`, fake)
	view, err := m.NewTestView("test", "view")
	require.NoError(t, err)
	b := NewBlock(view, false)
	frames := map[string]bool{}
	for range 3 {
		redraws := fake.Redraws()
		frames[b.Render(&theme, 20, 1)] = true
		require.Eventually(t, func() bool { return fake.Redraws() > redraws }, 30*time.Second, time.Millisecond)
	}
	require.Greater(t, len(frames), 1)

	require.Eventually(t, func() bool {
		redraws := fake.Redraws()
		time.Sleep(2 * spinnerFrame)
		return fake.Redraws() == redraws
	}, 30*time.Second, time.Millisecond, "it stops when nobody looks")
}

func TestImage(t *testing.T) {
	t.Parallel()
	img := image.NewNRGBA(image.Rect(0, 0, 80, 60))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	// The left half lets half of the background through.
	for y := range 60 {
		for x := range 40 {
			img.SetNRGBA(x, y, color.NRGBA{R: 0xff, A: 0x80})
		}
	}
	size := func(width, height int, props map[string]any) (int, int) {
		props["picture"] = img
		out := Render(&theme, &lua.Node{Kind: "image", Props: props}, width, height)
		requireContained(t, out, width, height)
		return lipgloss.Width(out), lipgloss.Height(out)
	}
	for _, tt := range []struct {
		width, height int
		props         map[string]any
		columns, rows int
	}{
		{100, 0, map[string]any{}, 53, 20},
		{30, 0, map[string]any{}, 30, 12},
		{100, 0, map[string]any{"width": 40.0}, 40, 15},
		{100, 0, map[string]any{"height": 10.0}, 27, 10},
		{100, 0, map[string]any{"width": 90.0}, 90, 34}, // Larger than it is.
		{100, 0, map[string]any{"width": 90.0, "height": 10.0}, 27, 10},
		{100, 6, map[string]any{}, 53, 6},
	} {
		columns, rows := size(tt.width, tt.height, tt.props)
		require.Equal(t, [2]int{tt.columns, tt.rows}, [2]int{columns, rows}, "%v", tt)
	}

	out := Render(&theme, &lua.Node{Kind: "image", Props: map[string]any{"picture": img, "width": 2.0, "bg": "#0000ff"}}, 2, 1)
	require.Equal(t, "\x1b[38;2;236;235;240;48;2;128;0;127m \x1b[48;2;255;255;255m \x1b[m", out)

	missing := &lua.Node{Kind: "image", Text: "logo.png: gone"}
	require.Equal(t, "logo.png: gone", ansi.Strip(Render(&theme, missing, 20, 0)))
}

// Some documents would take the renderers minutes. They show as they are, and
// leave time for what comes after them.
func TestTooMuch(t *testing.T) {
	t.Parallel()
	quotes := &lua.Node{Kind: "markdown", Text: strings.Repeat(">", 5_000) + " text"}
	bars := &lua.Node{Kind: "col"}
	for range 1_000 {
		bars.Children = append(bars.Children, &lua.Node{Kind: "sparkline", Props: map[string]any{"values": slices.Repeat([]float64{1}, 80), "height": 1e4}})
	}
	for name, node := range map[string]*lua.Node{
		"open links":      {Kind: "markdown", Text: strings.Repeat("[a](", 50_000)},
		"many blocks":     {Kind: "markdown", Text: strings.Repeat("```\na\n```\n", 5_000)},
		"long text":       {Kind: "text", Text: strings.Repeat("some words\n", 500_000)},
		"long code":       {Kind: "code", Text: strings.Repeat("\tx := 1\n", 500_000), Props: map[string]any{"lang": "go", "line": 1.0}},
		"unknown to code": {Kind: "code", Text: "x", Props: map[string]any{"lang": strings.Repeat("long ", 10_000)}},
		"long diff":       {Kind: "diff", Props: map[string]any{"old": strings.Repeat("a\n", 50_000), "new": strings.Repeat("b\n", 50_000), "path": "x.go"}},
		"high sparklines": bars,
	} {
		for _, height := range []int{0, 9} {
			start := time.Now()
			out := Render(&theme, &lua.Node{Kind: "col", Children: []*lua.Node{node, quotes, node, {Kind: "text", Text: "the end"}}}, 80, height)
			require.Less(t, time.Since(start), 30*time.Second, name)
			requireContained(t, out, 80, height)
			require.True(t, strings.HasSuffix(ansi.Strip(out), "\nthe end"), name)
			require.NotEmpty(t, strings.TrimSpace(strings.Split(ansi.Strip(out), "\n")[0]), name)

			// By itself it has all of the height, and here no time at all.
			r := newRenderer(&theme, someTime)
			r.rich = 0
			requireContained(t, r.render(node, 80, height), 80, height)
		}
	}
	// What is not shown does not count.
	node := &lua.Node{Kind: "code", Text: strings.Repeat("return 1\n", 50_000), Props: map[string]any{"lang": "go"}}
	require.Greater(t, strings.Count(Render(&theme, node, 80, 5), "\x1b[38"), 5, "the first lines are highlighted")
}

// However much a plugin has to show, the UI only spends time on what can be
// seen. The budget counts the nodes and characters that were looked at.
func TestLongContentIsFast(t *testing.T) {
	t.Parallel()
	text := func(format string, args ...any) *lua.Node {
		return &lua.Node{Kind: "text", Text: fmt.Sprintf(format, args...)}
	}
	var items, rows []*lua.Node
	for i := range 10_000 {
		items = append(items, text("item %d", i))
		rows = append(rows, &lua.Node{Kind: "cells", Children: []*lua.Node{text("row %d", i), text("%d", i*7)}})
	}
	selected := map[string]any{"selected": 9_000.0}
	log := strings.Repeat("some words that go on and on\n", 10_000)
	for name, tt := range map[string]struct {
		node *lua.Node
		// open and fixed are in the drawing if its height is open or not.
		open, fixed string
	}{
		"list":           {&lua.Node{Kind: "list", Children: items}, "• item 0", "• item 0"},
		"selected item":  {&lua.Node{Kind: "list", Children: items, Props: selected}, " • item 0", " • item 8999"},
		"table":          {&lua.Node{Kind: "table", Children: rows}, "row 0     0", "row 0     0"},
		"selected row":   {&lua.Node{Kind: "table", Children: rows, Props: selected}, " row 0     0", " row 8999  62993"},
		"col":            {&lua.Node{Kind: "col", Children: items}, "item 0", "item 0"},
		"text":           {text("%s", log), "some words", "some words"},
		"code":           {&lua.Node{Kind: "code", Text: strings.Repeat("\treturn 1\n", 10_000), Props: map[string]any{"lang": "go"}}, "return 1", "return 1"},
		"next to a list": {&lua.Node{Kind: "row", Children: []*lua.Node{{Kind: "list", Children: items}, text("side")}}, "• item 0   side", "• item 0   side"},
	} {
		for _, height := range []int{0, 20} {
			want := tt.open
			if height > 0 {
				want = tt.fixed
			}
			r := newRenderer(&theme, someTime)
			r.visible = 20 - height
			out := ansi.Strip(r.render(tt.node, 40, height))
			require.Contains(t, out, want, name)
			require.Equal(t, 20, strings.Count(out, "\n")+1, name)
			require.Less(t, maxWork-r.budget, 5_000, name)
			require.Less(t, maxRich-r.rich, 2_000, name)
		}
	}
}

func BenchmarkRender(b *testing.B) {
	for name, source := range map[string]string{
		"panel": `ui.box({
			ui.row { ui.text("Deploys", { bold = true }), ui.spacer(), ui.text("3 running", { fg = "fg_subtle" }) },
			ui.table({ { "api", "running", "3m" }, { "web", "failed", "10m" }, { "worker", "running", "8s" } },
				{ columns = { "Name", { "Status", fg = "success" }, { "Age", align = "end" } }, selected = 2 }),
			ui.list { "one", "a longer item that goes on in the next line", "three" },
			ui.row { "Build", ui.progress(0.42, { gradient = true }), "42%", gap = 1 },
			ui.keys { { "enter", "run" }, { "esc", "close" } },
			gap = 1,
		}, { title = "Services", footer = "3 of 3" })`,
		"markdown": "ui.markdown(\"# Title\\n\\nSome *text* with `code`.\\n\\n- one\\n- two\\n\")",
		"list":     `(function() local l = {} for i = 1, 1000 do l[i] = "item " .. i end return ui.list(l, { selected = 500 }) end)()`,
	} {
		b.Run(name, func(b *testing.B) {
			node := luatest.Node(b, 60, 40, "return "+source)
			b.ReportAllocs()
			for b.Loop() {
				Render(&theme, node, 60, 40)
			}
		})
	}
}

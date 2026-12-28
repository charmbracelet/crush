package lua_test

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

func TestElementsKeepWhatTheyAreGiven(t *testing.T) {
	t.Parallel()
	text := func(s string) *lua.Node { return &lua.Node{Kind: "text", Text: s} }
	type props = map[string]any
	for source, want := range map[string]*lua.Node{
		// Content and options in one table or in two.
		`ui.col { "a", "b", gap = 1 }`:      {Kind: "col", Children: []*lua.Node{text("a"), text("b")}, Props: props{"gap": 1.0}},
		`ui.col({ "a", "b" }, { gap = 1 })`: {Kind: "col", Children: []*lua.Node{text("a"), text("b")}, Props: props{"gap": 1.0}},
		`ui.spacer()`:                       {Kind: "spacer"},
		`ui.spacer { grow = true }`:         {Kind: "spacer", Props: props{"grow": 1.0}},

		// False leaves an option out, so that `cond and value` works.
		`ui.text("a", { fg = false, title = nil, bold = false })`: {Kind: "text", Text: "a", Props: props{"bold": false}},
		`ui.text(false)`: {Kind: "text"},

		// Sizes that make no sense are small or large ones.
		`ui.text("a", { width = -5, height = 1e300, pad = 0/0 })`: {Kind: "text", Text: "a", Props: props{"width": 0.0, "height": 10_000.0, "pad": [4]int{}}},
		`ui.text("a", { width = "50%", margin = { 1, 2, 3 } })`:   {Kind: "text", Text: "a", Props: props{"width": "50%", "margin": [4]int{1, 2, 3, 2}}},
		`ui.text("a", { fg = 200, bg = "Charple" })`:              {Kind: "text", Text: "a", Props: props{"fg": "200", "bg": "Charple"}},

		`ui.text { "a ", ui.text("b", { bold = true }), 3 }`: {Kind: "text", Children: []*lua.Node{text("a "), {Kind: "text", Text: "b", Props: props{"bold": true}}, text("3")}},
		`ui.box({ "a" }, { title = { "b", ui.text("c") } })`: {Kind: "box", Text: "a", Props: props{"title": &lua.Node{Kind: "text", Children: []*lua.Node{text("b"), text("c")}}}},
		`ui.box({ "a" }, { title = { "b", fg = "error" } })`: {Kind: "box", Text: "a", Props: props{"title": &lua.Node{Kind: "text", Text: "b", Props: props{"fg": "error"}}}},
		`ui.rule("a")`:            {Kind: "rule", Props: props{"title": text("a")}},
		`ui.rule { title = "a" }`: {Kind: "rule", Props: props{"title": text("a")}},
		`ui.progress(0.5)`:        {Kind: "progress", Props: props{"value": 0.5}},
		`ui.progress { value = 0.5, gradient = true }`: {Kind: "progress", Props: props{"value": 0.5, "gradient": []string{}}},
		`ui.sparkline { 1, 2.5, nil, 0/0 }`:            {Kind: "sparkline", Props: props{"values": []float64{1, 2.5, 0}}},
		`ui.table({}, { columns = { "A", 1 > 2 and "B", "C" } })`: {Kind: "table", Props: props{"columns": []*lua.Node{
			{Kind: "column", Props: props{"title": text("A")}}, {Kind: "column"}, {Kind: "column", Props: props{"title": text("C")}},
		}}},
		`ui.keys { { "enter", "run" }, false }`:                            {Kind: "keys", Props: props{"keys": [][2]string{{"enter", "run"}}}},
		`ui.pixels { { "red" and 1, nil, "#fff" }, false, { "primary" } }`: {Kind: "pixels", Props: props{"pixels": [][]string{{"1", "", "#fff"}, nil, {"primary"}}}},
		`ui.list { ui.text "a" }`:                                          {Kind: "list", Children: []*lua.Node{text("a")}},
		`ui.table({ { "a", nil, "c" }, { "d" }, false }, { columns = { "A", { "B", align = "end" } }, selected = 1 })`: {
			Kind: "table",
			Children: []*lua.Node{
				{Kind: "cells", Children: []*lua.Node{text("a"), text(""), text("c")}},
				{Kind: "cells", Children: []*lua.Node{text("d")}},
			},
			Props: props{"selected": 1.0, "columns": []*lua.Node{
				{Kind: "column", Props: props{"title": text("A")}},
				{Kind: "column", Props: props{"title": text("B"), "align": "end"}},
			}},
		},

		// A node is a table that a plugin can go on filling.
		`(function() local c = ui.col { gap = 1 } for i = 1, 2 do c[#c + 1] = "x" end c.gap = 2 return c end)()`: {
			Kind: "col", Children: []*lua.Node{text("x"), text("x")}, Props: props{"gap": 2.0},
		},
	} {
		require.Equal(t, want, luatest.Node(t, 10, 10, "return "+source), source)
	}
}

func TestElementErrors(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`ui.text("x", { colour = "red" })`:                             `test.lua:1: crush.ui.text: there is no option "colour"; the options are align, ansi, bg, bold, border, border_fg, faint, fg,`,
		`ui.box("x", { boder = "red" })`:                               `there is no option "boder" (did you mean "border"?)`,
		`ui.col { [0] = "x" }`:                                         `there is no option "0"`,
		`ui.text("x", { fg = "prmary" })`:                              `crush.ui.text: fg must be a color, not "prmary" (did you mean "primary"?); colors are "#ff8800", ANSI numbers`,
		`ui.text("x", { bg = "#12345" })`:                              `bg must be a color, not "#12345"`,
		`ui.text("x", { bg = 256 })`:                                   `bg must be a color, not 256`,
		`ui.text("x", { bold = "yes" })`:                               `bold must be true or false, not "yes"`,
		`ui.box("x", { border = "round" })`:                            `border must be "rounded", "normal", "thick", "double", "block", "hidden" or "none", not "round"`,
		`ui.text("x", { width = "wide" })`:                             `width must be a number of cells or a percentage such as "50%", not "wide"`,
		`ui.text("x", { pad = { 1, 2, 3, 4, 5 } })`:                    `pad must be a number of cells, { vertical, horizontal } or { top, right, bottom, left }, not a table`,
		`ui.text("x", { wrap = "maybe" })`:                             `wrap must be true, false, "start", "middle" or "end", not "maybe"`,
		`ui.box("x", { title = ui.row {} })`:                           `title must be a string or a crush.ui.text, not a crush.ui.row`,
		`ui.text { "x", ui.badge("y") }`:                               `item 2 must be a string or a crush.ui.text, not a crush.ui.badge; crush.ui.row puts elements next to each other`,
		`ui.row(ui.text("a"), ui.text("b"))`:                           `crush.ui.row: what comes after the content must be a table of options, not a crush.ui.text; to show several things, put them in a table: crush.ui.row { a, b }`,
		`ui.row("a", "b")`:                                             `what comes after the content must be a table of options, not "b"`,
		`ui.row({ "a" }, { "b" })`:                                     `what comes after the content must be a table of options, not a list`,
		`ui.box("x", { title = { "a", {} } })`:                         `crush.ui.box: title item 2 must be a string or a crush.ui.text, not a table`,
		`ui.row("a", {}, "c")`:                                         `crush.ui.row takes its content and a table of options`,
		`ui.row { print }`:                                             `crush.ui.row: a view shows strings and what crush.ui returns, not a function`,
		`ui.row { { { print } } }`:                                     `not a function`,
		`ui.spacer("x")`:                                               `it has no content, so "x" has no place in it`,
		`ui.markdown { "a", "b" }`:                                     `it takes one thing to show, not 2`,
		`ui.code(print)`:                                               `crush.ui.code: its content must be a string, not a function`,
		`ui.table { "a" }`:                                             `crush.ui.table: row 1 must be a table of cells, not "a"`,
		`ui.table({}, { columns = { { widht = 1 } } })`:                `test.lua:1: a column of crush.ui.table: there is no option "widht" (did you mean "width"?)`,
		`ui.table({}, { columns = { "a", 2 == 2 } })`:                  `columns must be titles or tables, but column 2 is a boolean`,
		`ui.keys { { "enter" } }`:                                      `item 1 must be two strings, a key and what it does, such as { "enter", "run" }`,
		`ui.keys { "enter" }`:                                          `item 1 must be a key and what it does`,
		`ui.sparkline { 1, "x" }`:                                      `item 2 must be a number, not "x"`,
		`ui.progress("half")`:                                          `its content must be a number, not "half"`,
		`ui.progress(1, { gradient = { "primary" } })`:                 `gradient must be true or a table of two or more colors`,
		`ui.progress(1, { gradient = { "primary", "nope" } })`:         `gradient color 2 must be a color, not "nope"`,
		`ui.pixels { { "primary" }, { "x", "y" } }`:                    `pixel 1 of row 2 must be a color, not "x"`,
		`ui.pixels { "primary" }`:                                      `row 1 must be a table of colors, not "primary"`,
		`ui.col { [1e9] = "x" }`:                                       `a list has room for 100000 items`,
		`(function() local t = {} t[1] = t return ui.col { t } end)()`: `nests too deeply or contains itself`,
		`ui.text("x", { fg = ("long"):rep(100) })`:                     `fg must be a color, not a long string`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": "local ui = crush.ui local _ = " + source}, lua.Options{}, nil)
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
	}
}

// A node that was changed after it was made is checked when it is shown.
func TestChangedNodesAreCheckedToo(t *testing.T) {
	t.Parallel()
	m, _ := load(t, "")
	for source, want := range map[string]string{
		`(function() local n = crush.ui.text("x") n.fg = "nope" return crush.ui.row { crush.ui.col { n } } end)()`: `crush.ui.text: fg must be a color, not "nope"`,
		`(function() local n = crush.ui.col {} n[1] = n return n end)()`:                                           `nests too deeply or contains itself`,
		`{ __node = "window" }`: `there is no crush.ui.window`,
	} {
		_, err := m.NewTestView("test", source)
		require.ErrorContains(t, err, want, source)
	}
}

var someTime = time.Unix(1_700_000_000, 0)

func TestImages(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	save := func(name string, width, height int) {
		img := image.NewNRGBA(image.Rect(0, 0, width, height))
		img.Set(0, 0, color.White)
		file, err := os.Create(filepath.Join(dir, name))
		require.NoError(t, err)
		require.NoError(t, png.Encode(file, img))
		require.NoError(t, file.Close())
	}
	save("small.png", 4, 3)
	save("large.png", 2048, 1024)
	write(t, filepath.Join(dir, "text.png"), "not a picture")

	m := luatest.LoadFiles(t, map[string]string{"test.lua": ""}, lua.Options{WorkingDir: dir}, nil)
	show := func(source string) *lua.Node {
		view, err := m.NewTestView("test", source)
		require.NoError(t, err, source)
		return view.Node(10, 10)
	}
	size := func(n *lua.Node) image.Point { return n.Props["picture"].(image.Image).Bounds().Size() }

	small := show(`crush.ui.image("small.png", { width = 10 })`)
	require.Equal(t, image.Pt(4, 3), size(small))
	require.Equal(t, 10.0, small.Props["width"])
	require.Equal(t, image.Pt(512, 256), size(show(`crush.ui.image(crush.cwd .. "/large.png")`)))
	require.True(t, small.Equal(show(`crush.ui.image("small.png", { width = 10 })`)), "reading it again would draw it again")

	save("small.png", 5, 5)
	require.NoError(t, os.Chtimes(filepath.Join(dir, "small.png"), someTime, someTime))
	require.Equal(t, image.Pt(5, 5), size(show(`crush.ui.image("small.png")`)), "the file has changed")

	require.Equal(t, "text.png: not an image that Crush can read", show(`crush.ui.image("text.png")`).Text)
	require.Contains(t, show(`crush.ui.image("missing.png")`).Text, "missing.png: ")
	require.Contains(t, show(`crush.ui.image(".")`).Text, "not a file")
}

package lua_test

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// panelShows waits for a view to show a text.
func panelShows(t *testing.T, view *lua.View, want string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *collect) {
		node := view.Node(20, 0)
		require.NotNil(c, node)
		require.Equal(c, want, node.Text)
	}, 30*time.Second, time.Millisecond)
}

func TestPanels(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local ui = crush.ui
		local last = ui.panel("top", { order = 2, view = "last", title = "  A\27[31m title\nof two lines ", height = 3.7, border = true })
		ui.panel("top", "first")
		ui.panel("sidebar", { view = { "a", "b" }, after = "lsp", max_height = 1e9, min_width = 100, min_height = 20 })
		ui.panel("status", { view = ui.text("x"), align = "right", order = 3 })
		ui.panel("overlay", { view = "over", x = 0, y = -2, width = 30, order = 4 })
		ui.panel("overlay", { view = "over", anchor = "bottom", x = 1, order = 5 })
		crush.on("panel.set", function(ev) if ev.colon then last:set(ev.view) else last.set(ev.view) end end)
		crush.on("panel.remove", function() last.remove() end)
	`)
	panels := m.Panels()
	require.Len(t, panels, 6)

	require.Equal(t, "first", panels[0].View.Node(9, 0).Text)
	require.Equal(t, "files", panels[0].Before)
	require.Equal(t, lua.RegionSidebar, panels[1].Region)
	require.Equal(t, []any{"", "lsp", 10000, 100, 20},
		[]any{panels[1].Before, panels[1].After, panels[1].MaxHeight, panels[1].MinWidth, panels[1].MinHeight})
	require.Len(t, panels[1].View.Node(9, 0).Children, 2)
	require.Equal(t, []any{"A title of two lines", 3, true}, []any{panels[2].Title, panels[2].Height, panels[2].Border})
	require.True(t, panels[3].Right)
	require.Equal(t, []any{"top_left", 0, -2, 30}, []any{panels[4].Anchor, panels[4].X, panels[4].Y, panels[4].Width})
	require.Equal(t, []any{"bottom", 1, 0}, []any{panels[5].Anchor, panels[5].X, panels[5].Width})

	last := panels[2]
	panelShows(t, last.View, "last")
	m.Emit(t.Context(), "panel.set", "", lua.Event{"view": "changed"})
	panelShows(t, last.View, "changed")
	m.Emit(t.Context(), "panel.set", "", lua.Event{"view": "again", "colon": true})
	panelShows(t, last.View, "again")
	m.Emit(t.Context(), "panel.set", "", lua.Event{})
	require.Nil(t, last.View.Node(20, 0), "nothing to show")

	m.Emit(t.Context(), "panel.remove", "", lua.Event{})
	m.Emit(t.Context(), "panel.remove", "", lua.Event{})
	require.Len(t, m.Panels(), 5)
	m.Close()
	require.Empty(t, m.Panels(), "panels go away with their plugin")
}

func TestPanelClick(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.ui.panel("top", { view = "x", on_click = function(x, y, button)
			if button == "right" then error("not that one") end
			crush.notify(x .. "," .. y .. " " .. button)
		end })
		crush.ui.panel("bottom", "x")
	`)
	panels := m.Panels()
	require.True(t, panels[0].Click(3, 1, "left"))
	require.True(t, panels[0].Click(1, 1, "right"))
	require.False(t, panels[1].Click(1, 1, "left"), "it doesn't want clicks")
	ui.WaitMessages(t, "3,1 left", "test: the top panel's on_click failed: test.lua:3: not that one")
}

func TestHide(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local hidden = crush.ui.hide { "logo", "sidebar.files" }
		crush.ui.hide("logo")
		crush.on("hide.sidebar", function() crush.ui.hide("sidebar") end)
		crush.on("show.sidebar", function() crush.ui.show { "sidebar", "help" } end)
		crush.on("hide.nothing", function() hidden.remove() end)
	`)
	hidden := func(part string) bool { return m.Hidden().Has(part) }
	for part, want := range map[string]bool{
		"logo": true, "landing.logo": true, "sidebar.logo": true, "header.logo": true, "sidebar.files": true,
		"sidebar": false, "sidebar.lsp": false, "header": false, "help": false,
	} {
		require.Equal(t, want, hidden(part), part)
	}
	m.Emit(t.Context(), "hide.sidebar", "", lua.Event{})
	require.True(t, hidden("sidebar"))
	require.True(t, hidden("sidebar.lsp"), "a part goes with the whole")
	m.Emit(t.Context(), "show.sidebar", "", lua.Event{})
	require.False(t, hidden("sidebar.lsp"))
	require.True(t, hidden("sidebar.files"), "hidden by itself")
	m.Emit(t.Context(), "hide.nothing", "", lua.Event{})
	require.Empty(t, m.Hidden())
}

func TestHiddenPartsOfOtherPlugins(t *testing.T) {
	t.Parallel()
	m := luatest.LoadFiles(t, map[string]string{
		"a.lua": `crush.ui.hide("help")`,
		"b.lua": `crush.ui.hide("pills") crush.on("show.all", function() crush.ui.show { "help", "pills" } end)`,
	}, lua.Options{}, nil)
	m.Emit(t.Context(), "show.all", "", lua.Event{})
	require.Equal(t, lua.HiddenParts{"help": true}, m.Hidden(), "a plugin only shows again what it hid itself")
}

func TestWorking(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local ui = crush.ui
		local mood = "Thinking"
		crush.on("working.frames", function() ui.working { frames = { "-", ui.text("|", { fg = "accent" }) }, interval = 0.25 } end)
		crush.on("working.text", function() handle = ui.working { text = function(s) return mood .. " " .. s end } end)
		crush.on("working.mood", function(ev) mood = ev.mood end)
		crush.on("working.still", function() ui.working(false) end)
		crush.on("working.remove", function() handle.remove() end)
		crush.on("working.reset", function() ui.working() end)
	`)
	emit := func(name string, fields lua.Event) { m.Emit(t.Context(), "working."+name, "", fields) }
	require.Equal(t, lua.Working{}, m.Working())

	emit("frames", nil)
	w := m.Working()
	require.Len(t, w.Frames, 2)
	require.Equal(t, "accent", w.Frames[1].Str("fg"))
	require.Equal(t, 250*time.Millisecond, w.Interval)
	require.False(t, w.HasText())

	emit("text", nil)
	w = m.Working()
	require.Nil(t, w.Frames, "it replaces what the plugin set before")
	says := func(want string, seconds int) {
		t.Helper()
		require.EventuallyWithT(t, func(c *collect) {
			node := w.Text(seconds)
			require.NotNil(c, node)
			require.Equal(c, want, node.Text)
		}, 30*time.Second, time.Millisecond)
	}
	says("Thinking 0", 0)
	says("Thinking 7", 7)
	emit("mood", lua.Event{"mood": "Dreaming"})
	says("Dreaming 7", 7)
	emit("remove", nil)
	require.False(t, m.Working().HasText())

	emit("still", nil)
	require.NotNil(t, m.Working().Frames)
	require.Empty(t, m.Working().Frames)
	emit("reset", nil)
	require.Equal(t, lua.Working{}, m.Working())
}

// Plugins that change different things don't get in each other's way, and of
// two that change the same one the last wins until it goes.
func TestScreenSettingsOfSeveralPlugins(t *testing.T) {
	t.Parallel()
	m := luatest.LoadFiles(t, map[string]string{
		"a.lua": `crush.ui.working { frames = { "a" }, text = "from a" } crush.ui.placeholder { ready = "a", working = "a" }`,
		"b.lua": `crush.ui.working { text = "from b" }
			local texts = crush.ui.placeholder { ready = { "b1", "b\n2" } }
			crush.on("b.stop", function() crush.ui.working() texts.remove() end)`,
	}, lua.Options{}, nil)
	require.Equal(t, "a", m.Working().Frames[0].Text)
	require.Equal(t, "from b", m.Working().Text(1).Text)
	require.Equal(t, lua.Placeholders{Ready: []string{"b1", "b 2"}, Working: []string{"a"}}, m.Placeholders())
	m.Emit(t.Context(), "b.stop", "", lua.Event{})
	require.Equal(t, "from a", m.Working().Text(1).Text)
	require.Equal(t, lua.Placeholders{Ready: []string{"a"}, Working: []string{"a"}}, m.Placeholders())
}

func TestScreenWithoutAUI(t *testing.T) {
	t.Parallel()
	source := `
		local panel = crush.ui.panel("top", function() error("nobody looks") end)
		panel.set("text")
		panel.remove()
		crush.ui.hide("logo").remove()
		crush.ui.show("logo")
		crush.ui.working(false)
		crush.ui.placeholder { ready = "x" }`
	for _, fake := range []*luatest.Fake{nil, {NoUI: true}, {}} {
		luatest.Load(t, source+"\ncrush.on('start', function() "+source+" end)", fake)
	}
	var none *lua.Manager
	require.Empty(t, none.Panels())
	require.False(t, none.Hidden().Has("logo"))
	require.Equal(t, lua.Working{}, none.Working())
	require.Equal(t, lua.Placeholders{}, none.Placeholders())
}

func TestScreenErrorsNameWhatIsWrong(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.ui.panel("topp", "x")`:                                            `there is no region "topp" (did you mean "top"?); the regions are top, bottom, above_editor,`,
		`crush.ui.panel()`:                                                       `string expected, got nil`,
		`crush.ui.panel("top", true)`:                                            `not a boolean`,
		`crush.ui.panel("top", { view = "x", heigth = 3 })`:                      `unknown field "heigth"; the fields are border, height, max_height,`,
		`crush.ui.panel("top", { view = "x", height = -3 })`:                     `height must be 0 or more, not -3`,
		`crush.ui.panel("top", { view = "x", max_height = 0/0 })`:                `max_height must be 0 or more, not NaN`,
		`crush.ui.panel("top", { view = "x", height = "3" })`:                    `height must be a number, not a string`,
		`crush.ui.panel("top", { view = "x", anchor = "left" })`:                 `unknown field "anchor"`,
		`crush.ui.panel("status", { view = "x", title = "x" })`:                  `unknown field "title"; the fields are align, min_height,`,
		`crush.ui.panel("status", { view = "x", align = "middle" })`:             `align can't be "middle"; it is one of left and right`,
		`crush.ui.panel("overlay", { view = "x", with = 3 })`:                    `unknown field "with"; the fields are anchor, border, height, max_height, min_height, min_width, on_click, order, title, view, width, x and y`,
		`crush.ui.panel("overlay", { view = "x", anchor = "top right" })`:        `anchor can't be "top right" (did you mean "top_right"?)`,
		`crush.ui.panel("sidebar", { view = "x", after = "file" })`:              `after can't be "file" (did you mean "files"?); it is one of session, path,`,
		`crush.ui.panel("sidebar", { view = "x", after = "lsp", before="lsp" })`: `a panel goes before a section or after one, not both`,
		`crush.ui.panel("top", "x").set(io.stdin)`:                               `not userdata`,
		`for i = 1, 51 do crush.ui.panel("top", "x") end`:                        `this plugin has 50 panels already; to change one, keep what crush.ui.panel returned`,
		`crush.ui.hide("sidebar.file")`:                                          `there is no part "sidebar.file" (did you mean "sidebar.files"?); the parts are editor.icon, header,`,
		`crush.ui.hide()`:                                                        `expected a part of the screen: editor.icon,`,
		`crush.ui.show { "logo", 3 }`:                                            `item 2 is a number`,
		`crush.ui.working("x")`:                                                  `expected options, false for no animation, or nothing for Crush's own, not a string`,
		`crush.ui.working(true)`:                                                 `expected options, false for no animation, or nothing for Crush's own`,
		`crush.ui.working {}`:                                                    `there is nothing to change; give it frames, text or both`,
		`crush.ui.working { frames = "-" }`:                                      `frames must be a list, not a string`,
		`crush.ui.working { frames = { "-", print } }`:                           `frames: a view shows strings and what crush.ui returns, not a function`,
		`crush.ui.working { frames = { "-" }, interval = 0 }`:                    `interval must be more than 0 seconds, not 0`,
		`crush.ui.working { text = true }`:                                       `text: a view shows strings`,
		`crush.ui.working { txt = "x" }`:                                         `unknown field "txt"; the fields are frames, interval and text`,
		`crush.ui.placeholder("x")`:                                              `table expected, got string`,
		`crush.ui.placeholder { ready = { 1 } }`:                                 `ready: expected a list of strings, but item 1 is a number`,
		`crush.ui.placeholder { redy = "x" }`:                                    `unknown field "redy"; the fields are ready and working`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, nil)
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
		require.Empty(t, m.Panels(), "nothing is left of a plugin that failed: %s", source)
	}
}

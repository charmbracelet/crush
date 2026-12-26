package lua_test

import (
	"testing"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

func keys(shortcuts []lua.Shortcut) []string {
	list := make([]string, len(shortcuts))
	for i, s := range shortcuts {
		list[i] = s.Key
	}
	return list
}

// Keys are kept as Bubble Tea reports them, however they were written.
func TestKeySpelling(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]string{
		"ctrl+shift+d":   "ctrl+shift+d",
		"Shift+Ctrl+D":   "ctrl+shift+d",
		"alt+X":          "alt+x",
		"F5":             "f5",
		"f63":            "f63",
		"ctrl++":         "ctrl++",
		"ctrl+space":     "ctrl+space",
		"shift+tab":      "shift+tab",
		"super+pgup":     "super+pgup",
		"alt+ö":          "alt+ö",
		"mediaplaypause": "mediaplaypause",
		" ctrl+x  d ":    "ctrl+x d",
		"ctrl+x shift+d": "ctrl+x D",
		"ctrl+x space":   "ctrl+x space",
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": "crush.key([[" + key + "]], print)"}, lua.Options{}, nil)
		require.NoError(t, m.Plugins()[0].Err, key)
		require.Equal(t, []string{want}, keys(m.Shortcuts()), key)
	}
}

func TestBadKeys(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.key("", print)`:               `the key is empty; write one such as "ctrl+shift+d", "alt+x" or "f5"`,
		`crush.key("x", print)`:              `"x" could no longer be typed if it were a shortcut; add a modifier, as in "ctrl+x" or "alt+x"`,
		`crush.key("X", print)`:              `as in "ctrl+x"`,
		`crush.key("shift+x", print)`:        `could no longer be typed`,
		`crush.key("/", print)`:              `could no longer be typed`,
		`crush.key("space", print)`:          `could no longer be typed`,
		`crush.key("shift+space", print)`:    `could no longer be typed`,
		`crush.key("+", print)`:              `could no longer be typed`,
		`crush.key("ctl+x", print)`:          `"ctl" in "ctl+x" is not a modifier (did you mean "ctrl"?); those are ctrl, alt, shift, meta, hyper and super`,
		`crush.key("ctrl+pageup", print)`:    `there is no key "pageup" (did you mean "pgup"?); a key is a character or one of enter, tab, esc`,
		`crush.key("ctrl+", print)`:          `there is no key ""`,
		`crush.key("ctrl", print)`:           `there is no key "ctrl"`,
		`crush.key("ctrl+\255", print)`:      `there is no key`,
		`crush.key("f64", print)`:            `there is no key "f64"`,
		`crush.key("ctrl+x shift+1", print)`: `what "shift+1" types depends on the keyboard`,
		`crush.key("ctrl+c", print)`:         `ctrl+c always quits; plugins can have any key but ctrl+c, enter and esc`,
		`crush.key("Enter", print)`:          `enter always sends the prompt`,
		`crush.key("esc", print)`:            `esc always cancels`,
		`crush.key("ctrl+x esc", print)`:     `esc always cancels`,
		`crush.key("f5")`:                    `expected a function or a table with run`,
		`crush.key("f5", { desc = "" })`:     `unknown field "desc"; the fields are description, run and when`,
		`crush.key("f5", {})`:                `run is missing`,

		`crush.keys.comands = "f5"`:         `there is no action "comands" in crush.keys (did you mean "commands"?); the actions are add_image, `,
		`crush.keys[1] = "f5"`:              `there is no action "1"`,
		`local a = crush.keys.nope`:         `there is no action "nope"`,
		`local a = crush.keys.commands`:     `do this in crush.on("start"`,
		`crush.keys()`:                      `do this in crush.on("start"`,
		`crush.keys.commands = true`:        `crush.keys.commands: expected a key, a list of keys, or false for none`,
		`crush.keys.commands = 1`:           `crush.keys.commands: expected a string or a list of strings, got a number`,
		`crush.keys.commands = { "f5", 1 }`: `item 2 is a number`,
		`crush.keys.commands = "ctrl+x k"`:  `there is no key "x k"`,
		`crush.keys.commands = "k"`:         `"k" could no longer be typed; add a modifier, as in "ctrl+k"`,
		`crush.keys.commands = "ctrl+c"`:    `ctrl+c always quits`,
		`crush.keys.commands = "enter"`:     `enter always sends the prompt`,
		`crush.keys.expand = "esc"`:         `esc always cancels`,
		`crush.keys.quit = false`:           `this action needs a key`,
		`crush.keys.send = {}`:              `this action needs a key`,
		`crush.keys.cancel = false`:         `this action needs a key`,
	} {
		require.ErrorContains(t, loadError(t, source), want, source)
	}
}

func TestKey(t *testing.T) {
	t.Parallel()
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{
		"a.lua": `
			crush.key("f5", { description = "Say\na", run = function() crush.notify("a") end })
			crush.key("f6", function() error("oops") end)`,
		"b.lua": `
			local on, mine = true, nil
			mine = crush.key("f5", { when = function() return on end, run = function() crush.notify("b") end })
			crush.key("f7", function() on = false end)
			crush.key("f8", function() on = true end)
			crush.key("f9", function() mine.remove() end)`,
	}, lua.Options{}, ui)

	// The last plugin has the key, as long as it wants to.
	owner := func(want string) {
		t.Helper()
		require.EventuallyWithT(t, func(c *collect) {
			for _, s := range m.Shortcuts() {
				if s.Key == "f5" {
					require.Equal(c, want, s.Plugin)
				}
			}
		}, waitFor, tick)
	}
	owner("b")
	m.PressKey("f5")
	ui.WaitMessages(t, "b")
	m.PressKey("f7")
	owner("a")
	require.Equal(t, lua.Shortcut{Key: "f5", Description: "Say a", Plugin: "a"}, m.Shortcuts()[0])
	m.PressKey("f5")
	ui.WaitMessages(t, "b", "a")
	m.PressKey("f8")
	owner("b")
	m.PressKey("f9")
	owner("a")
	m.PressKey("f6")
	m.PressKey("f1")
	ui.WaitMessages(t, "b", "a", `a: the "f6" key failed: a.lua:3: oops`)
}

// The start event comes before the UI is up, and with it its keys.
func TestKeysAtStart(t *testing.T) {
	t.Parallel()
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{
		"a.lua": `crush.on("start", function() crush.notify(crush.keys.commands[1] .. ", " .. crush.keys().quit[1]) end)`,
	}, lua.Options{Interactive: true}, ui)
	for range 2 { // They change whenever a plugin binds others.
		m.SetKeys(map[string][]string{"commands": {"ctrl+p"}, "quit": {"ctrl+c"}})
	}
	ui.WaitMessages(t, "ctrl+p, ctrl+c")
}

func TestBindings(t *testing.T) {
	t.Parallel()
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{
		"a.lua": `
			crush.keys.commands = "Ctrl+K"
			crush.keys.scroll_to_top = { "T", "home" }
			crush.keys.toggle_yolo = false
			crush.keys.quit = "ctrl+q"
			crush.keys.cancel = { "ctrl+x", "esc" }
			crush.keys.commands_in_empty_editor = ":"
			crush.keys.send, crush.keys.newline = "ctrl+enter", "enter"
			crush.keys.expand = "enter"`,
		"b.lua": `
			crush.on("keys.set", function(ev) crush.keys[ev.action] = ev.keys end)
			crush.on("keys.get", function(ev) ev.one, ev.all = crush.keys[ev.action], crush.keys() end)`,
	}, lua.Options{}, ui)
	want := map[string][]string{
		"commands":                 {"ctrl+k"},
		"scroll_to_top":            {"T", "home"},
		"toggle_yolo":              nil,
		"quit":                     {"ctrl+q", "ctrl+c"},
		"cancel":                   {"ctrl+x", "esc", "alt+esc"},
		"commands_in_empty_editor": {":"},
		"send":                     {"ctrl+enter"},
		"newline":                  {"enter"},
		"expand":                   {"enter"},
	}
	require.Equal(t, want, m.Bindings())

	set := func(action string, keys any) {
		m.Emit(t.Context(), "keys.set", "", lua.Event{"action": action, "keys": keys})
	}
	get := func(action string) (one, all any) {
		ev := m.Emit(t.Context(), "keys.get", "", lua.Event{"action": action})
		return ev["one"], ev["all"].(map[string]any)[action]
	}
	m.SetKeys(map[string][]string{"commands": {"ctrl+p"}, "models": {"ctrl+m", "ctrl+l"}})
	// What plugins bound counts before the UI has got to it.
	one, all := get("commands")
	require.Equal(t, []any{"ctrl+k"}, one)
	require.Equal(t, one, all)

	one, all = get("models")
	require.Equal(t, []any{"ctrl+m", "ctrl+l"}, one)
	require.Equal(t, one, all)
	one, all = get("toggle_yolo")
	require.NotNil(t, one, "no keys are an empty list")
	require.Empty(t, one)
	require.Equal(t, one, all)

	// The last one to bind an action decides, until it takes that back.
	set("commands", "f1")
	set("commands", "f2")
	one, _ = get("commands")
	require.Equal(t, []any{"f2"}, one)
	require.Equal(t, []string{"f2"}, m.Bindings()["commands"])
	set("commands", nil)
	require.Equal(t, []string{"ctrl+k"}, m.Bindings()["commands"])

	set("commands", "f3")
	m.SetEnabled(t.Context(), "b", false)
	require.Equal(t, want, m.Bindings())
	m.SetEnabled(t.Context(), "a", false)
	require.Empty(t, m.Bindings())
}

// Without a UI there are no keys, which is not an error.
func TestKeysWithoutAUI(t *testing.T) {
	t.Parallel()
	m := luatest.Load(t, `
		crush.key("f5", print)
		crush.keys.commands = "f6"
		crush.on("keys.get", function(ev) ev.models, ev.commands = #crush.keys.models, crush.keys.commands end)
	`, &luatest.Fake{NoUI: true})
	require.Equal(t, lua.Event{"models": 0.0, "commands": []any{"f6"}}, m.Emit(t.Context(), "keys.get", "", lua.Event{}))
}

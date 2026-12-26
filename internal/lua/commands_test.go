package lua_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// How long tests wait for something to happen on another goroutine, and how
// often they look.
const (
	waitFor = 30 * time.Second
	tick    = time.Millisecond
)

// loadError returns why a plugin with source does not load.
func loadError(t *testing.T, source string) error {
	t.Helper()
	return luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, nil).Plugins()[0].Err
}

func names(commands []lua.Command) []string {
	list := make([]string, len(commands))
	for i, c := range commands {
		list[i] = c.Name
	}
	return list
}

func TestCommand(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.command("hello", function(args) crush.notify("hello '" .. args.text .. "'") end)
		crush.command("deploy", {
			description = "Deploy\nthe \27[31mbranch",
			key = "Ctrl+X  d",
			args = {
				{ name = "env", description = "Where to", required = true, choices = { "staging", "production", 3 } },
				{ name = "note" },
			},
			run = function(args) crush.notify(args.env .. " " .. tostring(args.note) .. " (" .. args.text .. ")") end,
		})
	`)
	require.Equal(t, []lua.Command{
		{Name: "hello", Plugin: "test"},
		{
			Name: "deploy", Description: "Deploy the [31mbranch", Plugin: "test", Key: "ctrl+x d",
			Args: []lua.CommandArg{
				{Name: "env", Description: "Where to", Required: true, Choices: []string{"staging", "production", "3"}},
				{Name: "note"},
			},
		},
	}, m.Commands())
	require.Equal(t, []lua.Shortcut{{Key: "ctrl+x d", Description: "Deploy the [31mbranch", Plugin: "test", Command: "deploy"}}, m.Shortcuts())

	m.RunCommand("hello", "", nil)
	m.RunCommand("hello", "out there", nil)
	m.RunCommand("deploy", "staging", map[string]string{"env": "staging", "note": ""})
	// From a dialog, where nothing was typed after the name.
	m.RunCommand("deploy", "", map[string]string{"env": "production", "note": "at last"})
	m.RunCommand("nope", "", nil)
	require.EventuallyWithT(t, func(c *collect) {
		require.ElementsMatch(c, []string{
			"hello ''", "hello 'out there'", "staging nil (staging)", "production at last (production at last)",
			`There is no command "nope" anymore`,
		}, ui.Messages())
	}, waitFor, tick)
}

func TestCommandThatFailsIsNamed(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `crush.command("deploy", function() error("no network") end)`)
	m.RunCommand("deploy", "", nil)
	ui.WaitMessages(t, `test: the "deploy" command failed: test.lua:1: no network`)
}

// A command that waits holds up neither its plugin nor other commands.
func TestSlowCommand(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		local go_on = false
		crush.command("slow", function() while not go_on do crush.sleep(0.001) end crush.notify("slow") end)
		crush.command("quick", function() crush.notify("quick") go_on = true end)
	`)
	m.RunCommand("slow", "", nil)
	m.RunCommand("quick", "", nil)
	ui.WaitMessages(t, "quick", "slow")
}

func TestLaterCommandReplacesOneWithTheSameName(t *testing.T) {
	t.Parallel()
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{
		"a.lua": `crush.command("deploy", function() crush.notify("a") end) crush.command("other", print)`,
		"b.lua": `local mine = crush.command("deploy", function() crush.notify("b") end) crush.command("forget", mine.remove)`,
	}, lua.Options{}, ui)
	require.Equal(t, []string{"other", "deploy", "forget"}, names(m.Commands()))
	m.RunCommand("deploy", "", nil)
	ui.WaitMessages(t, "b")
	m.RunCommand("forget", "", nil)
	require.Eventually(t, func() bool { return slices.Equal(names(m.Commands()), []string{"deploy", "other", "forget"}) }, waitFor, tick)
	m.RunCommand("deploy", "", nil)
	ui.WaitMessages(t, "b", "a")
}

func TestCommandHiddenByWhen(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		local ready = false
		crush.command("rollback", { key = "f5", when = function() return ready end, run = function() crush.notify("back") end })
		crush.command("toggle", function() ready = not ready end)
	`)
	available := func(want bool) {
		t.Helper()
		require.EventuallyWithT(t, func(c *collect) {
			assert.Equal(c, want, strings.Contains(strings.Join(names(m.Commands()), " "), "rollback"))
			assert.Equal(c, want, len(m.Shortcuts()) == 1)
		}, waitFor, tick)
	}
	available(false)
	require.True(t, m.HasCommand("rollback"))
	require.False(t, m.HasCommand("roll"))
	redraws := ui.Redraws()
	m.RunCommand("toggle", "", nil)
	available(true)
	require.Eventually(t, func() bool { return ui.Redraws() > redraws }, waitFor, tick, "the UI must hear that the command appeared")
	m.RunCommand("rollback", "", nil)
	ui.WaitMessages(t, "back")
	m.RunCommand("toggle", "", nil)
	available(false)
}

// What a when function asks can change without the plugin's code running.
func TestWhenFollowsTheSession(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local asked = 0
		crush.command("second", { when = function() asked = asked + 1 return asked > 1 end, run = print })
	`)
	time.Sleep(20 * time.Millisecond)
	require.Empty(t, m.Commands())
	m.SetSession("a")
	require.Eventually(t, func() bool { return len(m.Commands()) == 1 }, waitFor, tick)
}

func TestBrokenWhen(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.command("a", { when = function() return nothing.here end, run = print })
		crush.key("f5", { when = function() crush.sleep(1) return true end, run = print })
	`)
	require.EventuallyWithT(t, func(c *collect) {
		messages := strings.Join(ui.Messages(), "\n")
		assert.Contains(c, messages, `test: when of the "a" command failed: test.lua:2:`)
		assert.Contains(c, messages, `test: when of the "f5" key failed: `)
	}, waitFor, tick)
	require.Empty(t, m.Commands())
	require.Empty(t, m.Shortcuts())
}

func TestSuggest(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.command("branch", {
			args = {
				{ name = "name", choices = function(typed)
					if typed == "bad" then return { {} } end
					if typed == "none" then return end
					crush.sleep(0.001)
					return { typed .. "-1", typed .. "-1", typed .. "\n2" }
				end },
				{ name = "force" },
			},
			run = print,
		})
	`)
	require.True(t, m.Commands()[0].Args[0].Suggests)
	require.Equal(t, []string{"fix-1", "fix 2"}, m.Suggest(t.Context(), "branch", "name", "fix"))
	require.Empty(t, m.Suggest(t.Context(), "branch", "name", "none"))
	require.Empty(t, m.Suggest(t.Context(), "branch", "force", ""))
	require.Empty(t, m.Suggest(t.Context(), "nope", "name", ""))
	require.Empty(t, m.Suggest(t.Context(), "branch", "name", "bad"))
	ui.WaitMessages(t, `test: the choices for "name" of the "branch" command failed: item 1 must be a string, not a table`)
}

func TestParseArgs(t *testing.T) {
	t.Parallel()
	env := lua.CommandArg{Name: "env", Required: true, Choices: []string{"staging", "north america"}}
	note := lua.CommandArg{Name: "note"}
	for _, tt := range []struct {
		args []lua.CommandArg
		text string
		want map[string]string
		ok   bool
	}{
		{nil, "anything goes", map[string]string{}, true},
		{[]lua.CommandArg{note}, "", map[string]string{}, true},
		{[]lua.CommandArg{note}, `  he said "hi"  twice `, map[string]string{"note": `he said "hi"  twice`}, true},
		{[]lua.CommandArg{note}, `"all of it"`, map[string]string{"note": "all of it"}, true},
		{[]lua.CommandArg{note}, `it's`, map[string]string{"note": "it's"}, true},
		{[]lua.CommandArg{note}, `"open`, map[string]string{"note": `"open`}, true},
		{[]lua.CommandArg{env}, "", map[string]string{}, false},
		{[]lua.CommandArg{env}, "nowhere", map[string]string{"env": "nowhere"}, false},
		{[]lua.CommandArg{env}, "north america", map[string]string{"env": "north america"}, true},
		{[]lua.CommandArg{env, note}, "staging", map[string]string{"env": "staging"}, true},
		{[]lua.CommandArg{env, note}, "staging\n with\nlines", map[string]string{"env": "staging", "note": "with\nlines"}, true},
		{[]lua.CommandArg{env, note}, `'north america' "a b" c`, map[string]string{"env": "north america", "note": `"a b" c`}, true},
	} {
		args, ok := lua.Command{Args: tt.args}.ParseArgs(tt.text)
		require.Equal(t, tt.want, args, tt.text)
		require.Equal(t, tt.ok, ok, tt.text)
	}
}

func TestListCommands(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.command("a", { description = "First", key = "f5", run = print })
		crush.command("b", print)
		crush.on("list.commands", function(ev) ev.commands = crush.commands() end)
	`)
	require.Equal(t, []any{
		map[string]any{"name": "a", "description": "First", "key": "f5", "plugin": "test"},
		map[string]any{"name": "b", "description": "", "plugin": "test"},
	}, m.Emit(t.Context(), "list.commands", "", lua.Event{})["commands"])
}

func TestBadCommands(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.command("two words", print)`:                                                  `"two words" can't be the name of a command`,
		`crush.command("/deploy", print)`:                                                    `without a slash`,
		`crush.command("", print)`:                                                           `"" can't be the name of a command`,
		`crush.command("a\27[31m", print)`:                                                   `can't be the name of a command`,
		`crush.command("a\255", print)`:                                                      `can't be the name of a command`,
		`crush.command("a")`:                                                                 `expected a function or a table with run`,
		`crush.command("a", "b")`:                                                            `expected a function or a table with run`,
		`crush.command("a", {})`:                                                             `run is missing`,
		`crush.command("a", { run = 1 })`:                                                    `run must be a function, not a number`,
		`crush.command("a", { run = print, desc = "" })`:                                     `unknown field "desc"; the fields are args, description, key, run and when`,
		`crush.command("a", { run = print, key = "x" })`:                                     `"x" could no longer be typed`,
		`crush.command("a", { run = print, key = {} })`:                                      `key must be a string, not a table`,
		`crush.command("a", { run = print, args = 1 })`:                                      `args must be the name of an argument or a list of tables, not a number`,
		`crush.command("a", { run = print, args = {} })`:                                     `args must be a list of tables`,
		`crush.command("a", { run = print, args = "" })`:                                     `args must not be empty`,
		`crush.command("a", { run = print, args = { "env" } })`:                              `args[1]: expected a table, got a string`,
		`crush.command("a", { run = print, args = { {} } })`:                                 `args[1]: name is missing`,
		`crush.command("a", { run = print, args = { { name = "b", choice = {} } } })`:        `args[1]: unknown field "choice"; the fields are choices, description, name and required`,
		`crush.command("a", { run = print, args = { { name = "b", choices = "c" } } })`:      `args[1]: choices: expected a list of strings, got a string`,
		`crush.command("a", { run = print, args = { { name = "b", choices = { true } } } })`: `args[1]: choices: item 1 must be a string, not a boolean`,
		`crush.command("a", { run = print, args = { { name = "b" }, { name = "b" } } })`:     `args[2]: there already is an argument "b"`,
		`crush.command("a", { run = print, args = { { name = "text" }, { name = "b" } } })`:  `can't be called "text"`,
		`crush.command("a", { run = print, args = { { name = "b", required = "yes" } } })`:   `required must be true or false, not a string`,
		`crush.command("a", { run = print, when = true })`:                                   `when must be a function, not a boolean`,
		`crush.quit()`:   `do this in crush.on("start"`,
		`crush.reload()`: `do this in crush.on("start"`,
	} {
		require.ErrorContains(t, loadError(t, source), want, source)
	}
	require.ErrorContains(t, loadError(t, `crush.command(("a"):rep(1e6), print)`), "can't be the name of a command")
	// The one thing a command asks for may be called text.
	require.NoError(t, loadError(t, `crush.command("a", { run = print, args = "text" })`))
}

func TestQuit(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `crush.command("leave", crush.quit)`)
	m.RunCommand("leave", "", nil)
	require.Eventually(t, func() bool { return len(ui.Requests()) == 1 }, waitFor, tick)
	require.Equal(t, lua.Quit{}, ui.Requests()[0])
}

func TestTitle(t *testing.T) {
	t.Parallel()
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{
		"a.lua": `crush.ui.title("from\27]0;a")`,
		"b.lua": `crush.on("title.set", function(ev) crush.ui.title(ev.text) end)`,
	}, lua.Options{}, ui)
	set := func(text any, want string) {
		t.Helper()
		m.Emit(t.Context(), "title.set", "", lua.Event{"text": text})
		require.Equal(t, want, m.Title())
	}
	require.Equal(t, "from]0;a", m.Title(), "a title can't end its escape sequence")
	redraws := ui.Redraws()
	set("b", "b")
	set("b2", "b2")
	require.Greater(t, ui.Redraws(), redraws)
	set(nil, "from]0;a")
	set("b3", "b3")
	m.SetEnabled(t.Context(), "b", false)
	require.Equal(t, "from]0;a", m.Title())
	m.SetEnabled(t.Context(), "a", false)
	require.Empty(t, m.Title())
}

package lua_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// eval runs source as the body of a handler in a plugin whose project is
// dir, and returns the event ev as it left it.
func eval(t *testing.T, dir, source string) lua.Event {
	t.Helper()
	m, ui := loadIn(t, lua.Options{WorkingDir: dir}, `crush.on("test.run", function(ev) `+source+"\nend)")
	ev := m.Emit(t.Context(), "test.run", "", lua.Event{})
	require.Empty(t, ui.Messages())
	return ev
}

// loadIn runs a plugin with the given options.
func loadIn(t *testing.T, opts lua.Options, source string) (*lua.Manager, *luatest.Fake) {
	t.Helper()
	ui := &luatest.Fake{}
	m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, opts, ui)
	require.NoError(t, m.Plugins()[0].Err)
	return m, ui
}

func toJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data)
}

func read(t *testing.T, path ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(path...))
	require.NoError(t, err)
	return string(data)
}

// waitForText waits until view draws want.
func waitForText(t *testing.T, view *lua.View, want string) {
	t.Helper()
	require.EventuallyWithT(t, func(c *collect) {
		node := view.Node(40, 5)
		if assert.NotNil(c, node) {
			assert.Equal(c, want, node.Text)
		}
	}, 30*time.Second, time.Millisecond)
}

func TestMisuseSaysWhatWouldBeRight(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.sh()`:                                           `string expected`,
		`crush.sh("ls", "cwd")`:                                `expected a table of options, not a string`,
		`crush.sh("ls", { dir = "x" })`:                        `unknown field "dir"; the fields are cwd, env, on_output, stdin and timeout`,
		`crush.sh("ls", { timeout = 0 })`:                      `timeout must be more than 0`,
		`crush.sh("ls", { timeout = -1 })`:                     `timeout must be more than 0`,
		`crush.sh("ls", { timeout = 0/0 })`:                    `timeout must be more than 0`,
		`crush.sh("ls", { timeout = "1" })`:                    `timeout must be a number, not a string`,
		`crush.sh("ls", { env = { A = {} } })`:                 `env.A must be a string, not a table`,
		`crush.sh("ls", { env = "A=1" })`:                      `env must be a table, not a string`,
		`crush.sh("ls", { on_output = "x" })`:                  `on_output must be a function, not a string`,
		`os.execute("ls")`:                                     `os.execute does not work inside Crush; call crush.sh`,
		`io.popen("ls")`:                                       `io.popen does not work inside Crush; call crush.sh`,
		`crush.fs.read()`:                                      `string expected`,
		`crush.fs.read("")`:                                    `the path is empty`,
		`crush.fs.write("a.txt")`:                              `string expected`,
		`crush.fs.write("a.txt", { "x" })`:                     `string expected, got table`,
		`crush.fs.remove("a", { force = true })`:               `unknown field "force"; the fields are recursive`,
		`crush.fs.remove("")`:                                  `the path is empty`,
		`crush.fs.remove(".", { recursive = true })`:           `the whole project`,
		`crush.fs.remove("..")`:                                `the whole project`,
		`crush.fs.remove("~", { recursive = true })`:           `home folder`,
		`crush.fs.watch("a")`:                                  `function expected`,
		`crush.http()`:                                         `string expected`,
		`crush.http("http://x", { data = "x" })`:               `unknown field "data"; the fields are body, headers, json, method, on_body, query and timeout`,
		`crush.http("http://x", { body = {} })`:                `body must be a string, not a table`,
		`crush.http("http://x", { body = "a", json = 1 })`:     `body and json both say what to send`,
		`crush.http("http://x", { json = { f = print } })`:     `f: can't use a function as a value`,
		`crush.http("http://x", { headers = { "a", {} } })`:    `headers.2 must be a string, not a table`,
		`crush.json.encode(print)`:                             `can't use a function as a value`,
		`crush.json.encode({ a = { 1, print } })`:              `a: item 2: can't use a function as a value`,
		`crush.json.encode(0/0)`:                               `NaN`,
		`local t = {} t.t = t crush.json.encode(t)`:            `nests too deeply or contains itself`,
		`crush.json.encode({}, { indent = 2 })`:                `unknown field "indent"; the fields are pretty`,
		`crush.json.decode({})`:                                `string expected, got table`,
		`crush.json.array("x")`:                                `table expected`,
		`crush.store("sesion")`:                                `there is no scope "sesion"; the scopes are global, project and session`,
		`crush.store({})`:                                      `string expected`,
		`crush.clipboard.write()`:                              `string expected`,
		`crush.browse()`:                                       `string expected`,
		`setmetatable(crush.json.null, {}) error("replaced")`:  `cannot change a protected metatable`,
		`crush.fs.read("a.txt" .. crush.json.null)`:            `cannot perform concat`,
		`crush.sh("true", { on_output = print, env = print })`: `env must be a table, not a function`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, nil)
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
	}
}

// Everything that waits has to say so in a view instead of holding it up.
func TestViewsCannotWaitForTheLibrary(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, _ := loadIn(t, lua.Options{WorkingDir: dir}, `
		calls = {
			function() crush.sh("echo x > ran.txt") end,
			function() crush.http("http://127.0.0.1:1") end,
			function() crush.fs.read("a") end,
			function() crush.fs.write("ran.txt", "") end,
			function() crush.fs.append("ran.txt", "") end,
			function() crush.fs.exists("a") end,
			function() crush.fs.stat("a") end,
			function() crush.fs.list(".") end,
			function() crush.fs.glob("*") end,
			function() crush.fs.mkdir("ran.txt") end,
			function() crush.fs.remove("a") end,
			function() crush.fs.watch("a", print) end,
			function() crush.clipboard.read() end,
			function() crush.clipboard.write("x") end,
			function() crush.browse("https://example.com") end,
		}
	`)
	view, err := m.NewTestView("test", `function()
		local waited = 0
		for _, call in ipairs(calls) do
			local ok, err = pcall(call)
			if not ok and err:find("a view can't do", 1, true) then waited = waited + 1 end
		end
		return waited .. " of " .. #calls
	end`)
	require.NoError(t, err)
	waitForText(t, view, "15 of 15")
	require.NoFileExists(t, filepath.Join(dir, "ran.txt"))
}

// What a plugin does with the library must work before anything else does:
// while its file loads, and in a process without a UI.
func TestLibraryWorksWhileLoadingWithoutAUI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m := luatest.LoadFiles(t, map[string]string{"test.lua": `
		crush.fs.write("notes.txt", "a note")
		local store = crush.store()
		store.out = crush.sh("cat notes.txt").stdout
		store.files = crush.fs.glob("*.txt")
		store.answer = crush.json.decode("[42]")[1]
		crush.on("test.run", function(ev) ev.store = store end)
	`}, lua.Options{WorkingDir: dir}, nil)
	require.NoError(t, m.Plugins()[0].Err)
	require.Equal(t, map[string]any{"out": "a note", "files": []any{"notes.txt"}, "answer": 42.0},
		m.Emit(t.Context(), "test.run", "", lua.Event{})["store"])
}

func TestDates(t *testing.T) {
	t.Parallel()
	ev := eval(t, t.TempDir(), `
		local time = 1798200301 -- a Friday
		ev.out = {}
		for _, format in ipairs { "!%a %A %b %B %d %e %j", "!%H:%M:%S %T %R %p %I", "!%x|%D|%F|%y %Y", "!%U %w %%" } do
			table.insert(ev.out, os.date(format, time))
		end
		local t = os.date("!*t", time)
		ev.fields = { t.year, t.month, t.day, t.hour, t.min, t.sec, t.wday, t.yday, t.isdst }
		ev.back = os.time(os.date("*t", time)) == time
		ev.now = os.date():find("%d%d:%d%d:%d%d") ~= nil and os.date("%Y") == tostring(os.date("*t").year)`)
	require.Equal(t, lua.Event{
		"out": []any{
			"Fri Friday Dec December 25 25 359", "12:05:01 12:05:01 12:05 PM 12",
			"12/25/26|12/25/26|2026-12-25|26 2026", "51 5 %",
		},
		"fields": []any{2026.0, 12.0, 25.0, 12.0, 5.0, 1.0, 6.0, 359.0, false},
		"back":   true,
		"now":    true,
	}, ev)
}

// A pattern that can't work must not look like one that found nothing.
func TestFrontierPatternsAreRefused(t *testing.T) {
	t.Parallel()
	ev := eval(t, t.TempDir(), `
		ev.failed = {
			select(2, pcall(string.find, "a sudo", "%f[%w]sudo")),
			pcall(function() return ("a sudo"):match("%f[%w]sudo") end),
			pcall(string.gmatch, "a sudo", "%%%f[%w]"),
			pcall(string.gsub, "a sudo", "%f[%w]", ""),
		}
		ev.fine = { ("100%f"):find("%f", 1, true), ("100%f"):match("%%f"), ("half"):gsub("f", "%%f"), ("x"):find("%") == nil }`)
	require.Contains(t, ev["failed"].([]any)[0], `patterns have no %f here; to find a whole word, search " " .. text .. " "`)
	require.Equal(t, []any{false, false, false}, ev["failed"].([]any)[1:4])
	require.Equal(t, "%f", ev["fine"].([]any)[1])
}

func TestMatchAndGmatch(t *testing.T) {
	t.Parallel()
	ev := eval(t, t.TempDir(), `
		ev.none = tostring(("abc"):match("x"))
		local pair = ("a=1, b=2"):gmatch("(%w)=(%w)")
		local k, v = pair()
		ev.first, ev.second = k .. v, pair()
		ev.over = { pair() == nil, pair() == nil }
		ev.all = ""
		for word in ("a b c"):gmatch("%a") do ev.all = ev.all .. word end`)
	require.Equal(t, lua.Event{"none": "nil", "first": "a1", "second": "b", "over": []any{true, true}, "all": "abc"}, ev)
}

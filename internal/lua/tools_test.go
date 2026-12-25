package lua_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// runTool calls the tool called t of a plugin with input, a JSON object, as
// the agent does.
func runTool(t *testing.T, m *lua.Manager, input string) (lua.ToolResult, error) {
	t.Helper()
	tool := m.Tool("t")
	require.NotNil(t, tool)
	parsed, err := lua.ParseInput(input)
	require.NoError(t, err)
	properties, required := lua.SchemaFields(tool.Schema)
	if err := lua.FitInput(properties, required, parsed); err != nil {
		return lua.ToolResult{}, err
	}
	return tool.Run(t.Context(), lua.ToolCall{ID: "call-1", Session: "s1", Input: parsed, Progress: func(string) {}})
}

func toolSchema(t *testing.T, m *lua.Manager) string {
	t.Helper()
	data, err := json.Marshal(m.Tool("t").Schema)
	require.NoError(t, err)
	return string(data)
}

func TestToolParams(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `crush.tool("t", {
		description = "Looks up the weather",
		params = {
			city = "The city",
			["days?"] = { "integer", "How many" },
			unit = { "string", enum = { "c", "f" }, default = "c" },
			tags = { type = "array", description = "Tags", items = "string" },
			["near?"] = { "object" },
		},
		run = function() end,
	})`)
	require.JSONEq(t, `{"type": "object", "required": ["city", "tags"], "properties": {
		"city": {"type": "string", "description": "The city"},
		"days": {"type": "integer", "description": "How many"},
		"unit": {"type": "string", "enum": ["c", "f"], "default": "c"},
		"tags": {"type": "array", "description": "Tags", "items": {"type": "string"}},
		"near": {"type": "object"}
	}}`, toolSchema(t, m))
	tool := m.Tool("t")
	require.Equal(t, "Looks up the weather", tool.Description)
	require.Equal(t, []string{"coder"}, tool.Agents)
	require.Equal(t, "test", tool.Plugin())
}

func TestToolSchema(t *testing.T) {
	t.Parallel()
	// Lua has no empty lists, and providers reject {} for one.
	m, _ := load(t, `crush.tool("t", {
		description = "d",
		schema = {
			type = "object",
			properties = { filter = { type = "object", properties = { name = { type = { "string", "null" } } }, required = {} } },
			required = {},
		},
		run = function() end,
	})`)
	require.JSONEq(t, `{"type": "object", "properties": {
		"filter": {"type": "object", "properties": {"name": {"type": ["string", "null"]}}}
	}}`, toolSchema(t, m))
}

func TestToolInput(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `crush.tool("t", {
		description = "d",
		params = {
			city = "The city",
			["days?"] = { "integer" },
			["ratio?"] = { "number" },
			["dry?"] = { "boolean" },
			["tags?"] = { "array", items = "string" },
			unit = { enum = { "c", "f" }, default = "c" },
		},
		run = function(input)
			local parts = {}
			for _, name in ipairs { "city", "days", "ratio", "dry", "unit" } do
				parts[#parts + 1] = type(input[name]) .. ":" .. tostring(input[name])
			end
			return table.concat(parts, " ") .. " " .. (input.tags and table.concat(input.tags, "+") or "-")
		end,
	})`)
	for input, want := range map[string]string{
		`{"city": "Yerevan"}`:                                  "string:Yerevan nil:nil nil:nil nil:nil string:c -",
		`{"city": "Yerevan", "days": 3, "ratio": 0.5}`:         "string:Yerevan number:3 number:0.5 nil:nil string:c -",
		`{"city": 12345678901234567890, "days": "3"}`:          "string:12345678901234567890 number:3 nil:nil nil:nil string:c -",
		`{"city": true, "ratio": "2", "dry": "True"}`:          "string:true nil:nil number:2 boolean:true string:c -",
		`{"city": "a", "tags": "[\"x\", \"y\"]", "unit": "f"}`: "string:a nil:nil nil:nil nil:nil string:f x+y",
		`{"city": "a", "tags": [1, "y"], "days": null}`:        "string:a nil:nil nil:nil nil:nil string:c 1+y",
		`{"city": "", "tags": {}, "days": "", "unit": ""}`:     "string: nil:nil nil:nil nil:nil string:c ",
	} {
		result, err := runTool(t, m, input)
		require.NoError(t, err, input)
		require.Equal(t, want, result.Text, input)
	}
	for input, want := range map[string]string{
		`{}`:                              `"city" is missing`,
		`{"city": null, "days": "soon"}`:  `"days" must be an integer, not "soon"; "city" is missing`,
		`{"city": "a", "days": 1.5}`:      `"days" must be an integer, not 1.5`,
		`{"city": ["a"]}`:                 `"city" must be a string, not ["a"]`,
		`{"city": "a", "unit": "kelvin"}`: `"unit" must be one of "c", "f", not "kelvin"`,
		`{"city": "a", "tags": [["b"]]}`:  `"tags[0]" must be a string, not ["b"]`,
		`{"city": "a", "tags": "b"}`:      `"tags" must be a list, not "b"`,
	} {
		_, err := runTool(t, m, input)
		require.EqualError(t, err, want, input)
	}
	for _, input := range []string{`[1]`, `"x"`, `{"city"`} {
		_, err := lua.ParseInput(input)
		require.ErrorContains(t, err, "must be a JSON object", input)
	}
	for _, input := range []string{``, ` `, `null`} {
		parsed, err := lua.ParseInput(input)
		require.NoError(t, err)
		require.Equal(t, map[string]any{}, parsed)
	}
}

// The choices are of the parameter's type, however the plugin wrote them.
func TestToolChoices(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `crush.tool("t", {
		description = "d",
		params = { level = { enum = { 1, 2 } }, days = { "integer", enum = { 1, "7" } } },
		run = function(input) return type(input.level) .. " " .. type(input.days) end,
	})`)
	require.JSONEq(t, `{"type": "object", "required": ["days", "level"], "properties": {
		"level": {"type": "string", "enum": ["1", "2"]},
		"days": {"type": "integer", "enum": [1, 7]}
	}}`, toolSchema(t, m))
	for _, input := range []string{`{"level": "1", "days": 7}`, `{"level": 1, "days": "7"}`} {
		result, err := runTool(t, m, input)
		require.NoError(t, err, input)
		require.Equal(t, "string number", result.Text, input)
	}
}

func TestToolResults(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `crush.tool("t", {
		description = "d",
		params = { code = "Lua to run" },
		run = function(input, call) return loadstring("local call = ... " .. input.code)(call) end,
	})`)
	for code, want := range map[string]lua.ToolResult{
		`return "hi"`:                {Text: "hi"},
		`return 42`:                  {Text: "42"},
		``:                           {},
		`return "hi", { n = 1 }`:     {Text: "hi", Data: json.RawMessage(`{"n":1}`)},
		`return nil, "no such city"`: {Text: "no such city", Failed: true},
		`return { text = "a", data = { "b" }, stop = true }`:     {Text: "a", Data: json.RawMessage(`["b"]`), Stop: true},
		`return { "a", { x = false } }`:                          {Text: "a", Data: json.RawMessage(`{"x":false}`)},
		`return { text = "bad", error = true }`:                  {Text: "bad", Failed: true},
		`return { image = "shot.png" }`:                          {Image: &lua.ToolImage{Path: "shot.png"}},
		`return { "a", image = { "bytes", "image/png" } }`:       {Text: "a", Image: &lua.ToolImage{Data: []byte("bytes"), Type: "image/png"}},
		`return call.id .. call.name .. call.session`:            {Text: "call-1ts1"},
		`return { image = { data = "x", type = "image/gif" } } `: {Image: &lua.ToolImage{Data: []byte("x"), Type: "image/gif"}},
	} {
		input, err := json.Marshal(map[string]string{"code": code})
		require.NoError(t, err)
		result, err := runTool(t, m, string(input))
		require.NoError(t, err, code)
		require.Equal(t, want, result, code)
	}
}

// What a plugin did wrong is an error the model can read, and the user hears
// of it. An error the plugin reports about the call is only for the model.
func TestToolFailures(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]string{
		`local x = nil return x.y`:           "test.lua:1: attempt to index a non-table object(nil) with key 'y'",
		`error("boom")`:                      "test.lua:1: boom",
		`error({ message = "boom" })`:        "boom",
		`return true`:                        "run must return text or a table with text, not a boolean",
		`return { txt = "a" }`:               `run returned a table that is not a result: unknown field "txt"; the fields are data, error, image, stop and text`,
		`return { text = {} }`:               "run returned a table that is not a result: text must be a string, not a table",
		`return { "a", data = print }`:       "the data that run returned: can't use a function as a value",
		`return "a", { 0 / 0 }`:              "the data that run returned: json: unsupported value: NaN",
		`return { image = 5 }`:               "image must be a path or { data, type }, not a number",
		`local t = {} t.t = t return "a", t`: "the data that run returned: the table nests too deeply or contains itself",
		`call.progress("a")`:                 "test.lua:1: bad argument #1 to progress (table expected, got string)",
	} {
		m, ui := load(t, `crush.tool("t", { description = "d", run = function(input, call) `+body+` end })`)
		_, err := runTool(t, m, "")
		require.EqualError(t, err, want, body)
		ui.WaitMessages(t, `test: the "t" tool failed: `+want)
	}
}

func TestToolTimesOut(t *testing.T) {
	t.Parallel()
	fake := &luatest.Fake{Answer: func(request any) (any, error) {
		time.Sleep(1500 * time.Millisecond)
		if program, ok := request.(*lua.Program); ok {
			program.Close()
		}
		return lua.ToolOutput{Text: "slow"}, nil
	}}
	m := luatest.Load(t, `
		crush.tool("t", { description = "d", timeout = 1, params = { how = "" }, run = function(input)
			if input.how == "sleep" then crush.sleep(10) end
			if input.how == "loop" then while true do end end
			-- Another tool, and the user it may ask, take the time they need.
			if input.how == "call" then return crush.tools.call("bash", { command = "ls" }) end
			crush.ui.run { view = function() return "Take your time" end }
			return "slow"
		end })`, fake)
	for _, how := range []string{"sleep", "loop"} {
		_, err := runTool(t, m, `{"how": "`+how+`"}`)
		require.EqualError(t, err, "it timed out after 1s")
	}
	for _, how := range []string{"call", "ask"} {
		result, err := runTool(t, m, `{"how": "`+how+`"}`)
		require.NoError(t, err)
		require.Equal(t, "slow", result.Text)
	}
	require.Empty(t, fake.Messages(), "a timeout is no bug of the plugin")
}

func TestToolIsCanceled(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `crush.tool("t", { description = "d", run = function() crush.sleep(10) end })`)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	start := time.Now()
	_, err := m.Tool("t").Run(ctx, lua.ToolCall{})
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(start), 30*time.Second)
	require.Empty(t, ui.Messages())
}

func TestToolProgress(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `crush.tool("t", { description = "d", run = function(_, call)
		call:progress("one")
		call:progress(2)
	end })`)
	var seen []string
	_, err := m.Tool("t").Run(t.Context(), lua.ToolCall{Progress: func(text string) { seen = append(seen, text) }})
	require.NoError(t, err)
	require.Equal(t, []string{"one", "2"}, seen)
}

func TestToolPermission(t *testing.T) {
	t.Parallel()
	for permission, want := range map[string]struct {
		ask      bool
		question string
		err      string
	}{
		``:                             {ask: true},
		`permission = "ask",`:          {ask: true},
		`permission = "allow",`:        {},
		`permission = function() end,`: {},
		`permission = function() return false end,`:                  {},
		`permission = function(i) return "Deploy to " .. i.env end,`: {ask: true, question: "Deploy to prod"},
		`permission = function() return 5 end,`:                      {err: "permission must return true, false or a question for the user, not a number"},
		`permission = function() error("boom") end,`:                 {err: "test.lua:1: boom"},
		`permission = "allow", replace = true,`:                      {},
		`permission = "original", replace = true,`:                   {},
		`permission = "ask", replace = true,`:                        {ask: true},
	} {
		m, _ := load(t, `crush.tool("t", { `+permission+` description = "d", run = function() end })`)
		ask, question, err := m.Tool("t").Asks(t.Context(), "", map[string]any{"env": "prod"})
		if want.err != "" {
			require.EqualError(t, err, want.err, permission)
			continue
		}
		require.NoError(t, err, permission)
		require.Equal(t, want.ask, ask, permission)
		require.Equal(t, want.question, question, permission)
	}
}

func TestToolMistakes(t *testing.T) {
	t.Parallel()
	run := `run = function() end`
	for source, want := range map[string]string{
		`crush.tool("bash", { replace = true, ` + run + ` })`:                          `bash: permission is missing, which a replacement needs: "original" if run calls the tool it replaces`,
		`crush.tool("t", { description = "d", permission = "original", ` + run + ` })`: `permission = "original" is for tools with replace = true`,
		`crush.tool("t")`:                                                                                               `table expected`,
		`crush.tool({ name = "t" })`:                                                                                    `string expected`,
		`crush.tool("my tool", {})`:                                                                                     `"my tool" can't be a tool's name`,
		`crush.tool("4ever", {})`:                                                                                       `"4ever" can't be a tool's name`,
		`crush.tool(("x"):rep(65), {})`:                                                                                 `can't be a tool's name`,
		`crush.tool("t", { description = "d" })`:                                                                        `t: run is missing`,
		`crush.tool("t", { ` + run + ` })`:                                                                              `t: description is missing`,
		`crush.tool("t", { desc = "d", ` + run + ` })`:                                                                  `t: unknown field "desc"; the fields are agents, description, params, permission, replace, run, schema, summary, timeout, title and view`,
		`crush.tool("mcp__a__b", { description = "d", ` + run + ` })`:                                                   `names that start with mcp_ are for the tools of MCP servers`,
		`crush.tool("t", { description = "d", timeout = 0, ` + run + ` })`:                                              `timeout must be more than 0 seconds`,
		`crush.tool("t", { description = "d", timeout = 0/0, ` + run + ` })`:                                            `timeout must be more than 0 seconds`,
		`crush.tool("t", { description = "d", permission = "never", ` + run + ` })`:                                     `permission must be "ask", "allow" or a function that decides`,
		`crush.tool("t", { description = "d", agents = "coders", ` + run + ` })`:                                        `there is no agent "coders" (did you mean "coder"?); the agents are coder, plan and task`,
		`crush.tool("t", { description = "d", params = {}, schema = {}, ` + run + ` })`:                                 `params is short for schema`,
		`crush.tool("t", { description = "d", params = "city", ` + run + ` })`:                                          `params must be a table of names and descriptions, not a string`,
		`crush.tool("t", { description = "d", params = { "city" }, ` + run + ` })`:                                      `params needs names`,
		`crush.tool("t", { description = "d", params = { ["a b"] = "x" }, ` + run + ` })`:                               `the name of the parameter "a b" must be`,
		`crush.tool("t", { description = "d", params = { a = 1 }, ` + run + ` })`:                                       `params.a: it must be a description or { type, description }, not a number`,
		`crush.tool("t", { description = "d", params = { a = { "int" } }, ` + run + ` })`:                               `params.a: there is no type "int"`,
		`crush.tool("t", { description = "d", params = { a = { "array", items = "x" } }, ` + run + ` })`:                `params.a: there is no type "x"`,
		`crush.tool("t", { description = "d", params = { a = { items = "string" } }, ` + run + ` })`:                    `params.a: items is for the type array, not string`,
		`crush.tool("t", { description = "d", params = { a = { enum = "x" } }, ` + run + ` })`:                          `params.a: enum must be a list`,
		`crush.tool("t", { description = "d", params = { a = { "integer", enum = { "x" } } }, ` + run + ` })`:           `params.a: "enum" must be an integer, not "x"`,
		`crush.tool("t", { description = "d", params = { a = { "string", "b", required = true } }, ` + run + ` })`:      `params.a: unknown field "required"`,
		`crush.tool("t", { description = "d", params = { a = { "integer", default = "x" } }, ` + run + ` })`:            `params.a: "default" must be an integer, not "x"`,
		`crush.tool("t", { description = "d", params = { a = { "integer", default = "" } }, ` + run + ` })`:             `params.a: "default" must be an integer, not ""`,
		`crush.tool("t", { description = "d", params = { city = "c" }, summary = "in {cty}", ` + run + ` })`:            `the title or summary shows {cty}, but there is no such parameter (did you mean "city"?)`,
		`crush.tool("t", { description = "d", schema = { city = { type = "string" } }, ` + run + ` })`:                  `schema must describe an object`,
		`crush.tool("t", { description = "d", schema = { properties = { a = "x" } }, ` + run + ` })`:                    `schema: a must be a table`,
		`crush.tool("t", { description = "d", schema = { properties = { a = { type = "int" } } }, ` + run + ` })`:       `schema: a: there is no type "int"`,
		`crush.tool("t", { description = "d", schema = { properties = { a = { required = true } } }, ` + run + ` })`:    `schema: a: required must be a list`,
		`crush.tool("t", { description = "d", schema = { properties = { a = {} }, required = { "b" } }, ` + run + ` })`: `schema: "b" is required but not one of the properties`,
		`crush.tool("t", { description = "d", schema = { properties = { a = { items = "string" } } }, ` + run + ` })`:   `schema: a: items must be a table with named fields`,
		`crush.tools.enable()`:       `value expected`,
		`crush.tools.enable({ 1 })`:  `item 1 is a number`,
		`crush.tools.call("a", "b")`: `expected a table with named fields, got a string`,
		`crush.tools.call("a")`:      `Crush is still starting`,
		`crush.tools.list()`:         `Crush is still starting`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, nil)
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
		require.Empty(t, m.Tools(), source)
	}
}

func TestToolsGoWithTheirPlugin(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local extra = crush.tool("extra", { description = "d", run = function() end })
		crush.tool("t", { description = "d", run = function() end })
		crush.tools.disable({ "bash", "extra" })
		crush.tools.enable("bash")
		crush.on("extra.remove", extra.remove)`)
	names := func() (names []string) {
		for _, tool := range m.Tools() {
			names = append(names, tool.Name)
		}
		return names
	}
	switches := func() (states []string) {
		for _, s := range m.ToolSwitches() {
			states = append(states, fmt.Sprintf("%s:%v", s.Name, s.On))
		}
		return states
	}
	require.Equal(t, []string{"extra", "t"}, names())
	require.Equal(t, []string{"extra:false", "bash:true"}, switches(), "only a plugin's last word on a tool counts")

	var changes int
	m.OnChange(func() { changes++ })
	m.Emit(t.Context(), "extra.remove", "", lua.Event{})
	require.Equal(t, []string{"t"}, names())
	require.Nil(t, m.Tool("extra"))
	require.Positive(t, changes)

	tool := m.Tool("t")
	m.Close()
	require.Empty(t, names())
	require.Empty(t, switches())
	_, err := tool.Run(t.Context(), lua.ToolCall{})
	require.EqualError(t, err, "the plugin was unloaded")

	var none *lua.Manager
	require.Empty(t, none.Tools())
	require.Empty(t, none.ToolSwitches())
	require.Nil(t, none.Tool("t"))
}

// Whoever still has a tool of before a reload gets the one of after it.
func TestToolAfterAReload(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/guard.lua"
	const tool = `crush.tool("t", { description = "d", agents = AGENTS, run = function() crush.sleep(0.05) return VERSION end })`
	write(t, file, `VERSION, AGENTS = "old", { "coder", "task" } `+tool)
	m, _ := loadFile(t, file)
	old := m.Tool("t")
	run := func(tool *lua.Tool) string {
		result, err := tool.Run(t.Context(), lua.ToolCall{})
		require.NoError(t, err)
		return result.Text
	}
	reload := func(source string) {
		write(t, file, source)
		m.Reload(t.Context())
	}

	kept, done := old.Current(t.Context())
	require.Same(t, old, kept)
	write(t, file, `crush.sleep(0.2) VERSION, AGENTS = "new", { "coder", "task" } `+tool)
	go m.Reload(context.Background())
	require.Eventually(t, m.Reloading, waitFor, tick)
	require.Equal(t, "old", run(kept), "its plugin stays for the call")
	done()
	current, done := old.Current(t.Context())
	require.False(t, m.Reloading(), "it waits for the plugins")
	require.Equal(t, "new", run(current))
	done()

	for _, source := range []string{
		`VERSION, AGENTS = "for others", { "coder" } ` + tool,
		`crush.tool("other", { description = "d", run = function() end })`,
		`this does not load`,
	} {
		reload(source)
		gone, done := old.Current(t.Context())
		require.Nil(t, gone, source)
		done()
	}
	reload(`VERSION, AGENTS = "back", { "coder", "task" } ` + tool)
	back, done := old.Current(t.Context())
	require.Equal(t, "back", run(back))
	done()
	m.SetEnabled(t.Context(), "guard", false)
	gone, _ := old.Current(t.Context())
	require.Nil(t, gone)
}

// A plugin that fails to take the place of a tool must not leave the original
// without what it was going to do about it.
func TestLostTools(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/guard.lua"
	const good = `crush.tool("bash", { replace = true, permission = "ask", run = print }) `
	const bad = `crush.tool("bash", { replace = true, run = print }) ` // no permission
	write(t, file, good+`crush.tool("extra", { description = "d", run = print })
		crush.on("tool.break", function() `+bad+` end)
		crush.on("tool.mend", function() `+good+` end)`)
	m, _ := loadFile(t, file)
	require.Empty(t, m.LostTools())
	var changes atomic.Int32
	m.OnChange(func() { changes.Add(1) })
	m.Emit(t.Context(), "tool.break", "", lua.Event{})
	require.Equal(t, []string{"bash"}, m.LostTools())
	require.Positive(t, changes.Load())
	m.Emit(t.Context(), "tool.mend", "", lua.Event{})
	require.Empty(t, m.LostTools())

	for source, want := range map[string][]string{
		good + `crush.typo()`: {"bash"},
		bad:                   {"bash"},
		good + `crush.tool("view", { replace = "yes" })`:                       {"view", "bash"},
		`pcall(crush.tool, "bash", { replace = true })`:                        {"bash"},
		`pcall(crush.tool, "bash", { replace = true }) ` + good:                nil,
		`crush.tool("bash", { description = "d" })`:                            nil,
		`crush.tool("extra", { description = "d", run = print }) crush.typo()`: nil,
		good + `.remove()`: nil,
	} {
		m := luatest.LoadFiles(t, map[string]string{"guard.lua": strings.ReplaceAll(source, " .remove", ".remove")}, lua.Options{}, nil)
		require.Equal(t, want, m.LostTools(), source)
		if err := m.Plugins()[0].Err; len(want) > 0 && err != nil {
			require.ErrorContains(t, err, "until that is fixed the agent has no "+strings.Join(want, " and ")+", which the plugin replaces", source)
			m.SetEnabled(t.Context(), "guard", false)
			require.Empty(t, m.LostTools(), "it is up to the user to do without the plugin")
		}
	}

	// A file that worked before gives away what it is about.
	for _, broken := range []string{`this is not Lua`, `crush.typo() ` + good, `crush.typo()`} {
		write(t, file, broken)
		m.Reload(t.Context())
		require.Equal(t, []string{"bash"}, m.LostTools(), broken)
		require.ErrorContains(t, m.Plugins()[0].Err, "until that is fixed the agent has no bash")
	}
	write(t, file, `crush.notify("no tools anymore")`)
	m.Reload(t.Context())
	require.Empty(t, m.LostTools())
	write(t, file, `crush.typo()`)
	m.Reload(t.Context())
	require.Empty(t, m.LostTools())

	var none *lua.Manager
	require.Empty(t, none.LostTools())
}

// The plugin whose tool another one replaces may be loaded after that.
func TestReplacementsComeLast(t *testing.T) {
	t.Parallel()
	const tool = `crush.tool("deploy", { description = "d", permission = "ask", run = print, replace = REPLACE })`
	m := luatest.LoadFiles(t, map[string]string{
		"a.lua": "REPLACE = true " + tool, "b.lua": "REPLACE = true " + tool, "c.lua": tool,
	}, lua.Options{}, nil)
	var plugins []string
	for _, tool := range m.Tools() {
		plugins = append(plugins, tool.Plugin())
	}
	require.Equal(t, []string{"c", "a", "b"}, plugins)
	require.Equal(t, "b", m.Tool("deploy").Plugin())
	require.NoError(t, m.Tool("deploy").Conflict([]string{"deploy"}))
	require.EqualError(t, m.Tool("deploy").Conflict([]string{"deplyo"}), `there is no tool "deploy" (did you mean "deplyo"?)`)
	require.EqualError(t, m.Tools()[0].Conflict([]string{"deploy"}), "the name is taken; set replace = true to take its place")
}

// What a replacement is for may be back later, such as when the user turns
// another plugin on again.
func TestRejectedReplacementStays(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `crush.tool("deploy", { replace = true, permission = "ask", run = print })`)
	for range 3 {
		m.Tool("deploy").Reject(lua.NoSuchTool("deploy", nil))
	}
	ui.WaitMessages(t, `test: the "deploy" tool failed: there is no tool "deploy"`)
	require.NotNil(t, m.Tool("deploy"))
}

// While plugins are loaded again, those that guard a tool may be missing. But
// one that is about to stop can't wait for the end of that.
func TestCallingToolsDuringAReload(t *testing.T) {
	t.Parallel()
	var m *lua.Manager
	fake := &luatest.Fake{Answer: func(request any) (any, error) {
		switch request.(type) {
		case lua.CallTool, lua.ListTools:
			return nil, fmt.Errorf("reloading=%v", m.Reloading())
		}
		return nil, nil
	}}
	file := t.TempDir() + "/user.lua"
	source := `
		crush.on("tools.use", function(ev)
			crush.notify("ready")
			while not go do crush.sleep(0.001) end
			ev.call, ev.list = select(2, crush.tools.call("bash")), select(2, crush.tools.list())
		end)
		crush.on("stop", function() go = true crush.notify("stopping " .. select(2, crush.tools.call("bash"))) end)`
	write(t, file, source)
	m = luatest.Start(t, lua.Options{Files: func() []string { return []string{file} }}, fake)
	used := make(chan lua.Event, 1)
	go func() { used <- m.Emit(context.Background(), "tools.use", "", lua.Event{}) }()
	fake.WaitMessages(t, "ready")
	write(t, file, `crush.sleep(0.1)`)
	m.Reload(t.Context())
	within(t, func() { require.Equal(t, lua.Event{"call": "reloading=false", "list": "reloading=false"}, <-used) })
	fake.WaitMessages(t, "ready", "stopping reloading=true")
}

func TestRejectedToolLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `crush.tool("bash", { description = "d", run = function() end, view = function() return "x" end })
		crush.tools.disable("bsah")`)
	require.Equal(t, 1, m.Drawers(), "its view draws its calls")
	m.Tool("bash").Reject(errors.New("that name is taken"))
	m.ToolSwitches()[0].Reject(lua.NoSuchTool("bsah", []string{"bash", "edit"}))
	require.Eventually(t, func() bool { return len(ui.Messages()) == 2 }, 30*time.Second, time.Millisecond)
	require.ElementsMatch(t, []string{
		`test: the "bash" tool failed: that name is taken`,
		`test: crush.tools.disable failed: there is no tool "bsah" (did you mean "bash"?)`,
	}, ui.Messages())
	require.Empty(t, m.Tools())
	require.Empty(t, m.ToolSwitches())
	require.Zero(t, m.Drawers())
}

func TestCallingTools(t *testing.T) {
	t.Parallel()
	fake := &luatest.Fake{Answer: func(request any) (any, error) {
		switch r := request.(type) {
		case lua.ListTools:
			return []lua.ToolInfo{
				{Name: "bash", Description: "Runs commands", Enabled: true, Schema: map[string]any{"required": []string{"command"}}},
				{Name: "t", Plugin: "test"},
			}, nil
		case lua.CallTool:
			switch r.Name {
			case "broken":
				return nil, errors.New("there is no tool")
			case "failing":
				return lua.ToolOutput{Text: "exit code 1", Failed: true}, nil
			}
			return lua.ToolOutput{Text: fmt.Sprint(r.Input), Data: map[string]any{"code": 0}}, nil
		}
		return nil, nil
	}}
	m := luatest.Load(t, `
		crush.on("tools.list", function(ev) ev.tools = crush.tools.list() end)
		crush.on("tools.call", function(ev)
			ev.good = { crush.tools.call("bash", { command = "ls" }) }
			ev.none = { crush.tools.call("bash") }
			local text, message = crush.tools.call("failing", {})
			ev.failing = tostring(text) .. " " .. message
			text, message = crush.tools.call("broken", {})
			ev.broken = tostring(text) .. " " .. message
		end)`, fake)
	require.Equal(t, []any{
		map[string]any{"name": "bash", "description": "Runs commands", "enabled": true, "schema": map[string]any{"required": []any{"command"}}},
		map[string]any{"name": "t", "description": "", "enabled": false, "plugin": "test", "schema": map[string]any{}},
	}, m.Emit(t.Context(), "tools.list", "", lua.Event{})["tools"])
	require.Equal(t, lua.Event{
		"good":    []any{"map[command:ls]", map[string]any{"code": 0.0}},
		"none":    []any{"map[]", map[string]any{"code": 0.0}},
		"failing": "nil exit code 1",
		"broken":  "nil there is no tool",
	}, m.Emit(t.Context(), "tools.call", "", lua.Event{}))
	require.True(t, slices.Contains(fake.Requests(), any(lua.ListTools{})))
}

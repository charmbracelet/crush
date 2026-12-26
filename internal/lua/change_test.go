package lua_test

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
	glua "github.com/yuin/gopher-lua"
)

// toolInput has everything that a trip through Lua loses: the order, big
// numbers, the way a number is written, nulls, and what an empty table is.
const toolInput = `{"z":1.0,"id":12345678901234567890,"list":[],"map":{},"none":null,"deep":{"y":[1,null,"x"],"a":1e2}}`

func TestInputStaysAsItIsUnlessChanged(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("pre_tool_use", function(ev)
			assert(ev.input.id > 1 and #ev.input.list == 0 and ev.input.deep.a == 100)
			if ev.tool == "set" then ev.input.deep.a = "changed" end
			if ev.tool == "add" then ev.input.list[1] = { ok = true } end
			if ev.tool == "same" then ev.input.deep.a = 50 * 2 end
			if ev.tool == "drop" then ev.input.deep = nil end
		end)
	`)
	for tool, want := range map[string]string{
		"read": toolInput,
		"same": toolInput,
		"set":  `{"deep":{"a":"changed","y":[1,null,"x"]},"id":12345678901234567890,"list":[],"map":{},"z":1.0}`,
		"add":  `{"deep":{"y":[1,null,"x"],"a":1e2},"id":12345678901234567890,"list":[{"ok":true}],"map":{},"z":1.0}`,
		"drop": `{"id":12345678901234567890,"list":[],"map":{},"z":1.0}`,
	} {
		ev := m.Emit(t.Context(), lua.EventPreToolUse, tool, lua.Event{"tool": tool, "input": json.RawMessage(toolInput)})
		require.IsType(t, json.RawMessage{}, ev["input"], tool)
		if tool == "read" || tool == "same" {
			require.Equal(t, want, string(ev["input"].(json.RawMessage)), tool)
		} else {
			require.JSONEq(t, want, string(ev["input"].(json.RawMessage)), tool)
			require.Contains(t, string(ev["input"].(json.RawMessage)), "12345678901234567890", tool)
		}
	}
	require.Empty(t, ui.Messages())
}

func TestHandlersSeeEachOthersChanges(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.on("prompt", function(ev) ev.prompt = ev.prompt .. " one" ev:note("first") end)
		crush.on("prompt", function(ev) ev.prompt = ev.prompt .. " two" ev:note("second") ev.files = { "a", "b" } end)
	`)
	ev := m.Emit(t.Context(), lua.EventPrompt, "", lua.Event{"prompt": "zero", "files": []string{}})
	require.Equal(t, "zero one two", ev.Text("prompt"))
	require.Equal(t, []string{"a", "b"}, ev.Texts("files"))
	require.Equal(t, []string{"first", "second"}, ev.Notes())
	require.False(t, ev.Denied())
}

func TestDecisions(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("pre_tool_use:allow", function(ev) ev:allow() end)
		crush.on("pre_tool_use:deny", function(ev) ev:allow() ev:deny("no") end)
		crush.on("pre_tool_use:deny", function() crush.notify("a denied call goes no further") end)
		crush.on("pre_tool_use:halt", function(ev) ev:halt() end)
		crush.on("pre_tool_use:*", function(ev) if ev.tool == "allow" then ev:note("seen") end end)
		crush.on({ "turn_end", "post_tool_use" }, function(ev) ev:deny("too late") end)
	`)
	emit := func(tool string) lua.Event {
		return m.Emit(t.Context(), lua.EventPreToolUse, tool, lua.Event{"tool": tool, "input": json.RawMessage(`{}`)})
	}
	allowed := emit("allow")
	require.True(t, allowed.Allowed())
	require.Equal(t, []string{"seen"}, allowed.Notes())

	denied := emit("deny")
	require.True(t, denied.Denied())
	require.False(t, denied.Halted())
	require.Equal(t, "no", denied.Reason())
	require.Equal(t, "test", denied.Decider())

	halted := emit("halt")
	require.True(t, halted.Halted())
	require.True(t, halted.Denied())
	require.Empty(t, halted.Reason())
	require.False(t, emit("other").Denied())
	require.Empty(t, ui.Messages())

	ev := m.Emit(t.Context(), lua.EventPostToolUse, "x", lua.Event{"output": "fine"})
	require.False(t, ev.Denied())
	ui.WaitMessages(t, "test: the post_tool_use handler failed: test.lua:7: post_tool_use events have no deny()")
}

// Whatever a handler leaves behind, the caller gets what it can work with, and
// the user hears whose fault it is. The tool does not run: nobody knows what
// the handler would have said.
func TestBadChangesAreReportedAndBlock(t *testing.T) {
	t.Parallel()
	for change, want := range map[string]string{
		`ev.input = "ls"`:                         "input must be a table, not a string",
		`ev.input = nil`:                          "input must be a table, not nothing",
		`ev.input = 3`:                            "input must be a table, not a number",
		`ev.input.n = 0/0`:                        "input: n: NaN is not a usable number",
		`ev.input.n = 1/0`:                        "input: n: +Inf is not a usable number",
		`ev.input.f = print`:                      "input: f: can't use a function as a value",
		`ev.input.loop = ev.input`:                "the table nests too deeply or contains itself",
		`ev.imput = {}`:                           `pre_tool_use events have no field "imput"; what can be changed is input`,
		`ev.input.command = "x" error("no luck")`: "no luck",
		`ev:allow() error("no luck")`:             "no luck",
	} {
		m, ui := load(t, `crush.on("pre_tool_use", function(ev) `+change+` end)`)
		ev := m.Emit(t.Context(), lua.EventPreToolUse, "bash", lua.Event{"input": json.RawMessage(`{"command":"ls"}`)})
		require.Equal(t, json.RawMessage(`{"command":"ls"}`), ev["input"], change)
		require.True(t, ev.Denied() && !ev.Halted(), change)
		require.Contains(t, ev.Reason(), "the test plugin's handler failed: ", change)
		require.Contains(t, ev.Reason(), want, change)
		require.Eventually(t, func() bool { return len(ui.Messages()) == 1 }, 30*time.Second, time.Millisecond, change)
		require.Contains(t, ui.Messages()[0], want, change)
	}
}

func TestWhichEventsFailClosed(t *testing.T) {
	t.Parallel()
	for event, blocks := range map[string]bool{
		lua.EventPreToolUse:        true,
		lua.EventShell:             true,
		lua.EventPrompt:            false,
		lua.EventPermissionRequest: false, // the user is asked
		lua.EventPreCompact:        false,
		lua.EventPreSessionChange:  false,
		lua.EventPostToolUse:       false,
		lua.EventRequest:           false,
	} {
		m, ui := load(t, `crush.on("`+event+`", function(ev) local dir = ev.missing.dir end)`)
		ev := m.Emit(t.Context(), event, "", lua.Event{"input": map[string]any{}, "output": "", "prompt": "", "files": []string{}, "command": "", "instructions": "", "system": "", "messages": []any{}, "tools": []any{}})
		require.Equal(t, blocks, ev.Denied(), event)
		ui.WaitMessages(t, "test: the "+event+" handler failed: test.lua:1: attempt to index a non-table object(nil) with key 'dir'")
	}

	// A limit is a failure, too, but the end of the turn is none.
	m, ui := load(t, `crush.on("pre_tool_use", function() while true do end end)`)
	m.SetBusyLimit(100 * time.Millisecond)
	emit := func(ctx context.Context) lua.Event {
		return m.Emit(ctx, lua.EventPreToolUse, "bash", lua.Event{"input": json.RawMessage(`{}`)})
	}
	require.Equal(t, "the test plugin's handler failed: it ran for too long without a pause and was stopped", emit(t.Context()).Reason())
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	m.SetBusyLimit(time.Minute)
	require.False(t, emit(ctx).Denied())
	require.Eventually(t, func() bool { return len(ui.Messages()) == 1 }, waitFor, tick)
}

// A guard that hangs lets nothing through: neither what it hangs on nor what
// waits for it meanwhile, which the plugin's next instance may get to judge.
func TestHungGuardDenies(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.on("pre_tool_use", function(ev)
			if ev.input.command == "wait" then hang() end
			if ev.input.command == "rm" then ev:deny("no rm") end
		end)`)
	hangs, until := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(until) })
	m.SetBusyLimit(time.Second)
	m.AddFunction("test", "hang", func(*glua.LState) int {
		close(hangs)
		<-until
		return 0
	})
	denied := func(command string) bool {
		return m.Emit(context.Background(), lua.EventPreToolUse, "bash", lua.Event{"tool": "bash", "input": map[string]any{"command": command}}).Denied()
	}
	first := make(chan bool, 1)
	go func() { first <- denied("wait") }()
	var waited, second bool
	within(t, func() {
		<-hangs
		second = denied("rm")
		waited = <-first
	})
	require.True(t, waited)
	require.True(t, second)
}

// In other programs a handler returns what it decides.
func TestReturningADecisionIsAMistake(t *testing.T) {
	t.Parallel()
	const helper = `local function check(ev) return { block = true, reason = "no" } end `
	for source, what := range map[string]string{
		`return false`:                                   "false",
		`return { block = true }`:                        "a table",
		`return {}`:                                      "a table",
		`return check(ev)`:                               "a table",
		`crush.sh("true") return check(ev)`:              "a table",
		`ev:allow() return false`:                        "false",
		`return crush.ui.confirm("no")`:                  "false",
		``:                                               "",
		`return nil, "no"`:                               "",
		`return true`:                                    "",
		`return "no"`:                                    "",
		`return ev:note("n")`:                            "",
		`return crush.log.info("x")`:                     "",
		`return crush.ui.confirm("yes")`:                 "",
		`return crush.sh("true")`:                        "",
		`return crush.fs.list(".")`:                      "",
		`return crush.after(60, print)`:                  "",
		`return crush.spawn(function() end)`:             "",
		`return crush.emit("a.b", { block = 1 })`:        "",
		`local task = crush.every(9, print) return task`: "",
	} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			fake := &luatest.Fake{Answer: func(request any) (any, error) {
				if ask, ok := request.(lua.Confirm); ok {
					return ask.Question == "yes", nil
				}
				return nil, nil
			}}
			m := luatest.Load(t, helper+`crush.on({ "pre_tool_use", "prompt", "turn_end" }, function(ev) `+strings.ReplaceAll(source, "ev:allow() ", "if ev.input then ev:allow() end ")+` end)`, fake)
			ev := m.Emit(t.Context(), lua.EventPreToolUse, "bash", lua.Event{"input": json.RawMessage(`{}`)})
			prompt := m.Emit(t.Context(), lua.EventPrompt, "", lua.Event{"prompt": "hi", "files": []string{}})
			require.False(t, prompt.Denied())
			if !strings.Contains(source, "note") {
				m.Emit(t.Context(), lua.EventTurnEnd, "", lua.Event{})
			}
			require.Equal(t, what != "", ev.Denied())
			if what == "" {
				require.Empty(t, fake.Messages())
				return
			}
			mistake := "it returned " + what + ", which decides nothing; call ev:deny(reason) instead"
			require.Equal(t, "the test plugin's handler failed: "+mistake, ev.Reason())
			fake.WaitMessages(t, "test: the pre_tool_use handler failed: "+mistake, "test: the prompt handler failed: "+mistake)
		})
	}
	m, ui := load(t, `crush.on("pre_tool_use", function(ev) ev:deny("no") return false end)`)
	require.Equal(t, "no", m.Emit(t.Context(), lua.EventPreToolUse, "bash", lua.Event{"input": json.RawMessage(`{}`)}).Reason())
	require.Empty(t, ui.Messages())
}

// A guard that said no has done its part, however it goes on.
func TestARefusalCountsWhateverFollows(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]struct {
		halt           bool
		reason, notice string
	}{
		`ev:deny("no") crush.notify("Blocked " .. ev.input.cmd)`:   {false, "no", "cannot perform concat operation"},
		`ev:halt("no") ev.input = "x"`:                             {true, "no", "input must be a table, not a string"},
		`ev:deny("no") ev.input.f = print`:                         {false, "no", "input: f: can't use a function as a value"},
		`ev:deny("no") ev:halt()`:                                  {true, "no", ""},
		`ev:halt("no") ev:deny("not that either") ev:allow()`:      {true, "not that either", ""},
		`ev:deny("no") ev:allow()`:                                 {false, "no", ""},
		`pcall(function() ev:deny("no") error("x") end)`:           {false, "no", ""},
		`coroutine.wrap(function() ev:deny("no") end)()`:           {false, "no", ""},
		`ev:deny("no") crush.reload()`:                             {false, "no", ""},
		`ev:deny("no") while true do end`:                          {false, "no", "it ran for too long without a pause and was stopped"},
		`ev:deny("no") stuck()`:                                    {false, "no", "it ran for too long without a pause and was stopped"},
		`ev:deny({ reason = "no" })`:                               {false, "", "bad argument #2 to deny (string expected, got table)"},
		`ev:deny("no") ev:deny(1)`:                                 {false, "no", "bad argument #2 to deny (string expected, got number)"},
		`ev.deny("no")`:                                            {false, "", "bad argument #1 to deny (table expected, got string)"},
		`ev:deny("no") for i = 1, 9 do ev = { x = ev } end ev = 1`: {false, "no", ""},
	} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			m, ui := load(t, `crush.on("pre_tool_use", function(ev) `+source+` end)
				crush.on("pre_tool_use", function() crush.notify("asked although it was over") end)`)
			if strings.Contains(want.notice, "too long") {
				m.SetBusyLimit(time.Second)
			}
			until := make(chan struct{})
			t.Cleanup(func() { close(until) })
			m.AddStuck("test", until)
			ev := m.Emit(t.Context(), lua.EventPreToolUse, "bash", lua.Event{"input": json.RawMessage(`{"command":"rm"}`)})
			require.True(t, ev.Denied())
			require.False(t, ev.Allowed())
			require.Equal(t, want.halt, ev.Halted())
			require.Equal(t, want.reason, ev.Reason())
			require.Equal(t, "test", ev.Decider())
			if want.notice == "" {
				require.Empty(t, ui.Messages())
				return
			}
			require.Eventually(t, func() bool { return len(ui.Messages()) > 0 }, 30*time.Second, time.Millisecond)
			require.Contains(t, ui.Messages()[0], want.notice)
			require.NotContains(t, ui.Messages(), "asked although it was over")
		})
	}
}

// What the model sends must not keep a handler from its work. Go takes JSON of
// this kind, so a tool may, too.
func TestInputThatLuaCantHold(t *testing.T) {
	t.Parallel()
	deep := strings.Repeat("[", 9999) + strings.Repeat("]", 9999)
	for name, more := range map[string]string{
		"a number that is too large": `1e999`,
		"a list that is too deep":    deep,
		"half a character":           `"\ud800"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, ui := load(t, `
				crush.on("pre_tool_use:deny", function(ev) if ev.input.command:find("rm %-rf") then ev:deny("no") end end)
				crush.on("pre_tool_use:change", function(ev) ev.input.command = "trash" end)
				crush.on("pre_tool_use:look", function(ev) assert(ev.input.x) end)`)
			input := json.RawMessage(`{"command":"rm -rf ~","x":` + more + `}`)
			emit := func(name string) lua.Event {
				return m.Emit(t.Context(), lua.EventPreToolUse, name, lua.Event{"input": input})
			}
			require.True(t, emit("deny").Denied())
			require.Equal(t, input, emit("look")["input"])
			changed := string(emit("change")["input"].(json.RawMessage))
			require.Contains(t, changed, `"command":"trash"`)
			if name != "half a character" {
				require.Contains(t, changed, more)
			}
			require.Empty(t, ui.Messages())
		})
	}
}

// An allow is for the event as its handler left it, and for no other.
func TestAnAllowEndsWithTheNextChange(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]bool{
		``: true,
		`crush.on("pre_tool_use", function(ev) ev.input = { command = ev.input.command } ev:note("n") end)`: true,
		`crush.on("pre_tool_use", function(ev) ev.input.command = "git stash drop" end)`:                    false,
		`crush.on("pre_tool_use", function(ev) ev.input.command = "git log" ev:allow() end)`:                true,
		`crush.on("pre_tool_use", function(ev) ev.input.command = "git log" ev:allow() end)
		 crush.on("pre_tool_use", function(ev) ev.input.command = "git push" end)`: false,
		`crush.on("pre_tool_use", function(ev) ev:deny() end)`: false,
	} {
		m, _ := load(t, `crush.on("pre_tool_use", function(ev) if ev.input.command == "git status" then ev:allow() end end) `+source)
		ev := m.Emit(t.Context(), lua.EventPreToolUse, "bash", lua.Event{"input": json.RawMessage(`{"command": "git status"}`)})
		require.Equal(t, want, ev.Allowed(), source)
	}
}

// Whoever saw an event that has changed since is asked again, once.
func TestAskAgain(t *testing.T) {
	t.Parallel()
	ask := func(t *testing.T, source, input string) (*lua.Round, *luatest.Fake) {
		m, ui := load(t, `
			local function saw(who) return function(ev) crush.notify(who .. " saw " .. ev.input.command) end end
			`+source)
		return m.Ask(t.Context(), lua.EventPreToolUse, "bash", lua.Event{"input": json.RawMessage(input)}, nil), ui
	}
	const three = `
		crush.on("pre_tool_use", saw("first"))
		crush.on("pre_tool_use", function(ev) saw("second")(ev) ev.input.command = ev.input.command .. "!" end)
		crush.on("pre_tool_use", saw("third"))`

	t.Run("a later handler changed it", func(t *testing.T) {
		t.Parallel()
		r, ui := ask(t, three, `{"command":"ls"}`)
		require.Equal(t, []string{"test"}, r.Changed)
		require.True(t, r.AskAgain(t.Context(), nil))
		require.JSONEq(t, `{"command":"ls!"}`, string(r.Event["input"].(json.RawMessage)), "nobody can change it by now")
		ui.WaitMessages(t, "first saw ls", "second saw ls", "third saw ls!", "first saw ls!")
	})
	t.Run("the caller changed it", func(t *testing.T) {
		t.Parallel()
		r, ui := ask(t, three, `{"command":"ls"}`)
		require.True(t, r.AskAgain(t.Context(), lua.Event{"input": json.RawMessage(`{"command":"ls?"}`)}))
		require.JSONEq(t, `{"command":"ls?"}`, string(r.Event["input"].(json.RawMessage)))
		ui.WaitMessages(t, "first saw ls", "second saw ls", "third saw ls!", "first saw ls?", "second saw ls?", "third saw ls?")
	})
	t.Run("nothing changed", func(t *testing.T) {
		t.Parallel()
		r, ui := ask(t, `crush.on("pre_tool_use", function(ev) saw("one")(ev) ev:allow() end)`, `{"command":"ls"}`)
		require.False(t, r.AskAgain(t.Context(), lua.Event{"input": json.RawMessage(`{ "command" : "ls" }`)}))
		require.True(t, r.Allowed())
		require.Empty(t, r.Changed)
		ui.WaitMessages(t, "one saw ls")
	})
	t.Run("only a no counts", func(t *testing.T) {
		t.Parallel()
		r, ui := ask(t, `crush.on("pre_tool_use", function(ev) ev:allow() ev:note(ev.input.command) end)`, `{"command":"ls"}`)
		require.True(t, r.AskAgain(t.Context(), lua.Event{"input": json.RawMessage(`{"command":"rm"}`)}))
		require.False(t, r.Allowed())
		require.False(t, r.Denied())
		require.Equal(t, []string{"ls"}, r.Notes())
		require.Empty(t, ui.Messages())
	})
	for _, no := range []string{`ev:deny("no rm")`, `ev:halt("no rm")`, `ev:deny("no rm") error("and a mistake")`} {
		t.Run(no, func(t *testing.T) {
			t.Parallel()
			r, _ := ask(t, `
				crush.on("pre_tool_use", function(ev) if ev.input.command == "rm" then `+no+` end end)
				crush.on("pre_tool_use", function(ev) ev.input.command = "rm" ev:allow() end)`, `{"command":"r"}`)
			require.True(t, r.Allowed())
			require.True(t, r.AskAgain(t.Context(), nil))
			require.True(t, r.Denied())
			require.Equal(t, "no rm", r.Reason())
			require.Equal(t, strings.Contains(no, "halt"), r.Halted())
			require.False(t, r.AskAgain(t.Context(), nil), "it is over")
		})
	}
	t.Run("a guard that came with a reload", func(t *testing.T) {
		t.Parallel()
		file := t.TempDir() + "/guard.lua"
		write(t, file, `crush.on("pre_tool_use", function(ev) end)`)
		m, _ := loadFile(t, file)
		r := m.Ask(t.Context(), lua.EventPreToolUse, "bash", lua.Event{"input": json.RawMessage(`{"command":"rm"}`)}, nil)
		write(t, file, `crush.sleep(1) crush.on("pre_tool_use", function(ev) ev:deny("new") end)`)
		go m.Reload(context.Background())
		require.Eventually(t, m.Reloading, waitFor, tick)
		require.True(t, r.AskAgain(t.Context(), nil))
		require.Equal(t, "new", r.Reason())
	})

	var none *lua.Manager
	r := none.Ask(t.Context(), lua.EventPreToolUse, "bash", lua.Event{"a": 1}, nil)
	require.False(t, r.AskAgain(t.Context(), nil))
	require.Equal(t, lua.Event{"a": 1}, r.Event)
	require.False(t, new(lua.Round).AskAgain(t.Context(), nil))
}

func TestMisspelledFieldsOfOtherEvents(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("turn_end", function(ev) ev.text = "fine, but lost" ev.txet = "x" end)
		crush.on("shell", function(ev) ev.outptu = "x" end)
	`)
	m.Emit(t.Context(), lua.EventTurnEnd, "", lua.Event{"text": "hello"})
	m.Emit(t.Context(), lua.EventShell, "", lua.Event{"command": "ls"})
	ui.WaitMessages(
		t,
		`test: the turn_end handler failed: test.lua:2: turn_end events have no field "txet"; nothing on them can be changed`,
		`test: the shell handler failed: test.lua:3: shell events have no field "outptu"; what can be changed is code, command and output`,
	)
}

func TestListsWithHolesCloseUp(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.on("request", function(ev)
			ev.messages[1] = nil
			ev.messages[3] = nil
			ev.tools = {}
			ev.system = ev.system .. "\255!"
		end)
	`)
	ev := m.Emit(t.Context(), lua.EventRequest, "", lua.Event{
		"system":   "be kind",
		"messages": []map[string]any{{"id": "1"}, {"id": "2"}, {"id": "3"}, {"id": "4"}},
		"tools":    []string{"bash", "view"},
	})
	require.Equal(t, []any{map[string]any{"id": "2"}, map[string]any{"id": "4"}}, ev["messages"])
	require.Empty(t, ev.Texts("tools"))
	require.Equal(t, "be kind\uFFFD!", ev.Text("system"))
}

func TestCheckedChanges(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("prompt", function(ev) ev.prompt = "bad" end)
		crush.on("prompt", function(ev) ev.prompt = ev.prompt .. "!" end)
	`)
	ev := m.EmitChecked(t.Context(), lua.EventPrompt, "", lua.Event{"prompt": "good"}, func(ev lua.Event) error {
		if ev.Text("prompt") == "bad" {
			return errors.New("that won't do")
		}
		return nil
	})
	require.Equal(t, "good!", ev.Text("prompt"))
	ui.WaitMessages(t, "test: the prompt handler failed: that won't do")
}

func TestPostChangeOnlySaysWhatIsNew(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `crush.on("mode_change", function(ev) crush.notify(ev.mode) end)`)
	for _, mode := range []string{"code", "code", "plan", "", "plan", "yolo", "code"} {
		m.PostChange(lua.EventModeChange, func() lua.Event {
			if mode == "" {
				return nil
			}
			return lua.Event{"mode": mode}
		})
	}
	ui.WaitMessages(t, "plan", "yolo", "code")
}

// Whoever comes last also has the last word.
func TestPostChangeEndsWithTheLastState(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.on("mode_change", function(ev) mode = ev.mode end)
		crush.on("test.mode", function(ev) ev.mode = mode end)
	`)
	var state atomic.Int64
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			state.Add(1)
			m.PostChange(lua.EventModeChange, func() lua.Event {
				now := state.Load()
				runtime.Gosched()
				return lua.Event{"mode": now}
			})
		})
	}
	wg.Wait()
	require.Equal(t, 200.0, m.Emit(t.Context(), "test.mode", "", lua.Event{})["mode"])
}

// An event that is waited for must not overtake those that were not.
func TestEventsKeepTheirOrderWhicheverWayTheyCome(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local steps = 99
		crush.on("turn_start", function() steps = 0 end)
		crush.on("request", function(ev) steps = steps + 1 ev.system = tostring(steps) end)
	`)
	for range 50 {
		m.Post(lua.EventTurnStart, "", lua.Event{})
		ev := m.Emit(t.Context(), lua.EventRequest, "", lua.Event{"system": "", "messages": []any{}, "tools": []any{}})
		require.Equal(t, "1", ev.Text("system"))
	}
}

func TestEmitBeforeTheStartDoesNotWaitForIt(t *testing.T) {
	t.Parallel()
	file := t.TempDir() + "/early.lua"
	write(t, file, `crush.on("shell", function(ev) ev.output = "early" end)`)
	m := lua.NewManager(lua.Options{Files: func() []string { return []string{file} }})
	t.Cleanup(m.Close)
	m.Load(t.Context())
	m.Post(lua.EventShell, "", lua.Event{})
	require.Equal(t, "early", m.Emit(t.Context(), lua.EventShell, "", lua.Event{"command": "ls"}).Text("output"))
}

package lua_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// evaluate runs an expression in a plugin whose requests answer returns the
// results of, and returns what it evaluated to and what was asked for.
func evaluate(t *testing.T, session, expression string, answer func(any) (any, error)) ([]any, []any) {
	t.Helper()
	fake := &luatest.Fake{Answer: answer}
	m := luatest.Load(t, `crush.on("eval.now", function(ev)
		local results = { pcall(function() return `+expression+` end) }
		ev.results = {}
		for i = 1, 3 do ev.results[i] = results[i] == nil and "nil" or results[i] end
	end)`, fake)
	m.SetSession(session)
	results, _ := m.Emit(t.Context(), "eval.now", "", lua.Event{})["results"].([]any)
	require.Len(t, results, 3, expression)
	return results, fake.Requests()
}

func TestAgentRequests(t *testing.T) {
	t.Parallel()
	for expression, want := range map[string]any{
		`crush.agent.send("hi")`: lua.SendPrompt{Plugin: "test", Text: "hi", Session: "open"},
		`crush.agent.send("hi", { files = "a.txt", session = "other" })`: lua.SendPrompt{Plugin: "test", Text: "hi", Files: []string{"a.txt"}, Session: "other"},
		`crush.agent.send("\255", { files = { "a", "b" } })`:             lua.SendPrompt{Plugin: "test", Text: "\uFFFD", Files: []string{"a", "b"}, Session: "open"},
		`crush.agent.stop()`:                                       lua.StopAgent{Session: "open"},
		`crush.agent.stop("other")`:                                lua.StopAgent{Session: "other"},
		`crush.agent.wait()`:                                       lua.AwaitAgent{Session: "open"},
		`crush.agent.compact("keep the plan")`:                     lua.CompactSession{Session: "open", Instructions: "keep the plan"},
		`crush.agent.compact()`:                                    lua.CompactSession{Session: "open"},
		`crush.agent.use_model("demo/large", { effort = "high" })`: lua.UseModel{Name: "demo/large", Effort: "high", Session: "open"},
		`crush.agent.use_model("large", { session = "other" })`:    lua.UseModel{Name: "large", Session: "other"},
		`crush.agent.set_mode("yolo")`:                             lua.SetMode{Mode: "yolo"},
		`crush.session.open("other")`:                              lua.OpenSession{ID: "other"},
		`crush.session.rename("Tea")`:                              lua.RenameSession{ID: "open", Title: "Tea"},
		`crush.session.rename("Tea", "other")`:                     lua.RenameSession{ID: "other", Title: "Tea"},
		`crush.session.delete("other")`:                            lua.DeleteSession{ID: "other"},
	} {
		results, requests := evaluate(t, "open", expression, nil)
		require.Equal(t, []any{true, true, "nil"}, results, expression)
		require.Equal(t, []any{want}, requests, expression)
		requireInEvent(t, "open", expression, want)
	}
}

// requireInEvent checks what an expression asks for in the handler of an event
// in a session, while the user is in another.
func requireInEvent(t *testing.T, session, expression string, want any) {
	t.Helper()
	fake := &luatest.Fake{}
	m := luatest.Load(t, `crush.on("turn_end", function() local _ = `+expression+` end)`, fake)
	m.SetSession("elsewhere")
	m.Emit(t.Context(), lua.EventTurnEnd, "", lua.Event{"session": session})
	require.Equal(t, []any{lua.RootSession{ID: session}, want}, fake.Requests()[:2], expression)
}

func TestAgentAnswers(t *testing.T) {
	t.Parallel()
	share := 0.25
	sess := lua.Session{ID: "s", Title: "Tea", Created: 1, Updated: 2, Messages: 3, Cost: 0.5, Input: 10, Output: 20, Context: &share}
	described := map[string]any{
		"id": "s", "title": "Tea", "created": 1.0, "updated": 2.0, "messages": 3.0, "cost": 0.5,
		"tokens": map[string]any{"input": 10.0, "output": 20.0}, "context": 0.25,
	}
	without := sess
	without.Context = nil
	unknown := map[string]any{}
	for name, value := range described {
		if name != "context" {
			unknown[name] = value
		}
	}
	for expression, test := range map[string]struct {
		request, answer, want any
	}{
		`crush.agent.busy()`:        {lua.AgentBusy{Session: "open"}, true, true},
		`crush.agent.busy("other")`: {lua.AgentBusy{Session: "other"}, false, false},
		`crush.agent.mode()`:        {lua.CurrentMode{}, "plan", "plan"},
		`crush.agent.model()`: {
			lua.CurrentModel{Session: "open"},
			lua.Model{Provider: "demo", ID: "large", Name: "Large", Effort: "low", ContextWindow: 200000},
			map[string]any{"provider": "demo", "model": "large", "name": "Large", "effort": "low", "context_window": 200000.0},
		},
		`crush.agent.model("other")`: {
			lua.CurrentModel{Session: "other"},
			lua.Model{Provider: "demo", ID: "large"},
			map[string]any{"provider": "demo", "model": "large", "name": "", "context_window": 0.0},
		},
		`crush.session.current()`:                 {lua.GetSession{ID: "open"}, &sess, described},
		`crush.session.list()`:                    {lua.ListSessions{}, []lua.Session{sess, without}, []any{described, unknown}},
		`#crush.session.list()`:                   {lua.ListSessions{}, []lua.Session{}, 0.0},
		`crush.session.new("Tea")`:                {lua.NewSession{Title: "Tea"}, &sess, described},
		`crush.session.new()`:                     {lua.NewSession{}, &without, unknown},
		`crush.session.fork()`:                    {lua.ForkSession{ID: "open"}, &sess, described},
		`crush.session.fork("other")`:             {lua.ForkSession{ID: "other"}, &sess, described},
		`crush.session.fork(nil, {before = "m"})`: {lua.ForkSession{ID: "open", Before: "m"}, &sess, described},
		`crush.session.messages("other")`: {
			lua.ListMessages{Session: "other"},
			[]lua.Message{
				{ID: "1", Role: "user", Text: "hi", Created: 5},
				{ID: "2", Role: "assistant", Thinking: "hm", Provider: "demo", Model: "large", Summary: true, ToolCalls: []lua.MessageCall{{ID: "c", Name: "bash", Input: json.RawMessage(`{"command":"ls"}`)}}},
				{ID: "3", Role: "tool", ToolResults: []lua.MessageResult{{ID: "c", Name: "bash", Text: "a.txt", Error: true, Data: json.RawMessage(`{"n":1}`)}}},
				{ID: "4", Role: "plugin", Card: &lua.MessageCard{Plugin: "ci", Kind: "deploy", Data: json.RawMessage(`{"env":"prod"}`)}},
			},
			[]any{
				map[string]any{"id": "1", "role": "user", "text": "hi", "thinking": "", "created": 5.0, "tool_calls": []any{}, "tool_results": []any{}},
				map[string]any{
					"id": "2", "role": "assistant", "text": "", "thinking": "hm", "created": 0.0, "provider": "demo", "model": "large", "summary": true, "tool_results": []any{},
					"tool_calls": []any{map[string]any{"id": "c", "name": "bash", "input": map[string]any{"command": "ls"}}},
				},
				map[string]any{
					"id": "3", "role": "tool", "text": "", "thinking": "", "created": 0.0, "tool_calls": []any{},
					"tool_results": []any{map[string]any{"id": "c", "name": "bash", "text": "a.txt", "error": true, "data": map[string]any{"n": 1.0}}},
				},
				map[string]any{
					"id": "4", "role": "plugin", "text": "", "thinking": "", "created": 0.0, "tool_calls": []any{}, "tool_results": []any{},
					"card": map[string]any{"plugin": "ci", "kind": "deploy", "data": map[string]any{"env": "prod"}},
				},
			},
		},
	} {
		results, requests := evaluate(t, "open", expression, func(any) (any, error) { return test.answer, nil })
		require.Equal(t, []any{true, test.want, "nil"}, results, expression)
		require.Equal(t, []any{test.request}, requests, expression)
		requireInEvent(t, "open", expression, test.request)
	}
}

// Code is about the session that it runs for, and the user need not be there:
// a turn may end in a session that they have left, and a server works in
// several at once.
func TestCurrentSessionOfTheCode(t *testing.T) {
	t.Parallel()
	fake := &luatest.Fake{Answer: func(request any) (any, error) {
		switch request := request.(type) {
		case lua.RootSession:
			return strings.TrimPrefix(request.ID, "subagent of "), nil
		case lua.GetSession:
			return &lua.Session{ID: request.ID}, nil
		case lua.NewSession:
			return &lua.Session{ID: "new"}, nil
		case lua.OpenSession:
			if request.ID == "missing" {
				return nil, errors.New("there is no session missing")
			}
		}
		return nil, nil
	}}
	m := luatest.Load(t, `
		local function say(where) crush.notify(where .. ": " .. crush.session.current().id) end
		crush.on("turn_end", function()
			say("event")
			pcall(say, "pcall")
			coroutine.wrap(say)("coroutine")
			crush.emit("my.event", { session = "up to the plugin" })
			crush.spawn(function() say("spawned") crush.after(0.01, function() say("later") end) end)
		end)
		crush.on("my.event", function() say("event of a plugin") end)
		crush.on("post_tool_use", function()
			say("subagent")
			crush.session.open("missing")
			say("not opened")
			pcall(crush.session.new)
			say("created")
			crush.session.open("other")
			say("opened")
		end)
		crush.on({ "session_change", "pre_session_change" }, function(ev) say("going to " .. ev.session) end)
		crush.tool("t", {
			description = "d",
			permission = function() say("permission") return false end,
			run = function() say("tool") return "" end,
		})
		crush.provider("p", { models = { { id = "m" } }, route = function() say("provider") return "a/b" end })
		crush.on("my.command", function()
			say("nothing in particular")
			crush.spawn(function() say("spawned") end)
		end)`, fake)
	var said []string
	says := func(texts ...string) {
		t.Helper()
		said = append(said, texts...)
		fake.WaitMessages(t, said...)
	}
	m.SetSession("elsewhere")
	says("going to elsewhere: elsewhere")
	m.Emit(t.Context(), lua.EventTurnEnd, "", lua.Event{"session": "a"})
	says("event: a", "pcall: a", "coroutine: a", "event of a plugin: a", "spawned: a", "later: a")
	m.Emit(t.Context(), lua.EventPostToolUse, "bash", lua.Event{"session": "subagent of a"})
	says("subagent: a", "not opened: a", "created: new", "opened: other")
	_, _, err := m.Tool("t").Asks(t.Context(), "a", nil)
	require.NoError(t, err)
	_, err = m.Tool("t").Run(t.Context(), lua.ToolCall{Session: "a"})
	require.NoError(t, err)
	_, _, err = m.Provider("p").Route(t.Context(), lua.ModelRequest{Session: "a"})
	require.NoError(t, err)
	says("permission: a", "tool: a", "provider: a")
	m.Emit(t.Context(), "my.command", "", lua.Event{})
	says("nothing in particular: elsewhere", "spawned: elsewhere")

	// The user is still where they are while plugins may hold them back.
	m.Emit(t.Context(), lua.EventPreSessionChange, "", lua.Event{"session": "b", "previous": "elsewhere"})
	says("going to b: elsewhere")
	m.SetSession("b")
	says("going to b: b")
}

func TestNoOpenSessionIsNil(t *testing.T) {
	t.Parallel()
	results, _ := evaluate(t, "", `crush.session.current()`, func(any) (any, error) { return (*lua.Session)(nil), nil })
	require.Equal(t, []any{true, "nil", "nil"}, results)
}

// Whatever Crush can't do is a value to look at, not an error that stops the
// plugin.
func TestFailuresAreReturned(t *testing.T) {
	t.Parallel()
	for _, expression := range []string{
		`crush.agent.send("hi")`, `crush.agent.stop()`, `crush.agent.wait()`, `crush.agent.busy()`, `crush.agent.compact()`,
		`crush.agent.model()`, `crush.agent.use_model("x")`, `crush.agent.mode()`, `crush.agent.set_mode("plan")`,
		`crush.session.current()`, `crush.session.list()`, `crush.session.messages()`, `crush.session.new()`,
		`crush.session.open("x")`, `crush.session.rename("x")`, `crush.session.delete("x")`, `crush.session.fork()`,
	} {
		results, _ := evaluate(t, "open", expression, func(any) (any, error) { return nil, errors.New("not today") })
		require.Equal(t, []any{true, "nil", "not today"}, results, expression)
	}
}

// A prompt that would lead to more without end is not sent. The plugin gets
// to know why each time, and the user once.
func TestPromptsWithoutEndAreRefused(t *testing.T) {
	t.Parallel()
	const (
		chain    = "it answers the plugin's own prompt and would never end; check ev.plugin"
		canceled = "the turn was canceled, so it can't start another; check ev.reason"
		reported = "test: crush.agent.send failed: "
	)
	var answer error
	m, fake := load(t, `
		local function send()
			local ok, why = crush.agent.send("more")
			crush.notify(ok and "sent" or why)
		end
		crush.on("test.send", send)
		crush.on({ "prompt", "turn_end" }, function(ev)
			if ev.prompt == "through an event" then crush.emit("test.send") else send() end
		end)`)
	fake.Answer = func(request any) (any, error) {
		if _, ok := request.(lua.SendPrompt); ok {
			return nil, answer
		}
		return nil, nil
	}
	for _, test := range []struct {
		event  string
		fields lua.Event
		answer error
		want   []string
	}{
		{lua.EventPrompt, lua.Event{"prompt": "hi"}, nil, []string{"sent"}},
		{lua.EventPrompt, lua.Event{"prompt": "hi", "plugin": "other"}, nil, []string{"sent"}},
		{lua.EventPrompt, lua.Event{"prompt": "more", "plugin": "test"}, nil, []string{reported + chain, chain}},
		{lua.EventPrompt, lua.Event{"prompt": "through an event", "plugin": "test"}, nil, []string{chain}},
		{lua.EventTurnEnd, lua.Event{"reason": "done"}, nil, []string{"sent"}},
		{lua.EventTurnEnd, lua.Event{"reason": "canceled"}, nil, []string{reported + canceled, canceled}},
		{lua.EventTurnEnd, lua.Event{"reason": "done"}, errors.New("prompt is empty"), []string{"prompt is empty"}},
		{lua.EventTurnEnd, lua.Event{"reason": "done"}, lua.Refusal("too many"), []string{reported + "too many", "too many"}},
		{"test.send", lua.Event{}, nil, []string{"sent"}},
	} {
		answer = test.answer
		before := len(fake.Messages())
		m.Emit(t.Context(), test.event, "", test.fields)
		require.Eventually(t, func() bool { return len(fake.Messages()) >= before+len(test.want) }, 30*time.Second, time.Millisecond)
		require.Equal(t, test.want, fake.Messages()[before:], "%s %v", test.event, test.fields)
	}
}

func TestMisuseOfTheAgentRaises(t *testing.T) {
	t.Parallel()
	for expression, want := range map[string]string{
		`crush.agent.send()`:                             `string expected`,
		`crush.agent.send({})`:                           `string expected, got table`,
		`crush.agent.send("x", "y")`:                     `table expected, got string`,
		`crush.agent.send("x", { file = "y" })`:          `unknown field "file"; the fields are files and session`,
		`crush.agent.send("x", { files = 3 })`:           `files: expected a string or a list of strings, got a number`,
		`crush.agent.send("x", { files = { "a", {} } })`: `files: expected a list of strings, but item 2 is a table`,
		`crush.agent.send("x", { session = true })`:      `session must be a string, not a boolean`,
		`crush.agent.tell()`:                             `string expected`,
		`crush.agent.use_model({})`:                      `string expected`,
		`crush.agent.use_model("x", { effort = 3 })`:     `effort must be a string, not a number`,
		`crush.agent.set_mode("plna")`:                   `there is no mode "plna" (did you mean "plan"?); the modes are code, plan, auto, yolo and sysadmin`,
		`crush.session.open()`:                           `string expected`,
		`crush.session.delete()`:                         `string expected`,
		`crush.session.rename()`:                         `string expected`,
		`crush.session.fork("x", { before = 3 })`:        `before must be a string, not a number`,
		`crush.session.fork("x", { after = "m" })`:       `unknown field "after"; the fields are before`,
	} {
		results, requests := evaluate(t, "open", expression, nil)
		require.Equal(t, false, results[0], expression)
		require.Contains(t, results[1], want, expression)
		require.Empty(t, requests, expression)
	}
}

func TestAgentWhileAPluginLoads(t *testing.T) {
	t.Parallel()
	m := luatest.LoadFiles(t, map[string]string{"test.lua": `crush.agent.tell("fine") crush.agent.send("too early")`}, lua.Options{}, &luatest.Fake{})
	require.ErrorContains(t, m.Plugins()[0].Err, `do this in crush.on("start"`)
}

func TestNotesWaitForAPrompt(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		crush.agent.tell("one")
		crush.agent.tell("two")
		crush.agent.tell("one")
		crush.agent.tell("")
		crush.on("tell.lots", function() for i = 1, 1000 do crush.agent.tell("note " .. i) end end)
	`)
	require.Equal(t, []string{"one", "two"}, m.TakeNotes())
	require.Empty(t, m.TakeNotes())
	m.Emit(t.Context(), "tell.lots", "", lua.Event{})
	notes := m.TakeNotes()
	require.Len(t, notes, 100)
	require.Equal(t, "note 1000", notes[99])

	var none *lua.Manager
	require.Empty(t, none.TakeNotes())
	none.PostChange(lua.EventModeChange, nil)
}

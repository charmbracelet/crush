package lua_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/stretchr/testify/require"
)

// askLLM calls crush.llm with the given arguments in a plugin whose host has the
// given answer. It returns the two results.
func askLLM(t *testing.T, args string, answer func(request any) (any, error)) (text, failure any, fake *luatest.Fake) {
	t.Helper()
	fake = &luatest.Fake{NoUI: true, Answer: answer}
	m := luatest.Load(t, `crush.on("ask.it", function(ev) ev.text, ev.failure = crush.llm(`+args+`) end)`, fake)
	ev := m.Emit(t.Context(), "ask.it", "", lua.Event{})
	return ev["text"], ev["failure"], fake
}

func TestLLMAsksTheHost(t *testing.T) {
	t.Parallel()
	hello := func(any) (any, error) { return "hello", nil }

	text, failure, fake := askLLM(t, `"hi"`, hello)
	require.Equal(t, "hello", text)
	require.Nil(t, failure)
	require.Equal(t, []any{lua.LLM{Model: "small", Messages: []lua.LLMMessage{{Role: "user", Text: "hi"}}}}, fake.Requests())

	_, _, fake = askLLM(t, `{
		{ role = "user", text = "a" }, { role = "assistant", text = "b" }, { text = "c" },
	}, { model = "demo/a/b", system = "Be brief", max_tokens = 5, temperature = 0, session = "s" }`, hello)
	require.Equal(t, []any{lua.LLM{
		Model:       "demo/a/b",
		System:      "Be brief",
		Messages:    []lua.LLMMessage{{Role: "user", Text: "a"}, {Role: "assistant", Text: "b"}, {Role: "user", Text: "c"}},
		MaxTokens:   5,
		Temperature: new(0.0),
		Session:     "s",
	}}, fake.Requests())

	text, failure, _ = askLLM(t, `"hi"`, func(any) (any, error) { return nil, errors.New("no credits left") })
	require.Nil(t, text)
	require.Equal(t, "no credits left", failure)
}

func TestLLMStreamsToOnText(t *testing.T) {
	t.Parallel()
	stream := func(request any) (any, error) {
		for _, chunk := range []string{"a", "b", "c"} {
			if err := request.(lua.LLM).OnText(chunk); err != nil {
				return nil, fmt.Errorf("stopped by %w", err)
			}
		}
		return "abc", nil
	}
	fake := &luatest.Fake{Answer: stream}
	m := luatest.Load(t, `
		crush.on("ask.it", function(ev)
			local seen = {}
			ev.text = crush.llm("hi", { on_text = function(chunk) seen[#seen + 1] = chunk crush.sleep(0.001) end })
			ev.seen = table.concat(seen, ",")
			ev.failed = { pcall(crush.llm, "hi", { on_text = function(chunk) if chunk == "b" then error("oops") end end }) }
		end)`, fake)
	ev := m.Emit(t.Context(), "ask.it", "", lua.Event{})
	require.Equal(t, "abc", ev["text"])
	require.Equal(t, "a,b,c", ev["seen"])
	require.Equal(t, []any{false, "test.lua:6: on_text: test.lua:6: oops"}, ev["failed"])
}

func TestLLMStopsWithItsHandler(t *testing.T) {
	t.Parallel()
	m := luatest.Start(t, pluginOptions(t, `crush.on("ask.it", function(ev) ev.text = crush.llm("hi") end)`), nil)
	entered := make(chan struct{})
	m.AttachHost(hostFunc(func(ctx context.Context, _ any) (any, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan lua.Event)
	go func() { done <- m.Emit(ctx, "ask.it", "", lua.Event{}) }()
	<-entered
	cancel()
	select {
	case ev := <-done:
		require.NotContains(t, ev, "text")
	case <-time.After(30 * time.Second):
		t.Fatal("crush.llm went on after its handler was canceled")
	}
}

type hostFunc func(ctx context.Context, request any) (any, error)

func (f hostFunc) Do(ctx context.Context, request any) (any, error) { return f(ctx, request) }

// pluginOptions are the options of a manager with one plugin.
func pluginOptions(t *testing.T, source string) lua.Options {
	t.Helper()
	file := t.TempDir() + "/test.lua"
	write(t, file, source)
	return lua.Options{Files: func() []string { return []string{file} }}
}

func TestModelMistakesAreExplained(t *testing.T) {
	t.Parallel()
	provider := func(spec string) string { return `crush.provider("p", ` + spec + `)` }
	for source, want := range map[string]string{
		`crush.llm()`:         `expected a string or a list of messages, got nothing`,
		`crush.llm({ "hi" })`: `message 1 must be a table with role and text, not a string`,
		`crush.llm({ { role = "system", text = "x" } })`:    `role must be "user" or "assistant", not "system"`,
		`crush.llm({ { role = "assistant", text = "x" } })`: `the last message must be one of the user`,
		`crush.llm({})`:                                                                   `the last message must be one of the user`,
		`crush.llm("hi", { models = "small" })`:                                           `unknown field "models"`,
		`crush.llm("hi", { model = "demo" })`:                                             `model must be "small", "large" or "provider/model", not "demo"`,
		`crush.llm("hi", { max_tokens = -1 })`:                                            `max_tokens can't be -1`,
		`crush.llm("hi", { temperature = 0/0 })`:                                          `temperature can't be NaN`,
		`crush.llm("hi", { on_text = "x" })`:                                              `on_text must be a function, not a string`,
		`crush.llm("hi")`:                                                                 `Crush is still starting`,
		`crush.provider("", {})`:                                                          `an ID can't be empty or have spaces`,
		`crush.provider("a/b", {})`:                                                       `can't have a "/"`,
		`crush.provider("openai", {})`:                                                    `"openai" is one of Crush's own providers`,
		`crush.provider("p")`:                                                             `table expected`,
		provider(`{ models = { { id = "m" } } }`):                                         `needs either run, to answer requests itself, or route`,
		provider(`{ models = { { id = "m" } }, run = print, route = print }`):             `needs either run, to answer requests itself, or route`,
		provider(`{ models = { { id = "m" } }, run = print, fallback = "a/b" }`):          `fallback is for providers with route`,
		provider(`{ models = { { id = "m" } }, route = print, fallback = "a" }`):          `fallback must be "provider/model", not "a"`,
		provider(`{ models = { { id = "m" } }, run = print, name = "a\nb" }`):             `name can't be blank or have line breaks`,
		provider(`{ models = { { id = "m" } }, run = print, color = 1 }`):                 `unknown field "color"`,
		provider(`{ run = print }`):                                                       `models must be a list with at least one model`,
		provider(`{ models = {}, run = print }`):                                          `models must be a list with at least one model`,
		provider(`{ models = { "m" }, run = print }`):                                     `model 1 must be a table with an id, not a string`,
		provider(`{ models = { {} }, run = print }`):                                      `model 1: an ID can't be empty`,
		provider(`{ models = { { id = "m" }, { id = "m" } }, run = print }`):              `model 2: the ID "m" is already taken`,
		provider(`{ models = { { id = "m", size = 1 } }, run = print }`):                  `model 1: unknown field "size"`,
		provider(`{ models = { { id = "m", name = " " } }, run = print }`):                `model 1: name can't be blank`,
		provider(`{ models = { { id = "m", context_window = 1e99 } }, run = f }`):         `run`,
		provider(`{ models = { { id = "m", max_tokens = 1e99 } }, run = print }`):         `model 1: max_tokens can't be 1e+99`,
		provider(`{ models = { { id = "m", cost = 5 } }, run = print }`):                  `model 1: cost must be a table with input and output, not a number`,
		provider(`{ models = { { id = "m", cost = { out = 5 } } }, run = print }`):        `model 1: cost: unknown field "out"`,
		provider(`{ models = { { id = "m", reasoning = "high", x = 1 } }, run = print }`): `unknown field "x"`,
		provider(`{ models = { { id = "m", reasoning = { 1 } } }, run = print }`):         `reasoning must be true or a list of efforts`,
	} {
		m := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{}, nil)
		require.ErrorContains(t, m.Plugins()[0].Err, want, source)
		require.Empty(t, m.Providers(), source)
	}
}

func TestProvidersAndTheirDefaults(t *testing.T) {
	t.Parallel()
	require.Empty(t, (*lua.Manager)(nil).Providers())
	require.Nil(t, (*lua.Manager)(nil).Provider("echo"))

	m, _ := load(t, `
		crush.provider("echo", {
			name = "Echo",
			models = {
				{ id = "echo-1" },
				{ id = "echo-2", name = "Echo 2", context_window = 8000, max_tokens = 500, images = true, reasoning = true,
				  cost = { input = 1, output = 2 } },
				{ id = "echo-3", reasoning = { "low", "max" }, cost = { input = 1, output = 2, cached = 0.1 } },
			},
			run = function() end,
		})
		crush.provider("auto", { models = { { id = "auto" } }, route = function() end })
		local gone = crush.provider("gone", { models = { { id = "m" } }, run = function() end })
		gone.remove()
	`)
	providers := m.Providers()
	require.Len(t, providers, 2)
	require.Equal(t, "Echo", providers[0].Name)
	require.False(t, providers[0].Routes())
	require.Equal(t, []catwalk.Model{
		{ID: "echo-1", Name: "echo-1", ContextWindow: 128_000},
		{
			ID: "echo-2", Name: "Echo 2", ContextWindow: 8000, DefaultMaxTokens: 500,
			Capabilities: catwalk.Capabilities{Vision: true},
			Pricing:      catwalk.Pricing{Input: 1, Output: 2, CacheHit: 1},
			Reasoning: catwalk.Reasoning{
				Thinking:           catwalk.ThinkingToggleable,
				EffortLevels:       catwalk.NewEffortLevels("low", "medium", "high"),
				DefaultEffortLevel: "medium",
			},
		},
		{
			ID: "echo-3", Name: "echo-3", ContextWindow: 128_000,
			Pricing: catwalk.Pricing{Input: 1, Output: 2, CacheHit: 0.1},
			Reasoning: catwalk.Reasoning{
				Thinking:           catwalk.ThinkingToggleable,
				EffortLevels:       catwalk.NewEffortLevels("low", "max"),
				DefaultEffortLevel: "low",
			},
		},
	}, providers[0].Models)
	require.Equal(t, "auto", providers[1].Name)
	require.True(t, providers[1].Routes())
	require.True(t, providers[1].Models[0].Capabilities.Vision, "what a router picks may see images")
	require.Nil(t, m.Provider("gone"))
}

// A plugin that found new models registers its provider again.
func TestProviderRegisteredAgainReplacesTheFirst(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `
		local function add(id) return crush.provider("p", { models = { { id = id } }, run = function() end }) end
		local old = add("old")
		local new = add("new")
		crush.on("old.remove", function() old.remove() end)
		crush.on("new.remove", function() new.remove() end)`)
	require.Len(t, m.Providers(), 1)
	m.Emit(t.Context(), "old.remove", "", lua.Event{})
	require.Equal(t, "new", m.Provider("p").Models[0].ID)
	m.Emit(t.Context(), "new.remove", "", lua.Event{})
	require.Nil(t, m.Provider("p"))
}

// Of two plugins the later one wins, for as long as it is there.
func TestProvidersOfTwoPluginsWithOneID(t *testing.T) {
	t.Parallel()
	plugin := func(name string) string {
		return `local p = crush.provider("p", { name = "` + name + `", models = { { id = "m" } }, run = function() end })
			crush.on("` + name + `.remove", function() p.remove() end)`
	}
	m := luatest.LoadFiles(t, map[string]string{"a.lua": plugin("a"), "b.lua": plugin("b")}, lua.Options{}, nil)
	require.Len(t, m.Providers(), 1)
	require.Equal(t, "b", m.Provider("p").Name)
	m.Emit(t.Context(), "b.remove", "", lua.Event{})
	require.Equal(t, "a", m.Provider("p").Name)
}

// reply records what a provider's run function sends.
type reply struct {
	log []string
	err error
}

func (r *reply) add(format string, args ...any) error {
	r.log = append(r.log, fmt.Sprintf(format, args...))
	return r.err
}

func (r *reply) Text(_ context.Context, chunk string) error {
	if chunk == "" {
		return nil
	}
	return r.add("text %s", chunk)
}

func (r *reply) Thinking(_ context.Context, chunk string) error { return r.add("thinking %s", chunk) }

func (r *reply) Tool(_ context.Context, name string, input json.RawMessage) error {
	return r.add("tool %s %s", name, input)
}

func (r *reply) Usage(_ context.Context, u lua.ModelUsage) error {
	if u.Cost == nil {
		return r.add("usage %d %d %d", u.Input, u.Output, u.Cached)
	}
	return r.add("usage %d %d %d $%v", u.Input, u.Output, u.Cached, *u.Cost)
}

// runProvider has a provider with the given run function answer a request.
func runProvider(t *testing.T, run string, request lua.ModelRequest) (*reply, error) {
	t.Helper()
	m, _ := load(t, `crush.provider("p", { models = { { id = "m" } }, run = `+run+` })`)
	r := &reply{}
	return r, m.Provider("p").Run(t.Context(), request, r)
}

func TestRunWritesTheReply(t *testing.T) {
	t.Parallel()
	r, err := runProvider(t, `function(request, reply)
		reply:thinking("hm")
		reply:text("a")
		crush.sleep(0.001)
		reply:text(1)
		reply:tool("bash", { command = "ls", list = { 1, 2 } })
		reply:tool("todos")
		reply:usage { input = 10, output = 2 }
		reply:usage { input = 10, output = 2, cached = 4, cost = 0.5 }
		return "end"
	end`, lua.ModelRequest{})
	require.NoError(t, err)
	require.Equal(t, []string{
		"thinking hm", "text a", "text 1", `tool bash {"command":"ls","list":[1,2]}`, "tool todos {}",
		"usage 10 2 0", "usage 10 2 4 $0.5", "text end",
	}, r.log)
}

func TestRunSeesTheRequest(t *testing.T) {
	t.Parallel()
	r, err := runProvider(t, `function(request, reply)
		local user, assistant, tool = unpack(request.messages)
		return table.concat({
			request.model, request.system, request.max_tokens, request.temperature, request.effort, request.session, #request.messages,
			user.role, user.text, user.images[1].type, user.images[1].data,
			assistant.text == "" and "no text", assistant.thinking, assistant.tool_calls[1].name, assistant.tool_calls[1].input.path,
			tool.role, tool.tool_result.id, tool.tool_result.text, tostring(tool.tool_result.error),
			request.tools[1].name, request.tools[1].schema.properties.path.type,
		}, "|")
	end`, lua.ModelRequest{
		Model:  "m",
		System: "sys",
		Messages: []lua.ModelMessage{
			{Role: "user", Text: "look", Images: []lua.ModelImage{{Type: "image/png", Data: "AAA="}}},
			{Role: "assistant", Thinking: "hm", ToolCalls: []lua.ModelToolCall{{ID: "1", Name: "view", Input: json.RawMessage(`{"path":"a.go"}`)}}},
			{Role: "tool", ToolResult: &lua.ModelToolResult{ID: "1", Text: "gone", Error: true}},
		},
		Tools: []lua.ModelTool{{Name: "view", Schema: map[string]any{
			"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}},
		}}},
		MaxTokens:   100,
		Temperature: new(0.5),
		Effort:      "low",
		Session:     "s1",
	})
	require.NoError(t, err)
	require.Equal(t, []string{"text m|sys|100|0.5|low|s1|3|user|look|image/png|AAA=|no text|hm|view|a.go|tool|1|gone|true|view|string"}, r.log)

	r, err = runProvider(t, `function(request)
		return tostring(request.max_tokens) .. tostring(request.temperature) .. tostring(request.effort) .. #request.messages .. #request.tools
	end`, lua.ModelRequest{Messages: []lua.ModelMessage{}, Tools: []lua.ModelTool{}})
	require.NoError(t, err)
	require.Equal(t, []string{"text nilnilnil00"}, r.log)
}

func TestRunFailures(t *testing.T) {
	t.Parallel()
	for run, want := range map[string]lua.ModelError{
		`function() return nil, "no credits" end`:                              {Message: "no credits"},
		`function() return nil, { retry = true, message = "busy" } end`:        {Message: "busy", Retry: true},
		`function() return nil, { retry = true, "busy" } end`:                  {Message: "busy", Retry: true},
		`function() return { message = "busy" } end`:                           {Message: "busy"},
		`function() return nil, { retry = true } end`:                          {Message: "it gave no reason", Retry: true},
		`function() return nil, { again = true } end`:                          {Message: `unknown field "again"; the fields are message and retry`},
		`function() error("oops") end`:                                         {Message: "test.lua:1: oops"},
		`function() return true end`:                                           {Message: "run must return text, or nil and a message, not a boolean"},
		`function(_, reply) reply.text("x") end`:                               {Message: "test.lua:1: call it with a colon: reply:text(...)"},
		`function(_, reply) reply:text() end`:                                  {Message: "string expected, got nil"},
		`function(_, reply) reply:tool("x", "{}") end`:                         {Message: "expected a table with named fields, got a string"},
		`function(_, reply) reply:tool("x", { 1, 2 }) end`:                     {Message: "expected a table with named fields, got a table"},
		`function(_, reply) reply:tool("x", { n = 1/0 }) end`:                  {Message: "unsupported value: +Inf"},
		`function(_, reply) reply:usage { input = -1 } end`:                    {Message: "input can't be -1"},
		`function(_, reply) reply:usage { tokens = 1 } end`:                    {Message: `unknown field "tokens"`},
		`function(_, reply) reply:shout("x") end`:                              {Message: "attempt to call a non-function object"},
		`function() local t = nil return t.x end`:                              {Message: "attempt to index a non-table object(nil)"},
		`function(_, reply) return nil, setmetatable({}, { __index = 1 }) end`: {Message: "it gave no reason"},
	} {
		_, err := runProvider(t, run, lua.ModelRequest{})
		failed, ok := errors.AsType[*lua.ModelError](err)
		require.True(t, ok, "%s: %v", run, err)
		require.Contains(t, failed.Message, want.Message, run)
		require.Equal(t, want.Retry, failed.Retry, run)
		require.Equal(t, "test", failed.Plugin)
	}
}

func TestRunStopsWithItsRequest(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `crush.provider("p", { models = { { id = "m" } }, run = function() while true do pcall(crush.sleep, 1) end end })`)
	cause := errors.New("the user pressed escape")
	ctx, cancel := context.WithCancelCause(t.Context())
	time.AfterFunc(20*time.Millisecond, func() { cancel(cause) })
	require.Equal(t, cause, m.Provider("p").Run(ctx, lua.ModelRequest{}, &reply{}))
}

// A reply that nobody reads anymore ends the function that writes it.
func TestRunFailsWhenTheReplyIsOver(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `crush.provider("p", { models = { { id = "m" } }, run = function(_, reply) while true do reply:text("x") end end })`)
	err := m.Provider("p").Run(t.Context(), lua.ModelRequest{}, &reply{err: errors.New("over")})
	require.EqualError(t, err, "plugin test: test.lua:1: over")
}

func TestRoute(t *testing.T) {
	t.Parallel()
	for route, want := range map[string]struct{ model, effort, err, report string }{
		`route = function(r) return "demo/" .. r.model end`:                                  {model: "demo/m"},
		`route = function() return "demo/a/b", { effort = "low" } end`:                       {model: "demo/a/b", effort: "low"},
		`route = function() end`:                                                             {err: "route picked no model, and the provider has no fallback"},
		`route = function() return nil, "not today" end`:                                     {err: "not today"},
		`route = function() end, fallback = "demo/big"`:                                      {model: "demo/big"},
		`route = function() return nil, "not today" end, fallback = "demo/big"`:              {model: "demo/big"},
		`route = function() error("oops") end`:                                               {err: "test.lua:1: oops"},
		`route = function() error("oops") end, fallback = "demo/big"`:                        {model: "demo/big", report: "test: the route function of p failed: test.lua:1: oops"},
		`route = function() return "big" end`:                                                {err: `route returned "big", but a model is written "provider/model"`},
		`route = function() return {} end`:                                                   {err: `route must return "provider/model" or nil, not a table`},
		`route = function() return "demo/big", "low" end`:                                    {err: `must be a table such as { effort = "low" }, not a string`},
		`route = function() return "demo/big", { efort = "low" } end`:                        {err: `unknown field "efort"`},
		`route = function() crush.sleep(0.001) return "demo/big" end, fallback = "demo/big"`: {model: "demo/big"},
	} {
		m, ui := load(t, `crush.provider("p", { models = { { id = "m" } }, `+route+` })`)
		model, effort, err := m.Provider("p").Route(t.Context(), lua.ModelRequest{Model: "m"})
		if want.err != "" {
			failed, ok := errors.AsType[*lua.ModelError](err)
			require.True(t, ok, "%s: %v", route, err)
			require.Contains(t, failed.Message, want.err, route)
			continue
		}
		require.NoError(t, err, route)
		require.Equal(t, want.model, model, route)
		require.Equal(t, want.effort, effort, route)
		if want.report != "" {
			ui.WaitMessages(t, want.report)
		}
	}
}

// The user stopping a request must not send it to the fallback.
func TestCanceledRouteDoesNotFallBack(t *testing.T) {
	t.Parallel()
	m, _ := load(t, `crush.provider("p", { models = { { id = "m" } }, fallback = "demo/big", route = function() crush.sleep(60) end })`)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	model, _, err := m.Provider("p").Route(ctx, lua.ModelRequest{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Empty(t, model)
}

func TestHTTPEventsAreNarrowedByProvider(t *testing.T) {
	t.Parallel()
	m, ui := load(t, `
		crush.on("http_request:open*", function(ev) ev.body = "changed" end)
		crush.on("http_request", function(ev) if ev.provider == "demo" then ev:deny("no") end end)`)
	require.Equal(t, "changed", m.Emit(t.Context(), lua.EventHTTPRequest, "openai", lua.Event{"provider": "openai", "body": "b"})["body"])
	require.Equal(t, "b", m.Emit(t.Context(), lua.EventHTTPRequest, "demo", lua.Event{"provider": "demo", "body": "b"})["body"])
	ui.WaitMessages(t, "test: the http_request handler failed: test.lua:3: http_request events have no deny()")
}

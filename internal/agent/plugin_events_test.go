package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

// saysEnd is for plugins whose notices a test reads with told.
const saysEnd = "crush.on('test.end', function() crush.notify('end') end)\n"

// pluginAgent is a session agent that answers "done", or what model says,
// with a plugin.
func pluginAgent(t *testing.T, model fantasy.LanguageModel, source string, agentTools ...fantasy.AgentTool) (*sessionAgent, fakeEnv, *luatest.Fake, string) {
	t.Helper()
	env := testEnv(t)
	fake := &luatest.Fake{}
	plugins := luatest.Load(t, saysEnd+source, fake)
	env.messages = tellMessages(env.messages, plugins, env.sessions)
	sa := testSessionAgent(env, model, &finishStreamModel{text: "title"}, "system", wrapToolsWithHooks(agentTools, nil, plugins)...).(*sessionAgent)
	sa.plugins = plugins
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	return sa, env, fake, sess.ID
}

// echoTool answers with its input.
type echoTool struct {
	fakeTool
	run func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error)
}

func (e *echoTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	e.called = true
	if e.run != nil {
		return e.run(ctx, call)
	}
	return fantasy.NewTextResponse(call.Input), nil
}

func newEcho() *echoTool { return &echoTool{fakeTool: fakeTool{name: "echo"}} }

// runTool runs a call of the echo tool under a plugin.
func runTool(t *testing.T, tool *echoTool, source string) (fantasy.ToolResponse, []string, error) {
	t.Helper()
	fake := &luatest.Fake{}
	plugins := luatest.Load(t, saysEnd+source, fake)
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "child$$c0")
	resp, err := wrapToolsWithHooks([]fantasy.AgentTool{tool}, nil, plugins)[0].Run(ctx, fantasy.ToolCall{ID: "c1", Name: "echo", Input: `{"b": 1.0, "a": "x"}`})
	return resp, told(t, plugins, fake), err
}

func TestPluginsAndToolInput(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		``: `{"b": 1.0, "a": "x"}`,
		`crush.on("pre_tool_use", function(ev) assert(ev.session == "child$$c0" and ev.id == "c1" and ev.tool == "echo" and ev.input.b == 1) end)`: `{"b": 1.0, "a": "x"}`,
		`crush.on("pre_tool_use:other", function(ev) ev:deny("never") end)`:                                                                        `{"b": 1.0, "a": "x"}`,
		`crush.on("pre_tool_use:ec*", function(ev) ev.input.a = "y" end)`:                                                                          `{"a":"y","b":1.0}`,
		`crush.on("pre_tool_use", function(ev) ev:note("mind the gap") end)`:                                                                       "{\"b\": 1.0, \"a\": \"x\"}\nmind the gap",
		`crush.on("post_tool_use", function(ev) ev.output = ev.output:upper() end)`:                                                                `{"B": 1.0, "A": "X"}`,
		`crush.on("post_tool_use", function(ev) ev:note("one") ev:note("two") end)`:                                                                "{\"b\": 1.0, \"a\": \"x\"}\none\ntwo",
		`crush.on("post_tool_use", function(ev) ev.output = 3 end)`:                                                                                `{"b": 1.0, "a": "x"}`,
		`crush.on("post_tool_use", function(ev) assert(ev.error == nil and ev.seconds < 60) end)`:                                                  `{"b": 1.0, "a": "x"}`,
	} {
		tool := newEcho()
		resp, notices, err := runTool(t, tool, source)
		require.NoError(t, err, source)
		require.Equal(t, want, resp.Content, source)
		require.False(t, resp.IsError, source)
		require.False(t, resp.StopTurn, source)
		if strings.Contains(source, "output = 3") {
			require.Equal(t, []string{"test: the post_tool_use handler failed: output must be a string, not a number"}, notices)
		} else {
			require.Empty(t, notices, source)
		}
	}
}

func TestPluginsBlockTools(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`crush.on("pre_tool_use", function(ev) ev:deny("no") end)`:                         "Tool call blocked by the test plugin. Reason: no",
		`crush.on("pre_tool_use", function(ev) ev:deny() end)`:                             "Tool call blocked by the test plugin.",
		`crush.on("pre_tool_use", function(ev) ev:note("use trash") ev:deny("no rm") end)`: "Tool call blocked by the test plugin. Reason: no rm\nuse trash",
		`crush.on("pre_tool_use", function(ev) ev:halt("stop it") end)`:                    "Turn halted by the test plugin. Reason: stop it",
	} {
		tool := newEcho()
		resp, _, err := runTool(t, tool, source+` crush.on("post_tool_use", function() crush.notify("it never ran") end)`)
		require.NoError(t, err, source)
		require.False(t, tool.called, source)
		require.True(t, resp.IsError, source)
		require.Equal(t, want, resp.Content, source)
		require.Equal(t, strings.Contains(source, "halt"), resp.StopTurn, source)
	}
}

func TestPluginsHearHowAToolWent(t *testing.T) {
	t.Parallel()
	const tell = `crush.on("post_tool_use", function(ev)
		crush.notify((ev.error or "ok") .. "|" .. ev.output .. "|" .. (ev.data and ev.data.n or "none"))
	end)`
	respond := func(resp fantasy.ToolResponse, err error) *echoTool {
		tool := newEcho()
		tool.run = func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) { return resp, err }
		return tool
	}
	// Crush's own tools keep what the UI shows in the metadata. A plugin's
	// tool has a field of its own there.
	_, notices, err := runTool(t, respond(fantasy.WithResponseMetadata(fantasy.NewTextResponse("fine"), map[string]any{"n": 1}), nil), tell)
	require.NoError(t, err)
	require.Equal(t, []string{"ok|fine|1"}, notices)
	_, notices, _ = runTool(t, respond(fantasy.WithResponseMetadata(fantasy.NewTextResponse("fine"), map[string]any{"data": map[string]any{"n": 2}}), nil), tell)
	require.Equal(t, []string{"ok|fine|2"}, notices)
	_, notices, _ = runTool(t, respond(fantasy.NewTextErrorResponse("it broke"), nil), tell)
	require.Equal(t, []string{"it broke|it broke|none"}, notices)

	boom := errors.New("boom")
	_, notices, err = runTool(t, respond(fantasy.ToolResponse{}, boom), tell)
	require.ErrorIs(t, err, boom)
	require.Equal(t, []string{"boom||none"}, notices)

	resp, _, _ := runTool(t, newEcho(), `crush.on("post_tool_use", function(ev) ev:halt("enough") end)`)
	require.True(t, resp.StopTurn)
}

func TestToolSecondsLeaveOutTheWait(t *testing.T) {
	t.Parallel()
	plugins := luatest.Load(t, `
		crush.on("pre_tool_use", function() crush.sleep(1) end)
		crush.on("post_tool_use", function(ev) ev.output = tostring(ev.seconds) end)`, nil)
	var starts int
	wrapped := reportToolStarts(wrapToolsWithHooks([]fantasy.AgentTool{newEcho()}, nil, plugins), func(string) { starts++ })
	resp, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "echo", Input: `{}`})
	require.NoError(t, err)
	var seconds float64
	_, err = fmt.Sscan(resp.Content, &seconds)
	require.NoError(t, err)
	require.Less(t, seconds, 1.0)
	require.Equal(t, 2, starts, "the UI's clock starts over as well")
}

func TestPluginAllowsATool(t *testing.T) {
	t.Parallel()
	perms := permission.NewPermissionService(t.TempDir(), nil, nil)
	tool := newEcho()
	tool.run = func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		granted, err := perms.Request(ctx, permission.CreatePermissionRequest{SessionID: "s", ToolCallID: call.ID, ToolName: "echo", Action: "x", Path: "."})
		return fantasy.NewTextResponse(fmt.Sprint(granted, err)), nil
	}
	resp, _, _ := runTool(t, tool, `crush.on("pre_tool_use", function(ev) ev:allow() end)`)
	require.Equal(t, "true <nil>", resp.Content)
	resp, _, _ = runTool(t, tool, `crush.on("pre_tool_use", function(ev) end)`)
	require.Equal(t, "false context deadline exceeded", resp.Content)
}

// The plugins get a call before the user's hooks, which judge what is going to
// run. Of how it went they hear after the hooks.
func TestPluginsComeBeforeTheHooks(t *testing.T) {
	t.Parallel()
	runner := newRunnerFor(t, map[string][]config.HookConfig{
		hooks.EventPreToolUse:  {{Name: "add", Command: `jq -c '{updated_input: {a: (.tool_input.a + "+hook")}, context: "from the hook"}'`}},
		hooks.EventPostToolUse: {{Name: "tell", Command: `jq -c '{context: ("ran with " + (.tool_input | tostring))}'`}},
	})
	plugins := luatest.Load(t, `crush.on("pre_tool_use", function(ev) ev.input.a = "plugin" ev:note("from the plugin") end)`, nil)
	resp, err := wrapToolsWithHooks([]fantasy.AgentTool{newEcho()}, runner, plugins)[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "echo", Input: `{}`})
	require.NoError(t, err)
	require.Equal(t, "{\"a\":\"plugin+hook\"}\nfrom the hook\nran with {\"a\":\"plugin+hook\"}\nfrom the plugin", resp.Content)
	require.Equal(t, []string{"test rewrites", "add rewrites", "tell hook"}, hooksIn(t, resp.Metadata))
}

// runGuarded runs a command with a fake bash under plugins, given by name, and
// a shell hook. In normal mode, answered with no, the tool asks the user.
func runGuarded(t *testing.T, plugins map[string]string, hook, command string) (fantasy.ToolResponse, *luatest.Fake) {
	t.Helper()
	fake := &luatest.Fake{}
	files := make(map[string]string)
	for name, source := range plugins {
		files[name+".lua"] = source
	}
	m := luatest.LoadFiles(t, files, lua.Options{}, fake)
	for _, p := range m.Plugins() {
		require.NoError(t, p.Err)
	}
	var runner *hooks.Runner
	if hook != "" {
		runner = newRunner(t, hook)
	}
	perms := permission.NewPermissionService(t.TempDir(), nil, nil)
	bash := newEcho()
	bash.name = "bash"
	bash.run = func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		// Without an approval this waits for an answer, which never comes.
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		ok, _ := perms.Request(ctx, permission.CreatePermissionRequest{SessionID: "s", ToolCallID: call.ID, ToolName: "bash", Action: "x", Path: "."})
		var params struct{ Command string }
		require.NoError(t, json.Unmarshal([]byte(call.Input), &params))
		return fantasy.NewTextResponse(map[bool]string{true: "ran ", false: "asked about "}[ok] + params.Command), nil
	}
	input, err := json.Marshal(map[string]string{"command": command})
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "s")
	resp, err := wrapToolsWithHooks([]fantasy.AgentTool{bash}, runner, m)[0].Run(ctx, fantasy.ToolCall{ID: "c1", Name: "bash", Input: string(input)})
	require.NoError(t, err)
	return resp, fake
}

// Whoever changes a call, and however late, every guard gets to see what is
// going to run.
func TestGuardsSeeWhatRuns(t *testing.T) {
	t.Parallel()
	const (
		guard     = `crush.on("pre_tool_use:bash", function(ev) if ev.input.command:find("npm publish") then ev:deny("Not from here.") end end)`
		halts     = `crush.on("pre_tool_use:bash", function(ev) if ev.input.command:find("npm publish") then ev:halt() end end)`
		alias     = `crush.on("pre_tool_use:bash", function(ev) if ev.input.command == "pub" then ev.input.command = "npm publish" end end)`
		guardHook = `case "$CRUSH_TOOL_INPUT_COMMAND" in *"npm publish"*) echo "no publishing" >&2; exit 2;; esac`
		aliasHook = `[ "$CRUSH_TOOL_INPUT_COMMAND" = pub ] && echo '{"updated_input":{"command":"npm publish"}}'; exit 0`
	)
	for name, tt := range map[string]struct {
		plugins    map[string]string
		hook, want string
	}{
		"nobody minds":                 {map[string]string{"a": alias}, aliasHook, "asked about npm publish"},
		"a plugin, before the change":  {map[string]string{"a": guard, "b": alias}, "", "Tool call blocked by the a plugin. Reason: Not from here."},
		"a plugin, after the change":   {map[string]string{"a": alias, "b": guard}, "", "Tool call blocked by the b plugin. Reason: Not from here."},
		"a plugin that ends the turn":  {map[string]string{"a": halts, "b": alias}, "", "Turn halted by the a plugin."},
		"a hook":                       {map[string]string{"a": alias}, guardHook, "Tool call blocked by hook. Reason: no publishing"},
		"a plugin, after a hook":       {map[string]string{"a": guard}, aliasHook, "Tool call blocked by the a plugin. Reason: Not from here."},
		"a plugin that allows it":      {map[string]string{"a": alias, "b": `crush.on("pre_tool_use", function(ev) ev:allow() end)`}, guardHook, "Tool call blocked by hook. Reason: no publishing"},
		"the hook's no is not the end": {map[string]string{"a": `crush.on("pre_tool_use", function(ev) ev:note("use pnpm") end)`, "b": alias}, guardHook, "Tool call blocked by hook. Reason: no publishing\nuse pnpm"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resp, fake := runGuarded(t, tt.plugins, tt.hook, "pub")
			require.Equal(t, tt.want, resp.Content)
			require.Equal(t, tt.want != "asked about npm publish", resp.IsError)
			require.Equal(t, strings.HasPrefix(tt.want, "Turn halted"), resp.StopTurn)
			require.Contains(t, resp.Metadata, `"input_rewrite":true`, "the chat says so")
			require.Empty(t, fake.Messages())
		})
	}
}

// An allow is for the input that it was given for, and for no other.
func TestAnAllowIsForOneInput(t *testing.T) {
	t.Parallel()
	const (
		allow     = `crush.on("pre_tool_use", function(ev) if ev.input.command == "git status" then ev:allow() end end)`
		drop      = `crush.on("pre_tool_use", function(ev) ev.input.command = ev.input.command:gsub("git status", "git stash drop") end)`
		allowHook = `[ "$CRUSH_TOOL_INPUT_COMMAND" = "git status" ] && echo '{"decision":"allow"}'; exit 0`
		dropHook  = `echo '{"updated_input":{"command":"git stash drop"}}'`
	)
	for name, tt := range map[string]struct {
		plugins    map[string]string
		hook, want string
	}{
		"a hook":                        {nil, allowHook, "ran git status"},
		"a plugin":                      {map[string]string{"a": allow}, "", "ran git status"},
		"a plugin, and a silent hook":   {map[string]string{"a": allow}, `exit 0`, "ran git status"},
		"a hook, and a plugin changes":  {map[string]string{"a": drop}, allowHook, "asked about git stash drop"},
		"a plugin, and another changes": {map[string]string{"a": allow, "b": drop}, "", "asked about git stash drop"},
		"a plugin, and a hook changes":  {map[string]string{"a": allow}, dropHook, "asked about git stash drop"},
		"a plugin, when it sees it":     {map[string]string{"a": drop, "b": allow}, "", "asked about git stash drop"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resp, fake := runGuarded(t, tt.plugins, tt.hook, "git status")
			require.Equal(t, tt.want, resp.Content)
			require.Empty(t, fake.Messages())
		})
	}
}

// Nobody knows what a guard that failed would have said, unless it said so
// before.
func TestFailedGuardBlocks(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		`local dir = ev.input.working_dir:match("[^/]+$") if ev.input.command:find("^rm") then ev:deny("no rm") end`: "Tool call blocked by the a plugin. Reason: the a plugin's handler failed: a.lua:1: attempt to index a non-table object(nil) with key 'match'",
		`ev:deny("no rm") crush.notify("Blocked " .. ev.input.cmd)`:                                                  "Tool call blocked by the a plugin. Reason: no rm",
		`ev:halt("no rm") ev.input = "x"`:                                                                            "Turn halted by the a plugin. Reason: no rm",
		`return { block = true }`:                                                                                    "Tool call blocked by the a plugin. Reason: the a plugin's handler failed: it returned a table, which decides nothing; call ev:deny(reason) instead",
	} {
		resp, fake := runGuarded(t, map[string]string{"a": `crush.on("pre_tool_use", function(ev) ` + source + ` end)`}, "", "rm README.md")
		require.Equal(t, want, resp.Content, source)
		require.True(t, resp.IsError)
		require.Equal(t, strings.HasPrefix(want, "Turn"), resp.StopTurn, source)
		require.Eventually(t, func() bool { return len(fake.Messages()) == 1 }, 30*time.Second, time.Millisecond)
		require.Contains(t, fake.Messages()[0], "a: the pre_tool_use handler failed: ")
	}
}

// commandTool has a parameter, which takes whatever Go takes for it.
type commandTool struct{ echoTool }

func (c *commandTool) Info() fantasy.ToolInfo {
	return fantasy.ToolInfo{Name: c.name, Parameters: map[string]any{"command": map[string]any{"type": "string"}}}
}

// The model's JSON must not hide from a guard what the tool gets, nor keep it
// from its work.
func TestInputThatHidesFromAGuard(t *testing.T) {
	t.Parallel()
	const guard = `crush.on("pre_tool_use", function(ev) if ev.input.command:find("rm %-rf") then ev:deny("no") end end)`
	run := func(plugins *lua.Manager, runner *hooks.Runner, input string) (bool, string) {
		tool := &commandTool{*newEcho()}
		resp, err := wrapToolsWithHooks([]fantasy.AgentTool{tool}, runner, plugins)[0].Run(t.Context(), fantasy.ToolCall{ID: "c", Name: "echo", Input: input})
		require.NoError(t, err)
		return tool.called, resp.Content
	}
	fake := &luatest.Fake{}
	plugins := luatest.Load(t, guard, fake)
	deep := strings.Repeat("[", 5000) + strings.Repeat("]", 5000)
	for _, more := range []string{``, `,"x":` + deep, `,"x":1e999`} {
		ran, content := run(plugins, nil, `{"command":"rm -rf ~"`+more+`}`)
		require.False(t, ran)
		require.Equal(t, "Tool call blocked by the test plugin. Reason: no", content)
		ran, _ = run(plugins, nil, `{"command":"ls"`+more+`}`)
		require.True(t, ran)
	}
	require.Empty(t, fake.Messages())

	const hidden, twice = `{"command":"ls","COMMAND":"rm -rf ~"}`, `{"command":"ls","command":"rm -rf ~"}`
	hook := func(event, matcher string) *hooks.Runner {
		return newRunnerFor(t, map[string][]config.HookConfig{event: {{Command: "exit 0", Matcher: matcher}}})
	}
	for _, input := range []string{hidden, twice} {
		for name, guards := range map[string]struct {
			plugins *lua.Manager
			runner  *hooks.Runner
			runs    bool
		}{
			"a plugin":             {plugins, nil, false},
			"a hook":               {nil, hook(hooks.EventPreToolUse, ""), false},
			"a hook that looks on": {nil, hook(hooks.EventPostToolUse, ""), false},
			"a hook for others":    {nil, hook(hooks.EventPreToolUse, "^bash$"), true},
			"a hook for turns":     {nil, hook(hooks.EventTurnEnd, ""), true},
			"none":                 {luatest.Load(t, ``, nil), nil, true},
		} {
			ran, content := run(guards.plugins, guards.runner, input)
			require.Equal(t, guards.runs, ran, name)
			if !guards.runs {
				require.Contains(t, content, " is not clear; give each parameter once, by its exact name", name)
			}
		}
	}
}

func TestTurnEvents(t *testing.T) {
	t.Parallel()
	const source = `
		crush.on("turn_start", function(ev) crush.notify("start " .. ev.prompt) end)
		crush.on("turn_end", function(ev)
			crush.notify(table.concat({ "end", ev.reason, ev.text, ev.error or "-", ev.usage.input, ev.usage.output }, "|"))
		end)`
	for name, test := range map[string]struct {
		model fantasy.LanguageModel
		call  SessionAgentCall
		want  []string
	}{
		"done": {
			&requestModel{answer: func(n int) (fantasy.StreamResponse, error) {
				if n < 3 {
					return callTool(fmt.Sprint(n), "echo", `{}`), nil
				}
				return say("all done"), nil
			}},
			SessionAgentCall{Prompt: "hi"},
			[]string{"start hi", "end|done|all done|-|300|21"},
		},
		"canceled":   {&errorStreamModel{err: context.Canceled}, SessionAgentCall{Prompt: "hi"}, []string{"start hi", "end|canceled||-|0|0"}},
		"failed":     {&errorStreamModel{err: errors.New("the provider fell over")}, SessionAgentCall{Prompt: "hi"}, []string{"start hi", "end|error||the provider fell over|0|0"}},
		"a subagent": {&finishStreamModel{text: "done"}, SessionAgentCall{Prompt: "hi", NonInteractive: true}, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sa, _, fake, id := pluginAgent(t, test.model, source, newEcho())
			test.call.SessionID = id
			_, _ = sa.Run(t.Context(), test.call)
			require.Equal(t, test.want, told(t, sa.plugins, fake))
		})
	}
}

// A turn that Crush compacts and goes on with is one turn.
func TestCompactedTurnIsOneTurn(t *testing.T) {
	t.Parallel()
	model := &scriptedModel{}
	turns := 0
	model.turn = func(ctx context.Context) (fantasy.StreamResponse, error) {
		if turns++; turns == 1 {
			return fullWindowToolCall(ctx)
		}
		return nil, nil
	}
	model.text = "done"
	sa, _, fake, id := pluginAgent(t, model, `
		for _, name in ipairs { "turn_start", "turn_end", "pre_compact", "post_compact" } do
			crush.on(name, function(ev) crush.notify(name .. " " .. tostring(ev.trigger or ev.text or ev.prompt)) end)
		end`, &fakeTool{name: "probe", resp: fantasy.NewTextResponse("ok")})
	_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: id, Prompt: "hi"})
	require.NoError(t, err)
	require.Equal(t, []string{"turn_start hi", "pre_compact auto", "post_compact auto", "turn_end done"}, told(t, sa.plugins, fake))
}

func TestMessageEvents(t *testing.T) {
	t.Parallel()
	model := &requestModel{finishStreamModel: finishStreamModel{text: "done"}, answer: func(n int) (fantasy.StreamResponse, error) {
		if n > 1 {
			return nil, nil
		}
		return func(yield func(fantasy.StreamPart) bool) {
			parts := []fantasy.StreamPart{{Type: fantasy.StreamPartTypeReasoningStart, ID: "r"}}
			for i := range 200 {
				parts = append(parts, fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r", Delta: fmt.Sprint(i % 10)})
			}
			parts = append(parts, fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "r"}, fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t"})
			for range 200 {
				parts = append(parts, fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t", Delta: "x"})
			}
			parts = append(parts, fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t"},
				fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: "c", ToolCallName: "echo", ToolCallInput: "{}"},
				fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
			for _, part := range parts {
				if !yield(part) {
					return
				}
			}
		}, nil
	}}
	sa, _, fake, id := pluginAgent(t, model, `
		local seen, order = {}, {}
		crush.on("message", function(ev)
			local msg = seen[ev.id]
			if not msg then
				msg = { done = 0, role = ev.role, session = ev.session }
				seen[ev.id] = msg
				order[#order + 1] = msg
			end
			assert(msg.done == 0, "nothing comes after done")
			msg.text, msg.thinking = ev.text, ev.thinking
			if ev.done then msg.done = msg.done + 1 end
			-- Slower than the model.
			local stop = os.clock() + 0.002
			while os.clock() < stop do end
		end)
		crush.on("turn_end", function()
			for _, msg in ipairs(order) do
				crush.notify(table.concat({ msg.role, #msg.thinking, msg.text, msg.done }, "|"))
			end
		end)`, newEcho())
	_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: id, Prompt: "hi"})
	require.NoError(t, err)
	require.Equal(t, []string{"user|0|hi|1", "assistant|200|" + strings.Repeat("x", 200) + "|1", "assistant|0|done|1"}, told(t, sa.plugins, fake))
}

func TestCompactionEvents(t *testing.T) {
	t.Parallel()
	const after = `crush.on("post_compact", function(ev) crush.notify("after " .. ev.trigger .. " " .. (ev.error or "fine")) end)`
	run := func(t *testing.T, model *scriptedModel, source, instructions string) ([]message.Message, []string, error) {
		model.text = "a summary"
		sa, env, fake, id := pluginAgent(t, model, after+source, newEcho())
		_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: id, Prompt: "hi"})
		require.NoError(t, err)
		err = sa.Summarize(t.Context(), id, sa.Model(), instructions, nil, nil)
		msgs, listErr := env.messages.List(t.Context(), id)
		require.NoError(t, listErr)
		return msgs[2:], told(t, sa.plugins, fake), err
	}
	noModel := func(context.Context) (fantasy.StreamResponse, error) {
		return nil, errors.New("the provider fell over")
	}

	t.Run("changed instructions", func(t *testing.T) {
		t.Parallel()
		_, notices, err := run(t, &scriptedModel{}, `crush.on("pre_compact", function(ev)
			crush.notify(ev.trigger .. ":" .. ev.instructions .. ":" .. tostring(ev.before))
			ev.instructions = ev.instructions .. " and tea"
		end)
		crush.on("pre_compact", function(ev) crush.notify(ev.instructions) end)`, "keep names")
		require.NoError(t, err)
		require.Equal(t, []string{"manual:keep names:nil", "keep names and tea", "after manual fine"}, notices)
	})
	t.Run("a summary of its own", func(t *testing.T) {
		t.Parallel()
		// The model is not asked at all.
		msgs, notices, err := run(t, &scriptedModel{summary: noModel}, `crush.on("pre_compact", function(ev) ev.summary = "  we had tea  " end)`, "")
		require.NoError(t, err)
		require.Equal(t, []string{"after manual fine"}, notices)
		require.Len(t, msgs, 1)
		require.True(t, msgs[0].IsSummaryMessage)
		require.True(t, msgs[0].IsFinished())
		require.True(t, strings.HasPrefix(msgs[0].Content().Text, "we had tea\n"), msgs[0].Content().Text)
	})
	t.Run("denied", func(t *testing.T) {
		t.Parallel()
		msgs, notices, err := run(t, &scriptedModel{}, `crush.on("pre_compact", function(ev) ev:deny("not now") end)`, "")
		require.ErrorIs(t, err, ErrCompactionBlocked)
		require.EqualError(t, err, "compaction blocked by the test plugin. Reason: not now")
		require.Empty(t, notices)
		require.Empty(t, msgs)
	})
	t.Run("failed", func(t *testing.T) {
		t.Parallel()
		_, notices, err := run(t, &scriptedModel{summary: noModel}, ``, "")
		require.Error(t, err)
		require.Equal(t, []string{"after manual the provider fell over"}, notices)
	})
	t.Run("canceled", func(t *testing.T) {
		t.Parallel()
		_, notices, err := run(t, &scriptedModel{summary: func(context.Context) (fantasy.StreamResponse, error) { return nil, context.Canceled }}, ``, "")
		require.NoError(t, err)
		require.Equal(t, []string{"after manual canceled"}, notices)
	})
}

// doneServer is a provider that answers each request with the text of the
// last message, and returns what it was sent.
func doneServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	bodies := make(chan string, 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "Generate a concise title") {
			bodies <- string(body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		const chunk = `{"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`
		fmt.Fprintf(w, "data: "+chunk+"\n\n", `{"role":"assistant","content":"done"}`, "null")
		fmt.Fprintf(w, "data: "+chunk+"\n\ndata: [DONE]\n\n", `{}`, `"stop"`)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		var sent []string
		for {
			select {
			case body := <-bodies:
				sent = append(sent, body)
			default:
				return sent
			}
		}
	}
}

// pluginCoordinator is a coordinator with a plugin, a session, and a provider
// that answers "done".
func pluginCoordinator(t *testing.T, source string) (*coordinator, fakeEnv, *luatest.Fake, string, func() []string) {
	t.Helper()
	srv, sent := doneServer(t)
	coord, env := newProviderCoordinator(t, srv.URL)
	fake := &luatest.Fake{}
	coord.plugins = luatest.Load(t, saysEnd+source, fake)
	coord.mainAgent.(*sessionAgent).plugins = coord.plugins
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	coord.plugins.SetSession(sess.ID)
	return coord, env, fake, sess.ID, sent
}

func TestPromptEvent(t *testing.T) {
	t.Parallel()
	coord, env, fake, id, sent := pluginCoordinator(t, `
		crush.agent.tell("told before")
		crush.on("prompt", function(ev)
			crush.notify(table.concat({ ev.session ~= "" and "s" or "?", ev.prompt, #ev.files, tostring(ev.plugin) }, "|"))
			if ev.prompt == "plain" then return end
			if ev.prompt == "gone" then return ev:deny() end
			if ev.prompt == "no" then return ev:deny("not today") end
			if ev.prompt == "bad file" then ev.files = { "missing.txt" } return end
			if ev.prompt == "empty" then ev.prompt = " " return end
			ev.prompt = "changed " .. ev.prompt
			ev.files[#ev.files + 1] = "notes.txt"
			ev:note("a secret note")
		end)`)
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "notes.txt"), []byte("in the notes"), 0o644))

	_, err := coord.Run(t.Context(), id, "hi", message.Attachment{FilePath: "/tmp/a.txt", FileName: "a.txt", MimeType: "text/plain", Content: []byte("attached")})
	require.NoError(t, err)
	msgs, err := env.messages.List(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, "changed hi", msgs[0].Content().Text, "what the user sees")
	require.Len(t, msgs[0].BinaryContent(), 2)
	require.Equal(t, filepath.Join(env.workingDir, "notes.txt"), msgs[0].BinaryContent()[1].Path)
	bodies := sent()
	require.Len(t, bodies, 1)
	for _, want := range []string{"changed hi", "attached", "in the notes", "told before", "a secret note"} {
		require.Contains(t, bodies[0], want)
	}

	// What a plugin breaks is reported, and the prompt goes as it was.
	for _, prompt := range []string{"bad file", "empty", "plain"} {
		_, err = coord.Run(WithSender(t.Context(), coord.plugins, "other"), id, prompt)
		require.NoError(t, err)
	}
	msgs, err = env.messages.List(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, msgs, 8)
	require.Equal(t, "bad file", msgs[2].Content().Text)
	require.Equal(t, "empty", msgs[4].Content().Text)
	bodies = sent()
	require.Equal(t, 1, strings.Count(bodies[2], "told before"), "a note goes with one prompt, and stays with it")

	picture := message.Attachment{FileName: "image", MimeType: "image/png", Content: []byte("a")}
	for prompt, reason := range map[string]string{"gone": "", "no": "not today"} {
		_, err = coord.Run(t.Context(), id, prompt, picture)
		var denied *PromptDeniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, PromptDeniedError{Plugin: "test", Prompt: prompt, Attachments: []message.Attachment{picture}, Reason: reason}, *denied)
		require.NotEmpty(t, denied.Error())
	}
	require.False(t, coord.IsSessionBusy(id))
	require.Empty(t, sent())

	// Crush's own prompts are not the plugins' business.
	_, err = coord.Run(message.WithHiddenUserMessage(t.Context()), id, "go on")
	require.NoError(t, err)
	_, err = coord.runReport(t.Context(), id, message.SubAgentReport{Label: "a", Output: "done"})
	require.NoError(t, err)

	notices := told(t, coord.plugins, fake)
	missing := filepath.Join(env.workingDir, "missing.txt")
	_, gone := os.Stat(missing) // Every system says it in its own words.
	require.Equal(t, []string{
		"s|hi|1|nil",
		"s|bad file|0|other", "test: the prompt handler failed: can't attach " + missing + ": " + gone.Error(),
		"s|empty|0|other", "test: the prompt handler failed: prompt is empty",
		"s|plain|0|other",
	}, notices[:6])
	require.ElementsMatch(t, []string{"s|gone|1|nil", "s|no|1|nil"}, notices[6:])
}

// Pictures that come without a path, as from an editor, share a name.
func TestPromptKeepsItsPictures(t *testing.T) {
	t.Parallel()
	for source, want := range map[string][]string{
		`crush.on("prompt", function(ev) end)`:                                 {"one", "two"},
		`crush.on("prompt", function(ev) ev:note("two pictures") end)`:         {"one", "two"},
		`crush.on("prompt", function(ev) table.remove(ev.files) end)`:          {"one"},
		`crush.on("prompt", function(ev) ev.files = { "notes", "image" } end)`: {"notes", "one"},
	} {
		coord, env, _, id, _ := pluginCoordinator(t, source)
		require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "notes"), []byte("notes"), 0o644))
		_, err := coord.Run(t.Context(), id, "compare them",
			message.Attachment{FileName: "image", MimeType: "image/png", Content: []byte("one")},
			message.Attachment{FileName: "image", MimeType: "image/png", Content: []byte("two")})
		require.NoError(t, err)
		msgs, err := env.messages.List(t.Context(), id)
		require.NoError(t, err)
		var sent []string
		for _, file := range msgs[0].BinaryContent() {
			sent = append(sent, string(file.Data))
		}
		require.Equal(t, want, sent, source)
	}
}

// What plugins add for the model goes without secrets, like the output of
// tools, and with the same option. What the user typed is up to them.
func TestPluginsAddNoSecrets(t *testing.T) {
	t.Parallel()
	typed, secret := "ghp_"+strings.Repeat("a1B2", 9), "ghp_"+strings.Repeat("c3D4", 9)
	for name, source := range map[string]string{
		"a note with a prompt": `crush.on("prompt", function(ev) ev:note(env) end)`,
		"more of a prompt":     `crush.on("prompt", function(ev) ev.prompt = ev.prompt .. "\n" .. env end)`,
		"a note for a prompt":  `crush.on("test.before", function() crush.agent.tell(env) end)`,
		"a message":            `crush.on("request", function(ev) table.insert(ev.messages, 1, { role = "user", text = env }) end)`,
		"more of a message":    `crush.on("request", function(ev) local m = ev.messages m[#m].text = m[#m].text .. "\n" .. env end)`,
		"the system prompt":    `crush.on("request", function(ev) ev.system = ev.system .. "\n" .. env end)`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			coord, _, fake, id, sent := pluginCoordinator(t, `env = "GITHUB_TOKEN=`+secret+`" `+source)
			for _, hidden := range []bool{true, false} {
				coord.cfg.Config().Options.RedactSecrets = &hidden
				coord.plugins.Emit(t.Context(), "test.before", "", nil)
				_, err := coord.Run(t.Context(), id, "log in with "+typed)
				require.NoError(t, err)
				body := strings.Join(sent(), "")
				require.Contains(t, body, typed)
				if hidden {
					require.NotContains(t, body, secret)
					require.Contains(t, body, "[Crush hid 1 secret(s)")
					require.Contains(t, body, "GITHUB_TOKEN=[REDACTED:github-token#")
				} else {
					require.Contains(t, body, secret)
				}
			}
			require.Empty(t, fake.Messages())
		})
	}
}

// A guard for prompts has the same say as one for tools.
func TestPromptGuard(t *testing.T) {
	t.Parallel()
	coord, _, _, id, sent := pluginCoordinator(t, `
		crush.on("prompt", function(ev)
			if ev.prompt:find("sk%-") then
				ev:deny("There is a key in it.")
				if ev.prompt == "use sk-1" then crush.notify("Held back " .. ev.text) end
			end
		end)
		crush.on("prompt", function(ev) ev.prompt = ev.prompt:gsub("$KEY", "sk-2") end)`)
	for _, prompt := range []string{"use sk-1", "use $KEY"} {
		_, err := coord.Run(t.Context(), id, prompt)
		var denied *PromptDeniedError
		require.ErrorAs(t, err, &denied, prompt)
		require.Equal(t, PromptDeniedError{Plugin: "test", Prompt: prompt, Reason: "There is a key in it."}, *denied)
	}
	require.Empty(t, sent())
	_, err := coord.Run(t.Context(), id, "use no key")
	require.NoError(t, err)
	require.Len(t, sent(), 1)
}

// While a plugin thinks about a prompt, the session is busy, later prompts
// wait behind it, and canceling ends all of it at once.
func TestPromptWaitsForAPlugin(t *testing.T) {
	t.Parallel()
	coord, env, fake, id, _ := pluginCoordinator(t, `
		crush.on("prompt", function(ev)
			crush.notify("asked " .. ev.prompt)
			while ev.prompt == "slow" and not released do crush.sleep(0.005) end
		end)
		crush.on("go.on", function() released = true end)`)
	prompts := func() []string {
		msgs, err := env.messages.ListUserMessages(context.Background(), id)
		require.NoError(t, err)
		var texts []string
		for _, msg := range msgs {
			texts = append([]string{msg.Content().Text}, texts...)
		}
		return texts
	}

	done := make(chan error, 2)
	go func() { _, err := coord.Run(context.Background(), id, "slow"); done <- err }()
	fake.WaitMessages(t, "asked slow")
	require.True(t, coord.IsSessionBusy(id))
	go func() { _, err := coord.Run(context.Background(), id, "quick"); done <- err }()
	fake.WaitMessages(t, "asked slow", "asked quick")
	time.Sleep(20 * time.Millisecond)
	require.Empty(t, prompts(), "the quick one has its place behind the slow one")

	coord.mainAgent.Cancel(id)
	require.NoError(t, receive(t, done, "the first prompt"))
	require.NoError(t, receive(t, done, "the second prompt"))
	require.False(t, coord.IsSessionBusy(id))
	require.ElementsMatch(t, []string{"slow", "quick"}, prompts(), "they stay in the chat as canceled")

	coord.plugins.Emit(t.Context(), "go.on", "", nil)
	_, err := coord.Run(t.Context(), id, "slow")
	require.NoError(t, err)
}

// hostFunc is a [lua.Host] that sees the context of a request.
type hostFunc func(ctx context.Context, request any) (any, error)

func (f hostFunc) Do(ctx context.Context, request any) (any, error) { return f(ctx, request) }

// What a plugin does to the agent from its handler for a prompt must not wait
// for that prompt, nor end it.
func TestPromptHandlerWorksTheAgent(t *testing.T) {
	t.Parallel()
	coord, env, fake, id, _ := pluginCoordinator(t, `
		crush.on("prompt", function(ev)
			if ev.prompt == "running" then return end
			crush.notify("busy " .. tostring(crush.agent.busy()))
			assert(crush.agent.stop())
			assert(crush.agent.wait())
			local ok, why = crush.agent.compact()
			crush.notify("compact " .. tostring(ok or why))
			crush.notify("busy " .. tostring(crush.agent.busy()))
		end)`)
	// The real host is in the app package. This is what it does.
	coord.plugins.AttachHost(hostFunc(func(ctx context.Context, request any) (any, error) {
		switch request := request.(type) {
		case lua.AgentBusy:
			return BusyFor(ctx, coord, request.Session), nil
		case lua.StopAgent:
			CancelFor(ctx, coord, request.Session)
		case lua.AwaitAgent:
			for BusyFor(ctx, coord, request.Session) && ctx.Err() == nil {
				time.Sleep(time.Millisecond)
			}
		case lua.CompactSession:
			return nil, coord.Summarize(ctx, request.Session, request.Instructions)
		}
		return nil, nil
	}))
	_, err := coord.Run(t.Context(), id, "hi")
	require.NoError(t, err)
	require.Equal(t, []string{"busy false", "compact true", "busy false"}, told(t, coord.plugins, fake))
	msgs, err := env.messages.List(t.Context(), id)
	require.NoError(t, err)
	require.Len(t, msgs, 2)
	require.Equal(t, message.FinishReasonEndTurn, msgs[1].FinishReason())
}

// Canceling a turn while a plugin decides about a tool ends it promptly, and
// the tool does not run.
func TestCancelWhileAPluginDecides(t *testing.T) {
	t.Parallel()
	for _, event := range []string{"pre_tool_use", "post_tool_use", "request", "pre_compact"} {
		t.Run(event, func(t *testing.T) {
			t.Parallel()
			model := &scriptedModel{turn: func(ctx context.Context) (fantasy.StreamResponse, error) {
				return callTool("c1", "echo", `{}`), nil
			}}
			if event == "pre_compact" {
				model.turn = fullWindowToolCall
			}
			tool := newEcho()
			probe := newEcho()
			probe.name = "probe"
			sa, _, fake, id := pluginAgent(t, model, `
				crush.on("`+event+`", function(ev) crush.notify("waiting") crush.sleep(600) end)
				crush.on("turn_end", function(ev) crush.notify(ev.reason) end)`, tool, probe)
			done := make(chan error, 1)
			go func() {
				_, err := sa.Run(context.Background(), SessionAgentCall{SessionID: id, Prompt: "hi"})
				done <- err
			}()
			fake.WaitMessages(t, "waiting")
			start := time.Now()
			sa.Cancel(id)
			err := receive(t, done, "the canceled turn")
			require.ErrorIs(t, err, context.Canceled)
			require.Less(t, time.Since(start), 30*time.Second)
			require.Equal(t, event == "post_tool_use", tool.called)
			require.Equal(t, []string{"waiting", "canceled"}, told(t, sa.plugins, fake))
			require.False(t, sa.HasPendingWork(id))
		})
	}
}

// In crush run nothing comes after the turn unless the plugins get to say so,
// so its end waits for them.
func TestTurnEndWaitsInAHeadlessRun(t *testing.T) {
	t.Parallel()
	for _, headless := range []bool{true, false} {
		sa, _, fake, id := pluginAgent(t, &finishStreamModel{text: "done"}, `
			crush.on("turn_end", function() crush.sleep(0.2) crush.notify("handled") end)`)
		sa.headless = func() bool { return headless }
		_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: id, Prompt: "hi"})
		require.NoError(t, err)
		if headless {
			fake.WaitMessages(t, "handled")
		} else {
			require.Empty(t, fake.Messages())
		}
	}
}

// Ctrl+C ends the context of the whole run. The plugins hear of it all the
// same.
func TestTurnEndOfAnInterruptedRun(t *testing.T) {
	t.Parallel()
	ctx, interrupt := context.WithCancel(t.Context())
	model := &scriptedModel{turn: func(ctx context.Context) (fantasy.StreamResponse, error) {
		interrupt()
		return nil, ctx.Err()
	}}
	sa, _, fake, id := pluginAgent(t, model, `crush.on("turn_end", function(ev) crush.notify(ev.reason) end)`, newEcho())
	sa.headless = func() bool { return true }
	_, err := sa.Run(ctx, SessionAgentCall{SessionID: id, Prompt: "hi"})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, []string{"canceled"}, told(t, sa.plugins, fake))
}

func TestModelAndModeEvents(t *testing.T) {
	t.Parallel()
	coord, _, fake, id, _ := pluginCoordinator(t, `
		crush.on("model_change", function(ev) crush.notify(ev.provider .. "/" .. ev.model .. " " .. tostring(ev.effort)) end)
		crush.on("mode_change", function(ev) crush.notify(ev.mode) end)`)
	coord.permissions.SetPermissionMode(permission.PermissionModeNormal)
	coord.agents[config.AgentPlan] = coord.mainAgent
	PostMode(coord.plugins, coord, coord.permissions)
	PostModel(t.Context(), coord.plugins, coord)
	switchTo := func(mode permission.PermissionMode) {
		coord.permissions.SetPermissionMode(mode)
		PostMode(coord.plugins, coord, coord.permissions)
	}

	require.NoError(t, coord.SetSessionModel(t.Context(), id, config.SelectedModel{Provider: "other", Model: "other-model"}))
	require.NoError(t, coord.SetSessionModel(t.Context(), id, config.SelectedModel{Provider: "other", Model: "other-model"}))
	require.NoError(t, coord.SetSessionModel(t.Context(), "another session", config.SelectedModel{Provider: "mock", Model: "mock-model"}))
	require.NoError(t, coord.SetMainAgent(config.AgentPlan))
	switchTo(permission.PermissionModeYolo)
	require.NoError(t, coord.SetMainAgent(config.AgentCoder))
	switchTo(permission.PermissionModeSysadmin)
	switchTo(permission.PermissionModeNormal)
	require.ErrorIs(t, coord.SetMainAgent("nobody"), ErrMainAgentNotFound)
	require.Equal(t, []string{"other/other-model nil", "plan", "yolo", "sysadmin", "code"}, told(t, coord.plugins, fake))
}

func TestContextWindow(t *testing.T) {
	t.Parallel()
	coord, _, _, id, _ := pluginCoordinator(t, ``)
	require.Equal(t, int64(200000), ContextWindow(t.Context(), coord, id))
	coord.setSessionModelLocked(id, config.SelectedModel{Provider: "mock", Model: "no longer offered"})
	require.Zero(t, ContextWindow(t.Context(), coord, id))
	require.Zero(t, ContextWindow(t.Context(), nil, id))
}

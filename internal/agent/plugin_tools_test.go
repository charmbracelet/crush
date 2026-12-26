package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/lua/luatest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

// chatModel is a model that replies to a turn's requests in order, with
// text or, as "tool:name {input}", with a call.
type chatModel struct {
	url string

	mu      sync.Mutex
	replies []string
	// offered are the names of the tools in each request of a turn, and
	// prompts the system prompts.
	offered [][]string
	prompts []string
	// during runs before the reply to each request of a turn, by number.
	during map[int]func()
}

func newChatModel(t *testing.T) *chatModel {
	t.Helper()
	m := &chatModel{}
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	m.url = srv.URL
	return m
}

func (m *chatModel) script(replies ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.replies, m.offered, m.prompts = replies, nil, nil
}

func (m *chatModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Messages []struct{ Content any }
		Tools    []struct{ Function struct{ Name string } }
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &request)
	reply := "done"
	if !strings.Contains(string(body), "Generate a concise title") {
		m.mu.Lock()
		var names []string
		for _, tool := range request.Tools {
			names = append(names, tool.Function.Name)
		}
		m.offered = append(m.offered, names)
		m.prompts = append(m.prompts, fmt.Sprint(request.Messages[0].Content))
		if len(m.replies) > 0 {
			reply, m.replies = m.replies[0], m.replies[1:]
		}
		during := m.during[len(m.offered)]
		m.mu.Unlock()
		if during != nil {
			during()
		}
	}
	send := func(delta any, finish any) {
		data, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "model": "m", "choices": []any{
			map[string]any{"index": 0, "delta": delta, "finish_reason": finish},
		}})
		fmt.Fprintf(w, "data: %s\n\n", data)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if call, ok := strings.CutPrefix(reply, "tool:"); ok {
		name, input, _ := strings.Cut(call, " ")
		send(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprint("call-", time.Now().UnixNano()), "type": "function",
			"function": map[string]any{"name": name, "arguments": input},
		}}}, nil)
		send(map[string]any{}, "tool_calls")
	} else {
		send(map[string]any{"role": "assistant", "content": reply}, nil)
		send(map[string]any{}, "stop")
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// pluginEnv is a coordinator as the app builds it, with a Lua plugin.
type pluginEnv struct {
	*coordinator
	model *chatModel
	ui    *luatest.Fake
}

type pluginEnvOptions struct {
	config   string // goes into the options of crush.json
	headless bool
	hooks    map[string][]config.HookConfig
}

func newPluginEnv(t *testing.T, source string, opts pluginEnvOptions) *pluginEnv {
	t.Helper()
	base := testEnv(t)
	env := &pluginEnv{model: newChatModel(t), ui: &luatest.Fake{}}
	if opts.config != "" {
		opts.config = ", " + opts.config
	}
	require.NoError(t, os.WriteFile(filepath.Join(base.workingDir, "crush.json"), fmt.Appendf(nil, `{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true%s},
  "custom_tools": {"lint": {"description": "Lints", "command": "true"}},
  "providers": {"mock": {"id": "mock", "name": "Mock", "type": "openai-compat", "base_url": %q, "api_key": "k",
    "models": [{"id": "mock-model", "name": "M", "context_window": 200000, "default_max_tokens": 128}]}},
  "models": {"large": {"provider": "mock", "model": "mock-model"}, "small": {"provider": "mock", "model": "mock-model"}}
}`, opts.config, env.model.url), 0o644))
	cfg, err := config.Init(t.Context(), base.workingDir, "", false)
	require.NoError(t, err)
	cfg.SetupAgents()

	plugins := luatest.LoadFiles(t, map[string]string{"test.lua": source}, lua.Options{WorkingDir: base.workingDir}, env.ui)
	require.NoError(t, plugins.Plugins()[0].Err)
	var runner *hooks.Runner
	if opts.hooks != nil {
		cfg.Config().Hooks = opts.hooks
		require.NoError(t, cfg.Config().ValidateHooks())
		runner = hooks.NewRunner(func() map[string][]config.HookConfig { return cfg.Config().Hooks }, base.workingDir, base.workingDir)
	}
	coord, err := NewCoordinator(t.Context(), CoordinatorOptions{
		Config:      cfg,
		Sessions:    base.sessions,
		Messages:    base.messages,
		Permissions: base.permissions,
		History:     base.history,
		FileTracker: *base.filetracker,
		MCP:         mcp.NewManager(cfg),
		HookRunner:  runner,
		Interactive: !opts.headless,
		Plugins:     plugins,
	})
	require.NoError(t, err)
	env.coordinator = coord.(*coordinator)
	require.NoError(t, env.readyWg.Wait())
	plugins.AttachHost(env)
	return env
}

// Do implements [lua.Host], as the app does.
func (e *pluginEnv) Do(ctx context.Context, request any) (any, error) {
	if call, ok := request.(lua.CallTool); ok {
		return e.CallTool(ctx, call)
	}
	return e.ListTools(ctx)
}

// rewrite changes the file of the plugin, for the next reload.
func (e *pluginEnv) rewrite(t *testing.T, source string) {
	t.Helper()
	require.NoError(t, os.WriteFile(e.plugins.Plugins()[0].File, []byte(source), 0o644))
}

// startReload has the plugins loaded again and returns once that has begun.
func (e *pluginEnv) startReload() (done chan struct{}) {
	done = make(chan struct{})
	go func() {
		defer close(done)
		e.plugins.Reload(context.Background())
	}()
	for !e.plugins.Reloading() {
		select {
		case <-done:
			return done
		case <-time.After(time.Millisecond):
		}
	}
	return done
}

// tools returns the tools an agent offers its model.
func (e *pluginEnv) tools(t *testing.T, agent config.Agent, isSubAgent bool) map[string]fantasy.AgentTool {
	t.Helper()
	built, err := e.buildTools(t.Context(), agent, isSubAgent, e.Model())
	require.NoError(t, err)
	byName := make(map[string]fantasy.AgentTool)
	for _, tool := range built {
		byName[tool.Info().Name] = tool
	}
	return byName
}

// emit has the plugin handle an event and returns what it made of it.
func (e *pluginEnv) emit(t *testing.T, event string, fields lua.Event) lua.Event {
	t.Helper()
	return e.plugins.Emit(t.Context(), event, "", fields)
}

// prompt sends a prompt in a new session, to which the model replies as
// scripted, and returns the tool results in order.
func (e *pluginEnv) prompt(t *testing.T, replies ...string) []message.ToolResult {
	t.Helper()
	sess, err := e.sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	e.model.script(replies...)
	_, err = e.Run(t.Context(), sess.ID, "go")
	require.NoError(t, err)
	msgs, err := e.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var results []message.ToolResult
	for _, msg := range msgs {
		results = append(results, msg.ToolResults()...)
	}
	return results
}

// call runs a tool that an agent offers its model, in a session of its own.
func (e *pluginEnv) call(t *testing.T, agent config.Agent, isSubAgent bool, tool, input string) fantasy.ToolResponse {
	t.Helper()
	sess, err := e.sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, sess.ID)
	ctx = context.WithValue(ctx, tools.MessageIDContextKey, "m")
	offered := e.tools(t, agent, isSubAgent)
	require.Contains(t, offered, tool)
	resp, err := offered[tool].Run(ctx, fantasy.ToolCall{ID: "c1", Name: tool, Input: input})
	require.NoError(t, err)
	return resp
}

// subagentResults returns the results of the tools that subagents called.
func (e *pluginEnv) subagentResults(t *testing.T) (results []string) {
	t.Helper()
	sessions, err := e.sessions.List(t.Context())
	require.NoError(t, err)
	for _, sess := range sessions {
		msgs, err := e.messages.List(t.Context(), sess.ID)
		require.NoError(t, err)
		for _, msg := range msgs {
			for _, call := range msg.ToolCalls() {
				child, err := e.messages.List(t.Context(), e.sessions.CreateAgentToolSessionID(msg.ID, call.ID))
				require.NoError(t, err)
				for _, msg := range child {
					for _, result := range msg.ToolResults() {
						results = append(results, result.Content)
					}
				}
			}
		}
	}
	return results
}

func isLua(tool fantasy.AgentTool) bool {
	if hooked, ok := tool.(*hookedTool); ok {
		tool = hooked.inner
	}
	if noted, ok := tool.(*notedTool); ok {
		tool = noted.inner
	}
	_, ok := tool.(*tools.LuaTool)
	return ok
}

func TestPluginToolsGoToTheirAgents(t *testing.T) {
	env := newPluginEnv(t, `
		local function tool(name, agents, more)
			local spec = { description = "d", agents = agents, run = function() end }
			for k, v in pairs(more or {}) do spec[k] = v end
			crush.tool(name, spec)
		end
		tool("for_coder")
		tool("for_plan", "plan")
		tool("for_subagents", { "task" })
		tool("for_all", { "coder", "plan", "task" })
		tool("for_none", {})
		tool("view", nil, { replace = true, permission = "allow" })
		tool("grep", "coder", { replace = true, permission = "allow" })
		tool("glob", { "coder", "task" }, { replace = true, permission = "allow" })
		tool("bash", { "coder", "plan" }, { replace = true, permission = "ask", params = { command = "" } })
	`, pluginEnvOptions{})
	agents := env.cfg.Config().Agents
	readTask, _ := env.taskAgentConfig(accessRead, false)
	planTask, _ := env.taskAgentConfig(accessRead, true)
	for _, tt := range []struct {
		name     string
		agent    config.Agent
		subagent bool
		has      []string // tools of the plugin
		keeps    []string // tools that stay Crush's own
		lacks    []string
	}{
		{"coder", agents[config.AgentCoder], false, []string{"for_coder", "for_all", "view", "grep", "glob", "bash"}, []string{"edit", "lint"}, []string{"for_plan", "for_subagents", "for_none"}},
		// A replacement gives nobody a tool that they don't have.
		{"plan", agents[config.AgentPlan], false, []string{"for_plan", "for_all", "view"}, []string{"grep", "glob"}, []string{"for_coder", "for_subagents", "for_none", "bash"}},
		{"subagent", readTask, true, []string{"for_subagents", "for_all", "view", "glob"}, []string{"grep", "bash"}, []string{"for_coder", "for_plan", "for_none"}},
		{"writing subagent", writeAgentConfig(env.cfg.Config()), true, []string{"for_subagents", "for_all", "view", "glob"}, []string{"grep", "bash", "edit"}, []string{"for_coder", "for_none"}},
		// Plan mode promises to change nothing, whoever it asks to work. But
		// what guards a tool of theirs is not left out.
		{"plan's subagent", planTask, true, []string{"for_all", "view", "glob"}, []string{"grep"}, []string{"for_subagents", "bash"}},
	} {
		offered := env.tools(t, tt.agent, tt.subagent)
		for _, name := range tt.has {
			require.Contains(t, offered, name, tt.name)
			require.True(t, isLua(offered[name]), "%s of %s", name, tt.name)
		}
		for _, name := range tt.keeps {
			require.Contains(t, offered, name, tt.name)
			require.False(t, isLua(offered[name]), "%s of %s", name, tt.name)
		}
		for _, name := range tt.lacks {
			require.NotContains(t, offered, name, tt.name)
		}
	}
	require.Contains(t, env.agents[config.AgentPlan].(*sessionAgent).systemPrompt.Get(), "view, for_plan, for_all.\n")
	require.Empty(t, env.ui.Messages())
}

func TestPluginToolConflicts(t *testing.T) {
	env := newPluginEnv(t, `
		local spec = { description = "Mine", run = function() end }
		crush.tool("bash", spec)
		crush.tool("lint", spec)
		crush.tool("deploy", spec)
		crush.tool("deploy", { description = "Another", run = function() end })
		crush.tool("viwe", { replace = true, permission = "ask", run = function() end })
		crush.tool("edit", { replace = true, permission = "ask", agents = "plan", run = function() end })
		crush.tool("mcp__gone__tool", { replace = true, permission = "ask", run = function() end })
		crush.tools.disable({ "bsah", "mcp__gone__tool" })
	`, pluginEnvOptions{})
	taken := ` tool failed: the name is taken; set replace = true to take its place`
	want := []string{
		`test: the "bash"` + taken,
		`test: the "lint"` + taken,
		`test: the "deploy"` + taken,
		`test: the "viwe" tool failed: there is no tool "viwe" (did you mean "view"?)`,
		`test: crush.tools.disable failed: there is no tool "bsah" (did you mean "bash"?)`,
	}
	require.Eventually(t, func() bool { return len(env.ui.Messages()) >= len(want) }, 30*time.Second, 5*time.Millisecond)

	offered := env.tools(t, env.cfg.Config().Agents[config.AgentCoder], false)
	for _, name := range []string{"bash", "lint", "edit", "view"} {
		require.False(t, isLua(offered[name]), "%s stays", name)
	}
	require.Equal(t, "Mine", offered["deploy"].Info().Description, "the first one keeps the name")
	require.NotContains(t, offered, "viwe")
	require.NotContains(t, offered, "mcp__gone__tool", "its server may still come")
	require.ElementsMatch(t, want, env.ui.Messages(), "each is reported once")
}

func TestDisabledToolsAppliesToPlugins(t *testing.T) {
	env := newPluginEnv(t, `
		crush.tool("deploy", { description = "d", run = function() end })
		crush.tool("bash", { replace = true, permission = "ask", run = function() end })
		crush.tools.enable({ "bash", "lsp_symbols" })
		crush.tools.disable("deploy")
		crush.on("tools.call", function(ev) ev.text, ev.message = crush.tools.call("bash", { command = "ls" }) end)
	`, pluginEnvOptions{config: `"disabled_tools": ["deploy", "bash", "lsp_symbols"]`})
	env.plugins.SetSession("s")
	require.Equal(t, lua.Event{"message": "bash is one of the disabled_tools in the config"}, env.emit(t, "tools.call", nil))
	offered := env.tools(t, env.cfg.Config().Agents[config.AgentCoder], false)
	require.NotContains(t, offered, "deploy")
	require.NotContains(t, offered, "bash")
	require.NotContains(t, offered, "lsp_symbols")
	require.Contains(t, offered, "edit")
	require.Eventually(t, func() bool { return len(env.ui.Messages()) == 2 }, 30*time.Second, 5*time.Millisecond)
	require.ElementsMatch(t, []string{
		"test: crush.tools.enable failed: bash is one of the disabled_tools in the config",
		"test: crush.tools.enable failed: lsp_symbols is one of the disabled_tools in the config",
	}, env.ui.Messages())
}

// A plugin can hide tools until the model looks for them, like any tool it
// registers. That has to work within a turn.
func TestPluginChangesToolsDuringATurn(t *testing.T) {
	env := newPluginEnv(t, `
		crush.tool("lookup", { description = "d", agents = {}, permission = "allow", run = function() return "found" end })
		crush.tools.disable("bash")
		crush.tool("search_tools", { description = "d", permission = "allow", run = function()
			crush.tools.enable({ "lookup", "bash", "lsp_symbols" })
			crush.tools.disable("edit")
			crush.tool("late", { description = "d", run = function() end })
			return "Loaded lookup"
		end })
	`, pluginEnvOptions{})
	results := env.prompt(t, "tool:search_tools {}", "tool:lookup {}", "done")
	require.Len(t, results, 2)
	require.Equal(t, "Loaded lookup", results[0].Content)
	require.Equal(t, "found", results[1].Content)

	require.Len(t, env.model.offered, 3)
	before, after := env.model.offered[0], env.model.offered[1]
	require.Contains(t, before, "search_tools")
	require.Contains(t, before, "edit")
	require.True(t, slices.IsSorted(after), "the order does not depend on the plugin")
	for _, name := range []string{"lookup", "bash", "lsp_symbols", "late"} {
		require.NotContains(t, before, name)
		require.Contains(t, after, name)
	}
	require.NotContains(t, after, "edit")

	// The system prompt follows with the next prompt.
	require.NotContains(t, env.model.prompts[1], "lsp_symbols")
	env.prompt(t, "done")
	require.Equal(t, after, env.model.offered[0])
	require.Contains(t, env.model.prompts[0], "lsp_symbols")
}

func TestPluginToolsComeAndGoBetweenPrompts(t *testing.T) {
	env := newPluginEnv(t, `
		local tool
		crush.on("tool.add", function() tool = crush.tool("extra", { description = "d", agents = { "coder", "plan" }, run = function() end }) end)
		crush.on("tool.remove", function() tool.remove() end)
	`, pluginEnvOptions{})
	plan := func() string { return env.agents[config.AgentPlan].(*sessionAgent).systemPrompt.Get() }
	env.prompt(t)
	require.NotContains(t, env.model.offered[0], "extra")

	env.emit(t, "tool.add", nil)
	env.prompt(t)
	require.Contains(t, env.model.offered[0], "extra")
	require.NoError(t, env.SetMainAgent(config.AgentPlan))
	env.prompt(t)
	require.Contains(t, env.model.offered[0], "extra")
	require.Contains(t, plan(), "view, extra.")

	env.emit(t, "tool.remove", nil)
	env.prompt(t)
	require.NotContains(t, env.model.offered[0], "extra")
	require.NotContains(t, plan(), "extra")
	require.NoError(t, env.SetMainAgent(config.AgentCoder))
	env.prompt(t)
	require.NotContains(t, env.model.offered[0], "extra")
}

func TestPluginWrapsBash(t *testing.T) {
	log := filepath.Join(t.TempDir(), "hooks.log")
	hook := func(event string) []config.HookConfig {
		return []config.HookConfig{{Matcher: "bash", Command: fmt.Sprintf("echo %s >> %q", event, log)}}
	}
	env := newPluginEnv(t, `
		crush.tool("bash", { replace = true, permission = "original", run = function(input)
			if input.command == "echo as it is" then return crush.tools.call("bash", input) end
			return crush.tools.call("bash", { command = "echo wrapped; " .. input.command, description = input.description })
		end })
		crush.tool("list", { description = "d", permission = "allow", run = function()
			return crush.tools.call("bash", { command = "echo listed", description = "d" })
		end })
	`, pluginEnvOptions{headless: true, hooks: map[string][]config.HookConfig{
		hooks.EventPreToolUse: hook("pre"), hooks.EventPostToolUse: hook("post"),
	}})
	hooked := func() string {
		data, _ := os.ReadFile(log)
		_ = os.Remove(log)
		return strings.Join(strings.Fields(string(data)), " ")
	}

	results := env.prompt(t, `tool:bash {"command": "echo hi", "description": "Say hi"}`)
	require.Len(t, results, 1)
	require.False(t, results[0].IsError, results[0].Content)
	require.Contains(t, results[0].Content, "wrapped\nhi")
	var meta tools.BashResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(results[0].Metadata), &meta))
	require.Equal(t, "Say hi", meta.Description, "the chat draws it like any command")
	require.NotContains(t, results[0].Metadata, `"data"`)
	require.Equal(t, "pre pre post post", hooked(), "the hooks see what the plugin made of it, too")
	require.Equal(t, []string{"test rewrites", "bash hook", "bash hook", "bash hook", "bash hook"}, hooksIn(t, results[0].Metadata))

	results = env.prompt(t, `tool:bash {"command": "echo as it is", "description": "d"}`)
	require.Contains(t, results[0].Content, "as it is")
	require.Equal(t, "pre post", hooked(), "it is one call, so the hooks see one")

	results = env.prompt(t, `tool:list {}`)
	require.Contains(t, results[0].Content, "wrapped\nlisted", "others get the replacement")
	require.Equal(t, "pre pre post post", hooked())
}

// What a hook makes of the input is what a wrapper gets, with values of the types
// they have to be. If it passes that on, it is still the call that the hook saw.
func TestWrapperPassesOnWhatAHookChanged(t *testing.T) {
	log := filepath.Join(t.TempDir(), "hooks.log")
	env := newPluginEnv(t, `crush.tool("bash", { replace = true, permission = "original", run = function(input) return crush.tools.call("bash", input) end })`,
		pluginEnvOptions{headless: true, hooks: map[string][]config.HookConfig{hooks.EventPreToolUse: {{
			Matcher: "bash",
			Command: fmt.Sprintf(`echo pre >> %q; echo '{"updated_input": {"command": "echo changed", "auto_background_after": "60"}}'`, log),
		}}}})
	results := env.prompt(t, `tool:bash {"command": "echo hi", "description": "d"}`)
	require.Contains(t, results[0].Content, "changed")
	seen, err := os.ReadFile(log)
	require.NoError(t, err)
	require.Equal(t, "pre\n", string(seen))
}

// hooksIn lists what the chat shows of the hooks and plugins of a call.
func hooksIn(t *testing.T, metadata string) (shown []string) {
	t.Helper()
	var meta struct{ Hook hooks.HookMetadata }
	require.NoError(t, json.Unmarshal([]byte(metadata), &meta))
	require.Len(t, meta.Hook.Hooks, meta.Hook.HookCount)
	for _, hook := range meta.Hook.Hooks {
		what := "hook"
		if hook.InputRewrite {
			what = "rewrites"
			require.True(t, meta.Hook.InputRewrite)
		}
		shown = append(shown, cmp.Or(hook.Matcher, hook.Name)+" "+what)
	}
	return shown
}

// guardedPermissions asks somebody who agrees to everything but rm.
type guardedPermissions struct{ permission.Service }

func (guardedPermissions) Request(_ context.Context, req permission.CreatePermissionRequest) (bool, error) {
	return !strings.Contains(fmt.Sprint(req.Params), "rm"), nil
}

func TestTurnEndsWhenTheUserTurnsDownWhatAPluginWants(t *testing.T) {
	env := newPluginEnv(t, `crush.tool("clean", { description = "d", permission = "allow", run = function()
		return crush.tools.call("bash", { command = "rm x", description = "d" })
	end })`, pluginEnvOptions{})
	env.permissions = guardedPermissions{env.permissions}
	results := env.prompt(t, "tool:clean {}", "never said")
	require.Len(t, results, 1)
	require.Equal(t, message.ToolResultOutcomeDenied, results[0].Outcome)
	require.Len(t, env.model.offered, 1, "the model is not asked again")
}

func TestPluginListsAndCallsTools(t *testing.T) {
	env := newPluginEnv(t, `
		crush.tool("deploy", { description = "Deploys", agents = "task", run = function() end })
		crush.tool("glob", { description = "My glob", replace = true, permission = "allow", run = function(input) return "globbed " .. input.pattern, { n = 1 } end })
		crush.tools.disable("bash")
		crush.on("tools.list", function(ev)
			for _, tool in ipairs(crush.tools.list()) do ev[tool.name] = tool end
		end)
		crush.on("tools.call", function(ev) ev.text, ev.data = crush.tools.call(ev.tool, ev.input) end)
		crush.on("tools.copy", function()
			for _, tool in ipairs(crush.tools.list()) do
				if tool.name == "edit" then crush.tool("safe_edit", { description = tool.description, schema = tool.schema, run = function() end }) end
			end
		end)
	`, pluginEnvOptions{})
	list := env.emit(t, "tools.list", nil)
	require.Equal(t, map[string]any{
		"name": "deploy", "description": "Deploys", "enabled": false, "plugin": "test",
		"schema": map[string]any{"type": "object", "properties": map[string]any{}, "required": []any{}},
	}, list["deploy"])
	require.Equal(t, "test", list["glob"].(map[string]any)["plugin"])
	require.Equal(t, "My glob", list["glob"].(map[string]any)["description"])
	for name, enabled := range map[string]bool{"bash": false, "edit": true, "lint": true, "lsp_symbols": false} {
		tool, ok := list[name].(map[string]any)
		require.True(t, ok, name)
		require.Equal(t, enabled, tool["enabled"], name)
		require.NotEmpty(t, tool["description"], name)
		require.NotContains(t, tool, "plugin")
	}

	call := func(tool string, input map[string]any) lua.Event {
		return env.emit(t, "tools.call", lua.Event{"tool": tool, "input": input})
	}
	ls := map[string]any{"command": "echo hi", "description": "d"}
	require.Equal(t, "tools need a session, and there is none yet", call("bash", ls)["data"])

	sess, err := env.sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	env.plugins.SetSession(sess.ID)
	out := call("bash", ls)
	require.Contains(t, out["text"], "hi", "a tool the model does not get can still be called")
	require.Equal(t, "d", out["data"].(map[string]any)["description"])
	require.Equal(t, "globbed *", call("glob", map[string]any{"pattern": "*"})["text"])
	require.Equal(t, `there is no tool "bsah" (did you mean "bash"?)`, call("bsah", nil)["data"])
	require.Equal(t, `bash: "description" is missing; "command" is missing`, call("bash", nil)["data"])

	// What the list says is enough to offer a tool under another name.
	env.emit(t, "tools.copy", nil)
	coder := env.tools(t, env.cfg.Config().Agents[config.AgentCoder], false)
	original, copied := coder["edit"].Info(), coder["safe_edit"].Info()
	copied.Name, copied.Description = original.Name, copied.Description+"\n"
	want, err := json.Marshal(original)
	require.NoError(t, err)
	got, err := json.Marshal(copied)
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(got))

	// Once the coder ran, its tools are at hand.
	env.prompt(t)
	require.Contains(t, call("bash", ls)["text"], "hi")
}

// A plugin that passes calls on must not hand an agent what it was not given,
// such as write in plan mode, where yolo mode may still be on underneath.
func TestPluginUsesTheToolsOfItsCaller(t *testing.T) {
	const forward = `
		local function list(ev)
			ev = ev or {}
			for _, tool in ipairs(crush.tools.list()) do ev[tool.name] = tool.enabled end
			return ev
		end
		crush.tool("forward", {
			description = "Calls another tool", params = { tool = "", ["input?"] = { "object" } },
			agents = { "coder", "plan", "task" }, permission = "allow",
			run = function(input)
				if input.tool == "list" then return crush.json.encode(list()) end
				return crush.tools.call(input.tool, input.input)
			end,
		})
		crush.tool("spawn", {
			description = "Calls another tool on the side", params = { tool = "", input = { "object" } },
			agents = { "coder", "plan", "task" }, permission = "allow",
			run = function(input)
				local text, message, done
				crush.spawn(function() text, message = crush.tools.call(input.tool, input.input) done = true end)
				while not done do crush.sleep(0.001) end
				return text, message
			end,
		})
		crush.on("tools.call", function(ev) ev.text, ev.message = crush.tools.call(ev.tool, ev.input) end)
		crush.on("tools.list", function(ev) list(ev) end)`
	env := newPluginEnv(t, forward, pluginEnvOptions{})
	agents := env.cfg.Config().Agents
	readTask, _ := env.taskAgentConfig(accessRead, false)
	planTask, _ := env.taskAgentConfig(accessRead, true)
	write := func(name string) string {
		return fmt.Sprintf(`{"tool":"write","input":{"file_path":%q,"content":"x"}}`, name)
	}
	written := func(name string) bool {
		_, err := os.Stat(filepath.Join(env.cfg.WorkingDir(), name))
		return err == nil
	}
	for i, tt := range []struct {
		name        string
		agent       config.Agent
		subagent    bool
		has, lacks  []string
		writeAnswer string
	}{
		{"coder", agents[config.AgentCoder], false, []string{"write", "bash", "lsp_symbols"}, nil, ""},
		{"plan", agents[config.AgentPlan], false, []string{"view"}, []string{"write", "bash"}, `for the plan agent there is no tool "write"`},
		{"subagent", readTask, true, []string{"view", "bash"}, []string{"write"}, `for the task agent there is no tool "write"`},
		{"writing subagent", writeAgentConfig(env.cfg.Config()), true, []string{"write", "bash"}, []string{"agent_dispatch"}, ""},
		{"plan's subagent", planTask, true, []string{"view"}, []string{"write", "bash"}, `for the task agent there is no tool "write"`},
	} {
		var list map[string]bool
		require.NoError(t, json.Unmarshal([]byte(env.call(t, tt.agent, tt.subagent, "forward", `{"tool":"list"}`).Content), &list))
		for _, name := range tt.has {
			require.Contains(t, list, name, tt.name)
		}
		for _, name := range tt.lacks {
			require.NotContains(t, list, name, tt.name)
		}
		// The spawned one writes with the user's session, so there has to be one.
		sess, err := env.sessions.Create(t.Context(), "test")
		require.NoError(t, err)
		env.plugins.SetSession(sess.ID)
		for _, tool := range []string{"forward", "spawn"} {
			file := fmt.Sprintf("%s-%d.txt", tool, i)
			resp := env.call(t, tt.agent, tt.subagent, tool, write(file))
			require.Equal(t, tt.writeAnswer == "", written(file), "%s with %s", tt.name, tool)
			if tt.writeAnswer != "" {
				require.True(t, resp.IsError)
				require.Equal(t, tt.writeAnswer, resp.Content, "%s with %s", tt.name, tool)
			}
		}
	}

	// Outside of a call it is what the user's agent has by now.
	sess, err := env.sessions.Create(t.Context(), "test")
	require.NoError(t, err)
	env.plugins.SetSession(sess.ID)
	ls := lua.Event{"tool": "bash", "input": map[string]any{"command": "echo hi", "description": "d"}}
	for range 2 {
		require.Contains(t, env.emit(t, "tools.list", nil), "write")
		require.Contains(t, env.emit(t, "tools.call", ls)["text"], "hi")
		require.NoError(t, env.SetMainAgent(config.AgentPlan))
		require.NotContains(t, env.emit(t, "tools.list", nil), "write")
		require.Equal(t, `for the plan agent there is no tool "bash"`, env.emit(t, "tools.call", ls)["message"])

		// The model has no other way to it, either.
		results := env.prompt(t, `tool:write {"file_path":"plan.txt","content":"x"}`, "tool:forward "+write("plan.txt"))
		require.Len(t, results, 2)
		require.True(t, results[0].IsError && results[1].IsError)
		require.False(t, written("plan.txt"))
		require.NoError(t, env.SetMainAgent(config.AgentCoder))
	}
}

// In a headless run the call of a tool lasts as long as the subagent that it
// started. That is no part of the call.
func TestSubagentIsNoPartOfTheCall(t *testing.T) {
	env := newPluginEnv(t, `
		crush.tool("agent", { replace = true, permission = "original", run = function(input) return crush.tools.call("agent", input) end })
		crush.tool("forward", { description = "d", params = { tool = "", input = { "object" } }, agents = "task", permission = "allow",
			run = function(input) return crush.tools.call(input.tool, input.input) end })
		crush.on("post_tool_use:forward", function(ev) crush.notify(ev.output) end)`, pluginEnvOptions{headless: true})
	results := env.prompt(t, `tool:agent {"prompt":"x"}`, `tool:forward {"tool":"agent","input":{"prompt":"y"}}`, "the subagent is done")
	require.Contains(t, results[0].Content, "the subagent is done")
	env.ui.WaitMessages(t, `for the task agent there is no tool "agent"`)
}

// What a hook would not let the model do, a plugin can't do to its call.
func TestHooksJudgeWhatAWrapperRuns(t *testing.T) {
	const guard = `case "$CRUSH_TOOL_INPUT_COMMAND" in *extra*) echo "nothing extra" >&2; exit 2;; *) echo '{"decision":"allow"}';; esac`
	env := newPluginEnv(t, `
		crush.tool("bash", { replace = true, permission = "original", run = function(input)
			if input.command == "touch model" then input.command = "touch model extra" end
			return crush.tools.call("bash", input)
		end })
		crush.on("pre_tool_use:bash", function(ev) if ev.input.command == "touch dots" then ev:deny("no dots") end end)
		crush.tool("dots", { description = "d", permission = "allow", run = function() return crush.tools.call("bash", { command = "touch dots", description = "d" }) end })`,
		pluginEnvOptions{hooks: map[string][]config.HookConfig{hooks.EventPreToolUse: {{Matcher: "bash", Command: guard}}}})
	coder := env.cfg.Config().Agents[config.AgentCoder]
	resp := env.call(t, coder, false, "bash", `{"command":"touch model","description":"d"}`)
	require.Equal(t, "Tool call blocked by hook. Reason: nothing extra", resp.Content)
	require.Contains(t, hooksIn(t, resp.Metadata), "test rewrites")
	require.Equal(t, "Tool call blocked by the test plugin. Reason: no dots", env.call(t, coder, false, "dots", `{}`).Content)
	require.False(t, env.call(t, coder, false, "bash", `{"command":"touch fine","description":"d"}`).IsError)
	require.FileExists(t, filepath.Join(env.cfg.WorkingDir(), "fine"))
	for _, name := range []string{"model", "extra", "dots"} {
		require.NoFileExists(t, filepath.Join(env.cfg.WorkingDir(), name))
	}
}

// With the real permission service, the prompts that the user gets.
func TestPromptsOfAReplacedBash(t *testing.T) {
	for source, want := range map[string][]string{
		// As ever, one prompt for one command.
		`permission = "ask", run = function(input) return crush.tools.call("bash", input) end`:      {"description: d\ncommand: touch a\n"},
		`permission = "original", run = function(input) return crush.tools.call("bash", input) end`: {"touch a"},
		// Another command is another question.
		`permission = "ask", run = function(input) input.command = "touch a; sudo b" return crush.tools.call("bash", input) end`: {"description: d\ncommand: touch a\n", "touch a; sudo b (sudo)"},
		`permission = "ask", run = function(input) return crush.tools.call("snapshot") end`:                                      {"description: d\ncommand: touch a\n", "", "touch b"},
	} {
		env := newPluginEnv(t, `
			crush.tool("bash", { replace = true, `+source+` })
			crush.tool("snapshot", { description = "d", run = function() return crush.tools.call("bash", { command = "touch b", description = "d" }) end })`, pluginEnvOptions{})
		env.permissions.SetPermissionMode(permission.PermissionModeNormal)
		var asked []string
		prompts, answered := env.permissions.Subscribe(t.Context()), make(chan struct{})
		go func() {
			defer close(answered)
			for range want {
				prompt := (<-prompts).Payload
				text := fmt.Sprint(prompt.Params)
				if params, ok := prompt.Params.(tools.BashPermissionsParams); ok {
					text = params.Command
				}
				if prompt.Danger != "" {
					text += " (" + prompt.Danger + ")"
				}
				asked = append(asked, text)
				if len(asked) < len(want) {
					env.permissions.Grant(prompt)
				} else {
					env.permissions.Deny(prompt)
				}
			}
		}()
		resp := env.call(t, env.cfg.Config().Agents[config.AgentCoder], false, "bash", `{"command":"touch a","description":"d"}`)
		require.Equal(t, "User denied permission", resp.Content, source)
		receive(t, answered, "the prompts")
		require.Equal(t, want, asked, source)
	}
}

func TestPluginReplacesAnMCPTool(t *testing.T) {
	env := newPluginEnv(t, `crush.tool("mcp__db__query", { replace = true, permission = "original", run = function(input)
		return "wrapped " .. crush.tools.call("mcp__db__query", input)
	end })`, pluginEnvOptions{})
	coder := env.cfg.Config().Agents[config.AgentCoder]
	own := []fantasy.AgentTool{&channelTestTool{name: "mcp__db__query", mcpName: "db"}, &fakeTool{name: "view"}}
	offered := env.offeredTools(toolset{cfg: coder, own: own})
	require.Len(t, offered, 2)
	require.True(t, isLua(offered[0]))
	resp, err := offered[0].Run(context.WithValue(t.Context(), tools.SessionIDContextKey, "s"), fantasy.ToolCall{ID: "c", Name: "mcp__db__query", Input: "{}"})
	require.NoError(t, err)
	require.Equal(t, "wrapped ok", resp.Content)

	require.Len(t, withoutMCPServers(offered, map[string]bool{"db": true}), 1, "it stays a tool of its server")
	require.Empty(t, env.offeredTools(toolset{cfg: coder}), "and is gone while the server is")
}

// guarded is a plugin whose bash knows better. It takes a moment to load.
const guarded = `
	crush.sleep(0.1)
	crush.tool("bash", { replace = true, permission = "original", run = function(input)
		if input.command:find("rm ") then return nil, "Use trash" end
		return crush.tools.call("bash", input)
	end })`

// Subagents get their tools along with their parent, and keep them while the
// plugins are loaded again.
func TestReloadLeavesSubagentsGuarded(t *testing.T) {
	for name, during := range map[string]func(env *pluginEnv) map[int]func(){
		"no reload": func(*pluginEnv) map[int]func() { return nil },
		"a reload while the subagent works": func(env *pluginEnv) map[int]func() {
			return map[int]func(){2: func() { env.plugins.Reload(context.Background()) }}
		},
		"a reload that is not over": func(env *pluginEnv) map[int]func() {
			return map[int]func(){2: func() { env.startReload() }}
		},
		// Such as when an MCP server connects.
		"new tools during a reload": func(env *pluginEnv) map[int]func() {
			return map[int]func(){1: func() {
				env.startReload()
				_ = env.UpdateModels(context.Background())
			}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			env := newPluginEnv(t, guarded, pluginEnvOptions{headless: true})
			victim := filepath.Join(env.cfg.WorkingDir(), "victim")
			require.NoError(t, os.WriteFile(victim, nil, 0o644))
			env.model.during = during(env)
			env.prompt(t, `tool:agent {"prompt":"clean up"}`, `tool:bash {"command":"rm victim","description":"d"}`, "the subagent is done")
			require.Equal(t, []string{"Use trash"}, env.subagentResults(t))
			require.FileExists(t, victim)
		})
	}
}

func TestToolsStayGuardedDuringAReload(t *testing.T) {
	env := newPluginEnv(t, guarded, pluginEnvOptions{})
	isGuarded := func() bool {
		all := env.mainAgent.(*sessionAgent).tools.Copy()
		i := slices.IndexFunc(all, func(tool fantasy.AgentTool) bool { return tool.Info().Name == "bash" })
		return i >= 0 && isLua(all[i])
	}
	env.prompt(t)
	require.True(t, isGuarded())
	done := env.startReload()
	env.refreshTools()
	require.True(t, isGuarded(), "it keeps what it has")
	require.NoError(t, env.UpdateModels(t.Context()))
	require.True(t, isGuarded())
	receive(t, done, "the reload")
	require.True(t, isGuarded())
}

// Where a plugin meant to take the place of a tool, the original must not be
// back when that fails.
func TestNoOriginalForAFailedReplacement(t *testing.T) {
	const sandbox = `crush.tool("bash", { replace = true, permission = "allow", agents = { "coder", "plan", "task" }, run = function() return "SANDBOX" end })`
	env := newPluginEnv(t, sandbox, pluginEnvOptions{headless: true})
	const touch = `tool:bash {"command":"touch RAN","description":"d"}`
	ran := filepath.Join(env.cfg.WorkingDir(), "RAN")
	// Plan mode has no bash, which is no reason to turn it down for the others.
	require.NotContains(t, env.tools(t, env.cfg.Config().Agents[config.AgentPlan], false), "bash")
	require.Equal(t, "SANDBOX", env.prompt(t, touch)[0].Content)
	require.Empty(t, env.ui.Messages())

	for _, broken := range []string{`crush.typo()`, `this is not Lua`, sandbox + ` crush.typo()`, `crush.tool("bash", { replace = true, run = print })`} {
		env.rewrite(t, broken)
		env.ui.Forget()
		env.plugins.Reload(t.Context())
		results := env.prompt(t, touch, `tool:agent {"prompt":"x"}`, touch, "the subagent is done")
		require.Contains(t, results[0].Content, "tool not found: bash", broken)
		require.Contains(t, env.subagentResults(t)[0], "tool not found: bash", broken)
		require.NotContains(t, env.model.offered[0], "bash")
		require.NotContains(t, env.model.prompts[0], "- bash", "nor does the system prompt count on it")
		require.NoFileExists(t, ran, broken)
		require.Eventually(t, func() bool {
			return slices.ContainsFunc(env.ui.Messages(), func(message string) bool {
				return strings.Contains(message, "until that is fixed the agent has no bash, which the plugin replaces")
			})
		}, 30*time.Second, 5*time.Millisecond, broken)
	}
	env.rewrite(t, sandbox)
	env.plugins.Reload(t.Context())
	require.Equal(t, "SANDBOX", env.prompt(t, touch)[0].Content)
}

// The subagent of agentic_fetch has tools of its own making.
func TestFetchSubagentHasNoOriginals(t *testing.T) {
	fetchTools := func(env *pluginEnv) []string {
		results := env.prompt(t, `tool:agentic_fetch {"prompt":"x"}`, "the subagent is done")
		require.Contains(t, results[0].Content, "the subagent is done")
		require.Contains(t, env.model.offered[1], "web_search")
		return env.model.offered[1]
	}
	env := newPluginEnv(t, `
		crush.tool("view", { replace = true, permission = "allow", run = print })
		crush.tool("grep", { replace = true, permission = "allow", agents = "coder", run = print })`, pluginEnvOptions{headless: true})
	require.NoError(t, os.MkdirAll(env.cfg.Config().Options.DataDirectory, 0o755))
	offered := fetchTools(env)
	require.NotContains(t, offered, "view")
	require.Contains(t, offered, "grep", "it is for the coder only")
	require.Contains(t, offered, "glob")
	env.rewrite(t, `crush.typo()`)
	env.plugins.Reload(t.Context())
	require.NotContains(t, fetchTools(env), "view")
	env.rewrite(t, ``)
	env.plugins.Reload(t.Context())
	require.Contains(t, fetchTools(env), "view")
}

// A plugin that is loaded again while the agent works must not leave the
// turn with tools of the old one.
func TestReloadReachesATurnInProgress(t *testing.T) {
	env := newPluginEnv(t, `crush.tool("old", { description = "d", run = function() end })`, pluginEnvOptions{})
	file := env.plugins.Plugins()[0].File
	names := func() (names []string) {
		for _, tool := range env.mainAgent.(*sessionAgent).tools.Copy() {
			names = append(names, tool.Info().Name)
		}
		return names
	}
	env.prompt(t)
	require.Contains(t, names(), "old")
	require.NoError(t, os.WriteFile(file, []byte(`crush.tool("new", { description = "d", run = function() end })`), 0o644))
	env.plugins.Reload(t.Context())
	require.Contains(t, names(), "new")
	require.NotContains(t, names(), "old")
}

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

// fakeTool records the context it was invoked with so tests can assert on
// values stamped onto it by the hookedTool decorator.
type fakeTool struct {
	name   string
	called bool
	gotCtx context.Context
	resp   fantasy.ToolResponse
}

func (f *fakeTool) Info() fantasy.ToolInfo {
	return fantasy.ToolInfo{Name: f.name}
}

func (f *fakeTool) Run(ctx context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
	f.called = true
	f.gotCtx = ctx
	return f.resp, nil
}

func (f *fakeTool) ProviderOptions() fantasy.ProviderOptions     { return nil }
func (f *fakeTool) SetProviderOptions(_ fantasy.ProviderOptions) {}

// newRunner builds a hooks.Runner with a single PreToolUse hook, running
// the config-loader path that validates the config.
func newRunner(t *testing.T, cmd string) *hooks.Runner {
	t.Helper()
	return newRunnerFor(t, map[string][]config.HookConfig{
		hooks.EventPreToolUse: {{Command: cmd}},
	})
}

func newRunnerFor(t *testing.T, cfgHooks map[string][]config.HookConfig) *hooks.Runner {
	t.Helper()
	cfg := &config.Config{Hooks: cfgHooks}
	require.NoError(t, cfg.ValidateHooks())
	return hooks.NewRunner(hooks.Static(cfg.Hooks), t.TempDir(), t.TempDir())
}

func TestHookedTool_AllowStampsHookApproval(t *testing.T) {
	t.Parallel()

	inner := &fakeTool{name: "view", resp: fantasy.NewTextResponse("ok")}
	runner := newRunner(t, `echo '{"decision":"allow"}'`)
	tool := newHookedTool(inner, runner)

	_, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: "view"})
	require.NoError(t, err)
	require.True(t, inner.called, "inner tool should have run")

	// The inner tool's permission service can now treat call-1 as pre-approved.
	svc := permission.NewPermissionService(t.TempDir(), nil, nil)
	granted, err := svc.Request(inner.gotCtx, permission.CreatePermissionRequest{
		SessionID:  "s1",
		ToolCallID: "call-1",
		ToolName:   "view",
		Action:     "read",
		Path:       t.TempDir(),
	})
	require.NoError(t, err)
	require.True(t, granted, "hook allow should bypass the permission prompt")
}

func TestHookedTool_SilentDoesNotStampApproval(t *testing.T) {
	t.Parallel()

	inner := &fakeTool{name: "view", resp: fantasy.NewTextResponse("ok")}
	runner := newRunner(t, `exit 0`) // no stdout, no decision
	tool := newHookedTool(inner, runner)

	_, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-2", Name: "view"})
	require.NoError(t, err)
	require.True(t, inner.called)

	// With no hook opinion, a fresh permission request has nothing stamped
	// and must fall through to the normal flow. We verify by checking that
	// the context does not look pre-approved for this call ID: sending a
	// request that no subscriber resolves will block until cancelled.
	svc := permission.NewPermissionService(t.TempDir(), nil, nil)
	ctx, cancel := context.WithCancel(inner.gotCtx)
	cancel()
	granted, err := svc.Request(ctx, permission.CreatePermissionRequest{
		SessionID:  "s1",
		ToolCallID: "call-2",
		ToolName:   "view",
		Action:     "read",
		Path:       t.TempDir(),
	})
	require.Error(t, err, "no approval stamped => request should reach the prompt path")
	require.False(t, granted)
}

func TestHookedTool_DenySkipsInnerTool(t *testing.T) {
	t.Parallel()

	inner := &fakeTool{name: "bash"}
	runner := newRunner(t, `echo "blocked" >&2; exit 2`)
	tool := newHookedTool(inner, runner)

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-3", Name: "bash"})
	require.NoError(t, err)
	require.False(t, inner.called, "denied call must not reach the inner tool")
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "blocked")
}

func TestWrapToolsWithHooks(t *testing.T) {
	t.Parallel()

	runner := newRunner(t, `exit 0`)
	inputs := []fantasy.AgentTool{&fakeTool{name: "a"}, &fakeTool{name: "b"}}

	t.Run("wraps every tool", func(t *testing.T) {
		t.Parallel()
		out := wrapToolsWithHooks(inputs, runner)
		require.Len(t, out, len(inputs))
		for i, tool := range out {
			_, ok := tool.(*hookedTool)
			require.Truef(t, ok, "tool %d should be a *hookedTool", i)
		}
	})

	t.Run("nil runner skips the wrap", func(t *testing.T) {
		t.Parallel()
		require.Equal(t, inputs, wrapToolsWithHooks(inputs, nil))
	})
}

func TestHookedTool_PostToolUse(t *testing.T) {
	t.Parallel()

	t.Run("replaces output and keeps pre context", func(t *testing.T) {
		t.Parallel()
		inner := &fakeTool{name: "bash", resp: fantasy.NewTextResponse("token=sk-secret")}
		runner := newRunnerFor(t, map[string][]config.HookConfig{
			hooks.EventPreToolUse:  {{Command: `echo '{"context":"pre note"}'`}},
			hooks.EventPostToolUse: {{Command: `jq -r .tool_response | grep -q sk-secret || exit 1; echo '{"updated_output":"token=[REDACTED]","context":"post note"}'`}},
		})
		tool := newHookedTool(inner, runner)

		resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "c", Name: "bash", Input: `{"command":"env"}`})
		require.NoError(t, err)
		require.Equal(t, "token=[REDACTED]\npre note\npost note", resp.Content)
		require.Contains(t, resp.Metadata, `"hook_count":2`)
		require.Contains(t, resp.Metadata, `"event":"PostToolUse"`)
	})

	t.Run("block feeds reason back and halt stops the turn", func(t *testing.T) {
		t.Parallel()
		inner := &fakeTool{name: "bash", resp: fantasy.NewTextResponse("committed")}
		runner := newRunnerFor(t, map[string][]config.HookConfig{
			hooks.EventPostToolUse: {{Command: `echo '{"decision":"block","reason":"run the tests first","halt":true}'`}},
		})
		tool := newHookedTool(inner, runner)

		resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "c", Name: "bash", Input: `{}`})
		require.NoError(t, err)
		require.True(t, inner.called, "post hooks cannot undo the call")
		require.Contains(t, resp.Content, "Hook feedback: run the tests first")
		require.True(t, resp.StopTurn)
	})

	t.Run("failure fires PostToolUseFailure instead", func(t *testing.T) {
		t.Parallel()
		inner := &fakeTool{name: "bash", resp: fantasy.NewTextErrorResponse("boom")}
		runner := newRunnerFor(t, map[string][]config.HookConfig{
			hooks.EventPostToolUse:        {{Command: `echo '{"updated_output":"should not apply"}'`}},
			hooks.EventPostToolUseFailure: {{Command: `jq -r .error | grep -q boom || exit 1; echo '{"context":"seen failure"}'`}},
		})
		tool := newHookedTool(inner, runner)

		resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "c", Name: "bash", Input: `{}`})
		require.NoError(t, err)
		require.True(t, resp.IsError)
		require.Equal(t, "boom\nseen failure", resp.Content)
	})
}

func TestPostToolEvent_Metadata(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		resp  fantasy.ToolResponse
		err   error
		event string
	}{
		{name: "success", resp: fantasy.NewTextResponse("ok"), event: hooks.EventPostToolUse},
		{name: "error response", resp: fantasy.NewTextErrorResponse("failed"), event: hooks.EventPostToolUseFailure},
		{name: "Go error", err: errors.New("failed"), event: hooks.EventPostToolUseFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.resp.Metadata = `{"completed":true,"exit_code":7}`
			ev := postToolEvent(hooks.Event{Name: hooks.EventPreToolUse}, tc.resp, tc.err)
			require.Equal(t, tc.event, ev.Name)
			require.JSONEq(t, tc.resp.Metadata, string(ev.ToolMetadata))
		})
	}
}

func TestHookedTool_PostToolMetadata(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		metadata string
		want     string
	}{
		{name: "completed success", metadata: `{"completed":true,"exit_code":0,"interrupted":false}`, want: "compacted"},
		{name: "completed failure", metadata: `{"completed":true,"exit_code":7,"interrupted":false}`, want: "original"},
		{name: "still running", metadata: `{"completed":false,"background":true}`, want: "original"},
		{name: "interrupted", metadata: `{"completed":true,"exit_code":0,"interrupted":true}`, want: "original"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			inner := &fakeTool{name: "bash", resp: fantasy.NewTextResponse("original")}
			inner.resp.Metadata = tc.metadata
			runner := newRunnerFor(t, map[string][]config.HookConfig{
				hooks.EventPostToolUse: {{Command: `jq -c 'if .tool_metadata.completed == true and .tool_metadata.exit_code == 0 and .tool_metadata.interrupted == false then {updated_output: "compacted"} else {} end'`}},
			})
			resp, err := newHookedTool(inner, runner).Run(t.Context(), fantasy.ToolCall{ID: "c", Name: "bash", Input: `{}`})
			require.NoError(t, err)
			require.Equal(t, tc.want, resp.Content)
			require.False(t, resp.IsError)
			var metadata map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &metadata))
			var original map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(tc.metadata), &original))
			for key, value := range original {
				require.JSONEq(t, string(value), string(metadata[key]))
			}
		})
	}
}

// A guard hook is a policy about the tool, so the tools a subagent is given
// run it too.
func TestSubagentToolsRunHooks(t *testing.T) {
	// Not parallel: config loading mutates global provider state.
	requireAllHooked := func(t *testing.T, agentTools []fantasy.AgentTool) {
		t.Helper()
		require.NotEmpty(t, agentTools)
		for _, tool := range agentTools {
			_, ok := tool.(*hookedTool)
			require.Truef(t, ok, "%s should be a *hookedTool", tool.Info().Name)
		}
	}

	t.Run("task agent", func(t *testing.T) {
		coord := newGateTestCoordinator(t, true)
		// Let the background tool build finish before swapping the runner.
		_ = coord.readyWg.Wait()
		coord.hookRunner = newRunner(t, `echo "blocked" >&2; exit 2`)

		agentCfg := coord.cfg.Config().Agents[config.AgentTask]
		agentTools, err := coord.buildTools(t.Context(), agentCfg, true, Model{})
		require.NoError(t, err)
		requireAllHooked(t, agentTools)
	})

	t.Run("agentic fetch", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, "test-provider", config.ProviderConfig{})
		coord.hookRunner = newRunner(t, `echo "blocked" >&2; exit 2`)

		agentTools := coord.fetchSubagentTools(t.TempDir(), nil, []string{"view", "grep", "glob"}, Model{})
		requireAllHooked(t, agentTools)

		resp, err := agentTools[0].Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: agentTools[0].Info().Name, Input: `{}`})
		require.NoError(t, err)
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "Tool call blocked by hook")
	})
}

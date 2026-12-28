package agent

import (
	"context"
	"errors"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/stretchr/testify/require"
)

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

	inner := &fakeTool{name: "view", res: fantasyagent.Text("ok")}
	runner := newRunner(t, `echo '{"decision":"allow"}'`)
	tools := wrapToolsWithHooks([]fantasyagent.Tool{fakeAgentTool(inner)}, runner)

	_, err := tools[0].Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: "view"})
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

	inner := &fakeTool{name: "view", res: fantasyagent.Text("ok")}
	runner := newRunner(t, `exit 0`) // no stdout, no decision
	tools := wrapToolsWithHooks([]fantasyagent.Tool{fakeAgentTool(inner)}, runner)

	_, err := tools[0].Run(t.Context(), fantasy.ToolCall{ID: "call-2", Name: "view"})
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
	tools := wrapToolsWithHooks([]fantasyagent.Tool{fakeAgentTool(inner)}, runner)

	resp, err := tools[0].Run(t.Context(), fantasy.ToolCall{ID: "call-3", Name: "bash"})
	require.Error(t, err, "a denied call is reported as an error")
	require.False(t, inner.called, "denied call must not reach the inner tool")
	require.Contains(t, resultText(resp), "blocked")
}

func TestWrapToolsWithHooks(t *testing.T) {
	t.Parallel()

	runner := newRunner(t, `echo "blocked" >&2; exit 2`)
	fakes := []*fakeTool{{name: "a"}, {name: "b"}}
	inputs := []fantasyagent.Tool{fakeAgentTool(fakes[0]), fakeAgentTool(fakes[1])}

	t.Run("wraps every tool", func(t *testing.T) {
		t.Parallel()
		out := wrapToolsWithHooks(inputs, runner)
		require.Len(t, out, len(inputs))
		for i, tool := range out {
			resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "c", Name: tool.Name})
			require.Errorf(t, err, "%s should run the hook first", tool.Name)
			require.Contains(t, resultText(resp), "Tool call blocked by hook")
			require.False(t, fakes[i].called)
		}
	})

	t.Run("nil runner skips the wrap", func(t *testing.T) {
		t.Parallel()
		out := wrapToolsWithHooks(inputs, nil)
		require.Len(t, out, len(inputs))
		require.Same(t, &inputs[0], &out[0], "the original slice is returned")
	})
}

func TestHookedTool_PostToolUse(t *testing.T) {
	t.Parallel()

	t.Run("replaces output and keeps pre context", func(t *testing.T) {
		t.Parallel()
		inner := &fakeTool{name: "bash", res: fantasyagent.Text("token=sk-secret")}
		runner := newRunnerFor(t, map[string][]config.HookConfig{
			hooks.EventPreToolUse:  {{Command: `echo '{"context":"pre note"}'`}},
			hooks.EventPostToolUse: {{Command: `jq -r .tool_response | grep -q sk-secret || exit 1; echo '{"updated_output":"token=[REDACTED]","context":"post note"}'`}},
		})
		tools := wrapToolsWithHooks([]fantasyagent.Tool{fakeAgentTool(inner)}, runner)

		resp, err := tools[0].Run(t.Context(), fantasy.ToolCall{ID: "c", Name: "bash", Input: []byte(`{"command":"env"}`)})
		require.NoError(t, err)
		require.Equal(t, "token=[REDACTED]\npre note\npost note", resultText(resp))
		meta, _ := resp.Meta.(string)
		require.Contains(t, meta, `"hook_count":2`)
		require.Contains(t, meta, `"event":"PostToolUse"`)
	})

	t.Run("block feeds reason back and halt stops the turn", func(t *testing.T) {
		t.Parallel()
		inner := &fakeTool{name: "bash", res: fantasyagent.Text("committed")}
		runner := newRunnerFor(t, map[string][]config.HookConfig{
			hooks.EventPostToolUse: {{Command: `echo '{"decision":"block","reason":"run the tests first","halt":true}'`}},
		})
		tools := wrapToolsWithHooks([]fantasyagent.Tool{fakeAgentTool(inner)}, runner)

		resp, err := tools[0].Run(t.Context(), fantasy.ToolCall{ID: "c", Name: "bash", Input: []byte(`{}`)})
		require.NoError(t, err, "halting a successful tool result leaves it a successful result")
		require.True(t, resp.Halt, "a halt ends the turn")
		require.True(t, inner.called, "post hooks cannot undo the call")
		require.Contains(t, resultText(resp), "Hook feedback: run the tests first")
	})

	t.Run("failure fires PostToolUseFailure instead", func(t *testing.T) {
		t.Parallel()
		boom := &fakeTool{name: "bash", res: fantasyagent.Text("boom"), err: errBoom}
		runner := newRunnerFor(t, map[string][]config.HookConfig{
			hooks.EventPostToolUse:        {{Command: `echo '{"updated_output":"should not apply"}'`}},
			hooks.EventPostToolUseFailure: {{Command: `jq -r .error | grep -q boom || exit 1; echo '{"context":"seen failure"}'`}},
		})
		tools := wrapToolsWithHooks([]fantasyagent.Tool{fakeAgentTool(boom)}, runner)

		resp, err := tools[0].Run(t.Context(), fantasy.ToolCall{ID: "c", Name: "bash", Input: []byte(`{}`)})
		require.Error(t, err)
		require.Equal(t, "boom\nseen failure", resultText(resp))
	})
}

var errBoom = errors.New("boom")

// A tool that fails with a bare error, as a load or decode failure does,
// still shows the model that error alongside what the hooks add.
func TestHookedTool_BareErrorKeepsItsText(t *testing.T) {
	t.Parallel()

	inner := &fakeTool{name: "edit", err: errBoom}
	runner := newRunner(t, `echo '{"context":"pre note"}'`)
	tool := wrapToolsWithHooks([]fantasyagent.Tool{fakeAgentTool(inner)}, runner)[0]

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "c", Name: "edit", Input: []byte(`{}`)})
	require.ErrorIs(t, err, errBoom)
	require.Equal(t, "boom\npre note", resultText(resp))
}

// Only the text before a file part is stored as its caption, so hook
// feedback has to go ahead of the media.
func TestHookedTool_MediaKeepsHookFeedback(t *testing.T) {
	t.Parallel()

	image := fantasy.FilePart("image/png", []byte("png"))
	for name, tc := range map[string]struct {
		parts []fantasy.Part
		want  string
	}{
		"captioned": {[]fantasy.Part{fantasy.TextPart("a chart"), image}, "a chart\nHook feedback: check it"},
		"bare":      {[]fantasy.Part{image}, "Hook feedback: check it"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inner := &fakeTool{name: "view", res: fantasyagent.Result{Parts: tc.parts}}
			runner := newRunnerFor(t, map[string][]config.HookConfig{
				hooks.EventPostToolUse: {{Command: `echo '{"decision":"block","reason":"check it"}'`}},
			})
			tool := wrapToolsWithHooks([]fantasyagent.Tool{fakeAgentTool(inner)}, runner)[0]

			resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "c", Name: "view", Input: []byte(`{}`)})
			require.NoError(t, err)
			require.Equal(t, []fantasy.Part{fantasy.TextPart(tc.want), image}, resp.Parts)

			stored := (&sessionAgent{}).convertToToolResult(toolResultEvent{
				Result: fantasy.ToolResult{CallID: "c", Name: "view", Parts: resp.Parts},
			})
			require.Equal(t, tc.want, stored.Content)
			require.Equal(t, "image/png", stored.MIMEType)
			require.NotEmpty(t, stored.Data)
		})
	}
}

// cancellingQuestions is a question service whose every question the user
// cancels.
type cancellingQuestions struct{ question.Service }

func (cancellingQuestions) Ask(context.Context, question.Request) ([]question.Answer, error) {
	return nil, question.ErrCancelled
}

func TestHookedTool_CancelledQuestionIsAFailure(t *testing.T) {
	t.Parallel()

	runner := newRunnerFor(t, map[string][]config.HookConfig{
		hooks.EventPostToolUse:        {{Command: `echo '{"context":"saw success"}'`}},
		hooks.EventPostToolUseFailure: {{Command: `echo '{"context":"saw failure"}'`}},
	})
	tool := wrapToolsWithHooks([]fantasyagent.Tool{tools.NewQuestionTool(cancellingQuestions{})}, runner)[0]

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{
		ID:    "c",
		Name:  tools.QuestionToolName,
		Input: []byte(`{"questions":[{"type":"yes_no","question":"Proceed?"}]}`),
	})
	require.ErrorIs(t, err, fantasyagent.ErrHalt)
	require.Equal(t, "User cancelled this question\nsaw failure", resultText(resp))
}

// A guard hook is a policy about the tool, so the tools a subagent is given
// run it too.
func TestSubagentToolsRunHooks(t *testing.T) {
	// Not parallel: config loading mutates global provider state.
	blocked := func(t *testing.T, agentTools []fantasyagent.Tool) {
		t.Helper()
		require.NotEmpty(t, agentTools)
		for _, tool := range agentTools {
			require.NotNilf(t, tool.Run, "%s has nothing to hook", tool.Name)
			// The reason is checked too: an unhooked tool would also fail
			// on this empty input.
			resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: tool.Name, Input: []byte(`{}`)})
			require.Errorf(t, err, "%s should run the guard hook", tool.Name)
			require.Containsf(t, resultText(resp), "Tool call blocked by hook", "%s should run the guard hook", tool.Name)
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
		blocked(t, agentTools)
	})

	t.Run("agentic fetch", func(t *testing.T) {
		env := testEnv(t)
		coord := newTestCoordinator(t, env, "test-provider", config.ProviderConfig{})
		coord.hookRunner = newRunner(t, `echo "blocked" >&2; exit 2`)

		agentTools := coord.fetchSubagentTools(t.TempDir(), nil, []string{"view", "grep", "glob"}, Model{})
		blocked(t, agentTools)
	})
}

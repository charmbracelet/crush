package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"sync/atomic"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestRun_MaxStepsEndsRunningTurn(t *testing.T) {
	t.Parallel()

	const maxSteps = 3

	env := testEnv(t)
	model := &fantasytest.Fake{Reply: longReplayReply(20)}
	small := textModel("title")
	echo := fantasyagent.NewTool("echo", "Echo a message.", func(_ context.Context, in struct {
		Message string `json:"message"`
	},
	) (string, error) {
		return in.Message, nil
	})
	agent := testSessionAgent(env, model, small, "system", echo)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	stepLimit := new(atomic.Bool)
	result, err := agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID,
		Prompt:    "keep working",
		MaxSteps:  maxSteps,
		stepLimit: stepLimit,
	})
	require.NoError(t, err)
	require.Len(t, model.Requests(), maxSteps)
	require.Len(t, result.Steps, maxSteps)
	require.True(t, stepLimit.Load(), "Run must report that it ended on its step budget")

	resp, respErr := subAgentResponse(subAgentTurn{result: result, stepLimited: stepLimit.Load()})
	require.Error(t, respErr)
	require.Contains(t, resultText(resp), subAgentStepLimit)
}

func TestRun_MaxStepsHoldsAcrossCompactions(t *testing.T) {
	t.Parallel()

	const maxSteps = 3

	env := testEnv(t)
	large := newRepeatedCompactionModel(20, 0)
	probe := fantasyagent.NewTool("probe", "Return a test result.", func(_ context.Context, _ struct{}) (string, error) {
		return "test result", nil
	})
	agent := testSessionAgent(env, large, textModel("title"), "system", probe)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	stepLimit := new(atomic.Bool)
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "keep working", MaxSteps: maxSteps, stepLimit: stepLimit})
	require.NoError(t, err)
	require.Equal(t, maxSteps, large.overflows, "compaction must not restart the step count")
	require.True(t, stepLimit.Load(), "the step budget is reported across compactions")
}

func TestRun_MaxStepsHoldsAcrossNudge(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	model := &nudgeThenToolModel{}
	echo := fantasyagent.NewTool("echo", "Echo a message.", func(_ context.Context, in struct {
		Message string `json:"message"`
	},
	) (string, error) {
		return in.Message, nil
	})
	agent := testSessionAgent(env, model, textModel("title"), "system", echo)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "keep working", MaxSteps: 2})
	require.NoError(t, err)
	require.Equal(t, int32(2), model.calls.Load(), "a nudge must not restart the step count")
}

// nudgeThenToolModel replies with a tool call written as text on its first
// call to trigger a nudge, then with a real tool call on every later call.
type nudgeThenToolModel struct {
	calls atomic.Int32
}

func (m *nudgeThenToolModel) Stream(ctx context.Context, req *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	n := m.calls.Add(1)
	if n == 1 {
		return turnStream(ctx, req, textTurn("echo hi"))
	}
	return turnStream(ctx, req, fantasytest.Turn{Parts: []fantasy.Part{fantasy.ToolCallPart(fantasy.ToolCall{
		ID:    fmt.Sprintf("call-%d", n),
		Name:  "echo",
		Input: fmt.Appendf(nil, `{"message":"step %d"}`, n),
	})}})
}

func TestSubAgentCallLimitsSteps(t *testing.T) {
	t.Parallel()

	const providerID = "test-provider"
	env := testEnv(t)
	coord := newTestCoordinator(t, env, providerID, config.ProviderConfig{ID: providerID})

	call, err := coord.subAgentCall(newMockAgent(providerID, 4096, nil), "child", "go")
	require.NoError(t, err)
	require.Equal(t, config.DefaultMaxSubagentSteps, call.MaxSteps)
}

func TestRunSubAgent_WrapsUpAtStepLimit(t *testing.T) {
	t.Parallel()

	const providerID = "test-provider"
	env := testEnv(t)
	coord := newTestCoordinator(t, env, providerID, config.ProviderConfig{ID: providerID})
	parent, err := env.sessions.Create(t.Context(), "Parent")
	require.NoError(t, err)

	stepLimited := stepLimitedResult()
	last := &stepLimited.Steps[0].Response.Message
	last.Parts = append(last.Parts, fantasy.TextPart("checking the last file"))

	var calls []SessionAgentCall
	agent := newMockAgent(providerID, 4096, func(_ context.Context, call SessionAgentCall) (*RunResult, error) {
		calls = append(calls, call)
		if len(calls) == 1 {
			return hitStepLimit(call, stepLimited), nil
		}
		return agentResultWithText("finished 3 of 4 files"), nil
	})

	resp, err := coord.runSubAgent(t.Context(), subAgentParams{
		Agent:          agent,
		SessionID:      parent.ID,
		AgentMessageID: "msg-1",
		ToolCallID:     "call-1",
		Prompt:         "do the thing",
		SessionTitle:   "Test",
		Label:          "scout-thing",
		Access:         accessRead,
	})
	require.Error(t, err)
	require.Len(t, calls, 2)
	require.True(t, calls[1].DisableTools, "wrap-up must not be able to call tools")
	require.Equal(t, subAgentWrapUpSteps, calls[1].MaxSteps)
	require.Equal(t, subAgentWrapUpPrompt, calls[1].Prompt)
	require.True(t, calls[1].HiddenUserMessage, "the wrap-up prompt stays out of the visible transcript")

	require.Contains(t, resultText(resp), subAgentStepLimit)
	require.Contains(t, resultText(resp), `agent_send using label "scout-thing"`)
	require.Contains(t, resultText(resp), "finished 3 of 4 files")

	var meta AgentBackgroundMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Meta.(string)), &meta))
	require.Equal(t, "scout-thing", meta.Label)
	require.Equal(t, accessRead, meta.Access)
	require.Equal(t, "do the thing", meta.Task)
}

func TestRunSubAgent_StepLimitWithoutLabel(t *testing.T) {
	t.Parallel()

	const providerID = "test-provider"
	env := testEnv(t)
	coord := newTestCoordinator(t, env, providerID, config.ProviderConfig{ID: providerID})
	parent, err := env.sessions.Create(t.Context(), "Parent")
	require.NoError(t, err)

	stepLimited := stepLimitedResult()

	agent := newMockAgent(providerID, 4096, func(_ context.Context, call SessionAgentCall) (*RunResult, error) {
		return hitStepLimit(call, stepLimited), nil
	})

	resp, err := coord.runSubAgent(t.Context(), subAgentParams{
		Agent:          agent,
		SessionID:      parent.ID,
		AgentMessageID: "msg-1",
		ToolCallID:     "call-1",
		Prompt:         "do the thing",
		SessionTitle:   "Test",
	})
	require.Error(t, err)
	require.Contains(t, resultText(resp), subAgentStepLimit)
	require.Contains(t, resultText(resp), "Dispatch a new subagent")
	require.Empty(t, resp.Meta)
}

// hitStepLimit reports a step-limit stop on call the way Run does, and
// returns result.
func hitStepLimit(call SessionAgentCall, result *RunResult) *RunResult {
	if call.stepLimit != nil {
		call.stepLimit.Store(true)
	}
	return result
}

// stepLimitedResult is a subagent result that stopped on a tool call, as a
// step budget stop or a loop stop returns.
func stepLimitedResult() *RunResult {
	call := fantasy.ToolCall{ID: "c1", Name: "view", Input: []byte(`{}`)}
	return &RunResult{Steps: []StepResult{{
		Response: fantasy.Response{
			Finish:  fantasy.FinishToolCalls,
			Message: fantasy.Message{Role: fantasy.RoleAssistant, Parts: []fantasy.Part{fantasy.ToolCallPart(call)}},
		},
		ToolCalls:   []fantasy.ToolCall{call},
		ToolResults: []fantasy.ToolResult{{CallID: "c1", Name: "view", Parts: []fantasy.Part{fantasy.TextPart("unseen")}}},
	}}}
}

func TestRunSubAgent_CutShortSkipsWrapUp(t *testing.T) {
	t.Parallel()

	const providerID = "test-provider"
	env := testEnv(t)
	coord := newTestCoordinator(t, env, providerID, config.ProviderConfig{ID: providerID})
	parent, err := env.sessions.Create(t.Context(), "Parent")
	require.NoError(t, err)

	calls := 0
	agent := newMockAgent(providerID, 4096, func(_ context.Context, _ SessionAgentCall) (*RunResult, error) {
		calls++
		return stepLimitedResult(), nil
	})

	resp, err := coord.runSubAgent(t.Context(), subAgentParams{
		Agent:          agent,
		SessionID:      parent.ID,
		AgentMessageID: "msg-1",
		ToolCallID:     "call-1",
		Prompt:         "do the thing",
		SessionTitle:   "Test",
		Label:          "scout-cut",
		Access:         accessRead,
	})
	require.Error(t, err)
	require.Equal(t, 1, calls, "a turn that did not hit its step limit gets no wrap-up")
	require.Contains(t, resultText(resp), subAgentStoppedMessage(subAgentStopCutShort, "scout-cut"))
	require.NotContains(t, resultText(resp), subAgentStepLimit)
	require.NotEmpty(t, resp.Meta, "a cut-short subagent can still be continued")
}

func TestRunSubAgent_WrapUpIsTrackedAndRolledUp(t *testing.T) {
	t.Parallel()

	const providerID = "test-provider"
	env := testEnv(t)
	coord := newTestCoordinator(t, env, providerID, config.ProviderConfig{ID: providerID})
	parent, err := env.sessions.Create(t.Context(), "Parent")
	require.NoError(t, err)

	stepLimited := stepLimitedResult()
	var (
		calls            int
		childID          string
		busyDuringWrapUp bool
	)
	agent := newMockAgent(providerID, 4096, func(ctx context.Context, call SessionAgentCall) (*RunResult, error) {
		calls++
		child, err := env.sessions.Get(ctx, call.SessionID)
		require.NoError(t, err)
		childID = call.SessionID
		if calls == 1 {
			child.Cost = 0.05
			_, err = env.sessions.Save(ctx, child)
			require.NoError(t, err)
			return hitStepLimit(call, stepLimited), nil
		}
		busyDuringWrapUp = coord.subSessionBusy(call.SessionID)
		child.Cost = 0.08
		_, err = env.sessions.Save(ctx, child)
		require.NoError(t, err)
		return agentResultWithText("progress report"), nil
	})

	_, err = coord.runSubAgent(t.Context(), subAgentParams{
		Agent:          agent,
		SessionID:      parent.ID,
		AgentMessageID: "msg-1",
		ToolCallID:     "call-1",
		Prompt:         "do the thing",
		SessionTitle:   "Test",
	})
	require.Error(t, err)
	require.Equal(t, 2, calls)
	require.True(t, busyDuringWrapUp, "wrap-up must run while the subagent session is still tracked")
	require.False(t, coord.subSessionBusy(childID), "tracking must end when the turn finishes")

	updated, err := env.sessions.Get(t.Context(), parent.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.08, updated.Cost, 1e-9, "parent must be billed for the wrap-up turn")
}

func TestRunSubAgent_LoopGetsContinuationLabel(t *testing.T) {
	t.Parallel()

	const providerID = "test-provider"
	env := testEnv(t)
	coord := newTestCoordinator(t, env, providerID, config.ProviderConfig{ID: providerID})
	parent, err := env.sessions.Create(t.Context(), "Parent")
	require.NoError(t, err)

	steps := make([]StepResult, loopDetectionWindowSize)
	for i := range steps {
		steps[i] = makeToolStep("read", `{"file":"a.go"}`, "same")
		steps[i].Response.Finish = fantasy.FinishToolCalls
	}
	agent := newMockAgent(providerID, 4096, func(_ context.Context, _ SessionAgentCall) (*RunResult, error) {
		return &RunResult{Steps: steps}, nil
	})

	resp, err := coord.runSubAgent(t.Context(), subAgentParams{
		Agent:          agent,
		SessionID:      parent.ID,
		AgentMessageID: "msg-1",
		ToolCallID:     "call-1",
		Prompt:         "go",
		SessionTitle:   "Test",
		Label:          "scout-loop",
		Access:         accessRead,
	})
	require.Error(t, err)
	require.Contains(t, resultText(resp), subAgentStoppedMessage(subAgentStopLoop, "scout-loop"))

	var meta AgentBackgroundMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Meta.(string)), &meta))
	require.Equal(t, "scout-loop", meta.Label)
	require.False(t, meta.Backgrounded)
}

func TestRunSubAgent_FetchIsNotContinuable(t *testing.T) {
	t.Parallel()

	const providerID = "test-provider"
	env := testEnv(t)
	coord := newTestCoordinator(t, env, providerID, config.ProviderConfig{ID: providerID})
	parent, err := env.sessions.Create(t.Context(), "Parent")
	require.NoError(t, err)

	stepLimited := stepLimitedResult()
	agent := newMockAgent(providerID, 4096, func(_ context.Context, call SessionAgentCall) (*RunResult, error) {
		return hitStepLimit(call, stepLimited), nil
	})

	resp, err := coord.runSubAgent(t.Context(), subAgentParams{
		Agent:          agent,
		SessionID:      parent.ID,
		AgentMessageID: "msg-1",
		ToolCallID:     "call-1",
		Prompt:         "search",
		SessionTitle:   "Test",
		Label:          "search-abc123",
		Access:         accessRead,
		Tool:           tools.AgenticFetchToolName,
	})
	require.Error(t, err)
	require.Contains(t, resultText(resp), "Dispatch a new subagent")
	require.NotContains(t, resultText(resp), "agent_send")
	require.Empty(t, resp.Meta)
}

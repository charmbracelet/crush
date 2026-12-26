package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestRun_MaxStepsEndsRunningTurn(t *testing.T) {
	t.Parallel()

	const maxSteps = 3

	env := testEnv(t)
	model := &longReplayProbeModel{toolSteps: 20}
	small := &finishStreamModel{text: "title"}
	echo := fantasy.NewAgentTool(
		"echo",
		"Echo the input.",
		func(_ context.Context, input struct {
			Message string `json:"message"`
		}, _ fantasy.ToolCall,
		) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("Echo: " + input.Message), nil
		},
	)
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
	require.Len(t, model.recordedCalls(), maxSteps)
	require.Len(t, result.Steps, maxSteps)
	require.True(t, stepLimit.Load(), "Run must report that it ended on its step budget")

	resp := subAgentResponse(subAgentTurn{result: result, stepLimited: stepLimit.Load()})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, subAgentStepLimit)
}

func TestRun_MaxStepsHoldsAcrossCompactions(t *testing.T) {
	t.Parallel()

	const maxSteps = 3

	env := testEnv(t)
	large := &repeatedCompactionModel{finishStreamModel: finishStreamModel{text: "done"}, limit: 20}
	probe := fantasy.NewAgentTool("probe", "Return a test result.", func(_ context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.NewTextResponse("ok"), nil
	})
	agent := testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system", probe)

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
	echo := fantasy.NewAgentTool(
		"echo",
		"Echo the input.",
		func(_ context.Context, input struct {
			Message string `json:"message"`
		}, _ fantasy.ToolCall,
		) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("Echo: " + input.Message), nil
		},
	)
	agent := testSessionAgent(env, model, &finishStreamModel{text: "title"}, "system", echo)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "keep working", MaxSteps: 2})
	require.NoError(t, err)
	require.Equal(t, int32(2), model.calls.Load(), "a nudge must not restart the step count")
}

// nudgeThenToolModel replies with a tool call written as text on its first
// call to trigger a nudge, then with a real tool call on every later call.
type nudgeThenToolModel struct {
	finishStreamModel
	calls atomic.Int32
}

func (m *nudgeThenToolModel) Stream(_ context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
	n := m.calls.Add(1)
	return func(yield func(fantasy.StreamPart) bool) {
		if n == 1 {
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"})
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: "echo hi"})
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"})
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			return
		}
		yield(fantasy.StreamPart{
			Type:          fantasy.StreamPartTypeToolCall,
			ID:            fmt.Sprintf("call-%d", n),
			ToolCallName:  "echo",
			ToolCallInput: fmt.Sprintf(`{"message":"step %d"}`, n),
		})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
	}, nil
}

func TestSubAgentCallLimitsSteps(t *testing.T) {
	t.Parallel()

	const providerID = "test-provider"
	env := testEnv(t)
	coord := newTestCoordinator(t, env, providerID, config.ProviderConfig{ID: providerID})

	call, err := coord.subAgentCall(newMockAgent(providerID, 4096, nil), "child", "", "go")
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
	stepLimited.Steps[0].Content = append(stepLimited.Steps[0].Content, fantasy.TextContent{Text: "checking the last file"})

	var calls []SessionAgentCall
	agent := newMockAgent(providerID, 4096, func(_ context.Context, call SessionAgentCall) (*fantasy.AgentResult, error) {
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
	require.NoError(t, err)
	require.Len(t, calls, 2)
	require.True(t, calls[1].DisableTools, "wrap-up must not be able to call tools")
	require.Equal(t, subAgentWrapUpSteps, calls[1].MaxSteps)
	require.Equal(t, subAgentWrapUpPrompt, calls[1].Prompt)
	require.True(t, calls[1].HiddenUserMessage, "the wrap-up prompt stays out of the visible transcript")

	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, subAgentStepLimit)
	require.Contains(t, resp.Content, `agent_send using label "scout-thing"`)
	require.Contains(t, resp.Content, "finished 3 of 4 files")

	var meta AgentBackgroundMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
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

	agent := newMockAgent(providerID, 4096, func(_ context.Context, call SessionAgentCall) (*fantasy.AgentResult, error) {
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
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, subAgentStepLimit)
	require.Contains(t, resp.Content, "Dispatch a new subagent")
	require.Empty(t, resp.Metadata)
}

// hitStepLimit reports a step-limit stop on call the way Run does, and
// returns result.
func hitStepLimit(call SessionAgentCall, result *fantasy.AgentResult) *fantasy.AgentResult {
	if call.stepLimit != nil {
		call.stepLimit.Store(true)
	}
	return result
}

// stepLimitedResult is a subagent result that stopped on a tool call, as a
// step budget stop or a loop stop returns.
func stepLimitedResult() *fantasy.AgentResult {
	return &fantasy.AgentResult{Steps: []fantasy.StepResult{{
		Response: fantasy.Response{
			FinishReason: fantasy.FinishReasonToolCalls,
			Content: fantasy.ResponseContent{
				fantasy.ToolCallContent{ToolCallID: "c1", ToolName: "view", Input: `{}`},
				fantasy.ToolResultContent{ToolCallID: "c1", ToolName: "view", Result: fantasy.ToolResultOutputContentText{Text: "unseen"}},
			},
		},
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
	agent := newMockAgent(providerID, 4096, func(_ context.Context, _ SessionAgentCall) (*fantasy.AgentResult, error) {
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
	require.NoError(t, err)
	require.Equal(t, 1, calls, "a turn that did not hit its step limit gets no wrap-up")
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, subAgentStoppedMessage(subAgentStopCutShort, "scout-cut"))
	require.NotContains(t, resp.Content, subAgentStepLimit)
	require.NotEmpty(t, resp.Metadata, "a cut-short subagent can still be continued")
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
	agent := newMockAgent(providerID, 4096, func(ctx context.Context, call SessionAgentCall) (*fantasy.AgentResult, error) {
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

	resp, err := coord.runSubAgent(t.Context(), subAgentParams{
		Agent:          agent,
		SessionID:      parent.ID,
		AgentMessageID: "msg-1",
		ToolCallID:     "call-1",
		Prompt:         "do the thing",
		SessionTitle:   "Test",
	})
	require.NoError(t, err)
	require.True(t, resp.IsError)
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

	steps := make([]fantasy.StepResult, loopDetectionWindowSize)
	for i := range steps {
		steps[i] = makeToolStep("read", `{"file":"a.go"}`, "same")
		steps[i].FinishReason = fantasy.FinishReasonToolCalls
	}
	agent := newMockAgent(providerID, 4096, func(_ context.Context, _ SessionAgentCall) (*fantasy.AgentResult, error) {
		return &fantasy.AgentResult{Steps: steps}, nil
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
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, subAgentStoppedMessage(subAgentStopLoop, "scout-loop"))

	var meta AgentBackgroundMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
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
	agent := newMockAgent(providerID, 4096, func(_ context.Context, call SessionAgentCall) (*fantasy.AgentResult, error) {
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
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "Dispatch a new subagent")
	require.NotContains(t, resp.Content, "agent_send")
	require.Empty(t, resp.Metadata)
}

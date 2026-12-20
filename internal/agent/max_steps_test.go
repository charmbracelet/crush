package agent

import (
	"context"
	"testing"

	"charm.land/fantasy"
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

	result, err := agent.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID,
		Prompt:    "keep working",
		MaxSteps:  maxSteps,
	})
	require.NoError(t, err)
	require.Len(t, model.recordedCalls(), maxSteps)
	require.Len(t, result.Steps, maxSteps)

	resp := subAgentResponse(result)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, subAgentUnfinished)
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

	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "keep working", MaxSteps: maxSteps})
	require.NoError(t, err)
	require.Equal(t, maxSteps, large.overflows, "compaction must not restart the step count")
}

func TestSubAgentCallLimitsSteps(t *testing.T) {
	t.Parallel()

	const providerID = "test-provider"
	env := testEnv(t)
	coord := newTestCoordinator(t, env, providerID, config.ProviderConfig{ID: providerID})

	call, err := coord.subAgentCall(newMockAgent(providerID, 4096, nil), "child", "", "go")
	require.NoError(t, err)
	require.Equal(t, subAgentMaxSteps, call.MaxSteps)
}

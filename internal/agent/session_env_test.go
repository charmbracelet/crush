package agent

import (
	"context"
	"os"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/stretchr/testify/require"
)

// TestRun_SubagentUsesTheEnvironmentOfItsTopLevelSession covers a subagent,
// which runs in a session and a context of its own: its commands must start
// from the environment of the client that prompted the session it works for.
func TestRun_SubagentUsesTheEnvironmentOfItsTopLevelSession(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	child, err := env.sessions.CreateTaskSession(t.Context(), "child", parent.ID, "task")
	require.NoError(t, err)

	var got []string
	probe := fantasy.NewAgentTool("probe", "Return a test result.", func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		got = shell.BaseEnv(ctx, os.Environ)
		return fantasy.NewTextResponse("ok"), nil
	})
	large := &probeToolModel{finishStreamModel: finishStreamModel{text: "done"}}
	agent := testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system", probe)
	agent.(*sessionAgent).cfg.SetSessionEnviron(parent.ID, []string{"CRUSH_TEST_WINDOW=second"})

	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: child.ID, Prompt: "Run the probe."})
	require.NoError(t, err)
	require.Equal(t, []string{"CRUSH_TEST_WINDOW=second"}, got)
}

// probeEachTurnModel calls the probe tool once in every turn.
type probeEachTurnModel struct {
	finishStreamModel
	steps int
}

func (m *probeEachTurnModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.steps++
	return (&probeToolModel{finishStreamModel: m.finishStreamModel, called: m.steps%2 == 0}).Stream(ctx, call)
}

// TestRun_QueuedPromptKeepsItsEnvironment covers a client that prompts a
// session while it still works for another one. Its environment must wait for
// its turn, and not reach the commands of the turn before.
func TestRun_QueuedPromptKeepsItsEnvironment(t *testing.T) {
	t.Parallel()

	// Without a RunID a queued prompt can join the running turn.
	for name, runID := range map[string]string{"with a RunID": "run", "without a RunID": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testQueuedPromptKeepsItsEnvironment(t, runID)
		})
	}
}

func testQueuedPromptKeepsItsEnvironment(t *testing.T, runID string) {
	env := testEnv(t)
	sess, err := env.sessions.Create(t.Context(), "shared")
	require.NoError(t, err)

	prompt := func(client string) SessionAgentCall {
		return SessionAgentCall{
			SessionID: sess.ID, Prompt: "Run the probe.", RunID: runID,
			ClientID: client, ClientEnviron: []string{"CRUSH_TEST_WINDOW=" + client},
		}
	}
	var agent SessionAgent
	var got [][]string
	probe := fantasy.NewAgentTool("probe", "Return a test result.", func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		if len(got) == 0 {
			if _, err := agent.Run(t.Context(), prompt("second")); err != nil {
				return fantasy.ToolResponse{}, err
			}
		}
		got = append(got, shell.BaseEnv(ctx, os.Environ))
		return fantasy.NewTextResponse("ok"), nil
	})
	large := &probeEachTurnModel{finishStreamModel: finishStreamModel{text: "done"}}
	agent = testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system", probe)

	_, err = agent.Run(t.Context(), prompt("first"))
	require.NoError(t, err)
	require.Equal(t, [][]string{{"CRUSH_TEST_WINDOW=first"}, {"CRUSH_TEST_WINDOW=second"}}, got)
}

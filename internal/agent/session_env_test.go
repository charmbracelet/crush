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

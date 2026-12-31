package agent

import (
	"context"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

func TestReportToolStartsBeforeRun(t *testing.T) {
	t.Parallel()

	var events []string
	inner := fantasy.NewAgentTool("probe", "probe", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		events = append(events, "run")
		return fantasy.NewTextResponse("ok"), nil
	})
	wrapped, _ := reportToolStarts([]fantasy.AgentTool{inner}, func(id string) {
		events = append(events, "start "+id)
	})

	require.Equal(t, "probe", wrapped[0].Info().Name)
	_, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "probe", Input: "{}"})
	require.NoError(t, err)
	require.Equal(t, []string{"start c1", "run"}, events)
}

func TestReportToolStartsAgainWhenAPromptIsGranted(t *testing.T) {
	t.Parallel()

	var starts int
	inner := fantasy.NewAgentTool("probe", "probe", func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		require.Equal(t, 1, starts, "stamped once when the call is run")
		svc := permission.NewPermissionService("/tmp", nil, nil)
		events := svc.Subscribe(ctx)
		go func() { svc.Grant((<-events).Payload) }()
		ok, err := svc.Request(ctx, permission.CreatePermissionRequest{
			SessionID: "s", ToolCallID: "c1", ToolName: "probe", Action: "run", Path: "/tmp",
		})
		require.NoError(t, err)
		require.True(t, ok)
		return fantasy.NewTextResponse("ok"), nil
	})
	wrapped, _ := reportToolStarts([]fantasy.AgentTool{inner}, func(string) { starts++ })

	_, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "probe", Input: "{}"})
	require.NoError(t, err)
	require.Equal(t, 2, starts, "and again once the permission wait is over")
}

// Bash runs one command at a time, and a message to a subagent does not wait
// for it. Calls ahead of the command keep their place.
func TestSubagentCallsStartWithBash(t *testing.T) {
	t.Parallel()
	sent := make(chan string, 2)
	send := fantasy.NewParallelAgentTool(AgentSendToolName, "send", func(_ context.Context, _ struct{}, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		sent <- call.ID
		return fantasy.NewTextResponse("sent " + call.ID), nil
	})
	bash := fantasy.NewAgentTool(tools.BashToolName, "bash", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		select {
		case id := <-sent:
			return fantasy.NewTextResponse("saw " + id), nil
		case <-time.After(5 * time.Second):
			return fantasy.NewTextResponse("nothing was sent"), nil
		}
	})
	wrapped, early := reportToolStarts([]fantasy.AgentTool{send, bash}, func(string) {})
	early.add(fantasy.ToolCallContent{ToolCallID: "b", ToolName: tools.BashToolName, Input: "{}"})
	early.add(fantasy.ToolCallContent{ToolCallID: "s", ToolName: AgentSendToolName, Input: "{}"})

	resp, err := wrapped[1].Run(t.Context(), fantasy.ToolCall{ID: "b", Name: tools.BashToolName, Input: "{}"})
	require.NoError(t, err)
	require.Equal(t, "saw s", resp.Content)
	resp, err = wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "s", Name: AgentSendToolName, Input: "{}"})
	require.NoError(t, err)
	require.Equal(t, "sent s", resp.Content)
	require.Empty(t, sent, "it runs once")
}

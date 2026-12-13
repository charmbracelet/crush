package agent

import (
	"context"
	"testing"

	"charm.land/fantasy"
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
	wrapped := reportToolStarts([]fantasy.AgentTool{inner}, func(id string) {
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
	wrapped := reportToolStarts([]fantasy.AgentTool{inner}, func(string) { starts++ })

	_, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "probe", Input: "{}"})
	require.NoError(t, err)
	require.Equal(t, 3, starts, "again when the prompt is announced, and again once it is granted")
}

// The clock restarts when the prompt is announced, so the wait is timed from
// the prompt and not from the call's queue behind earlier prompts.
func TestReportToolStartsWhenAPromptIsAnnounced(t *testing.T) {
	t.Parallel()

	var starts int
	inner := fantasy.NewAgentTool("probe", "probe", func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		require.Equal(t, 1, starts, "stamped once when the call is run")
		svc := permission.NewPermissionService("/tmp", nil, nil)
		events := svc.Subscribe(ctx)
		go func() { svc.Deny((<-events).Payload) }()
		ok, err := svc.Request(ctx, permission.CreatePermissionRequest{
			SessionID: "s", ToolCallID: "c1", ToolName: "probe", Action: "run", Path: "/tmp",
		})
		require.NoError(t, err)
		require.False(t, ok)
		require.Equal(t, 2, starts, "stamped again as the prompt opened, not again on a denial")
		return fantasy.NewTextResponse("ok"), nil
	})
	wrapped := reportToolStarts([]fantasy.AgentTool{inner}, func(string) { starts++ })

	_, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "probe", Input: "{}"})
	require.NoError(t, err)
	require.Equal(t, 2, starts)
}

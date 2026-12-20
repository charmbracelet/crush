package agent

import (
	"context"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

func TestReportToolStartsBeforeRun(t *testing.T) {
	t.Parallel()

	var events []string
	inner := newParallelTool("probe", "probe", func(context.Context, struct{}, fantasy.ToolCall) (fantasyagent.Result, error) {
		events = append(events, "run")
		return fantasyagent.Text("ok"), nil
	})
	wrapped := reportToolStarts([]fantasyagent.Tool{inner}, func(id string) {
		events = append(events, "start "+id)
	})

	require.Equal(t, "probe", wrapped[0].Name)
	_, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "probe", Input: []byte("{}")})
	require.NoError(t, err)
	require.Equal(t, []string{"start c1", "run"}, events)
}

func TestReportToolStartsAgainWhenAPromptIsGranted(t *testing.T) {
	t.Parallel()

	var starts int
	inner := newParallelTool("probe", "probe", func(ctx context.Context, _ struct{}, _ fantasy.ToolCall) (fantasyagent.Result, error) {
		require.Equal(t, 1, starts, "stamped once when the call is run")
		svc := permission.NewPermissionService("/tmp", nil, nil)
		events := svc.Subscribe(ctx)
		go func() { svc.Grant((<-events).Payload) }()
		ok, err := svc.Request(ctx, permission.CreatePermissionRequest{
			SessionID: "s", ToolCallID: "c1", ToolName: "probe", Action: "run", Path: "/tmp",
		})
		require.NoError(t, err)
		require.True(t, ok)
		return fantasyagent.Text("ok"), nil
	})
	wrapped := reportToolStarts([]fantasyagent.Tool{inner}, func(string) { starts++ })

	_, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "probe", Input: []byte("{}")})
	require.NoError(t, err)
	require.Equal(t, 2, starts, "and again once the permission wait is over")
}

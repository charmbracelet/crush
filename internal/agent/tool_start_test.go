package agent

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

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
	}, func(string) {})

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
	wrapped := reportToolStarts([]fantasy.AgentTool{inner}, func(string) { starts++ }, func(string) {})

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
	wrapped := reportToolStarts([]fantasy.AgentTool{inner}, func(string) { starts++ }, func(string) {})

	_, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "probe", Input: "{}"})
	require.NoError(t, err)
	require.Equal(t, 2, starts)
}

// A call held back behind the prompt of an earlier call is reported as
// queued before its own prompt is announced, so the caller can stop timing
// it for that wait and start again when the prompt opens.
func TestReportToolQueuedBehindAnEarlierPrompt(t *testing.T) {
	t.Parallel()

	service := permission.NewPermissionService("/tmp", nil, nil)
	events := service.Subscribe(t.Context())

	var mu sync.Mutex
	var stamps []string
	record := func(kind, id string) {
		mu.Lock()
		defer mu.Unlock()
		stamps = append(stamps, kind+" "+id)
	}
	inner := fantasy.NewAgentTool("probe", "probe", func(ctx context.Context, _ struct{}, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		_, err := service.Request(ctx, permission.CreatePermissionRequest{
			SessionID: "s", ToolCallID: call.ID, ToolName: "probe", Action: "run", Path: "/tmp",
		})
		return fantasy.NewTextResponse("ok"), err
	})
	wrapped := reportToolStarts([]fantasy.AgentTool{inner}, func(id string) { record("start", id) }, func(id string) { record("queue", id) })

	first := make(chan error, 1)
	go func() {
		_, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "probe", Input: "{}"})
		first <- err
	}()
	earlier := (<-events).Payload

	second := make(chan error, 1)
	go func() {
		_, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c2", Name: "probe", Input: "{}"})
		second <- err
	}()
	queued := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Contains(stamps, "queue c2")
	}
	require.Eventually(t, queued, 5*time.Second, 5*time.Millisecond, "the second call waits behind the first prompt")

	service.Deny(earlier)
	require.NoError(t, <-first)
	request := (<-events).Payload
	require.Equal(t, "c2", request.ToolCallID)
	service.Deny(request)
	require.NoError(t, <-second)

	mu.Lock()
	got := slices.Clone(stamps)
	mu.Unlock()
	require.Equal(t, []string{"start c1", "start c1", "start c2", "queue c2", "start c2"}, got,
		"stamped when run, cleared when queued, and stamped again when its prompt opened")
}

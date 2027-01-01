package agent

import (
	"context"
	"testing"
	"time"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/agent/tools"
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
	wrapped, _ := reportToolStarts([]fantasyagent.Tool{inner}, func(id string) {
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
	wrapped, _ := reportToolStarts([]fantasyagent.Tool{inner}, func(string) { starts++ })

	_, err := wrapped[0].Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "probe", Input: []byte("{}")})
	require.NoError(t, err)
	require.Equal(t, 2, starts, "and again once the permission wait is over")
}

// Bash runs one command at a time, and a message to a subagent does not wait
// for it. Calls ahead of the command keep their place.
func TestSubagentCallsStartWithBash(t *testing.T) {
	t.Parallel()
	sent := make(chan string, 2)
	send := newParallelTool(AgentSendToolName, "send", func(_ context.Context, _ struct{}, call fantasy.ToolCall) (fantasyagent.Result, error) {
		sent <- call.ID
		return fantasyagent.Text("sent " + call.ID), nil
	})
	bash := tools.NewTool(tools.BashToolName, "bash", func(context.Context, struct{}, fantasy.ToolCall) (fantasyagent.Result, error) {
		select {
		case id := <-sent:
			return fantasyagent.Text("saw " + id), nil
		case <-time.After(5 * time.Second):
			return fantasyagent.Text("nothing was sent"), nil
		}
	})
	wrapped, early := reportToolStarts([]fantasyagent.Tool{send, bash}, func(string) {})
	calls := []fantasy.ToolCall{
		{ID: "b", Name: tools.BashToolName, Input: []byte("{}")},
		{ID: "s", Name: AgentSendToolName, Input: []byte("{}")},
	}
	for _, call := range calls {
		early.add(call)
	}

	// The agent loop puts the call being run in the context, so a call started
	// early from bash has to see its own rather than bash's.
	var results []string
	state := &fantasyagent.State{Messages: []fantasy.Message{fantasy.User("go")}}
	model := &fantasytest.Fake{Turns: []fantasytest.Turn{
		{Parts: []fantasy.Part{fantasy.ToolCallPart(calls[0]), fantasy.ToolCallPart(calls[1])}},
		textTurn("done"),
	}}
	for ev, err := range (&fantasyagent.Agent{Model: model, Tools: wrapped}).Run(t.Context(), state) {
		require.NoError(t, err)
		if done, ok := ev.(fantasyagent.ToolDone); ok {
			results = append(results, done.Result.Parts[0].Text)
		}
	}
	require.ElementsMatch(t, []string{"saw s", "sent s"}, results)
	require.Empty(t, sent, "it runs once")
}

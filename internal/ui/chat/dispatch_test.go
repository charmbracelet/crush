package chat

import (
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func dispatchItem(t *testing.T) *AgentToolMessageItem {
	t.Helper()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID:       "call-1",
		Name:     agent.AgentDispatchToolName,
		Input:    `{"prompt":"look into it","label":"audit"}`,
		Finished: true,
	}, &message.ToolResult{
		ToolCallID: "call-1",
		Content:    "Started subagent \"audit\".",
	}, false, "/tmp")

	dispatch, ok := item.(*AgentToolMessageItem)
	require.True(t, ok)
	require.Equal(t, "audit", dispatch.DispatchLabel())
	return dispatch
}

func running(t *testing.T, dispatch *AgentToolMessageItem) bool {
	t.Helper()
	status, ok := dispatch.DispatchStatus()
	require.True(t, ok)
	return status.Running
}

// A dispatch call is answered the moment its subagent starts, so the
// presence of a result says nothing about whether the work is done. Judging
// it by the result alone leaves a finished subagent looking like it is
// still running after the session is reopened.
func TestDispatchRunsUntilItReports(t *testing.T) {
	t.Parallel()

	dispatch := dispatchItem(t)
	require.True(t, running(t, dispatch), "a launched subagent has not answered yet")
	require.True(t, dispatch.Spinning())

	dispatch.MarkDispatchReported(time.Now())
	require.False(t, running(t, dispatch), "the report settles it")
	require.False(t, dispatch.Spinning())
}

// The plain agent tool is not a dispatch, so it carries no dispatch status.
func TestSyncAgentToolHasNoDispatchStatus(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID: "call-1", Name: agent.AgentToolName, Input: `{"prompt":"go"}`, Finished: true,
	}, &message.ToolResult{ToolCallID: "call-1", Content: "done"}, false, "/tmp")

	_, ok := item.(*AgentToolMessageItem).DispatchStatus()
	require.False(t, ok)
}

func TestDispatchCancelledIsSettled(t *testing.T) {
	t.Parallel()

	dispatch := dispatchItem(t)
	dispatch.SetStatus(ToolStatusCanceled)
	require.False(t, running(t, dispatch), "a cancelled dispatch is settled")
}

// A refused dispatch never started a subagent, so it has no status to show.
func TestRefusedDispatchHasNoStatus(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID:       "call-1",
		Name:     agent.AgentDispatchToolName,
		Input:    `{"prompt":"look","label":"audit"}`,
		Finished: true,
	}, &message.ToolResult{ToolCallID: "call-1", Content: "unknown model", IsError: true}, false, "/tmp")
	_, ok := item.(*AgentToolMessageItem).DispatchStatus()
	require.False(t, ok)
}

// A blocking agent call that moved to the background is a subagent from
// then on: it keeps spinning until its report, and the sidebar lists it.
func TestBackgroundedAgentCallIsADispatch(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID: "call-1", Name: agent.AgentToolName, Input: `{"prompt":"long"}`, Finished: true,
	}, nil, false, "/tmp").(*AgentToolMessageItem)
	_, ok := item.DispatchStatus()
	require.False(t, ok, "a blocking call is not a dispatch")

	item.SetResult(&message.ToolResult{
		ToolCallID: "call-1",
		Content:    "moved to the background",
		Metadata:   `{"label":"sofia-agent-123456","backgrounded":true}`,
	})
	require.Equal(t, "sofia-agent-123456", item.DispatchLabel())
	require.True(t, running(t, item))
	require.True(t, item.Spinning())

	item.MarkDispatchReported(time.Now())
	require.False(t, running(t, item))
}

// A blocking call that stopped early comes back with a label and an error
// result, but agent_send can reopen it, so the item must be able to run again.
func TestInlineContinuationCanReopen(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID: "call-1", Name: agent.AgentToolName, Input: `{"prompt":"long"}`, Finished: true,
	}, nil, false, "/tmp").(*AgentToolMessageItem)

	item.SetResult(&message.ToolResult{
		ToolCallID: "call-1",
		Name:       agent.AgentToolName,
		Content:    "stopped early",
		IsError:    true,
		Metadata:   `{"label":"agent-abc123","access":"read"}`,
	})
	require.Equal(t, "agent-abc123", item.DispatchLabel())
	status, ok := item.DispatchStatus()
	require.True(t, ok, "an inline continuation is listed as a finished subagent")
	require.False(t, status.Running)

	item.MarkDispatchRunning()
	require.True(t, running(t, item), "agent_send can reopen the inline subagent")
	require.True(t, item.Spinning())

	item.MarkDispatchReported(time.Now())
	status, ok = item.DispatchStatus()
	require.True(t, ok)
	require.False(t, status.Running, "the new report settles it again")
}

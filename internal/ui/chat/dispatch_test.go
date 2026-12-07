package chat

import (
	"os"
	"testing"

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
		Name:     agent.SubagentToolName,
		Input:    `{"prompt":"look into it","label":"audit"}`,
		Finished: true,
	}, &message.ToolResult{
		ToolCallID: "call-1",
		Content:    "Started subagent \"audit\".",
	}, false, os.TempDir())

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

	dispatch.MarkDispatchReported()
	require.False(t, running(t, dispatch), "the report settles it")
	require.False(t, dispatch.Spinning())
}

// The plain agent tool is not a dispatch, so it carries no dispatch status.
func TestSyncAgentToolHasNoDispatchStatus(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID: "call-1", Name: agent.SubagentToolName, Input: `{"prompt":"go"}`, Finished: true,
	}, &message.ToolResult{ToolCallID: "call-1", Content: "done"}, false, os.TempDir())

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
		Name:     agent.SubagentToolName,
		Input:    `{"prompt":"look","label":"audit"}`,
		Finished: true,
	}, &message.ToolResult{ToolCallID: "call-1", Content: "unknown model", IsError: true}, false, os.TempDir())
	_, ok := item.(*AgentToolMessageItem).DispatchStatus()
	require.False(t, ok)
}

// A blocking agent call that moved to the background is a subagent from
// then on: it keeps spinning until its report, and the sidebar lists it.
func TestBackgroundedAgentCallIsADispatch(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	item := NewToolMessageItem(&sty, "msg-1", message.ToolCall{
		ID: "call-1", Name: agent.SubagentToolName, Input: `{"prompt":"long"}`, Finished: true,
	}, nil, false, os.TempDir()).(*AgentToolMessageItem)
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

	item.MarkDispatchReported()
	require.False(t, running(t, item))
}

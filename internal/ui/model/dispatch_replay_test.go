package model

import (
	"encoding/json"
	"testing"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func replayDispatchItem(t *testing.T, sty *styles.Styles, messageID, callID, label string, refused bool) *chat.AgentToolMessageItem {
	t.Helper()
	input, err := json.Marshal(agent.AgentDispatchParams{Prompt: "go", Label: label})
	require.NoError(t, err)
	call := message.ToolCall{ID: callID, Name: agent.AgentDispatchToolName, Input: string(input), Finished: true}
	result := &message.ToolResult{ToolCallID: callID, Name: agent.AgentDispatchToolName, Content: "started", IsError: refused}
	item, ok := chat.NewToolMessageItem(sty, messageID, call, result, false, "").(*chat.AgentToolMessageItem)
	require.True(t, ok)
	return item
}

// TestReplayDispatchReportsSettlesDeadSubAgents covers reloading a session
// whose subagents are not all running. Only the latest, unreported, live
// dispatch under a label may keep spinning; one cut off when Crush exited, an
// older dispatch under a reused label, and a refused dispatch all settle.
func TestReplayDispatchReportsSettlesDeadSubAgents(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()

	live := replayDispatchItem(t, &sty, "m1", "c1", "live", false)
	dead := replayDispatchItem(t, &sty, "m1", "c2", "dead", false)
	old := replayDispatchItem(t, &sty, "m1", "c3", "reused", false)
	newer := replayDispatchItem(t, &sty, "m2", "c4", "reused", false)
	refused := replayDispatchItem(t, &sty, "m2", "c5", "live", true)

	msgs := []*message.Message{
		{ID: "m1", Role: message.Assistant, Parts: []message.ContentPart{live.ToolCall(), dead.ToolCall(), old.ToolCall()}},
		{ID: "m2", Role: message.Assistant, Parts: []message.ContentPart{newer.ToolCall(), refused.ToolCall()}},
		{ID: "t2", Role: message.Tool, Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "c5", Name: agent.AgentDispatchToolName, IsError: true},
		}},
	}
	busy := map[string]bool{"c1": true, "c3": true, "c4": true}

	items := []chat.MessageItem{live, dead, old, newer, refused}
	replayDispatchReports(items, msgs, func(_, callID string) bool { return busy[callID] })

	running := func(item *chat.AgentToolMessageItem) bool {
		status, ok := item.DispatchStatus()
		require.True(t, ok)
		return status.Running
	}
	require.True(t, running(live))
	require.False(t, running(dead), "a dispatch cut off by a restart must stop spinning")
	require.False(t, running(old), "only the latest dispatch under a label can be running")
	require.True(t, running(newer))
	_, ok := refused.DispatchStatus()
	require.False(t, ok, "a refused dispatch never started, so it has no status")
}

// A report waits in the prompt queue until the model reads it, but its
// subagent has finished, so seeing it queued stops the dispatch spinner.
func TestQueuedReportSettlesItsDispatch(t *testing.T) {
	pinTTLs(t)
	m := newBusyUI(&countingWorkspace{ready: true})
	warmCaches(m, false)
	item := replayDispatchItem(t, m.com.Styles, "m1", "c1", "akiko-bugs", false)
	other := replayDispatchItem(t, m.com.Styles, "m1", "c2", "sarah-speedy", false)
	m.chat.AppendMessages(item, other)

	report := message.SubAgentReport{Label: "akiko-bugs", Output: "all good"}
	m.applyPromptQueue(promptQueueMsg{forSession: "s1", gen: m.promptQueueGen, prompts: []string{"pw hunter2", report.PromptText()}})

	status, ok := item.DispatchStatus()
	require.True(t, ok)
	require.False(t, status.Running)
	status, ok = other.DispatchStatus()
	require.True(t, ok)
	require.True(t, status.Running, "only the reported subagent settles")
}

// A blocking call that stopped early is built already reported. Once
// agent_send reopened it and it is still live, reloading the session must
// show it working again.
func TestReplayDispatchReportsResumesReopenedInlineSubAgent(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()

	call := message.ToolCall{ID: "c1", Name: agent.AgentToolName, Input: `{"prompt":"go"}`, Finished: true}
	meta, err := json.Marshal(agent.AgentBackgroundMetadata{Label: "agent-abc123", Access: "read"})
	require.NoError(t, err)
	result := message.ToolResult{ToolCallID: "c1", Name: agent.AgentToolName, Content: "stopped early", IsError: true, Metadata: string(meta)}
	reopen, err := json.Marshal(agent.AgentSendResponseMetadata{Label: "agent-abc123", Reopened: true})
	require.NoError(t, err)

	item, ok := chat.NewToolMessageItem(&sty, "m1", call, &result, false, "").(*chat.AgentToolMessageItem)
	require.True(t, ok)
	msgs := []*message.Message{
		{ID: "m1", Role: message.Assistant, Parts: []message.ContentPart{call}},
		{ID: "t1", Role: message.Tool, Parts: []message.ContentPart{result}},
		{ID: "t2", Role: message.Tool, Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "s1", Name: agent.AgentSendToolName, Metadata: string(reopen)},
		}},
	}

	replayDispatchReports([]chat.MessageItem{item}, msgs, func(string, string) bool { return true })
	status, ok := item.DispatchStatus()
	require.True(t, ok)
	require.True(t, status.Running, "a reopened inline subagent that is still live keeps spinning")

	replayDispatchReports([]chat.MessageItem{item}, msgs, func(string, string) bool { return false })
	status, _ = item.DispatchStatus()
	require.False(t, status.Running, "once its session is dead it settles")
}

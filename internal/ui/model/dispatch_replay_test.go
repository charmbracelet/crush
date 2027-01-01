package model

import (
	"encoding/json"
	"testing"
	"time"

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
	m.applyPromptQueue(promptQueueMsg{forSession: "s1", gen: m.promptQueueGen, prompts: queuedTexts("pw hunter2", report.PromptText())})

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

// Reopening a session must not bring back every subagent it ever had.
func TestReopenedSessionListsOnlyRecentSubAgents(t *testing.T) {
	pinTTLs(t)
	m := newBusyUI(&countingWorkspace{ready: true})
	now := time.Now()
	ago := func(d time.Duration) int64 { return now.Add(-d).Unix() }
	call := func(id, label string) message.ToolCall {
		return replayDispatchItem(t, m.com.Styles, "", id, label, false).ToolCall()
	}
	report := func(label string) []message.ContentPart {
		return []message.ContentPart{message.SubAgentReport{Label: label, Output: "ok"}}
	}
	early, err := json.Marshal(agent.AgentBackgroundMetadata{Label: "early-stop"})
	require.NoError(t, err)
	m.setSessionMessagesWithBusy([]message.Message{
		{ID: "m1", Role: message.Assistant, CreatedAt: ago(3 * time.Hour), Parts: []message.ContentPart{
			call("c1", "old"), call("c2", "recent"), call("c3", "cut-off"), call("c4", "running"), call("c5", "reused"),
			message.ToolCall{ID: "c6", Name: agent.AgentToolName, Input: `{"prompt":"go"}`, Finished: true},
		}},
		{ID: "r1", Role: message.User, CreatedAt: ago(2 * time.Hour), Parts: report("old")},
		{ID: "r2", Role: message.User, CreatedAt: ago(2 * time.Minute), Parts: report("reused")},
		{ID: "m2", Role: message.Assistant, CreatedAt: ago(time.Minute), Parts: []message.ContentPart{call("c7", "reused")}},
		{ID: "r3", Role: message.User, CreatedAt: ago(time.Minute), Parts: report("recent")},
		{ID: "t1", Role: message.Tool, CreatedAt: ago(time.Minute), Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: "c6", Name: agent.AgentToolName, Content: "stopped early", IsError: true, Metadata: string(early)},
		}},
	}, map[string]bool{m.com.Workspace.CreateAgentToolSessionID("m1", "c4"): true})

	labels := func() (labels []string) {
		for _, status := range m.subAgentStatuses() {
			labels = append(labels, status.Label)
		}
		return labels
	}
	require.ElementsMatch(t, []string{"recent", "running", "reused", "reused", "early-stop"}, labels())

	// Its report was still on the way when the session was reopened.
	queued := message.SubAgentReport{Label: "cut-off", Output: "ok"}
	m.applyPromptQueue(promptQueueMsg{forSession: "s1", gen: m.promptQueueGen, prompts: []message.QueuedPrompt{{Text: queued.PromptText()}}})
	require.Contains(t, labels(), "cut-off")
	require.NotContains(t, labels(), "old")
}

// A dispatch that was refused, as its label was taken, is not the one that
// reports.
func TestReportPassesOverARefusedDispatch(t *testing.T) {
	pinTTLs(t)
	m := newBusyUI(&countingWorkspace{ready: true})
	live := replayDispatchItem(t, m.com.Styles, "m1", "c1", "review", false)
	refused := replayDispatchItem(t, m.com.Styles, "m1", "c2", "review", true)
	m.chat.SetMessages(live, refused)
	m.markDispatchReported("review", time.Now())
	status, ok := live.DispatchStatus()
	require.True(t, ok)
	require.False(t, status.Running)
}

// Some providers repeat tool call IDs, so the message tells runs apart.
func TestRepeatedCallIDsAreSeparateRuns(t *testing.T) {
	pinTTLs(t)
	m := newBusyUI(&countingWorkspace{ready: true})
	call := func(label string) []message.ContentPart {
		return []message.ContentPart{replayDispatchItem(t, m.com.Styles, "", "c1", label, false).ToolCall()}
	}
	states := agent.DispatchStates([]*message.Message{
		{ID: "m1", Role: message.Assistant, CreatedAt: 1, Parts: call("first")},
		{ID: "r1", Role: message.User, CreatedAt: 2, Parts: []message.ContentPart{message.SubAgentReport{Label: "first"}}},
		{ID: "m2", Role: message.Assistant, CreatedAt: 3, Parts: call("second")},
	})
	require.False(t, states[agent.DispatchRun{MessageID: "m1", CallID: "c1"}].Open)
	require.True(t, states[agent.DispatchRun{MessageID: "m2", CallID: "c1"}].Open)
}

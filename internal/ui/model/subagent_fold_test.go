package model

import (
	"os"
	"testing"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func testDispatchItem(sty *styles.Styles, messageID, callID, label string) *chat.AgentToolMessageItem {
	return chat.NewToolMessageItem(sty, messageID, message.ToolCall{
		ID:       callID,
		Name:     agent.SubagentToolName,
		Input:    `{"prompt":"look","label":"` + label + `"}`,
		Finished: true,
	}, &message.ToolResult{
		ToolCallID: callID,
		Metadata:   `{"label":"` + label + `"}`,
	}, false, os.TempDir()).(*chat.AgentToolMessageItem)
}

func TestFoldSubAgentReportsAttachesToDispatch(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	dispatch := testDispatchItem(&sty, "m", "c", "sasha-audit")
	reportItem := chat.NewSubAgentReportItem(&sty, "sasha-audit", "hyper/glm-5", "done", false)
	report := message.SubAgentReport{
		Label:     "sasha-audit",
		Output:    "done",
		SessionID: session.AgentToolSessionID("m", "c"),
	}
	msg := &message.Message{ID: "r", Role: message.User, Parts: []message.ContentPart{report}}

	items := foldSubAgentReports([]chat.MessageItem{dispatch, reportItem}, []*message.Message{msg})
	require.Len(t, items, 1)
	agentItem, ok := items[0].(*chat.AgentToolMessageItem)
	require.True(t, ok)
	require.True(t, agentItem.HasReport())
	require.Equal(t, "done", agentItem.Report().Output)
	require.Equal(t, session.AgentToolSessionID("m", "c"), agentItem.Report().SessionID)
}

func TestFoldSubAgentReportsKeepsOrphan(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	reportItem := chat.NewSubAgentReportItem(&sty, "orphan", "", "done", false)
	report := message.SubAgentReport{Label: "orphan", Output: "done"}
	msg := &message.Message{ID: "r", Role: message.User, Parts: []message.ContentPart{report}}

	items := foldSubAgentReports([]chat.MessageItem{reportItem}, []*message.Message{msg})
	require.Len(t, items, 1)
	_, ok := items[0].(*chat.SubAgentReportItem)
	require.True(t, ok)
}

func TestDispatchChildSessionIDIsDerived(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	dispatch := testDispatchItem(&sty, "m", "c", "audit")
	id, ok := dispatch.ChildSessionID()
	require.True(t, ok)
	require.Equal(t, session.AgentToolSessionID("m", "c"), id)
}

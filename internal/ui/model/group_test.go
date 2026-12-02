package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func testReadItem(sty *styles.Styles, messageID, id string) chat.ToolMessageItem {
	return chat.NewToolMessageItem(sty, messageID, message.ToolCall{
		ID:       id,
		Name:     tools.ReadToolName,
		Input:    `{"path":"file.go"}`,
		Finished: true,
	}, nil, false, "")
}

func TestAppendGroupedMessagesCollapsesConsecutiveReads(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	sty := u.com.Styles

	u.chat.AppendGroupedMessages(sty, testReadItem(sty, "m1", "a"))
	u.chat.AppendGroupedMessages(sty, testReadItem(sty, "m1", "b"))

	require.Equal(t, 1, u.chat.Len(), "both reads collapse into one top-level item")
	_, ok := u.chat.MessageItemAt(0).(*chat.ExplorationGroupItem)
	require.True(t, ok, "the top-level item is an exploration group")
	require.NotNil(t, u.chat.ToolItem("a"))
	require.NotNil(t, u.chat.ToolItem("b"))
	require.NotSame(t, u.chat.ToolItem("a"), u.chat.ToolItem("b"))
}

func TestGroupedToolResultReachesChild(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	sty := u.com.Styles

	u.chat.AppendGroupedMessages(sty, testReadItem(sty, "m1", "a"))
	u.chat.AppendGroupedMessages(sty, testReadItem(sty, "m1", "b"))

	u.appendSessionMessage(message.Message{
		ID:   "tr1",
		Role: message.Tool,
		Parts: []message.ContentPart{
			message.ToolResult{
				ToolCallID: "b",
				Name:       tools.ReadToolName,
				Content:    "unique-result-content",
			},
		},
	})

	child := u.chat.ToolItem("b")
	require.NotNil(t, child)
	require.False(t, child.(chat.Animatable).Spinning(), "the result stops the child spinner")
	rendered := ansi.Strip(child.Render(120))
	require.Contains(t, rendered, "Read")
	require.NotContains(t, rendered, "unique-result-content", "compact children never show their result body")
}

func TestRemoveStaleToolCallsRemovesGroupedChild(t *testing.T) {
	t.Parallel()
	u := newTestUI()
	sty := u.com.Styles

	u.chat.AppendGroupedMessages(sty, testReadItem(sty, "m1", "a"))
	u.chat.AppendGroupedMessages(sty, testReadItem(sty, "m1", "b"))

	u.chat.RemoveStaleToolCalls("m1", []message.ToolCall{{ID: "a", Name: tools.ReadToolName}})
	require.NotNil(t, u.chat.ToolItem("a"), "kept call survives")
	require.Nil(t, u.chat.ToolItem("b"), "stale call is removed")
	require.Equal(t, 1, u.chat.Len(), "the group itself survives while it has children")

	u.chat.RemoveStaleToolCalls("m1", nil)
	require.Nil(t, u.chat.ToolItem("a"))
	require.Equal(t, 0, u.chat.Len(), "an emptied group is removed")
}

package model

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// newChatLogUI returns a UI whose main session has one dispatched subagent
// with a loaded transcript.
func newChatLogUI(t *testing.T) (*UI, *nestedWorkspace) {
	t.Helper()
	top := []message.Message{
		{ID: "u0", Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "main prompt"}}},
		assistantWithCalls("m1", dispatchCall(t, "d1", "audit")),
	}
	ws := &nestedWorkspace{
		testWorkspace: testWorkspace{cfg: &config.Config{Options: &config.Options{}}},
		transcripts: map[string][]message.Message{
			"m1$$d1": {
				{ID: "n0", Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "look at auth"}}},
				{ID: "n1", Role: message.Assistant, Parts: []message.ContentPart{message.TextContent{Text: "checking auth"}}},
			},
		},
	}
	u := newTestUI()
	u.com.Workspace = ws
	u.session = &session.Session{ID: "s1", Title: "Main"}
	_, seq := u.beginSessionLoad()
	_, _ = u.Update(loadSessionMsg{seq: seq, session: u.session, messages: top})
	cmd := u.loadNestedTranscriptsCmd(top)
	require.NotNil(t, cmd)
	snapshot, ok := cmd().(nestedTranscriptsMsg)
	require.True(t, ok)
	_, _ = u.Update(snapshot)
	return u, ws
}

func TestSwitchChatLogCyclesMainAndSubagents(t *testing.T) {
	t.Parallel()

	u, _ := newChatLogUI(t)

	entries := u.chatLogEntries()
	require.Len(t, entries, 1)
	require.Equal(t, "m1$$d1", entries[0].SessionID)
	require.Equal(t, "audit", entries[0].Label)

	main := u.chat
	require.NotNil(t, main.MessageItem("d1"))

	_ = u.openDialog(dialog.ChatLogsID)
	require.True(t, u.dialog.ContainsDialog(dialog.ChatLogsID))

	_ = u.handleDialogAction(dialog.ActionSelectChatLog{SessionID: "m1$$d1"})
	require.False(t, u.dialog.ContainsDialog(dialog.ChatLogsID))
	require.Equal(t, "m1$$d1", u.chatLog.sessionID)
	require.NotSame(t, main, u.chat, "the subagent gets its own view")
	require.NotNil(t, u.chat.MessageItem("n0"))
	require.NotNil(t, u.chat.MessageItem("n1"))
	require.Nil(t, u.chat.MessageItem("d1"))
	require.NotNil(t, u.mainChatView().MessageItem("d1"), "the main view stays intact")
	require.Equal(t, "Subagent: audit", u.chatLogTitle())

	_ = u.handleDialogAction(dialog.ActionSelectChatLog{})
	require.True(t, u.chatLog.isMain())
	require.Same(t, main, u.chat)
	require.NotNil(t, u.chat.MessageItem("d1"))
	require.Nil(t, u.chat.MessageItem("n0"))
	require.Equal(t, "Main", u.chatLogTitle())
}

func TestChatLogsKeyOpensDialog(t *testing.T) {
	t.Parallel()

	u, _ := newChatLogUI(t)
	u.keyMap = DefaultKeyMap()
	_, _ = u.Update(tea.KeyPressMsg{Code: 'l', Mod: tea.ModAlt})
	require.True(t, u.dialog.ContainsDialog(dialog.ChatLogsID))
}

func TestChatLogsSortByLastActive(t *testing.T) {
	t.Parallel()

	top := []message.Message{
		{ID: "u0", Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "main prompt"}}},
		assistantWithCalls("m1",
			dispatchCall(t, "d1", "old"),
			dispatchCall(t, "d2", "new"),
			dispatchCall(t, "d3", "recent"),
		),
	}
	transcript := func(id string, createdAt, updatedAt int64) []message.Message {
		return []message.Message{{
			ID: id, Role: message.Assistant, CreatedAt: createdAt, UpdatedAt: updatedAt,
			Parts: []message.ContentPart{message.TextContent{Text: "work"}},
		}}
	}
	ws := &nestedWorkspace{
		testWorkspace: testWorkspace{cfg: &config.Config{Options: &config.Options{}}},
		transcripts: map[string][]message.Message{
			"m1$$d1": transcript("n1", 100, 500),
			"m1$$d2": transcript("n2", 200, 500),
			"m1$$d3": transcript("n3", 300, 600),
		},
	}
	u := newTestUI()
	u.com.Workspace = ws
	u.session = &session.Session{ID: "s1", Title: "Main"}
	_, seq := u.beginSessionLoad()
	_, _ = u.Update(loadSessionMsg{seq: seq, session: u.session, messages: top})
	cmd := u.loadNestedTranscriptsCmd(top)
	require.NotNil(t, cmd)
	snapshot, ok := cmd().(nestedTranscriptsMsg)
	require.True(t, ok)
	_, _ = u.Update(snapshot)

	entries := u.chatLogEntries()
	labels := make([]string, 0, len(entries))
	for _, e := range entries {
		labels = append(labels, e.Label)
	}
	require.Equal(t, []string{"recent", "new", "old"}, labels,
		"sorted by last active, ties broken by latest creation")

	u.openChatLogsDialog()
	dlg := u.dialog.Dialog(dialog.ChatLogsID)
	action, ok := dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}).(dialog.ActionSelectChatLog)
	require.True(t, ok)
	require.Empty(t, action.SessionID, "main stays first")
}

func TestSubagentChatLogUpdatesLive(t *testing.T) {
	t.Parallel()

	u, _ := newChatLogUI(t)
	_ = u.selectChatLog("m1$$d1")

	_, _ = u.Update(childEvent(pubsub.CreatedEvent, "m1$$d1", message.Message{
		ID: "n2", Role: message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "more"}},
	}))
	require.NotNil(t, u.chat.MessageItem("n2"))

	_, _ = u.Update(childEvent(pubsub.UpdatedEvent, "m1$$d1", message.Message{
		ID: "n2", Role: message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "more detail"}},
	}))
	item, ok := u.chat.MessageItem("n2").(*chat.AssistantMessageItem)
	require.True(t, ok)
	require.Contains(t, ansi.Strip(item.Render(80)), "more detail")

	// A main-session message updates the hidden main view only.
	_, _ = u.Update(pubsub.Event[message.Message]{
		Type: pubsub.CreatedEvent,
		Payload: message.Message{
			ID: "u9", Role: message.User, SessionID: "s1",
			Parts: []message.ContentPart{message.TextContent{Text: "new main"}},
		},
	})
	require.Nil(t, u.chat.MessageItem("u9"))
	require.NotNil(t, u.mainChatView().MessageItem("u9"))

	_ = u.selectChatLog("")
	require.True(t, u.chatLog.isMain())
	require.NotNil(t, u.chat.MessageItem("u9"))
	require.NotNil(t, u.chat.MessageItem("d1"))
	require.GreaterOrEqual(t, len(u.nestedTranscripts["m1$$d1"]), 3)
}

func TestNestedToolUpdatesReachHiddenMainChat(t *testing.T) {
	t.Parallel()

	u, _ := newChatLogUI(t)
	_ = u.selectChatLog("m1$$d1")

	_, _ = u.Update(childEvent(pubsub.CreatedEvent, "m1$$d1",
		assistantWithCalls("n3", toolCall("v1", "view", `{"file_path":"a.go"}`))))
	require.NotNil(t, u.chat.MessageItem("v1"), "the subagent log shows its own tool calls")

	_ = u.selectChatLog("")
	dispatch, ok := u.chat.MessageItem("d1").(*chat.AgentToolMessageItem)
	require.True(t, ok)
	require.Len(t, dispatch.NestedTools(), 1)
	require.Equal(t, "v1", dispatch.NestedTools()[0].ToolCall().ID)
	require.Equal(t, "Main", u.chatLogTitle())
}

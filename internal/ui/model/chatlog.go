package model

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/ansi"
)

// chatLogView is the transcript shown in the chat pane. The zero value
// shows the main session; a non-empty session ID shows one of its
// subagent sessions.
type chatLogView struct {
	sessionID string
	label     string
}

func (v chatLogView) isMain() bool {
	return v.sessionID == ""
}

// chatLogEntry describes one selectable subagent chat log.
type chatLogEntry struct {
	SessionID  string
	Label      string
	lastActive int64
	createdAt  int64
}

// mainChatView returns the chat view of the main session. m.chat points
// at it normally, and at a subagent's view while one is on screen.
func (m *UI) mainChatView() *Chat {
	if m.mainChat != nil {
		return m.mainChat
	}
	return m.chat
}

// chatLogTitle names the transcript in the chat pane, for the sidebar
// and compact details.
func (m *UI) chatLogTitle() string {
	if m.chatLog.isMain() {
		if m.session == nil {
			return ""
		}
		return m.session.Title
	}
	return "Subagent: " + ansi.Truncate(m.chatLog.label, 48, "…")
}

// chatLogEntries lists the subagent sessions reachable from the main
// chat, ordered by last activity. A session is included once its
// transcript has been loaded.
func (m *UI) chatLogEntries() []chatLogEntry {
	main := m.mainChatView()
	if main == nil || m.com == nil || m.com.Workspace == nil {
		return nil
	}

	var entries []chatLogEntry
	seen := make(map[string]bool)
	var walk func(items []chat.MessageItem)
	walk = func(items []chat.MessageItem) {
		for _, item := range items {
			tool, ok := item.(chat.ToolMessageItem)
			if !ok {
				continue
			}
			tc := tool.ToolCall()
			if !chat.HasNestedTools(tc.Name) {
				continue
			}
			sessionID := m.com.Workspace.CreateAgentToolSessionID(tool.MessageID(), tc.ID)
			if msgs := m.nestedTranscripts[sessionID]; !seen[sessionID] && len(msgs) > 0 {
				seen[sessionID] = true
				lastActive, createdAt := transcriptActivity(msgs)
				entries = append(entries, chatLogEntry{
					SessionID:  sessionID,
					Label:      subagentLogLabel(tool),
					lastActive: lastActive,
					createdAt:  createdAt,
				})
			}
			if container, ok := item.(chat.NestedToolContainer); ok {
				nested := make([]chat.MessageItem, 0, len(container.NestedTools()))
				for _, n := range container.NestedTools() {
					nested = append(nested, n)
				}
				walk(nested)
			}
		}
	}

	items := make([]chat.MessageItem, 0, main.Len())
	for i := range main.Len() {
		if item := main.MessageItemAt(i); item != nil {
			items = append(items, item)
		}
	}
	walk(items)
	slices.SortStableFunc(entries, func(a, b chatLogEntry) int {
		if a.lastActive != b.lastActive {
			return cmp.Compare(b.lastActive, a.lastActive)
		}
		return cmp.Compare(b.createdAt, a.createdAt)
	})
	return entries
}

// transcriptActivity returns when a transcript was last active and when it
// was created: the latest message timestamp and the earliest CreatedAt.
func transcriptActivity(msgs []message.Message) (lastActive, createdAt int64) {
	for _, msg := range msgs {
		if active := max(msg.CreatedAt, msg.UpdatedAt); active > lastActive {
			lastActive = active
		}
		if createdAt == 0 || msg.CreatedAt < createdAt {
			createdAt = msg.CreatedAt
		}
	}
	return lastActive, createdAt
}

// subagentLogLabel names a subagent in the chat log titles: its dispatch
// label when it has one, else its task or tool name.
func subagentLogLabel(tool chat.ToolMessageItem) string {
	if a, ok := tool.(*chat.AgentToolMessageItem); ok {
		if label := strings.TrimSpace(a.DispatchLabel()); label != "" {
			return displaySubagentLabel(label)
		}
	}
	tc := tool.ToolCall()
	var params struct {
		Label  string `json:"label"`
		Prompt string `json:"prompt"`
		URL    string `json:"url"`
	}
	_ = json.Unmarshal([]byte(tc.Input), &params)
	if label := strings.TrimSpace(params.Label); label != "" {
		return displaySubagentLabel(label)
	}
	if prompt := strings.TrimSpace(params.Prompt); prompt != "" {
		line, _, _ := strings.Cut(prompt, "\n")
		return line
	}
	if params.URL != "" {
		return params.URL
	}
	return tc.Name
}

func displaySubagentLabel(label string) string {
	first, rest := agent.SubagentDisplayName(label)
	if first == "" {
		return rest
	}
	return first + " " + rest
}

// chatLogsAvailable reports whether the chat logs switcher can open: only
// a session with subagent logs has anything to switch between.
func (m *UI) chatLogsAvailable() bool {
	return m.state == uiChat && len(m.chatLogEntries()) > 0
}

// openChatLogsDialog opens the menu of main and subagent chat logs.
func (m *UI) openChatLogsDialog() {
	if m.dialog.ContainsDialog(dialog.ChatLogsID) {
		m.dialog.BringToFront(dialog.ChatLogsID)
		return
	}
	entries := []dialog.ChatLogEntry{{Label: "Main", Current: m.chatLog.isMain()}}
	for _, e := range m.chatLogEntries() {
		entries = append(entries, dialog.ChatLogEntry{
			SessionID: e.SessionID,
			Label:     e.Label,
			Current:   e.SessionID == m.chatLog.sessionID,
		})
	}
	m.dialog.OpenDialog(dialog.NewChatLogs(m.com, entries))
}

// selectChatLog shows the chat log chosen in the menu. An empty session ID
// selects the main chat.
func (m *UI) selectChatLog(sessionID string) tea.Cmd {
	if sessionID == "" {
		if m.chatLog.isMain() {
			return nil
		}
		return m.showMainChatLog()
	}
	if sessionID == m.chatLog.sessionID {
		return nil
	}
	for _, e := range m.chatLogEntries() {
		if e.SessionID == sessionID {
			return m.showSubagentChatLog(e)
		}
	}
	return util.ReportWarn("Subagent chat log is no longer available")
}

// showMainChatLog brings the main session's chat back on screen and
// reports it.
func (m *UI) showMainChatLog() tea.Cmd {
	m.restoreMainChatView()
	return util.ReportInfo("Chat log: main")
}

// restoreMainChatView points the chat pane back at the main session's
// chat view, keeping its scroll position and items intact.
func (m *UI) restoreMainChatView() {
	if m.chatLog.isMain() {
		return
	}
	main := m.mainChatView()
	if m.focus == uiFocusMain {
		m.chat.Blur()
		main.Focus()
	}
	m.chat = main
	m.chatLog = chatLogView{}
	m.chat.SetSize(m.layout.main.Dx(), m.layout.main.Dy())
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
	m.syncPendingItem()
	m.invalidateFrames()
}

// showSubagentChatLog builds a read-only chat view from a subagent's
// transcript and puts it on screen.
func (m *UI) showSubagentChatLog(entry chatLogEntry) tea.Cmd {
	main := m.mainChatView()
	if m.mainChat == nil {
		m.mainChat = main
	}
	if m.chat == main {
		if m.focus == uiFocusMain {
			main.Blur()
		}
	} else if m.chat != nil {
		m.chat.Blur()
	}

	sub := NewChat(m.com, main.scrollbarMode)
	sub.showImages = main.showImages
	sub.SetSize(m.layout.main.Dx(), m.layout.main.Dy())
	if m.focus == uiFocusMain {
		sub.Focus()
	}

	items := m.subagentChatItems(m.nestedTranscripts[entry.SessionID])
	setCmd := sub.SetMessages(items...)
	m.chat = sub
	m.chatLog = chatLogView{sessionID: entry.SessionID, label: entry.Label}
	m.invalidateFrames()

	return tea.Batch(setCmd, util.ReportInfo("Chat log: "+entry.Label))
}

// subagentChatItems builds the chat items of a subagent transcript,
// attaching nested agent sessions and settling their dispatches.
func (m *UI) subagentChatItems(msgs []message.Message) []chat.MessageItem {
	items := m.messageItems(msgs, false)
	m.loadNestedToolCalls(items, maps.Clone(m.nestedTranscripts), chat.NestedToolContainer.SetNestedTools)
	msgPtrs := make([]*message.Message, len(msgs))
	for i := range msgs {
		msgPtrs[i] = &msgs[i]
	}
	replayDispatchReports(items, msgPtrs, func(_, _ string) bool { return false })
	return items
}

// appendSubagentMessage appends a message to the subagent chat on screen.
func (m *UI) appendSubagentMessage(msg message.Message) tea.Cmd {
	var cmds []tea.Cmd
	switch msg.Role {
	case message.User:
		items := chat.ExtractMessageItems(m.com.Styles, &msg, nil, m.com.Workspace.WorkingDir())
		m.chat.AppendMessages(items...)
		if m.chat.Follow() {
			m.chat.ScrollToBottom()
		}
	case message.Assistant:
		items := chat.ExtractMessageItems(m.com.Styles, &msg, nil, m.com.Workspace.WorkingDir())
		m.chat.AppendMessages(items...)
		if m.chat.Follow() {
			m.chat.ScrollToBottom()
		}
	case message.Tool:
		for _, tr := range msg.ToolResults() {
			toolItem := m.chat.MessageItem(tr.ToolCallID)
			if toolItem == nil {
				continue
			}
			if toolMsgItem, ok := toolItem.(chat.ToolMessageItem); ok {
				toolMsgItem.SetResult(&tr)
				if m.chat.Follow() {
					m.chat.ScrollToBottom()
				}
			}
		}
	}
	return tea.Sequence(cmds...)
}

// updateSubagentMessage updates a message in the subagent chat on screen.
func (m *UI) updateSubagentMessage(msg message.Message) tea.Cmd {
	m.animClock.frozen = false
	return m.updateChatMessage(m.chat, msg, false)
}

// recordNestedEvent keeps the stored subagent transcripts current with a
// child-session message event.
func (m *UI) recordNestedEvent(sessionID string, event pubsub.Event[message.Message]) {
	if m.nestedTranscripts == nil {
		m.nestedTranscripts = make(map[string][]message.Message)
	}
	msgs := m.nestedTranscripts[sessionID]
	switch event.Type {
	case pubsub.DeletedEvent:
		msgs = deleteMessageByID(msgs, event.Payload.ID)
	default:
		msgs = upsertMessage(msgs, event.Payload)
	}
	m.nestedTranscripts[sessionID] = msgs
}

func upsertMessage(msgs []message.Message, msg message.Message) []message.Message {
	for i := range msgs {
		if msgs[i].ID == msg.ID {
			msgs[i] = msg
			return msgs
		}
	}
	return append(msgs, msg)
}

func deleteMessageByID(msgs []message.Message, id string) []message.Message {
	return slices.DeleteFunc(msgs, func(m message.Message) bool {
		return m.ID == id
	})
}

// updateNestedToolsForEvent updates a tool call container's nested tools
// from a child-session message event.
func (m *UI) updateNestedToolsForEvent(target *Chat, toolCallID string, payload message.Message, scroll bool) {
	if len(payload.ToolCalls()) == 0 && len(payload.ToolResults()) == 0 {
		return
	}
	item := target.MessageItem(toolCallID)
	agentItem, ok := item.(chat.NestedToolContainer)
	if tool, isTool := item.(chat.ToolMessageItem); !ok || !isTool || tool.ToolCall().ID != toolCallID {
		return
	}

	nestedTools := agentItem.NestedTools()
	for _, tc := range payload.ToolCalls() {
		found := false
		for _, existingTool := range nestedTools {
			// Some providers repeat call IDs in later messages.
			if existingTool.ToolCall().ID == tc.ID && existingTool.MessageID() == payload.ID {
				existingTool.SetToolCall(tc)
				found = true
				break
			}
		}
		if !found && !agentItem.DroppedNestedTool(payload.ID, tc.ID) {
			nestedItem := chat.NewToolMessageItem(m.com.Styles, payload.ID, tc, nil, false, m.com.Workspace.WorkingDir())
			if simplifiable, ok := nestedItem.(chat.Compactable); ok {
				simplifiable.SetCompact(true)
			}
			nestedTools = append(nestedTools, nestedItem)
		}
	}
	for _, tr := range payload.ToolResults() {
		// A result does not name its call's message: it is for the latest.
		for _, nestedTool := range slices.Backward(nestedTools) {
			if nestedTool.ToolCall().ID == tr.ToolCallID {
				nestedTool.SetResult(&tr)
				break
			}
		}
	}

	agentItem.SetNestedTools(nestedTools)
	target.UpdateNestedToolIDs(toolCallID)
	if scroll && target.Follow() {
		target.ScrollToBottom()
		target.SelectLast()
	}
}

// restyleChats drops cached renders in every chat view after a style change.
func (m *UI) restyleChats() {
	m.chat.Restyle()
	if main := m.mainChatView(); main != m.chat {
		main.Restyle()
	}
}

// setLiveToolOutput shows a running tool's output chunk in target's chat.
func (m *UI) setLiveToolOutput(target *Chat, payload tools.ToolProgress) {
	item := target.MessageItem(payload.ToolCallID)
	if item == nil || item.ID() != payload.ToolCallID {
		return
	}
	live, ok := item.(chat.LiveOutputItem)
	if !ok {
		return
	}
	if live.SetLiveOutput(payload.Output) && target.Follow() {
		target.ScrollToBottom()
	}
}

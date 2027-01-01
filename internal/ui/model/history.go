package model

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
)

// promptHistoryEntry is one prompt or "!" command the user can recall.
type promptHistoryEntry struct {
	messageID string
	text      string
}

// promptHistory is the state of up/down navigation through previous prompts.
type promptHistory struct {
	// messages holds the prompts of sessionID, or of every session if it is
	// empty, newest first.
	messages  []promptHistoryEntry
	sessionID string
	// back is how many prompts back the recalled one is, or zero.
	back int
	// draft is the text to return to, and recalled the one that replaced it.
	draft, recalled string
	// loads counts the loads started, so that only the last one counts.
	loads   int
	loading bool
}

// promptHistoryLoadedMsg is sent when prompt history is loaded.
type promptHistoryLoadedMsg struct {
	messages []promptHistoryEntry
	load     int
	err      error
}

// promptEntries returns what the user typed in msg.
func promptEntries(msg message.Message) []promptHistoryEntry {
	var entries []promptHistoryEntry
	if content := msg.Content(); content.Text != "" && !content.Hidden && !chat.IsChannelMessage(&msg) {
		entries = append(entries, promptHistoryEntry{msg.ID, content.Text})
	}
	for _, sc := range msg.ShellCommands() {
		entries = append(entries, promptHistoryEntry{msg.ID, bangText("!", sc.Command)})
	}
	return entries
}

// loadPromptHistory loads the prompts of the session on screen, or of every
// session without one. [UI.recordPrompt] adds the ones sent after that.
func (m *UI) loadPromptHistory() tea.Cmd {
	h := &m.promptHistory
	sessionID := m.currentSessionID()
	if h.sessionID != sessionID {
		h.sessionID, h.messages, h.back = sessionID, nil, 0
	}
	h.loads++
	h.loading = true
	load, ws := h.loads, m.com.Workspace
	return func() tea.Msg {
		ctx := context.Background()
		var messages []message.Message
		var err error
		if sessionID != "" {
			messages, err = ws.ListUserMessages(ctx, sessionID)
		} else {
			messages, err = ws.ListAllUserMessages(ctx)
		}
		var entries []promptHistoryEntry
		for _, msg := range messages {
			entries = append(entries, promptEntries(msg)...)
		}
		return promptHistoryLoadedMsg{messages: entries, load: load, err: err}
	}
}

// applyPromptHistory takes in the last load. One that failed changes nothing,
// and the next prompt tries again.
func (m *UI) applyPromptHistory(msg promptHistoryLoadedMsg) {
	h := &m.promptHistory
	if msg.load != h.loads {
		return
	}
	if msg.err != nil {
		slog.Error("Failed to load prompt history", "error", msg.err)
		return
	}
	h.loading = false
	if h.back > 0 {
		if i := slices.Index(msg.messages, h.messages[h.back-1]); i >= 0 {
			h.back = i + 1
		} else {
			h.back = min(h.back, len(msg.messages))
		}
	}
	h.messages = msg.messages
}

// recordPrompt adds a message just stored in the session on screen.
func (m *UI) recordPrompt(msg message.Message) tea.Cmd {
	h := &m.promptHistory
	entries := promptEntries(msg)
	if msg.Role != message.User || len(entries) == 0 {
		return nil
	}
	if h.loading {
		// The load may have read the database before msg was stored.
		return m.loadPromptHistory()
	}
	if slices.ContainsFunc(h.messages, func(e promptHistoryEntry) bool { return e.messageID == msg.ID }) {
		return nil
	}
	h.messages = append(entries, h.messages...)
	if h.back > 0 {
		h.back += len(entries)
	}
	return nil
}

// handleHistoryUp handles up arrow for history navigation.
func (m *UI) handleHistoryUp(msg tea.Msg) tea.Cmd {
	prevHeight := m.textarea.Height()
	// Navigate to older history entry from cursor position (0,0).
	if m.textarea.Length() == 0 || m.isAtEditorStart() {
		if m.historyPrev() {
			// we send this so that the textarea moves the view to the correct position
			// without this the cursor will show up in the wrong place.
			return m.updateTextareaWithPrevHeight(nil, prevHeight)
		}
	}

	// First move cursor to start before entering history.
	if m.textarea.Line() == 0 {
		m.textarea.CursorStart()
		return nil
	}

	// Let textarea handle normal cursor movement.
	return m.updateTextarea(msg)
}

// handleHistoryDown handles down arrow for history navigation.
func (m *UI) handleHistoryDown(msg tea.Msg) tea.Cmd {
	prevHeight := m.textarea.Height()
	// Navigate to newer history entry from end of text.
	if m.isAtEditorEnd() {
		if m.historyNext() {
			// we send this so that the textarea moves the view to the correct position
			// without this the cursor will show up in the wrong place.
			return m.updateTextareaWithPrevHeight(nil, prevHeight)
		}
	}

	// First move cursor to end before navigating history.
	if m.textarea.Line() == max(m.textarea.LineCount()-1, 0) {
		m.textarea.MoveToEnd()
		return m.updateTextarea(nil)
	}

	// Let textarea handle normal cursor movement.
	return m.updateTextarea(msg)
}

// handleHistoryEscape handles escape for exiting history navigation.
func (m *UI) handleHistoryEscape(msg tea.Msg) tea.Cmd {
	prevHeight := m.textarea.Height()
	// Return to current draft when browsing history.
	if m.browsingHistory() {
		m.promptHistory.back = 0
		m.textarea.Reset()
		m.textarea.InsertString(m.promptHistory.draft)
		m.syncBangModeFromTextarea()
		return m.updateTextareaWithPrevHeight(nil, prevHeight)
	}

	// Let textarea handle escape normally.
	return m.updateTextarea(msg)
}

// browsingHistory reports whether the editor shows a recalled prompt. Once
// edited, it is a draft of its own.
func (m *UI) browsingHistory() bool {
	h := &m.promptHistory
	if h.back > 0 && m.draftText() != h.recalled {
		h.back = 0
	}
	return h.back > 0
}

// draftText is the composer text with the "!" prefix bang mode strips from
// it, for syncBangModeFromTextarea to parse again.
func (m *UI) draftText() string {
	prefix := ""
	switch {
	case m.bangMode && m.privateBang:
		prefix = "!!!"
	case m.bangMode && m.interactiveBang:
		prefix = "!!"
	case m.bangMode:
		prefix = "!"
	}
	return bangText(prefix, m.textarea.Value())
}

// bangText puts a bang mode prefix before command. A space keeps a command
// that itself starts with "!", as a shell negation does, out of the prefix.
func bangText(prefix, command string) string {
	if prefix != "" && strings.HasPrefix(command, "!") {
		return prefix + " " + command
	}
	return prefix + command
}

// syncBangModeFromTextarea sets bang mode from a draft that replaced the
// whole composer text, whatever mode the old one was in, and strips the
// prefix: "!" runs a command, "!!" runs it in the interactive terminal and
// "!!!" makes that terminal private.
func (m *UI) syncBangModeFromTextarea() {
	val := m.textarea.Value()
	bangs := 0
	for bangs < 3 && strings.HasPrefix(val[bangs:], "!") {
		bangs++
	}
	m.bangMode = bangs >= 1
	m.interactiveBang = bangs >= 2
	m.privateBang = bangs == 3
	m.bangWasEmpty = m.bangMode && len(val) == bangs
	if m.bangMode {
		m.textarea.SetValue(val[bangs:])
		m.textarea.MoveToBegin()
	}
	m.setEditorPrompt(m.permModeCached())
}

// historyPrev changes the text area content to the previous message in the history
// it returns false if it could not find the previous message.
func (m *UI) historyPrev() bool {
	h := &m.promptHistory
	browsing := m.browsingHistory()
	if h.back >= len(h.messages) {
		return false
	}
	if !browsing {
		h.draft = m.draftText()
	}
	h.back++
	m.textarea.Reset()
	m.textarea.InsertString(h.messages[h.back-1].text)
	m.textarea.MoveToBegin()
	m.syncBangModeFromTextarea()
	h.recalled = m.draftText()
	return true
}

// historyNext changes the text area content to the next message in the history
// it returns false if it could not find the next message.
func (m *UI) historyNext() bool {
	h := &m.promptHistory
	if !m.browsingHistory() {
		return false
	}
	h.back--
	text := h.draft
	if h.back > 0 {
		text = h.messages[h.back-1].text
	}
	m.textarea.Reset()
	m.textarea.InsertString(text)
	m.syncBangModeFromTextarea()
	h.recalled = m.draftText()
	return true
}

// historyReset goes back to an empty draft, keeping the prompts.
func (m *UI) historyReset() {
	m.promptHistory.back = 0
	m.promptHistory.draft = ""
}

// isAtEditorStart returns true if we are at the 0 line and 0 col in the textarea.
func (m *UI) isAtEditorStart() bool {
	return m.textarea.Line() == 0 && m.textarea.LineInfo().ColumnOffset == 0
}

// isAtEditorEnd returns true if we are in the last line and the last column in the textarea.
func (m *UI) isAtEditorEnd() bool {
	lineCount := m.textarea.LineCount()
	if lineCount == 0 {
		return true
	}
	if m.textarea.Line() != lineCount-1 {
		return false
	}
	info := m.textarea.LineInfo()
	return info.CharOffset >= info.CharWidth-1 || info.CharWidth == 0
}

package model

import (
	"context"
	"log/slog"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/crush/internal/message"
)

type promptHistoryEntry struct {
	messageID  string
	shellIndex int // -1 for text prompts.
	text       string
}

// promptHistoryLoadedMsg is sent when prompt history is loaded.
type promptHistoryLoadedMsg struct {
	messages   []promptHistoryEntry
	sessionID  string
	generation uint64
}

// loadPromptHistory loads user messages for history navigation. Both queries
// stop at the 200 most recent entries; recall only steps back one at a time.
func (m *UI) loadPromptHistory() tea.Cmd {
	m.promptHistory.generation++
	generation := m.promptHistory.generation
	sessionID := m.currentSessionID()
	ws := m.com.Workspace
	return func() tea.Msg {
		ctx := context.Background()
		var messages []message.Message
		var err error

		if sessionID != "" {
			messages, err = ws.ListUserMessages(ctx, sessionID)
		} else {
			messages, err = ws.ListAllUserMessages(ctx)
		}
		if err != nil {
			slog.Error("Failed to load prompt history", "error", err)
			return promptHistoryLoadedMsg{sessionID: sessionID, generation: generation}
		}

		entries := make([]promptHistoryEntry, 0, len(messages))
		for _, msg := range messages {
			if content := msg.Content(); content.Text != "" && !content.Hidden {
				entries = append(entries, promptHistoryEntry{messageID: msg.ID, shellIndex: -1, text: content.Text})
			}
			for i, sc := range msg.ShellCommands() {
				entries = append(entries, promptHistoryEntry{messageID: msg.ID, shellIndex: i, text: bangText("!", sc.Command)})
			}
		}
		return promptHistoryLoadedMsg{messages: entries, sessionID: sessionID, generation: generation}
	}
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
	if m.promptHistory.index >= 0 {
		m.promptHistory.index = -1
		m.textarea.Reset()
		m.textarea.InsertString(m.promptHistory.draft)
		m.syncBangModeFromTextarea()
		return m.updateTextareaWithPrevHeight(nil, prevHeight)
	}

	// Let textarea handle escape normally.
	return m.updateTextarea(msg)
}

// updateHistoryDraft updates history state when text is modified.
func (m *UI) updateHistoryDraft(oldValue string) {
	if m.textarea.Value() != oldValue {
		m.promptHistory.draft = m.draftText()
		m.promptHistory.index = -1
	}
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
	if len(m.promptHistory.messages) == 0 {
		return false
	}
	if m.promptHistory.index == -1 {
		m.promptHistory.draft = m.draftText()
	}
	nextIndex := m.promptHistory.index + 1
	if nextIndex >= len(m.promptHistory.messages) {
		return false
	}
	m.promptHistory.index = nextIndex
	m.textarea.Reset()
	m.textarea.InsertString(m.promptHistory.messages[nextIndex].text)
	m.textarea.MoveToBegin()
	m.syncBangModeFromTextarea()
	m.promptHistory.recalled = m.draftText()
	return true
}

// historyNext changes the text area content to the next message in the history
// it returns false if it could not find the next message.
func (m *UI) historyNext() bool {
	if m.promptHistory.index < 0 {
		return false
	}
	nextIndex := m.promptHistory.index - 1
	if nextIndex < 0 {
		m.promptHistory.index = -1
		m.textarea.Reset()
		m.textarea.InsertString(m.promptHistory.draft)
		m.syncBangModeFromTextarea()
		return true
	}
	m.promptHistory.index = nextIndex
	m.textarea.Reset()
	m.textarea.InsertString(m.promptHistory.messages[nextIndex].text)
	m.syncBangModeFromTextarea()
	m.promptHistory.recalled = m.draftText()
	return true
}

// historyReset resets the history, but does not clear the message
// it just sets the current draft to empty and the position in the history.
func (m *UI) historyReset() {
	m.promptHistory.index = -1
	m.promptHistory.draft = ""
	m.promptHistory.recalled = ""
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

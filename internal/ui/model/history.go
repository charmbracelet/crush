package model

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/crush/internal/message"
)

// historyEntry is a prompt and when it was sent, in Unix seconds.
type historyEntry struct {
	text string
	at   int64
}

// promptHistoryLoadedMsg is sent when prompt history is loaded.
type promptHistoryLoadedMsg struct {
	messages []historyEntry
}

// loadPromptHistory loads user messages for history navigation. Both queries
// stop at the 200 most recent entries; recall only steps back one at a time.
func (m *UI) loadPromptHistory() tea.Cmd {
	sessionID := m.currentSessionID()
	return func() tea.Msg {
		ctx := context.Background()
		var messages []message.Message
		var err error

		if sessionID != "" {
			messages, err = m.com.Workspace.ListUserMessages(ctx, sessionID)
		} else {
			messages, err = m.com.Workspace.ListAllUserMessages(ctx)
		}
		if err != nil {
			slog.Error("Failed to load prompt history", "error", err)
			return promptHistoryLoadedMsg{messages: nil}
		}

		entries := make([]historyEntry, 0, len(messages))
		for _, msg := range messages {
			if text := msg.Content().Text; text != "" {
				entries = append(entries, historyEntry{text, msg.CreatedAt})
			}
			for _, sc := range msg.ShellCommands() {
				entries = append(entries, historyEntry{"!" + sc.Command, msg.CreatedAt})
			}
		}
		return promptHistoryLoadedMsg{messages: entries}
	}
}

// setPromptHistory takes over the prompts of a session, along with those that
// plugins held back. No session has them, so they are in the history of each.
func (m *UI) setPromptHistory(loaded []historyEntry) {
	entries := slices.Concat(m.promptHistory.denied, loaded)
	slices.SortStableFunc(entries, func(a, b historyEntry) int { return cmp.Compare(b.at, a.at) })
	m.promptHistory.messages = make([]string, len(entries))
	for i, entry := range entries {
		m.promptHistory.messages[i] = entry.text
	}
	m.historyReset()
}

// rememberDenied adds a prompt that a plugin held back to the history.
func (m *UI) rememberDenied(text string) {
	if text == "" {
		return
	}
	history := &m.promptHistory
	history.denied = slices.Insert(history.denied, 0, historyEntry{text, time.Now().Unix()})
	history.messages = slices.Insert(history.messages, 0, text)
	if history.index >= 0 {
		history.index++ // The user is looking at one of the others.
	}
}

// handleHistoryUp handles up arrow for history navigation.
func (m *UI) handleHistoryUp(msg tea.Msg) tea.Cmd {
	prevHeight := m.prompt.Height()
	// Navigate to older history entry from cursor position (0,0).
	if m.prompt.Length() == 0 || m.isAtEditorStart() {
		if m.historyPrev() {
			// we send this so that the textarea moves the view to the correct position
			// without this the cursor will show up in the wrong place.
			return m.updateTextareaWithPrevHeight(nil, prevHeight)
		}
	}

	// First move cursor to start before entering history.
	if m.prompt.Line() == 0 {
		m.prompt.CursorStart()
		return nil
	}

	// Let textarea handle normal cursor movement.
	return m.updateTextarea(msg)
}

// handleHistoryDown handles down arrow for history navigation.
func (m *UI) handleHistoryDown(msg tea.Msg) tea.Cmd {
	prevHeight := m.prompt.Height()
	// Navigate to newer history entry from end of text.
	if m.isAtEditorEnd() {
		if m.historyNext() {
			// we send this so that the textarea moves the view to the correct position
			// without this the cursor will show up in the wrong place.
			return m.updateTextareaWithPrevHeight(nil, prevHeight)
		}
	}

	// First move cursor to end before navigating history.
	if m.prompt.Line() == max(m.prompt.LineCount()-1, 0) {
		m.prompt.MoveToEnd()
		return m.updateTextarea(nil)
	}

	// Let textarea handle normal cursor movement.
	return m.updateTextarea(msg)
}

// handleHistoryEscape handles escape for exiting history navigation.
func (m *UI) handleHistoryEscape(msg tea.Msg) tea.Cmd {
	prevHeight := m.prompt.Height()
	// In vim and Helix modes Esc is the editor's, to leave insert mode: it
	// stops browsing the history and keeps the recalled prompt to edit.
	if m.promptHistory.index >= 0 && m.prompt.Modal() {
		m.promptHistory.index = -1
		m.promptHistory.draft = m.prompt.Value()
		return m.updateTextarea(msg)
	}
	// Return to current draft when browsing history.
	if m.promptHistory.index >= 0 {
		m.promptHistory.index = -1
		m.prompt.Reset()
		m.prompt.InsertString(m.promptHistory.draft)
		m.syncBangModeFromTextarea()
		return m.updateTextareaWithPrevHeight(nil, prevHeight)
	}

	// Let textarea handle escape normally.
	return m.updateTextarea(msg)
}

// updateHistoryDraft updates history state when text is modified.
func (m *UI) updateHistoryDraft(oldValue string) {
	if m.prompt.Value() != oldValue {
		m.promptHistory.draft = m.prompt.Value()
		m.promptHistory.index = -1
	}
}

// syncBangModeFromTextarea engages or disengages bang mode based on
// whether the current textarea value starts with "!". The "!" prefix
// is stripped when entering bang mode and re-added when leaving it so
// the visible text always reflects the correct state. A second "!"
// while already in bang mode engages the interactive terminal ("!!"),
// and a third makes it private ("!!!").
func (m *UI) syncBangModeFromTextarea() {
	val := m.prompt.Value()
	hasBang := strings.HasPrefix(val, "!")
	if hasBang {
		if m.bangMode {
			m.privateBang = m.interactiveBang
			m.interactiveBang = true
		}
		m.bangMode = true
		m.bangWasEmpty = false
		m.prompt.SetValue(strings.TrimPrefix(val, "!"))
		m.prompt.MoveToBegin()
	} else if m.bangMode {
		m.bangMode = false
		m.interactiveBang = false
		m.privateBang = false
		m.bangWasEmpty = false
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
		m.promptHistory.draft = m.prompt.Value()
	}
	nextIndex := m.promptHistory.index + 1
	if nextIndex >= len(m.promptHistory.messages) {
		return false
	}
	m.promptHistory.index = nextIndex
	m.prompt.Reset()
	m.prompt.InsertString(m.promptHistory.messages[nextIndex])
	m.prompt.MoveToBegin()
	m.syncBangModeFromTextarea()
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
		m.prompt.Reset()
		m.prompt.InsertString(m.promptHistory.draft)
		m.syncBangModeFromTextarea()
		return true
	}
	m.promptHistory.index = nextIndex
	m.prompt.Reset()
	m.prompt.InsertString(m.promptHistory.messages[nextIndex])
	m.syncBangModeFromTextarea()
	return true
}

// historyReset resets the history, but does not clear the message
// it just sets the current draft to empty and the position in the history.
func (m *UI) historyReset() {
	m.promptHistory.index = -1
	m.promptHistory.draft = ""
}

// isAtEditorStart returns true if we are at the 0 line and 0 col in the textarea.
func (m *UI) isAtEditorStart() bool {
	return m.prompt.Line() == 0 && m.prompt.LineInfo().ColumnOffset == 0
}

// isAtEditorEnd returns true if we are in the last line and the last column in the textarea.
func (m *UI) isAtEditorEnd() bool {
	lineCount := m.prompt.LineCount()
	if lineCount == 0 {
		return true
	}
	if m.prompt.Line() != lineCount-1 {
		return false
	}
	info := m.prompt.LineInfo()
	return info.CharOffset >= info.CharWidth-1 || info.CharWidth == 0
}

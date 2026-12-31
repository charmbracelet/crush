package model

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

type historyWorkspace struct {
	workspace.Workspace
}

func (historyWorkspace) Config() *config.Config {
	return &config.Config{}
}

func (historyWorkspace) PermissionMode() permission.PermissionMode {
	return permission.PermissionModeNormal
}

func TestHistoryBangCommandStripsPrefixWhileAlreadyInBangMode(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = historyWorkspace{}
	u.promptHistory.messages = []promptHistoryEntry{{text: "!echo one"}, {text: "!echo two"}}
	u.promptHistory.index = -1

	require.True(t, u.historyPrev())
	require.True(t, u.bangMode)
	require.Equal(t, "echo one", u.textarea.Value())

	require.True(t, u.historyPrev())
	require.True(t, u.bangMode)
	require.False(t, u.interactiveBang, "a plain command stays one")
	require.Equal(t, "echo two", u.textarea.Value())
}

func TestSyncBangModeSecondBangEngagesInteractive(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = historyWorkspace{}

	// First "!" engages bang mode.
	u.textarea.SetValue("!")
	u.syncBangModeFromTextarea()
	require.True(t, u.bangMode)
	require.False(t, u.interactiveBang)
	require.Equal(t, "", u.textarea.Value())

	// Two engage the interactive terminal on top of bang mode.
	u.textarea.SetValue("!!")
	u.syncBangModeFromTextarea()
	require.True(t, u.bangMode)
	require.True(t, u.interactiveBang)
	require.Equal(t, "", u.textarea.Value())

	// Regular typing does not resync; interactive mode stays armed.
	u.textarea.InsertString("gh auth login")
	require.Equal(t, "gh auth login", u.textarea.Value())
	require.True(t, u.interactiveBang)
}

func TestSyncBangModeThirdBangMakesTerminalPrivate(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = historyWorkspace{}

	u.textarea.SetValue("!!")
	u.syncBangModeFromTextarea()
	require.True(t, u.interactiveBang)
	require.False(t, u.privateBang)

	u.textarea.SetValue("!!!")
	u.syncBangModeFromTextarea()
	require.True(t, u.privateBang)

	u.textarea.SetValue("plain text")
	u.syncBangModeFromTextarea()
	require.False(t, u.privateBang, "leaving bang mode drops private mode too")
}

func TestSyncBangModeInteractiveDisengagesWithBangMode(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = historyWorkspace{}

	u.bangMode = true
	u.interactiveBang = true

	// A paste or history value without the bang prefix disengages bang
	// mode, and interactive mode goes with it.
	u.textarea.SetValue("plain text")
	u.syncBangModeFromTextarea()
	require.False(t, u.bangMode)
	require.False(t, u.interactiveBang)
}

// A draft means the same after a trip through the external editor or prompt
// history as before it.
func TestBangDraftSurvivesRoundTrips(t *testing.T) {
	t.Parallel()

	trips := map[string]func(*testing.T, *UI){
		"editor": func(_ *testing.T, u *UI) { u.Update(openEditorMsg{Text: u.draftText()}) },
		"history": func(t *testing.T, u *UI) {
			require.True(t, u.historyPrev())
			require.True(t, u.historyNext())
		},
		"history escape": func(t *testing.T, u *UI) {
			require.True(t, u.historyPrev())
			u.handleHistoryEscape(nil)
		},
	}
	for name, trip := range trips {
		for _, draft := range []string{"ls", "!ls", "!!ls", "!!!ls", "!"} {
			t.Run(name+" "+draft, func(t *testing.T) {
				t.Parallel()
				u := newTestUI()
				u.com.Workspace = historyWorkspace{}
				u.dialog = dialog.NewOverlay()
				u.promptHistory.messages = []promptHistoryEntry{{text: "!!!other"}}
				u.promptHistory.index = -1
				u.textarea.SetValue(draft)
				u.syncBangModeFromTextarea()
				bang, interactive, private := u.bangMode, u.interactiveBang, u.privateBang

				for range 2 {
					trip(t, u)
					require.Equal(t, draft, u.draftText())
					require.Equal(t, []bool{bang, interactive, private}, []bool{u.bangMode, u.interactiveBang, u.privateBang})
				}
			})
		}
	}
}

// The "!" of a shell negation belongs to the command, not to bang mode.
func TestBangTextKeepsNegation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		prefix               string
		interactive, private bool
	}{
		{"!", false, false},
		{"!!", true, false},
		{"!!!", true, true},
	} {
		u := newTestUI()
		u.com.Workspace = historyWorkspace{}
		u.textarea.SetValue(bangText(tc.prefix, "! grep x f"))
		for range 2 {
			u.syncBangModeFromTextarea()
			require.True(t, u.bangMode)
			require.Equal(t, tc.interactive, u.interactiveBang)
			require.Equal(t, tc.private, u.privateBang)
			require.Equal(t, "! grep x f", strings.TrimSpace(u.textarea.Value()))
			u.textarea.SetValue(u.draftText())
		}
	}
	require.Equal(t, "!plain chat", bangText("", "!plain chat"))
}

func TestPromptHistoryKeepsNegation(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = shellHistoryWorkspace{}
	loaded, ok := u.loadPromptHistory()().(promptHistoryLoadedMsg)
	require.True(t, ok)
	require.Equal(t, []promptHistoryEntry{
		{shellIndex: 0, text: "! ! grep x f"},
		{shellIndex: 1, text: "!ls"},
	}, loaded.messages)
}

// shellHistoryWorkspace has run a negated command and a plain one.
type shellHistoryWorkspace struct{ historyWorkspace }

func (shellHistoryWorkspace) ListAllUserMessages(context.Context) ([]message.Message, error) {
	return shellHistory, nil
}

func (shellHistoryWorkspace) ListUserMessages(context.Context, string) ([]message.Message, error) {
	return shellHistory, nil
}

var shellHistory = []message.Message{{Parts: []message.ContentPart{
	message.ShellCommand{Command: "! grep x f"},
	message.ShellCommand{Command: "ls"},
}}}

type promptHistoryWorkspace struct {
	*countingWorkspace
	messages          []message.Message
	requestedSessions []string
}

func (w *promptHistoryWorkspace) ListUserMessages(_ context.Context, sessionID string) ([]message.Message, error) {
	w.requestedSessions = append(w.requestedSessions, sessionID)
	return w.messages, nil
}

func TestPromptHistoryIncludesPersistedUserMessage(t *testing.T) {
	pinTTLs(t)

	ws := &promptHistoryWorkspace{countingWorkspace: &countingWorkspace{ready: true}}
	u := newBusyUI(ws.countingWorkspace)
	u.com.Workspace = ws
	warmCaches(u, true)
	u.Update(u.loadPromptHistory()())

	// Cancel before the message creation event reaches the UI.
	escape := tea.KeyPressMsg{Code: tea.KeyEscape}
	u.handleKeyPressMsg(escape)
	require.True(t, u.isCanceling)
	runSequence(u, u.handleKeyPressMsg(escape))
	require.Equal(t, 1, ws.cancelCalls)

	prompt := message.Message{
		ID: "user-1", SessionID: "s1", Role: message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "cancel this run"}},
	}
	ws.messages = []message.Message{prompt}
	_, cmd := u.Update(pubsub.Event[message.Message]{Type: pubsub.CreatedEvent, Payload: prompt})
	for _, msg := range runCmd(cmd) {
		if _, ok := msg.(promptHistoryLoadedMsg); ok {
			u.Update(msg)
		}
	}

	// No next submission or successful completion is needed to recall it.
	u.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	require.Equal(t, "cancel this run", u.textarea.Value())
}

func TestPromptHistoryKeepsNewestSnapshot(t *testing.T) {
	t.Parallel()

	ws := &promptHistoryWorkspace{countingWorkspace: &countingWorkspace{ready: true}}
	u := newBusyUI(ws.countingWorkspace)
	u.com.Workspace = ws
	warmCaches(u, false)
	// The database read finishes early, but its result reaches Update late.
	stale := u.loadPromptHistory()()
	prompt := message.Message{
		ID: "user-1", SessionID: "s1", Role: message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "cancel this run"}},
	}
	ws.messages = []message.Message{prompt}
	_, cmd := u.Update(pubsub.Event[message.Message]{Type: pubsub.CreatedEvent, Payload: prompt})
	for _, msg := range runCmd(cmd) {
		if _, ok := msg.(promptHistoryLoadedMsg); ok {
			u.Update(msg)
		}
	}
	u.Update(stale)

	require.True(t, u.historyPrev())
	require.Equal(t, "cancel this run", u.textarea.Value())
}

func TestPromptHistoryLoadStaysWithOriginalSession(t *testing.T) {
	t.Parallel()

	ws := &promptHistoryWorkspace{countingWorkspace: &countingWorkspace{ready: true}}
	u := newBusyUI(ws.countingWorkspace)
	u.com.Workspace = ws
	warmCaches(u, false)
	u.historyReset()
	cmd := u.loadPromptHistory()
	u.session = &session.Session{ID: "s2"}
	u.promptHistory.messages = []promptHistoryEntry{{text: "another session's prompt"}}
	u.Update(cmd())

	require.Equal(t, []string{"s1"}, ws.requestedSessions)
	require.True(t, u.historyPrev())
	require.Equal(t, "another session's prompt", u.textarea.Value())
}

func TestPromptHistoryRefreshPreservesDraft(t *testing.T) {
	t.Parallel()

	for _, change := range []string{"unchanged", "prepended", "removed"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()

			old := message.Message{
				ID: "old", SessionID: "s1", Role: message.User,
				Parts: []message.ContentPart{message.TextContent{Text: "old prompt"}},
			}
			prompt := message.Message{ID: "new", SessionID: "s1", Role: message.User}
			ws := &promptHistoryWorkspace{
				countingWorkspace: &countingWorkspace{ready: true},
				messages:          []message.Message{old},
			}
			u := newBusyUI(ws.countingWorkspace)
			u.com.Workspace = ws
			warmCaches(u, false)
			u.Update(u.loadPromptHistory()())
			u.textarea.SetValue("unsent draft")
			require.True(t, u.historyPrev())

			if change != "unchanged" {
				prompt.Parts = []message.ContentPart{message.TextContent{Text: "new prompt"}}
				ws.messages = []message.Message{prompt}
				if change == "prepended" {
					ws.messages = append(ws.messages, old)
				}
			}
			_, cmd := u.Update(pubsub.Event[message.Message]{Type: pubsub.CreatedEvent, Payload: prompt})
			for _, msg := range runCmd(cmd) {
				if _, ok := msg.(promptHistoryLoadedMsg); ok {
					u.Update(msg)
				}
			}

			if change != "removed" {
				require.Equal(t, "old prompt", u.textarea.Value())
				require.True(t, u.historyNext())
				if change == "prepended" {
					require.Equal(t, "new prompt", u.textarea.Value())
					require.True(t, u.historyNext())
				}
			}
			require.Equal(t, "unsent draft", u.textarea.Value())
		})
	}
}

func TestPromptHistoryIgnoresHiddenContinuation(t *testing.T) {
	t.Parallel()

	ws := &promptHistoryWorkspace{countingWorkspace: &countingWorkspace{ready: true}}
	old := message.Message{
		ID: "old", SessionID: "s1", Role: message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "old prompt"}},
	}
	ws.messages = []message.Message{old}
	u := newBusyUI(ws.countingWorkspace)
	u.com.Workspace = ws
	warmCaches(u, false)
	u.Update(u.loadPromptHistory()())
	hidden := message.Message{
		ID: "hidden", SessionID: "s1", Role: message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "Implement the plan.", Hidden: true}},
	}
	ws.messages = []message.Message{hidden, old}
	_, cmd := u.Update(pubsub.Event[message.Message]{Type: pubsub.CreatedEvent, Payload: hidden})
	for _, msg := range runCmd(cmd) {
		if _, ok := msg.(promptHistoryLoadedMsg); ok {
			u.Update(msg)
		}
	}
	require.True(t, u.historyPrev())
	require.Equal(t, "old prompt", u.textarea.Value())
}

func TestPromptHistoryRefreshKeepsUneditedSelection(t *testing.T) {
	t.Parallel()
	u := newBusyUI(&countingWorkspace{ready: true})
	warmCaches(u, false)
	history := promptHistoryLoadedMsg{
		sessionID: "s1",
		messages:  []promptHistoryEntry{{messageID: "old", text: "first\r\nsecond"}},
	}
	u.Update(history)
	u.textarea.SetValue("unsent draft")
	require.True(t, u.historyPrev())
	u.Update(history)
	require.True(t, u.historyNext())
	require.Equal(t, "unsent draft", u.textarea.Value())
}

func TestPromptHistoryRefreshKeepsEdits(t *testing.T) {
	t.Parallel()

	for name, edit := range map[string]tea.Msg{
		"editor": openEditorMsg{Text: "!!!ls -a"},
		"paste":  tea.PasteMsg{Content: " -a"},
	} {
		for _, change := range []string{"retained", "removed"} {
			t.Run(name+" "+change, func(t *testing.T) {
				t.Parallel()
				u := newBusyUI(&countingWorkspace{ready: true})
				warmCaches(u, false)
				u.textarea.Focus()
				history := promptHistoryLoadedMsg{
					sessionID: "s1",
					messages:  []promptHistoryEntry{{messageID: "old", text: "!!!ls"}},
				}
				u.Update(history)
				u.textarea.SetValue("unsent draft")
				require.True(t, u.historyPrev())
				u.textarea.MoveToEnd()
				u.Update(edit)
				require.Equal(t, "!!!ls -a", u.draftText())

				if change == "removed" {
					history.messages = nil
				}
				u.Update(history)
				require.False(t, u.historyNext())
				require.Equal(t, "!!!ls -a", u.draftText())
			})
		}
	}
}

func TestPromptHistoryRefreshKeepsDuplicateSelection(t *testing.T) {
	t.Parallel()

	ws := &promptHistoryWorkspace{countingWorkspace: &countingWorkspace{ready: true}}
	for _, item := range []struct{ id, text string }{
		{"first", "repeat prompt"}, {"middle", "middle prompt"}, {"last", "repeat prompt"},
	} {
		ws.messages = append(ws.messages, message.Message{
			ID: item.id, SessionID: "s1", Role: message.User,
			Parts: []message.ContentPart{message.TextContent{Text: item.text}},
		})
	}
	u := newBusyUI(ws.countingWorkspace)
	u.com.Workspace = ws
	warmCaches(u, false)
	u.Update(u.loadPromptHistory()())
	u.textarea.SetValue("unsent draft")
	for range 3 {
		require.True(t, u.historyPrev())
	}
	prompt := message.Message{
		ID: "new", SessionID: "s1", Role: message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "new prompt"}},
	}
	ws.messages = append([]message.Message{prompt}, ws.messages...)
	_, cmd := u.Update(pubsub.Event[message.Message]{Type: pubsub.CreatedEvent, Payload: prompt})
	for _, msg := range runCmd(cmd) {
		if _, ok := msg.(promptHistoryLoadedMsg); ok {
			u.Update(msg)
		}
	}
	require.Equal(t, "repeat prompt", u.textarea.Value())
	require.True(t, u.historyNext())
	require.Equal(t, "middle prompt", u.textarea.Value())
	u.handleHistoryEscape(nil)
	require.Equal(t, "unsent draft", u.textarea.Value())
}

func TestPromptHistoryRefreshKeepsShellCommandSelection(t *testing.T) {
	t.Parallel()

	ws := &promptHistoryWorkspace{
		countingWorkspace: &countingWorkspace{ready: true},
		messages: []message.Message{{
			ID: "shells", SessionID: "s1", Role: message.User,
			Parts: []message.ContentPart{
				message.ShellCommand{Command: "echo same"},
				message.ShellCommand{Command: "echo middle"},
				message.ShellCommand{Command: "echo same"},
			},
		}},
	}
	u := newBusyUI(ws.countingWorkspace)
	u.com.Workspace = ws
	warmCaches(u, false)
	u.Update(u.loadPromptHistory()())
	u.textarea.SetValue("unsent draft")
	for range 3 {
		require.True(t, u.historyPrev())
	}
	prompt := message.Message{
		ID: "new", SessionID: "s1", Role: message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "new prompt"}},
	}
	ws.messages = append([]message.Message{prompt}, ws.messages...)
	_, cmd := u.Update(pubsub.Event[message.Message]{Type: pubsub.CreatedEvent, Payload: prompt})
	for _, msg := range runCmd(cmd) {
		if _, ok := msg.(promptHistoryLoadedMsg); ok {
			u.Update(msg)
		}
	}
	require.True(t, u.bangMode)
	require.Equal(t, "echo same", u.textarea.Value())
	require.True(t, u.historyNext())
	require.Equal(t, "echo middle", u.textarea.Value())
	u.handleHistoryEscape(nil)
	require.False(t, u.bangMode)
	require.Equal(t, "unsent draft", u.textarea.Value())
}

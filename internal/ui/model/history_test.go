package model

import (
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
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
	u.promptHistory.messages = []string{"!echo one", "!echo two"}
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
				u.promptHistory.messages = []string{"!!!other"}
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
	require.Equal(t, []string{"! ! grep x f", "!ls"}, loaded.messages)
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

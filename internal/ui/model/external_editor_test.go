package model

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/stretchr/testify/require"
)

func TestExternalEditorOpensWhileAgentBusy(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp) // Windows.
	t.Setenv("EDITOR", "vi")

	for name, open := range map[string]func(*UI) tea.Cmd{
		"key": func(u *UI) tea.Cmd {
			return u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
		},
		"palette": func(u *UI) tea.Cmd {
			return u.handleDialogAction(dialog.ActionExternalEditor{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := newFrameTestUI(t)
			u.focus = uiFocusEditor
			u.textarea.SetValue("ls")
			u.bangMode = true
			u.interactiveBang = true
			u.agentBusyCache.set(true)

			if name == "palette" {
				u.com.Config().Options = &config.Options{TUI: &config.TUIOptions{}}
				u.openCommandsDialog()
				require.True(t, u.dialog.ContainsDialog(dialog.CommandsID))
			}

			require.NotNil(t, open(u))
			require.False(t, u.dialog.ContainsDialog(dialog.CommandsID))
			drafts, err := filepath.Glob(filepath.Join(tmp, "msg_*.md"))
			require.NoError(t, err)
			require.Len(t, drafts, 1, "the draft is handed to the editor")
			content, err := os.ReadFile(drafts[0])
			require.NoError(t, err)
			require.Equal(t, "!!ls", string(content))
			require.NoError(t, os.Remove(drafts[0]))
		})
	}
}

// An external pinentry reads the same terminal as the editor, so a turn that
// signs a commit would have them fight over the keyboard.
func TestExternalEditorWaitsForAgentWithExternalPinentry(t *testing.T) {
	t.Parallel()
	u, ws := newPlanUI(t, "sess-1")
	integrated := false
	ws.cfg.Options = &config.Options{PinentryIntegrated: &integrated, TUI: &config.TUIOptions{}}
	u.agentBusyCache.set(true)

	u.openCommandsDialog()
	require.True(t, u.dialog.ContainsDialog(dialog.CommandsID))

	info, ok := u.openEditor()().(util.InfoMsg)
	require.True(t, ok)
	require.Equal(t, util.InfoTypeWarn, info.Type)
	require.True(t, u.dialog.ContainsDialog(dialog.CommandsID), "a refusal leaves the palette open")
}

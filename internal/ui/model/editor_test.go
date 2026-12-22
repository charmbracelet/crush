package model

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/stretchr/testify/require"
)

func TestEditorFileMsg(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		content string
		want    string
	}{
		{"emptied buffer reports empty text", "", ""},
		{"whitespace-only buffer reports empty text", "\n \n\t\n", ""},
		{"edited text keeps inner newlines", "line one\nline two\n", "line one\nline two"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "msg.md")
			require.NoError(t, os.WriteFile(path, []byte(tt.content), 0o644))

			msg, ok := editorFileMsg(path).(openEditorMsg)
			require.True(t, ok, "editor result must reach the composer even when empty")
			require.Equal(t, tt.want, msg.Text)
		})
	}
}

// Leaving the editor with status 1, as vim's :cq does, abandons the edit. Any
// other failure is shown.
func TestEditorClosedMsg(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}

	exit := func(code string) error { return exec.CommandContext(t.Context(), "sh", "-c", "exit "+code).Run() }
	require.Nil(t, editorClosedMsg("unused", exit("1")))
	require.IsType(t, util.InfoMsg{}, editorClosedMsg("unused", exit("2")))
	require.IsType(t, util.InfoMsg{}, editorClosedMsg("unused", errors.New("no such editor")))
}

func TestEditorFileMsgUnreadableFile(t *testing.T) {
	t.Parallel()

	msg := editorFileMsg(filepath.Join(t.TempDir(), "missing.md"))
	_, isEditorMsg := msg.(openEditorMsg)
	require.False(t, isEditorMsg, "a failed read must not overwrite the composer")
	require.Len(t, reportedErrors([]tea.Msg{msg}), 1, "the failure is shown")
}

func TestOpenEditorMsgClearsComposer(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.dialog = dialog.NewOverlay()
	u.textarea.SetValue("a message typed before opening the editor")

	updated, _ := u.Update(openEditorMsg{Text: ""})
	ui, ok := updated.(*UI)
	require.True(t, ok)
	require.Empty(t, ui.textarea.Value())
}

func TestOpenEditorMsgReplacesComposer(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.dialog = dialog.NewOverlay()
	u.textarea.SetValue("original")

	updated, _ := u.Update(openEditorMsg{Text: "edited in vim"})
	ui, ok := updated.(*UI)
	require.True(t, ok)
	require.Equal(t, "edited in vim", ui.textarea.Value())
}

func TestPasteFailuresAreShown(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	big := filepath.Join(t.TempDir(), "big.png")
	require.NoError(t, os.WriteFile(big, nil, 0o644))
	require.NoError(t, os.Truncate(big, common.MaxAttachmentSize+1))

	for name, cmd := range map[string]tea.Cmd{
		"oversized paste": u.handlePasteMsg(tea.PasteMsg{Content: strings.Repeat("x", int(common.MaxAttachmentSize)+1)}),
		"missing file":    u.handleFilePathPaste(filepath.Join(t.TempDir(), "missing.png")),
		"directory":       u.handleFilePathPaste(t.TempDir()),
		"oversized file":  u.handleFilePathPaste(big),
	} {
		require.IsType(t, util.InfoMsg{}, cmd(), name)
	}
}

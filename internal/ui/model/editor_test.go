package model

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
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

func TestEditorFileMsgUnreadableFile(t *testing.T) {
	t.Parallel()

	msg := editorFileMsg(filepath.Join(t.TempDir(), "missing.md"))
	info, ok := msg.(util.InfoMsg)
	require.True(t, ok, "a failed read must report an error instead of overwriting the composer")
	require.Equal(t, util.InfoTypeError, info.Type)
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

func TestOpenExternalEditorWhileBusy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test editor requires a POSIX shell")
	}
	pinTTLs(t)

	dir := t.TempDir()
	editor := []byte(`#!/bin/sh
[ "$(cat "$1")" = "$CRUSH_TEST_EDITOR_INPUT" ] || exit 2
printf '%s' "$CRUSH_TEST_EDITOR_OUTPUT" > "$1" || exit 3
exit "$CRUSH_TEST_EDITOR_STATUS"
`)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "crush-test-editor"), editor, 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EDITOR", "crush-test-editor")
	t.Setenv("SNAP_REVISION", "")

	for _, tt := range []struct {
		name    string
		palette bool
		bang    bool
		output  string
		status  string
		want    string
	}{
		{name: "shortcut clears draft", status: "0"},
		{name: "palette preserves bang mode", palette: true, bang: true, output: "!echo edited", status: "0", want: "echo edited"},
		{name: "failed editor keeps draft", output: "discard this", status: "1", want: "original"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ws := &countingWorkspace{agentBusy: true}
			u := newBusyUI(ws)
			warmCaches(u, ws.agentBusy)
			u.textarea.Focus()
			u.textarea.SetValue("original")
			u.bangMode = tt.bang

			input := "original"
			if tt.bang {
				input = "!" + input
			}
			t.Setenv("CRUSH_TEST_EDITOR_INPUT", input)
			t.Setenv("CRUSH_TEST_EDITOR_OUTPUT", tt.output)
			t.Setenv("CRUSH_TEST_EDITOR_STATUS", tt.status)

			var launch tea.Cmd
			if tt.palette {
				launch = u.handleDialogAction(dialog.ActionExternalEditor{})
			} else {
				_, launch = u.Update(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
			}
			require.NotNil(t, launch)

			// Let Bubble Tea execute the editor and deliver its real callback.
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			model := &editorTestModel{ui: u, launch: launch}
			_, err := tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutRenderer()).Run()
			require.NoError(t, err)
			if tt.status == "0" {
				require.IsType(t, openEditorMsg{}, model.result)
			} else {
				msg, ok := model.result.(util.InfoMsg)
				require.True(t, ok)
				require.Equal(t, util.InfoTypeError, msg.Type)
				require.Contains(t, msg.Msg, "exit status 1")
			}
			require.Equal(t, tt.want, u.textarea.Value())
			require.Equal(t, tt.bang, u.bangMode)
			require.True(t, u.isAgentBusy())
			require.Zero(t, ws.cancelCalls)
		})
	}
}

type editorTestModel struct {
	ui     *UI
	launch tea.Cmd
	result tea.Msg
}

func (m *editorTestModel) Init() tea.Cmd  { return m.launch }
func (m *editorTestModel) View() tea.View { return tea.View{} }

func (m *editorTestModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case openEditorMsg, util.InfoMsg:
		m.result = msg
		m.ui.Update(msg)
		return m, tea.Quit
	}
	return m, nil
}

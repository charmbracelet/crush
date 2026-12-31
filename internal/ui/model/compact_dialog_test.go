package model

import (
	"context"
	"errors"
	"image"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// TestCompactClosesTheDialogItWasSubmittedFrom pins the reported bug: the
// instructions box stayed open over a compaction that was already running,
// because the handler closed the command palette rather than whatever dialog
// the user had actually submitted.
func TestCompactClosesTheDialogItWasSubmittedFrom(t *testing.T) {
	pinTTLs(t)

	m := newBusyUI(&countingWorkspace{ready: true})
	m.dialog.OpenDialog(dialog.NewCompactArguments(m.com, dialog.ActionSummarize{SessionID: "s1"}, true))
	require.True(t, m.dialog.HasDialogs())

	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	require.False(t, m.dialog.HasDialogs(),
		"a submitted compaction must not leave its box on screen")
	require.NotNil(t, cmd, "and it must hand the compaction to the workspace")
}

type suggestingWorkspace struct {
	countingWorkspace
	suggestion string
	err        error
	calls      int
}

func (w *suggestingWorkspace) AgentSuggestCompactInstructions(context.Context, string) (string, error) {
	w.calls++
	return w.suggestion, w.err
}

// TestCompactDialogFetchesASuggestion verifies the suggestion reaches the
// dialog it was fetched for, and that a failure or a busy agent leaves the
// dialog usable without one.
func TestCompactDialogFetchesASuggestion(t *testing.T) {
	pinTTLs(t)
	action := dialog.ActionSummarize{SessionID: "s1"}
	tab := tea.KeyPressMsg{Code: tea.KeyTab}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}

	ws := &suggestingWorkspace{countingWorkspace: countingWorkspace{ready: true}, suggestion: "keep the plan"}
	m := newBusyUI(ws)
	warmCaches(m, false)
	cmd := m.openCompactDialog(action)
	require.NotNil(t, cmd)
	drawn := func() string {
		scr := uv.NewScreenBuffer(100, 30)
		m.dialog.DialogLast().Draw(scr, image.Rect(0, 0, 100, 30))
		return ansi.Strip(scr.String())
	}
	require.Contains(t, drawn(), "Thinking of a suggestion")
	deliver := func(cmd tea.Cmd) {
		t.Helper()
		for _, msg := range runCmdSync(cmd) {
			if msg, ok := msg.(compactSuggestionMsg); ok {
				m.Update(msg)
				return
			}
		}
		require.Fail(t, "the dialog was never told how it went")
	}
	deliver(cmd)
	d := m.dialog.Dialog(dialog.ArgumentsID)
	d.HandleMsg(tab)
	require.Equal(t, "keep the plan", d.HandleMsg(enter).(dialog.ActionSummarize).Instructions)

	ws.err = errors.New("offline")
	ws.suggestion = ""
	deliver(m.openCompactDialog(action))
	require.NotContains(t, drawn(), "Thinking of a suggestion")
	require.Contains(t, drawn(), "e.g. focus on the failing tests")
	require.Equal(t, 2, ws.calls)

	warmCaches(m, true)
	require.Nil(t, m.openCompactDialog(action))
	require.Equal(t, 2, ws.calls)
}

// TestCompactDialogPreviews verifies ctrl+r in the compact dialog closes it
// and writes a preview, unless one is already waiting for an answer.
func TestCompactDialogPreviews(t *testing.T) {
	t.Parallel()
	ctrlR := tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}
	action := dialog.ActionSummarize{SessionID: "sess-1"}

	u, _, _ := newPreviewUI(t)
	u.dialog.OpenDialog(dialog.NewCompactArguments(u.com, action, true))
	cmd := u.handleDialogMsg(ctrlR)
	require.NotNil(t, cmd)
	require.False(t, u.dialog.HasDialogs())

	u.agentBusyCache.set(true)
	require.Nil(t, u.openCompactDialog(action))
	_, ok := u.dialog.Dialog(dialog.ArgumentsID).HandleMsg(ctrlR).(dialog.ActionPreviewSummarize)
	require.False(t, ok, "a pending preview must be answered first")
}

package model

import (
	"context"
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

// TestCompactClosesTheDialogItWasSubmittedFrom pins the reported bug: the
// instructions box stayed open over a compaction that was already running,
// because the handler closed the command palette rather than whatever dialog
// the user had actually submitted.
func TestCompactClosesTheDialogItWasSubmittedFrom(t *testing.T) {
	pinTTLs(t)

	m := newBusyUI(&countingWorkspace{ready: true})
	m.dialog.OpenDialog(dialog.NewCompactArguments(m.com, "Compact Session", dialog.ActionSummarize{SessionID: "s1"}))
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
	cmd := m.openCompactDialog("Compact Session", "s1", action)
	require.NotNil(t, cmd)
	m.Update(cmd())
	d := m.dialog.Dialog(dialog.ArgumentsID)
	d.HandleMsg(tab)
	require.Equal(t, "keep the plan", d.HandleMsg(enter).(dialog.ActionSummarize).Instructions)

	ws.err = errors.New("offline")
	require.Nil(t, m.openCompactDialog("Compact Session", "s1", action)())
	require.Equal(t, 2, ws.calls)

	warmCaches(m, true)
	require.Nil(t, m.openCompactDialog("Compact Session", "s1", action))
	require.Equal(t, 2, ws.calls)
}

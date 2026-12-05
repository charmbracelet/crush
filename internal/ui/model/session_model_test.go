package model

import (
	"context"
	"errors"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/scheduler"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

// saveModelWorkspace records the order saveModelPick touches the workspace.
type saveModelWorkspace struct {
	workspace.Workspace
	calls  []string
	pinErr error
}

func (w *saveModelWorkspace) SetSessionModel(_ context.Context, sessionID string, _ config.SelectedModel) error {
	w.calls = append(w.calls, "pin:"+sessionID)
	return w.pinErr
}

func (w *saveModelWorkspace) UpdatePreferredModel(config.Scope, config.SelectedModelType, config.SelectedModel) error {
	w.calls = append(w.calls, "default")
	return nil
}

// A pick lands on the current session before it becomes the default, so a
// model that cannot serve changes nothing.
func TestSaveModelPickPinsSessionFirst(t *testing.T) {
	t.Parallel()
	sel := config.SelectedModel{Provider: "p", Model: "m", Think: true}
	large := config.SelectedModelTypeLarge

	ws := &saveModelWorkspace{}
	require.NoError(t, saveModelPick(ws, "s1", large, sel))
	require.Equal(t, []string{"pin:s1", "default"}, ws.calls)

	ws = &saveModelWorkspace{}
	require.NoError(t, saveModelPick(ws, "", large, sel))
	require.Equal(t, []string{"default"}, ws.calls, "with no session only the default changes")

	ws = &saveModelWorkspace{}
	require.NoError(t, saveModelPick(ws, "s1", config.SelectedModelTypeSmall, sel))
	require.Equal(t, []string{"default"}, ws.calls, "the small model is not per session")

	ws = &saveModelWorkspace{pinErr: errors.New("cannot build")}
	require.Error(t, saveModelPick(ws, "s1", large, sel))
	require.Equal(t, []string{"pin:s1"}, ws.calls, "a refused pin leaves the default alone")
}

func (w *saveModelWorkspace) AgentListCronTasks(string) []scheduler.Task { return nil }

package dialog

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/stretchr/testify/require"
)

type verbosityTestWorkspace struct {
	workspace.Workspace
	cfg *config.Config
}

func (w verbosityTestWorkspace) Config() *config.Config { return w.cfg }

func TestVerbosityPicker(t *testing.T) {
	t.Parallel()
	s := styles.CharmtonePantera()
	cfg := &config.Config{Options: &config.Options{TUI: &config.TUIOptions{Verbosity: config.VerbosityMedium}}}
	v := NewVerbosity(&common.Common{Styles: &s, Workspace: verbosityTestWorkspace{cfg: cfg}})
	require.Equal(t, VerbosityID, v.ID())

	out := drawNotifications(v, 100, 30)
	require.Contains(t, out, "Verbosity")
	require.Contains(t, out, "Low")
	require.Contains(t, out, "Max")
	require.Contains(t, out, "Show file edits and commands", "the current level starts selected")

	v.HandleMsg(tea.KeyPressMsg{Code: tea.KeyUp})
	action := v.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Equal(t, ActionSelectVerbosity{Verbosity: config.VerbosityLow}, action)
}

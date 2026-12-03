package model

import (
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission"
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

func TestRememberPromptRecallsJustSentPrompt(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.com.Workspace = historyWorkspace{}
	u.promptHistory.messages = []string{"A"}
	u.promptHistory.index = -1

	u.rememberPrompt("B")

	require.True(t, u.historyPrev())
	require.Equal(t, "B", u.textarea.Value(), "the prompt just sent is recalled first")
	require.True(t, u.historyPrev())
	require.Equal(t, "A", u.textarea.Value())
}

func TestRememberPromptIgnoresEmpty(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.promptHistory.messages = []string{"A"}

	u.rememberPrompt("")

	require.Equal(t, []string{"A"}, u.promptHistory.messages)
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
	require.Equal(t, "echo two", u.textarea.Value())
}

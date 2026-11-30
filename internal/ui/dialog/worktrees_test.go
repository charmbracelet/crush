package dialog

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/gitutil"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/stretchr/testify/require"
)

func newTestWorktrees(t *testing.T) *Worktrees {
	t.Helper()
	w := NewWorktrees(newPickerTestCommon())
	w.HandleMsg(WorktreesLoadedMsg{
		Root:    "/repo",
		Current: "/repo",
		Worktrees: []gitutil.Worktree{
			{Path: "/repo", Branch: "main", Main: true},
			{Path: "/repo-feature", Branch: "feature"},
		},
	})
	return w
}

func TestCompactAliasFilters(t *testing.T) {
	t.Parallel()
	c, err := NewCommands(newPickerTestCommon(), "s1", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)
	for _, r := range "compact" {
		c.HandleMsg(keyMsg(r))
	}
	items := c.list.FilteredItems()
	require.NotEmpty(t, items, "/compact should match the compact command")
	item, ok := items[0].(*CommandItem)
	require.True(t, ok)
	require.Equal(t, "summarize", item.ID())
	require.IsType(t, ActionSummarize{}, item.Action())
}

func TestWorktreesSwitchAndCreate(t *testing.T) {
	t.Parallel()
	w := newTestWorktrees(t)
	require.Len(t, w.list.FilteredItems(), 2)

	action := w.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	switchMsg, ok := action.(ActionWorktreeSwitch)
	require.True(t, ok)
	require.True(t, switchMsg.Main, "the first entry is the main worktree")

	// Typing n opens the create form; invalid names stay in the form.
	require.Nil(t, w.HandleMsg(keyMsg('n')))
	w.input.SetValue("bad..name")
	require.Nil(t, w.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
	require.Equal(t, worktreeCreateMode, w.mode)

	w.input.SetValue("feature-2")
	action = w.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	createMsg, ok := action.(ActionWorktreeCreate)
	require.True(t, ok)
	require.Equal(t, "feature-2", createMsg.Name)
	require.Equal(t, worktreeListMode, w.mode)
}

func TestWorktreesRemoveConfirmation(t *testing.T) {
	t.Parallel()
	w := newTestWorktrees(t)
	// Main cannot be removed.
	require.Nil(t, w.HandleMsg(keyMsg('d')))
	require.Equal(t, worktreeListMode, w.mode)

	w.list.SelectNext()
	require.Nil(t, w.HandleMsg(keyMsg('d')))
	require.Equal(t, worktreeDeleteMode, w.mode)

	// Esc cancels without producing an action.
	require.Nil(t, w.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEsc}))
	require.Equal(t, worktreeListMode, w.mode)

	require.Nil(t, w.HandleMsg(keyMsg('d')))
	action := w.HandleMsg(keyMsg('y'))
	removeMsg, ok := action.(ActionWorktreeRemove)
	require.True(t, ok)
	require.Equal(t, "/repo-feature", removeMsg.Path)
	require.False(t, removeMsg.Force)
}

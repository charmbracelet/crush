package dialog

import (
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/stretchr/testify/require"
)

func newPickerTestCommands(t *testing.T) *Commands {
	t.Helper()
	c, err := NewCommands(newPickerTestCommon(), "", false, false, false, false, nil, nil)
	require.NoError(t, err)
	return c
}

// TestCommandsResizeKeepsFilter verifies resizing the terminal does not
// clear what the user typed into the command filter.
func TestCommandsResizeKeepsFilter(t *testing.T) {
	t.Parallel()
	c := newPickerTestCommands(t)
	drawFits(t, c, 100, 30)
	for _, r := range "sess" {
		c.HandleMsg(keyMsg(r))
	}
	filtered := len(c.list.FilteredItems())
	text := strings.Join(drawFits(t, c, 90, 30), "\n")
	require.Equal(t, "sess", c.input.Value())
	require.Contains(t, text, "> sess")
	require.Len(t, c.list.FilteredItems(), filtered)
}

// TestCommandsShowsScrollbar verifies the command list shows a scrollbar
// when it overflows, like the other pickers.
func TestCommandsShowsScrollbar(t *testing.T) {
	t.Parallel()
	c := newPickerTestCommands(t)
	text := strings.Join(drawFits(t, c, 100, 12), "\n")
	require.Contains(t, text, "┃")
}

// TestCommandsHelpHidesTabWithoutLists verifies tab is only advertised
// when there are other command lists to switch to, after enter and esc.
func TestCommandsHelpHidesTabWithoutLists(t *testing.T) {
	t.Parallel()
	c := newPickerTestCommands(t)
	text := strings.Join(drawFits(t, c, 100, 30), "\n")
	require.NotContains(t, text, "tab")
	require.Contains(t, text, "esc")

	c, err := NewCommands(newPickerTestCommon(), "", false, false, false, false,
		[]commands.CustomCommand{{ID: "user:hi", Name: "hi"}}, nil)
	require.NoError(t, err)
	help := c.ShortHelp()
	require.Equal(t, "tab", help[len(help)-1].Help().Key)
}

// TestArchivedSessionOffersNoCompaction verifies an archived session, which
// is read-only until restored, offers restoring it and nothing that changes
// its history.
func TestArchivedSessionOffersNoCompaction(t *testing.T) {
	t.Parallel()
	c, err := NewCommands(newPickerTestCommon(), "session", true, false, false, false, nil, nil)
	require.NoError(t, err)
	c.SetHasCheckpoint(true)
	ids := func() []string {
		var ids []string
		for _, item := range c.defaultCommands() {
			ids = append(ids, item.ID())
		}
		return ids
	}
	historyChanges := []string{"compact", "compact-preview", "keep-checkpoint", "discard-checkpoint", "restore"}

	require.Subset(t, ids(), []string{"compact", "compact-preview", "restore"})
	require.NotContains(t, ids(), "restore_session")

	c.SetPendingPreview(&compaction.Preview{CheckpointID: "checkpoint"})
	c.SetSessionArchived(true)
	require.Contains(t, ids(), "restore_session")
	for _, id := range historyChanges {
		require.NotContains(t, ids(), id)
	}
}

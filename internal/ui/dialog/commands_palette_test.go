package dialog

import (
	"image"
	"testing"

	"github.com/charmbracelet/crush/internal/permission"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// drawCommands renders the palette and returns the visible text.
func drawCommands(t *testing.T, c *Commands) string {
	t.Helper()
	const w, h = 100, 44
	scr := uv.NewScreenBuffer(w, h)
	c.Draw(scr, image.Rect(0, 0, w, h))
	return ansi.Strip(scr.Render())
}

func findCommand(c *Commands, id string) *CommandItem {
	for _, it := range c.list.FilteredItems() {
		if ci, ok := it.(*CommandItem); ok && ci.id == id {
			return ci
		}
	}
	return nil
}

// TestCommandsPaletteIsGrouped verifies the palette reads as an instrument
// panel: labeled sections instead of one flat list.
func TestCommandsPaletteIsGrouped(t *testing.T) {
	t.Parallel()

	c, err := NewCommands(newPickerTestCommon(), "", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)

	out := drawCommands(t, c)
	for _, label := range []string{"Session", "View", "Agent", "Project"} {
		require.Contains(t, out, label, "the palette must group its commands")
	}
	require.NotContains(t, out, "Toggle Yolo Mode", "state-less verbs are gone")
}

// TestCommandsNavigationNeverRestsOnLabels verifies arrow keys skip group
// labels and spacers in both directions.
func TestCommandsNavigationNeverRestsOnLabels(t *testing.T) {
	t.Parallel()

	c, err := NewCommands(newPickerTestCommon(), "", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)

	_, ok := c.list.SelectedItem().(*CommandItem)
	require.True(t, ok, "the palette must open on a command, not a label")

	for range 40 {
		_, ok := c.list.SelectedItem().(*CommandItem)
		require.True(t, ok, "navigation must never rest on a label or spacer")
		if !c.list.SelectNext() {
			break
		}
		c.skipToCommand(1)
	}
	for range 40 {
		_, ok := c.list.SelectedItem().(*CommandItem)
		require.True(t, ok, "navigation must never rest on a label or spacer")
		if !c.list.SelectPrev() {
			break
		}
		c.skipToCommand(-1)
	}
}

// TestCommandsTogglesShowTheirState verifies every toggle states its
// current on/off value in the info column instead of a verb.
func TestCommandsTogglesShowTheirState(t *testing.T) {
	t.Parallel()

	c, err := NewCommands(newPickerTestCommon(), "", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)

	mouse := findCommand(c, "toggle_mouse")
	require.NotNil(t, mouse)
	require.Equal(t, "on", mouse.value, "mouse is on by default")
	require.False(t, mouse.valueWarn)
	require.Equal(t, "on", mouse.InfoText())

	background := findCommand(c, "toggle_transparent")
	require.NotNil(t, background)
	require.Equal(t, "on", background.value, "the background color is on unless disabled")

	yolo := findCommand(c, "toggle_yolo")
	require.NotNil(t, yolo)
	require.Equal(t, "off", yolo.value)
	require.False(t, yolo.valueWarn, "an off permissive mode is quiet")

	sysadmin := findCommand(c, "toggle_sysadmin")
	require.NotNil(t, sysadmin)
	require.Equal(t, "off", sysadmin.value)
}

// TestCommandsPermissiveModesWarnWhenOn verifies "on" for the permissive
// modes carries the warning flag, so it renders in the warning color.
func TestCommandsPermissiveModesWarnWhenOn(t *testing.T) {
	t.Parallel()

	c, err := NewCommands(newPickerTestCommon(), "", permission.PermissionModeYolo, true, false, false, false, nil, nil)
	require.NoError(t, err)

	yolo := findCommand(c, "toggle_yolo")
	require.NotNil(t, yolo)
	require.Equal(t, "on", yolo.value)
	require.True(t, yolo.valueWarn, "yolo on must render in the warning color")

	sysadmin := findCommand(c, "toggle_sysadmin")
	require.NotNil(t, sysadmin)
	require.Equal(t, "off", sysadmin.value)

	// Rebuilding on the same state keeps the value stable.
	c.rebuildCommandItems()
	yolo = findCommand(c, "toggle_yolo")
	require.NotNil(t, yolo)
	require.Equal(t, "on", yolo.value)
	require.True(t, yolo.valueWarn)
}

// TestCommandsDrillRowsShowMarker verifies rows that open another dialog
// show the drill marker instead of a shortcut.
func TestCommandsDrillRowsShowMarker(t *testing.T) {
	t.Parallel()

	c, err := NewCommands(newPickerTestCommon(), "", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)

	for _, id := range []string{"switch_theme", "channels", "worktrees"} {
		item := findCommand(c, id)
		require.NotNil(t, item, "%s must exist", id)
		require.True(t, item.drill, "%s opens another dialog", id)
		require.Equal(t, "›", item.infoColumn())
	}
}

// TestCommandsFilteringHidesLabels verifies a query yields a flat list of
// matches rather than headers above empty sections.
func TestCommandsFilteringHidesLabels(t *testing.T) {
	t.Parallel()

	c, err := NewCommands(newPickerTestCommon(), "", permission.PermissionModeNormal, true, false, false, false, nil, nil)
	require.NoError(t, err)

	c.list.SetFilter("mouse")
	items := c.list.FilteredItems()
	require.NotEmpty(t, items)
	for _, it := range items {
		_, isLabel := it.(*commandGroupLabel)
		require.False(t, isLabel, "labels must not survive a filter")
	}
	_, ok := items[0].(*CommandItem)
	require.True(t, ok, "the first filtered row must be a command")
}

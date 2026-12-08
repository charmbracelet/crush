package keybind

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestActionsCoverRebindableBindings(t *testing.T) {
	t.Parallel()

	required := []string{
		"quit", "help", "commands", "models", "effort", "suspend",
		"sessions", "tab", "toggle_yolo", "shift_tab", "new_session",
		"add_attachment", "cancel", "background", "details",
		"toggle_pills", "toggle_sidebar", "copy", "expand", "open",
		"peek", "focus_sidebar", "focus_chat", "editor_send",
		"editor_open_editor", "editor_newline", "editor_add_image",
		"editor_paste_image", "editor_paste_text", "editor_mention",
		"editor_commands", "editor_attachment_delete", "editor_escape",
		"editor_history_prev", "editor_history_next",
		"editor_copy_selection", "editor_cut_selection",
		"editor_select_all",
	}
	for _, action := range required {
		require.True(t, IsAction(action), "action %q should be known", action)
	}
	require.False(t, IsAction("leader"))
	require.False(t, IsAction("no_such_action"))
	require.False(t, IsAction(""))
}

func TestSupportsLeader(t *testing.T) {
	t.Parallel()

	require.True(t, SupportsLeader("models"))
	require.True(t, SupportsLeader("sessions"))
	require.False(t, SupportsLeader("editor_send"))
	require.False(t, SupportsLeader("editor_attachment_delete"))
	require.False(t, SupportsLeader("no_such_action"))
}

func TestParseDirect(t *testing.T) {
	t.Parallel()

	direct, leaderKey, isLeader, err := Parse([]string{"ctrl+m", "ctrl+l"})
	require.NoError(t, err)
	require.Equal(t, []string{"ctrl+m", "ctrl+l"}, direct)
	require.Empty(t, leaderKey)
	require.False(t, isLeader)
}

func TestParseLeader(t *testing.T) {
	t.Parallel()

	direct, leaderKey, isLeader, err := Parse([]string{"leader", "m"})
	require.NoError(t, err)
	require.Nil(t, direct)
	require.Equal(t, "m", leaderKey)
	require.True(t, isLeader)
}

func TestParseErrors(t *testing.T) {
	t.Parallel()

	_, _, _, err := Parse(nil)
	require.Error(t, err)

	_, _, _, err = Parse([]string{"leader"})
	require.Error(t, err)

	_, _, _, err = Parse([]string{"leader", "m", "x"})
	require.Error(t, err)

	_, _, _, err = Parse([]string{"ctrl+m", ""})
	require.Error(t, err)
}

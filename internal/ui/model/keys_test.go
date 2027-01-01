package model

import (
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"
)

// Terminals without extended key reports often send ESC CR for
// shift+enter, which arrives as alt+enter.
func TestEditorNewlineKeys(t *testing.T) {
	t.Parallel()

	newline := DefaultKeyMap().Editor.Newline
	for _, msg := range []tea.KeyPressMsg{
		{Code: tea.KeyEnter, Mod: tea.ModShift},
		{Code: tea.KeyEnter, Mod: tea.ModAlt},
		{Code: 'j', Mod: tea.ModCtrl},
	} {
		require.True(t, key.Matches(msg, newline), msg.String())
	}
	require.False(t, key.Matches(tea.KeyPressMsg{Code: tea.KeyEnter}, newline))
}

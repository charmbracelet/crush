package model

import (
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

// keybindTestWorkspace returns a workspace whose config can open the
// models dialog without reaching the network. The empty provider map
// keeps dialog.NewModels from dereferencing a nil map.
func keybindTestWorkspace() *testWorkspace {
	return &testWorkspace{cfg: &config.Config{
		Options:   &config.Options{DisableDefaultProviders: true},
		Providers: csync.NewMap[string, config.ProviderConfig](),
	}}
}

func TestDefaultKeyMapHasLeader(t *testing.T) {
	t.Parallel()

	km := DefaultKeyMap()
	require.Equal(t, []string{"ctrl+x"}, km.Leader.Key.Keys())
	require.Equal(t, "leader", km.Leader.Key.Help().Desc)
	require.Empty(t, km.Leader.Chords)
}

func TestApplyKeybindingsDirectOverrideChangesKeysAndHelp(t *testing.T) {
	t.Parallel()

	km := DefaultKeyMap()
	err := ApplyKeybindings(&km, "", map[string]string{"models": "ctrl+o ctrl+m"})
	require.NoError(t, err)
	require.Equal(t, []string{"ctrl+o", "ctrl+m"}, km.Models.Keys())
	require.Equal(t, "ctrl+o", km.Models.Help().Key)
	require.Equal(t, "models", km.Models.Help().Desc)
	require.True(t, km.Models.Enabled())
}

func TestApplyKeybindingsUnknownActionErrors(t *testing.T) {
	t.Parallel()

	km := DefaultKeyMap()
	err := ApplyKeybindings(&km, "", map[string]string{"no_such": "ctrl+q"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "no_such")
}

func TestApplyKeybindingsEmptyKeysErrors(t *testing.T) {
	t.Parallel()

	km := DefaultKeyMap()
	err := ApplyKeybindings(&km, "", map[string]string{"models": "  "})
	require.Error(t, err)
}

func TestApplyKeybindingsLeaderSetsKey(t *testing.T) {
	t.Parallel()

	km := DefaultKeyMap()
	err := ApplyKeybindings(&km, "ctrl+space", nil)
	require.NoError(t, err)
	require.Equal(t, []string{"ctrl+space"}, km.Leader.Key.Keys())
	require.Equal(t, "ctrl+space", km.Leader.Key.Help().Key)
	require.Equal(t, "leader", km.Leader.Key.Help().Desc)
}

func TestApplyKeybindingsLeaderChordDisablesDirect(t *testing.T) {
	t.Parallel()

	km := DefaultKeyMap()
	err := ApplyKeybindings(&km, "", map[string]string{"models": "leader m"})
	require.NoError(t, err)
	require.False(t, km.Models.Enabled())
	require.Empty(t, km.Models.Keys())

	chord, ok := km.Leader.Chords["models"]
	require.True(t, ok)
	require.Equal(t, []string{"m"}, chord.Keys())
	require.Equal(t, "m", chord.Help().Key)
	require.Equal(t, "models", chord.Help().Desc)
	require.True(t, key.Matches(tea.KeyPressMsg{Code: 'm'}, chord))
}

func TestApplyKeybindingsEmptyLeaderKeepsDefault(t *testing.T) {
	t.Parallel()

	km := DefaultKeyMap()
	require.NoError(t, ApplyKeybindings(&km, "", nil))
	require.Equal(t, []string{"ctrl+x"}, km.Leader.Key.Keys())
}

func TestApplyKeybindingsLeaderUnsupportedErrors(t *testing.T) {
	t.Parallel()

	km := DefaultKeyMap()
	err := ApplyKeybindings(&km, "", map[string]string{"editor_send": "leader x"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "editor_send")
	require.True(t, km.Editor.SendMessage.Enabled())
}

func TestLeaderPressThenChordOpensModels(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.keyMap = DefaultKeyMap()
	require.NoError(t, ApplyKeybindings(&u.keyMap, "", map[string]string{"models": "leader m"}))
	u.dialog = dialog.NewOverlay()
	u.com.Workspace = keybindTestWorkspace()
	u.state = uiChat
	u.focus = uiFocusEditor

	// Leader press arms the chord without opening anything.
	u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	require.True(t, u.leaderPending)
	require.False(t, u.dialog.HasDialogs())

	// The chord opens the models dialog.
	_ = u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'm'})
	require.False(t, u.leaderPending)
	require.True(t, u.dialog.ContainsDialog(dialog.ModelsID))
}

func TestLeaderThenEscClears(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.keyMap = DefaultKeyMap()
	require.NoError(t, ApplyKeybindings(&u.keyMap, "", map[string]string{"models": "leader m"}))
	u.dialog = dialog.NewOverlay()
	u.com.Workspace = keybindTestWorkspace()
	u.attachments = attachments.New(nil, attachments.Keymap{})

	u.handleKeyPressMsg(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	require.True(t, u.leaderPending)

	u.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, u.leaderPending)
	require.False(t, u.dialog.ContainsDialog(dialog.ModelsID))
}

func TestLeaderHelpReflectsOverride(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.keyMap = DefaultKeyMap()
	require.NoError(t, ApplyKeybindings(&u.keyMap, "ctrl+space", map[string]string{
		"models": "leader m",
	}))
	u.dialog = dialog.NewOverlay()
	u.com.Workspace = keybindTestWorkspace()
	u.attachments = attachments.New(nil, attachments.Keymap{})

	shortKeys := map[string]string{}
	for _, b := range u.ShortHelp() {
		shortKeys[b.Help().Desc] = b.Help().Key
	}
	require.Equal(t, "ctrl+space", shortKeys["leader"])
	require.Equal(t, "m", shortKeys["models"])

	fullKeys := map[string]string{}
	for _, row := range u.FullHelp() {
		for _, b := range row {
			fullKeys[b.Help().Desc] = b.Help().Key
		}
	}
	require.Equal(t, "m", fullKeys["models"])

	// The direct models binding is gone from help entirely.
	for _, b := range u.ShortHelp() {
		require.NotEqual(t, "ctrl+l", b.Help().Key)
	}
	for _, row := range u.FullHelp() {
		for _, b := range row {
			require.NotEqual(t, "ctrl+l", b.Help().Key)
		}
	}
}

func TestDirectOverrideHelpReflectsOverride(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.keyMap = DefaultKeyMap()
	require.NoError(t, ApplyKeybindings(&u.keyMap, "", map[string]string{
		"quit": "ctrl+q",
	}))
	u.dialog = dialog.NewOverlay()
	u.com.Workspace = keybindTestWorkspace()
	u.attachments = attachments.New(nil, attachments.Keymap{})

	found := false
	for _, b := range u.ShortHelp() {
		if b.Help().Desc == "quit" {
			require.Equal(t, "ctrl+q", b.Help().Key)
			found = true
		}
	}
	require.True(t, found)
}

package shellconfig

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKeybindAction(t *testing.T) {
	t.Parallel()

	result := loadScript(t, "keybind models leader m\nkeybind quit ctrl+q")

	tui := result["options"].(map[string]any)["tui"].(map[string]any)
	kb := tui["keybindings"].(map[string]any)
	require.Equal(t, "leader m", kb["models"])
	require.Equal(t, "ctrl+q", kb["quit"])
}

func TestKeybindLeader(t *testing.T) {
	t.Parallel()

	result := loadScript(t, "keybind leader ctrl+x")

	tui := result["options"].(map[string]any)["tui"].(map[string]any)
	require.Equal(t, "ctrl+x", tui["leader"])
}

func TestKeybindUnknownAction(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	_, err := LoadShellConfig(t.Context(), path, []byte("keybind no_such ctrl+q"))
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown action")
}

func TestKeybindRequiresKeys(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	_, err := LoadShellConfig(t.Context(), path, []byte("keybind models"))
	require.Error(t, err)
}

func TestKeybindLeaderRequiresOneKey(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crushrc")
	_, err := LoadShellConfig(t.Context(), path, []byte("keybind leader ctrl+x ctrl+y"))
	require.Error(t, err)
}

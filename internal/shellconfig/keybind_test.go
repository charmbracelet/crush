package shellconfig

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKeybind(t *testing.T) {
	t.Parallel()

	script := `keybind accept e
keybind models.accept l enter
keybind chat.copy none
keybind accept d`
	jsonBytes, err := LoadShellConfig(t.Context(), filepath.Join(t.TempDir(), "crushrc"), []byte(script))
	require.NoError(t, err)

	var result struct {
		Keybinds map[string][]string `json:"keybinds"`
	}
	require.NoError(t, json.Unmarshal(jsonBytes, &result))
	require.Equal(t, map[string][]string{
		"accept":        {"d"},
		"models.accept": {"l", "enter"},
		"chat.copy":     {"none"},
	}, result.Keybinds)
}

func TestKeybindUsage(t *testing.T) {
	t.Parallel()

	_, err := LoadShellConfig(t.Context(), filepath.Join(t.TempDir(), "crushrc"), []byte(`keybind accept`))
	require.Error(t, err)
}

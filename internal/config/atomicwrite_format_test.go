package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestConfigWritesAreIndented checks that saving a setting leaves the config
// file indented and its numbers exact.
func TestConfigWritesAreIndented(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crush.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"n":9007199254740993}`), 0o600))
	store := NewTestStore(&Config{})
	store.globalDataPath = path

	require.NoError(t, store.SetConfigField(ScopeGlobal, "options.debug", true))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "{\n  \"n\": 9007199254740993,\n  \"options\": {\n    \"debug\": true\n  }\n}", string(data))
}

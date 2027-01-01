package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestNumberNames guards that a name which is only a number stays a name. In a
// file without its section it became a place in a list, and Crush did not
// start with that file any more.
func TestNumberNames(t *testing.T) {
	t.Parallel()

	for desc, tt := range map[string]struct {
		file, key, want string
	}{
		"MCP server":     {`{}`, MCPPath("1", "disabled"), `{"mcp":{"1":{"disabled":true}}}`},
		"provider":       {`{"options":{}}`, ProviderPath("302", "disabled"), `{"options":{},"providers":{"302":{"disabled":true}}}`},
		"minus one":      {`{}`, MCPPath("-1", "disabled"), `{"mcp":{"-1":{"disabled":true}}}`},
		"empty section":  {`{"mcp":null}`, MCPPath("1", "disabled"), `{"mcp":{"1":{"disabled":true}}}`},
		"section exists": {`{"mcp":{"a":{}}}`, MCPPath("1", "disabled"), `{"mcp":{"a":{},"1":{"disabled":true}}}`},
	} {
		t.Run(desc, func(t *testing.T) {
			t.Parallel()
			store := NewTestStore(&Config{})
			store.globalDataPath = filepath.Join(t.TempDir(), "crush.json")
			require.NoError(t, os.WriteFile(store.globalDataPath, []byte(tt.file), 0o600))

			require.NoError(t, store.SetConfigField(ScopeGlobal, tt.key, true))
			data, err := os.ReadFile(store.globalDataPath)
			require.NoError(t, err)
			require.JSONEq(t, tt.want, string(data))

			require.NoError(t, store.RemoveConfigField(ScopeGlobal, tt.key))
			require.False(t, store.HasConfigField(ScopeGlobal, tt.key))
		})
	}
}

func TestCleanKeepsLoginOfNumberProvider(t *testing.T) {
	const logins = `{"providers":{"302":{"api_key":"sk-302"}}}`
	from := filepath.Join(t.TempDir(), "crush.json")
	require.NoError(t, os.WriteFile(from, []byte(logins), 0o600))
	_, scratch := cleanProject(t)
	t.Setenv("CRUSH_CLEAN_LOGINS", "")
	to := filepath.Join(scratch, "data", "crush.json")

	require.NoError(t, CopyLogins(t.Context(), from, to))
	copied, err := os.ReadFile(to)
	require.NoError(t, err)
	require.JSONEq(t, logins, string(copied))
}

// TestSetFieldKeepsMisplacedList checks that a section that holds a list by
// mistake is reported, not replaced.
func TestSetFieldKeepsMisplacedList(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "crush.json")
	const content = `{"mcp":[{"command":"keep-me"}]}`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	store := NewTestStore(&Config{})
	store.globalDataPath = path

	require.Error(t, store.SetConfigField(ScopeGlobal, "mcp.github.disabled", true))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, content, string(data))
}

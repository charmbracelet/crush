package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/stretchr/testify/require"
)

// TestLuaPluginsRunInTheProject checks what the config gives plugins to work
// with: the project as the place for files and commands, the config's env
// block, the app's prompts, and folders for what they keep.
func TestLuaPluginsRunInTheProject(t *testing.T) {
	isolated := t.TempDir()
	t.Setenv("HOME", isolated)
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(isolated, "config"))
	t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(isolated, "data"))

	workDir, dataDir := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "crush.json"), []byte(`{"env": {"FROM_CONFIG": "yes"}}`), 0o644))
	writePlugin(t, workDir, "hello.lua", `
		crush.store().loaded = true
		crush.store("project").readme = crush.sh("cat README.md").stdout
		crush.on("test.run", function(ev)
			ev.out = crush.sh('echo "$FROM_CONFIG $CRUSH_PROMPT_SCOPE"').stdout
		end)`)
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "README.md"), []byte("# Project"), 0o644))

	store, err := config.Load(t.Context(), workDir, dataDir, false)
	require.NoError(t, err)
	store.SetShellEnv([]string{"CRUSH_PROMPT_SCOPE=app"})
	plugins := store.Plugins()
	require.Equal(t, "yes app", plugins.Emit(t.Context(), "test.run", "", lua.Event{})["out"])
	require.NoError(t, plugins.Plugins()[0].Err)
	plugins.Close()

	saved, err := os.ReadFile(filepath.Join(isolated, "data", "plugin-data", "hello.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"loaded": true}`, string(saved))
	saved, err = os.ReadFile(filepath.Join(dataDir, "plugin-data", "hello.json"))
	require.NoError(t, err)
	require.JSONEq(t, `{"readme": "# Project"}`, string(saved))
}

package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// TestLoadIgnoresWorkingDirOverride verifies that the deprecated
// workspace-global working_dir option is ignored. A worktree is per-session
// state now, so the workspace always operates in the directory config was
// loaded from.
func TestLoadIgnoresWorkingDirOverride(t *testing.T) {
	isolated := t.TempDir()
	t.Setenv("HOME", isolated)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(isolated, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(isolated, ".local", "share"))
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(isolated, ".config", "crush"))
	t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(isolated, ".local", "share", "crush"))

	workDir := t.TempDir()
	target := t.TempDir()
	data, err := json.Marshal(map[string]any{
		"options": map[string]any{"working_dir": target},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "crush.json"), data, 0o644))

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)
	require.Equal(t, workDir, store.BaseWorkingDir())
	require.Equal(t, workDir, store.WorkingDir(), "working_dir must not override the workspace directory")
}

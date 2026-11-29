package config_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestWorkingDirOverride(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store := config.NewTestStore(&config.Config{})
	require.Empty(t, store.WorkingDir())

	require.NoError(t, store.SetWorkingDir(dir))
	require.Equal(t, dir, store.WorkingDir())
	require.Empty(t, store.BaseWorkingDir(), "config discovery still uses the original directory")

	require.Error(t, store.SetWorkingDir(""))
	require.Error(t, store.SetWorkingDir(filepath.Join(dir, "missing")))
	notDir := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(notDir, []byte("x"), 0o644))
	require.Error(t, store.SetWorkingDir(notDir))

	store.ResetWorkingDir()
	require.Empty(t, store.WorkingDir())
}

func TestLoadRestoresWorkingDirOverride(t *testing.T) {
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
	require.Equal(t, target, store.WorkingDir())
}

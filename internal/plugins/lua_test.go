package plugins

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLuaPlugins(t *testing.T) {
	t.Parallel()
	global, project := t.TempDir(), t.TempDir()
	for _, file := range []string{
		filepath.Join(global, "b.lua"),
		filepath.Join(global, "a.lua"),
		filepath.Join(global, ".hidden.lua"),
		filepath.Join(global, "provider.sh"),
		filepath.Join(global, "clock", "init.lua"),
		filepath.Join(global, "clock", "face.lua"),
		filepath.Join(global, "someone__plugins", "x.lua"),
		filepath.Join(global, "someone__plugins", "y.lua"),
		filepath.Join(global, "someone__plugins", "lua", "z.lua"),
		filepath.Join(global, "lua", "shared.lua"),
		filepath.Join(global, ".someone__plugins.stage-1", "x.lua"),
		filepath.Join(project, "a.lua"),
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, nil, 0o644))
	}
	// The last one with a name counts, so installs come before the user's own.
	require.Equal(t, []string{
		filepath.Join(global, "someone__plugins", "x.lua"),
		filepath.Join(global, "someone__plugins", "y.lua"),
		filepath.Join(global, "a.lua"),
		filepath.Join(global, "b.lua"),
		filepath.Join(global, "clock", "init.lua"),
		filepath.Join(project, "a.lua"),
	}, LuaPlugins(global, filepath.Join(global, "missing"), project))
}

func TestLinkedLuaPlugins(t *testing.T) {
	t.Parallel()
	root, elsewhere := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(elsewhere, "init.lua"), nil, 0o644))
	if err := os.Symlink(elsewhere, filepath.Join(root, "clock")); err != nil {
		t.Skip("no links here:", err)
	}
	require.NoError(t, os.Symlink(filepath.Join(elsewhere, "init.lua"), filepath.Join(root, "one.lua")))
	require.NoError(t, os.Symlink(filepath.Join(elsewhere, "gone"), filepath.Join(root, "broken")))
	require.Equal(t, []string{filepath.Join(root, "clock", "init.lua"), filepath.Join(root, "one.lua")}, LuaPlugins(root))
}

func TestLuaName(t *testing.T) {
	t.Parallel()
	for file, want := range map[string]string{
		"clock.lua":                      "clock",
		"clock/init.lua":                 "clock",
		"someone__crush-clock/init.lua":  "crush-clock",
		"someone__plugins/clock.lua":     "clock",
		"trailing__/init.lua":            "trailing__",
		"someone__my__plugin/init.lua":   "my__plugin",
		"someone__plugins/init.test.lua": "init.test",
	} {
		require.Equal(t, want, LuaName(filepath.Join("plugins", filepath.FromSlash(file))), file)
	}
}

func TestLuaPluginsAt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, file := range []string{
		filepath.Join(dir, "one.lua"),
		filepath.Join(dir, "clock", "init.lua"),
		filepath.Join(dir, "clock", "face.lua"),
		filepath.Join(dir, "empty", "readme.md"),
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, nil, 0o644))
	}
	for path, want := range map[string]string{
		"one.lua":                          "one.lua",
		"clock":                            filepath.Join("clock", "init.lua"),
		filepath.Join("clock", "face.lua"): filepath.Join("clock", "face.lua"),
		".":                                "one.lua",
		filepath.Join("clock", "init.lua"): filepath.Join("clock", "init.lua"),
	} {
		files, err := LuaPluginsAt(filepath.Join(dir, path))
		require.NoError(t, err, path)
		require.Equal(t, []string{filepath.Join(dir, want)}, files, path)
	}
	for path, want := range map[string]string{
		"two.lua":                           "there is no such file or folder",
		filepath.Join("empty", "readme.md"): "not a Lua plugin",
		"empty":                             "there is no Lua file in this folder",
	} {
		_, err := LuaPluginsAt(filepath.Join(dir, path))
		require.ErrorContains(t, err, want, path)
	}
}

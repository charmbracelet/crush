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
		filepath.Join(global, "someone__plugins", "lib", "z.lua"),
		filepath.Join(global, ".someone__plugins.stage-1", "x.lua"),
		filepath.Join(project, "a.lua"),
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, nil, 0o644))
	}
	require.Equal(t, []string{
		filepath.Join(global, "a.lua"),
		filepath.Join(global, "b.lua"),
		filepath.Join(global, "clock", "init.lua"),
		filepath.Join(global, "someone__plugins", "x.lua"),
		filepath.Join(global, "someone__plugins", "y.lua"),
		filepath.Join(project, "a.lua"),
	}, LuaPlugins(global, filepath.Join(global, "missing"), project))
}

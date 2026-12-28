package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func pluginFlagsCmd(t *testing.T, args ...string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "crush"}
	addPromptFlag(cmd.Flags())
	addPluginFlags(cmd.Flags())
	require.NoError(t, cmd.ParseFlags(args))
	cmd.SetContext(t.Context())
	return cmd
}

func TestPluginFlagsReachTheConfig(t *testing.T) {
	// Not parallel: it changes directory and the environment.
	start, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("CRUSH_GLOBAL_CONFIG", t.TempDir())
	t.Setenv("CRUSH_GLOBAL_DATA", t.TempDir())
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	require.NoError(t, os.WriteFile(filepath.Join(start, "one,two.lua"),
		[]byte(`crush.config.options.notifications = crush.settings { style = "auto" }.style`), 0o644))
	t.Chdir(start)

	cmd := pluginFlagsCmd(t, "--plugin", "./one,two.lua", "--set", "one,two.style=osc", "--set", "one,two.style=bell")
	require.NoError(t, resolveFlagPaths(cmd))
	t.Chdir(t.TempDir())
	store, err := config.Load(withPluginFlags(cmd), t.TempDir(), t.TempDir(), false)
	require.NoError(t, err)
	t.Cleanup(store.Plugins().Close)
	require.Equal(t, "bell", store.Config().Options.Notifications)

	args := strings.Join(resumeCommand(cmd), " ")
	require.Contains(t, args, "--plugin "+filepath.Join(start, "one,two.lua"), "a resumed Crush has the plugin too")
	require.Contains(t, args, "--set one,two.style=osc --set one,two.style=bell")
}

func TestPluginFlagExpandsHome(t *testing.T) {
	t.Parallel()
	cmd := pluginFlagsCmd(t, "--plugin", "~/hello.lua")
	require.NoError(t, resolvePluginPaths(cmd))
	paths, err := cmd.Flags().GetStringArray("plugin")
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(home.Dir(), "hello.lua")}, paths)
}

func TestPluginFlagsAreOnTheCommandsThatRunPlugins(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"plugin", "set"} {
		require.NotNil(t, rootCmd.Flags().Lookup(name))
		require.NotNil(t, runCmd.Flags().Lookup(name))
		require.Nil(t, serverCmd.Flags().Lookup(name))
	}
}

func TestPluginFlagsWarnAboutServer(t *testing.T) {
	t.Parallel()
	for args, want := range map[string]bool{"": false, "--plugin=a.lua": true, "--set=a.b=c": true} {
		var out strings.Builder
		warnPluginFlags(pluginFlagsCmd(t, strings.Fields(args)...), &out)
		require.Equal(t, want, strings.Contains(out.String(), "--plugin and --set have no effect here"), "%q", args)
	}
}

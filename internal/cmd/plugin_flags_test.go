package cmd

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/server"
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
	store, err := config.Load(withPluginFlags(t.Context(), cmd), t.TempDir(), t.TempDir(), false)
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

// TestCommandsKeepPluginsIdle covers commands that only look something up or
// change the configuration, here and on a server. A plugin that starts for
// one could send a prompt, which costs money.
func TestCommandsKeepPluginsIdle(t *testing.T) {
	if os.Getenv(childTestEnv) == "1" {
		runWithIdlePlugins(t, os.Getenv("CRUSH_TEST_PROJECT"))
		return
	}
	t.Parallel()

	for _, clientServer := range []string{"0", "1"} {
		runChildTest(t,
			"CRUSH_CLIENT_SERVER="+clientServer,
			"CRUSH_GLOBAL_CONFIG="+t.TempDir(),
			"CRUSH_GLOBAL_DATA="+t.TempDir(),
			"CRUSH_CACHE_DIR="+t.TempDir(),
			"CRUSH_DISABLE_PROVIDER_AUTO_UPDATE=1",
			"CRUSH_DISABLE_METRICS=1",
			"CRUSH_TEST_PROJECT="+t.TempDir(),
		)
	}
}

func runWithIdlePlugins(t *testing.T, project string) {
	file := filepath.Join(project, ".crush", "plugins", "test.lua")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(`
		local function note(what)
			local log = assert(io.open(crush.cwd .. "/log.txt", "a"))
			log:write(what, "\n")
			log:close()
		end
		note("loaded")
		crush.config.providers.mine = { type = "openai-compat", base_url = "http://127.0.0.1:1", api_key = "x", models = { { id = "m" } } }
		crush.on("start", function() note("started") end)
		crush.on("session_end", function() note("ended") end)`), 0o644))
	args := []string{"--cwd", project}
	if useClientServer(rootCmd) {
		srv := clienttest.NewServer(server.NewServer(nil, "tcp", "127.0.0.1:0").Handler())
		defer srv.Close()
		u, err := url.Parse(srv.URL)
		require.NoError(t, err)
		args = append(args, "--host", "tcp://"+u.Host)
	}
	run := func(command ...string) error {
		rootCmd.SetArgs(append(command, args...))
		return rootCmd.ExecuteContext(t.Context())
	}

	require.NoError(t, run("logout", "--force", "hyper"))
	require.NoError(t, run("session", "list"))
	// What the plugin's file adds to the configuration is there.
	require.ErrorContains(t, run("login", "mine"), "provider mine has no OAuth flow")
	log, err := os.ReadFile(filepath.Join(project, "log.txt"))
	require.NoError(t, err)
	require.Equal(t, strings.Repeat("loaded\n", 3), string(log))

	require.NoError(t, run("logs"))
	log, err = os.ReadFile(filepath.Join(project, "log.txt"))
	require.NoError(t, err)
	require.Equal(t, strings.Repeat("loaded\n", 3), string(log), "the logs may be about a plugin that does harm when it loads")
}

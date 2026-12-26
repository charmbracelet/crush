package cmd

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// addPluginFlags registers --plugin and --set, for the commands that run Lua
// plugins.
func addPluginFlags(flags *pflag.FlagSet) {
	flags.StringArray("plugin", nil, "Load one more Lua plugin for this run, from a file or a folder (repeatable)")
	flags.StringArray("set", nil, "Change a setting of a plugin for this run (repeatable), e.g. --set hello.greeting=Yo")
}

// resolvePluginPaths makes the paths in --plugin absolute, see
// [resolveFlagPaths].
func resolvePluginPaths(cmd *cobra.Command) error {
	paths, _ := cmd.Flags().GetStringArray("plugin")
	if len(paths) == 0 {
		return nil
	}
	for i, path := range paths {
		abs, err := filepath.Abs(home.Long(path))
		if err != nil {
			return fmt.Errorf("resolving --plugin %s: %w", path, err)
		}
		paths[i] = abs
	}
	if f, ok := cmd.Flags().Lookup("plugin").Value.(pflag.SliceValue); ok {
		return f.Replace(paths)
	}
	return nil
}

// withPluginFlags returns ctx with the command's --plugin and --set in it, for
// loading the config.
func withPluginFlags(ctx context.Context, cmd *cobra.Command) context.Context {
	paths, _ := cmd.Flags().GetStringArray("plugin")
	settings, _ := cmd.Flags().GetStringArray("set")
	return config.WithPluginFlags(ctx, config.PluginFlags{Paths: paths, Settings: settings})
}

type idlePluginsKey struct{}

// keepPluginsIdle is for commands that only look something up or change the
// configuration. The Lua plugins do not start for them, here or on a server,
// since a plugin that starts may do anything, even send a prompt. What their
// files add to the configuration is there all the same.
func keepPluginsIdle(cmd *cobra.Command) {
	cmd.SetContext(context.WithValue(cmd.Context(), idlePluginsKey{}, true))
}

func pluginsIdle(cmd *cobra.Command) bool {
	idle, _ := cmd.Context().Value(idlePluginsKey{}).(bool)
	return idle
}

// warnPlugins says what is wrong with Lua plugins, for commands that may miss
// something because of that.
func warnPlugins(w io.Writer, manager *lua.Manager) {
	for _, p := range manager.Plugins() {
		if p.Err != nil {
			fmt.Fprintf(w, "warn: the plugin %s did not load: %v\n", p.Name, p.Err)
		}
		if p.ConfigErr != nil {
			fmt.Fprintf(w, "warn: what the plugin %s set in crush.config is not in effect: %v\n", p.Name, p.ConfigErr)
		}
	}
}

// warnPluginFlags says that a server does not follow --plugin and --set.
func warnPluginFlags(cmd *cobra.Command, w io.Writer) {
	if cmd.Flags().Changed("plugin") || cmd.Flags().Changed("set") {
		fmt.Fprintln(w, "Warning: --plugin and --set have no effect here. The plugins run on the Crush server, with the settings in its config files. To run without a server, leave out --host and set CRUSH_CLIENT_SERVER=0.")
	}
}

package shellconfig

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/charmbracelet/crush/internal/lua"
)

// handlePlugin implements the `plugin` builtin.
//
// Usage:
//
//	plugin set <name> <setting> [value]
//	plugin disable <name>
//	plugin enable <name>
//
// The plugins are the Lua ones, and <name> is the name of the file without
// .lua, or of its folder. "set" gives a plugin one of the settings it
// documents. As with option, true can be left out. The plugin knows if 1 is a
// number, a string or true, so there is no need to say it. A list is written
// as a,b or as JSON. "disable" keeps a plugin from running, and "enable"
// undoes that, such as for one project.
//
// Examples:
//
//	plugin set hello greeting "Yo"
//	plugin set guard paths .env,secrets
//	plugin disable hello
func handlePlugin(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	b := configBuilderFromCtx(ctx)
	if b == nil {
		return nil
	}
	if len(args) < 2 {
		return usage(stderr, "usage: plugin set <name> <setting> [value] | plugin disable <name> | plugin enable <name>")
	}

	switch args[1] {
	case "set":
		return pluginSet(b, args, stderr)
	case "disable", "enable":
		if len(args) != 3 {
			return usage(stderr, fmt.Sprintf("usage: plugin %s <name>", args[1]))
		}
		childMap(b.section("plugins"), args[2])["disabled"] = args[1] == "disable"
		slog.Info("Plugin turned on or off in shell config", "plugin", args[2], "disabled", args[1] == "disable")
		return nil
	default:
		return usage(stderr, fmt.Sprintf("plugin: unknown subcommand %q (expected set, disable, or enable)", args[1]))
	}
}

func pluginSet(b *ConfigBuilder, args []string, stderr io.Writer) error {
	if len(args) < 4 || len(args) > 5 {
		return usage(stderr, "usage: plugin set <name> <setting> [value]")
	}
	name, setting, value := args[2], args[3], "true"
	if len(args) == 5 {
		value = args[4]
	}
	plugin := childMap(b.section("plugins"), name)
	childMap(plugin, "settings")[setting] = lua.ParseSetting(value)
	// The plugin reads it from this, see config.PluginConfig.
	childMap(plugin, "text")[setting] = value

	slog.Info("Plugin setting set in shell config", "plugin", name, "setting", setting)
	return nil
}

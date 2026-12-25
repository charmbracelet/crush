// Package shellconfig implements the Bash-powered config format for Crush.
//
// It provides shell builtins (provider, model, mcp, lsp, permissions,
// auto_mode, hook, option, tool, router, widget, schedule, palette, plugin)
// that populate config by mutating a ConfigBuilder stored on the shell
// context. The builtins are registered at init time via
// shell.RegisterBuiltin and are gated by the ConfigBuilder on the context —
// they are no-ops during normal bash tool execution.
//
// This package sits between shell and config: it imports shell (for
// RegisterBuiltin and Run), and config imports shellconfig to run crushrc
// files.
package shellconfig

import (
	"fmt"
	"io"

	"github.com/charmbracelet/crush/internal/shell"
)

func init() {
	shell.RegisterBuiltin("provider", handleProvider)
	shell.RegisterBuiltin("model", handleModel)
	shell.RegisterBuiltin("mcp", handleMCP)
	shell.RegisterBuiltin("lsp", handleLSP)
	shell.RegisterBuiltin("permissions", handlePermissions)
	shell.RegisterBuiltin("auto_mode", handleAutoMode)
	shell.RegisterBuiltin("hook", handleHook)
	shell.RegisterBuiltin("option", handleOption)
	shell.RegisterBuiltin("tool", handleTool)
	shell.RegisterBuiltin("router", handleRouter)
	shell.RegisterBuiltin("widget", handleWidget)
	shell.RegisterBuiltin("schedule", handleSchedule)
	shell.RegisterBuiltin("palette", handlePalette)
	shell.RegisterBuiltin("plugin", handlePlugin)
}

// usage prints a usage message to stderr and returns an error.
func usage(stderr io.Writer, msg string) error {
	fmt.Fprintln(stderr, msg)
	return fmt.Errorf("%s", msg)
}

// appendArr appends value to the string slice stored at m[key], creating it if
// needed, and returns the result.
func appendArr(m map[string]any, key, value string) []any {
	arr, _ := m[key].([]any)
	return append(arr, value)
}

// applyFlagsWithSources is applyFlags for a widget, schedule, or palette
// command. It then records this script as the source of the entry's command
// when the flags changed it, and as the prompt's source when they changed
// that. Both may call files shipped next to the script that wrote them, but
// they keep separate sources: each script has its own builder and cannot see
// which file set the other, so a crushrc that only rewords a plugin's prompt
// must not move where the plugin's command finds its files.
func (b *ConfigBuilder) applyFlagsWithSources(specs []flagSpec, args []string, start int, entry map[string]any, cmd string, stderr io.Writer) error {
	command, _ := entry["command"].(string)
	prompt, _ := entry["prompt"].(string)
	if err := applyFlags(specs, args, start, entry, cmd, stderr); err != nil {
		return err
	}
	if after, _ := entry["command"].(string); after != command {
		entry["source"] = b.source
	}
	if after, _ := entry["prompt"].(string); after != prompt {
		entry["prompt_source"] = b.source
	}
	return nil
}

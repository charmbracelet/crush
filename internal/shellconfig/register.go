// Package shellconfig implements the Bash-powered config format for Crush.
//
// It provides shell builtins (provider, model, mcp, lsp, permissions, hook,
// option, tool, widget, schedule, palette) that populate config by mutating
// a ConfigBuilder stored on the shell context. The builtins are registered at
// init time via shell.RegisterBuiltin and are gated by the ConfigBuilder on
// the context — they are no-ops during normal bash tool execution.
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
	shell.RegisterBuiltin("hook", handleHook)
	shell.RegisterBuiltin("option", handleOption)
	shell.RegisterBuiltin("tool", handleTool)
	shell.RegisterBuiltin("widget", handleWidget)
	shell.RegisterBuiltin("schedule", handleSchedule)
	shell.RegisterBuiltin("palette", handlePalette)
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

// sourced returns what a widget, schedule, or palette command runs later: its
// command and prompt. Either may call files shipped next to the script that
// set it, so a script becomes the entry's source only when it changes one.
func sourced(entry map[string]any) [2]string {
	command, _ := entry["command"].(string)
	prompt, _ := entry["prompt"].(string)
	return [2]string{command, prompt}
}

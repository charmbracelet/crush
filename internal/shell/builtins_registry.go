package shell

import (
	"context"
	"io"
)

// BuiltinHandler is a function that handles a shell builtin command.
// It receives the full args slice (including the command name as args[0]),
// the context (which may carry a ConfigBuilder), and I/O streams.
type BuiltinHandler func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error

// builtins holds all in-process builtin handlers, including config
// builtins (registered by shellconfig via RegisterBuiltin to avoid an
// import cycle). The jq builtin registers itself in jq.go, which is
// excluded under the noq build tag so dispatch falls through to a system
// jq binary. Dispatched by builtinHandler in run.go.
var builtins = make(map[string]BuiltinHandler)

// RegisterBuiltin registers a builtin command handler. Must be called during
// init(), before any shell execution. If a handler is already registered for
// the same name, the new one replaces it.
func RegisterBuiltin(name string, handler BuiltinHandler) {
	builtins[name] = handler
}

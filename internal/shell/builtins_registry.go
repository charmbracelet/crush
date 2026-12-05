package shell

import (
	"context"
	"errors"
	"io"
)

// BuiltinHandler is a function that handles a shell builtin command.
// It receives the full args slice (including the command name as args[0]),
// the context (which may carry state such as a ConfigBuilder), and I/O
// streams. stdin is nil when the shell has no standard input.
type BuiltinHandler func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error

// ErrPassThrough is returned by a builtin, before it reads stdin or writes
// anything, to decline a command. The command then runs as if no builtin
// were registered: the rest of the handler chain resolves it to a script or
// a program on PATH. It lets a builtin share its name with a real program
// and handle only some of its invocations.
var ErrPassThrough = errors.New("builtin passed the command through")

// builtins holds all in-process builtin handlers, including jq (registered
// in this package), config builtins (registered by shellconfig via
// RegisterBuiltin to avoid an import cycle), and the crush builtin
// (registered by pluginhost). Dispatched by builtinHandler in run.go.
var builtins = make(map[string]BuiltinHandler)

func init() {
	RegisterBuiltin("jq", handleJQ)
}

// RegisterBuiltin registers a builtin command handler. Must be called during
// init(), before any shell execution. If a handler is already registered for
// the same name, the new one replaces it.
func RegisterBuiltin(name string, handler BuiltinHandler) {
	builtins[name] = handler
}

// ContextReader returns a reader that checks ctx before every read, so a
// builtin reading its input stops at the next chunk once its deadline passes.
// A source that blocks inside Read can still outlast ctx.
func ContextReader(ctx context.Context, r io.Reader) io.Reader {
	return ctxReader{ctx: ctx, r: r}
}

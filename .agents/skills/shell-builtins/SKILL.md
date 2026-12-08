---
name: shell-builtins
description: Use when creating a new shell builtin command for Crush (internal/shell/), editing an existing one, or when the user needs to understand how commands are intercepted in Crush's embedded shell.
---

# Shell Builtins

Crush's shell (`internal/shell/`) uses `mvdan.cc/sh/v3` for POSIX shell
emulation. Commands can be intercepted before they reach the OS by adding
**builtins** — functions handled in-process.

## How Builtins Work

Builtins are `shell.BuiltinHandler` functions kept in the `builtins` map in
`internal/shell/builtins_registry.go`. Each is added with
`shell.RegisterBuiltin(name, handler)` from an `init()`: `jq` by the shell
package itself, the crushrc config builtins by `internal/shellconfig`, and
`crush` by `internal/pluginhost`. Registering from the package that owns a
builtin avoids import cycles, but its `init()` only runs when something in
the binary imports that package.

`builtinHandler()` in `internal/shell/run.go` dispatches them: it looks
`args[0]` up in the map and calls the handler with the streams from
`interp.HandlerCtx(ctx)`. It is one `interp.ExecHandlerFunc` middleware in
the chain `standardHandlers()` builds, which runs in this order:

1. the block list, so a deny rule stops a builtin just as it stops a
   program of the same name;
2. builtins, so they win over Turtle coreutils and programs on `PATH`;
3. script dispatch for path-prefixed commands such as `./foo.sh`, the
   integrated gpg pinentry, and optional Turtle coreutils, ending in the
   handler that runs programs.

The same chain is shared by the stateful `Shell` type (the `bash` tool) and
the stateless `Run` entrypoint (hooks, custom tools, plugin jobs, crushrc
loading), so a builtin is available identically in all of them. One that
should only act in some of them checks a value its caller puts on the
context: the config builtins look for a `ConfigBuilder`, `crush` for a
plugin job's recorder.

## Adding a New Builtin

1. **Implement the handler** in its own file (e.g.,
   `internal/shell/mycommand.go`). It is a `shell.BuiltinHandler`:
   ```go
   func handleMyCommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
       // args[0] is the command name ("mycommand"), args[1:] are arguments.
       // Write output to stdout, errors to stderr.
       // Return nil on success, or interp.ExitStatus(n) for non-zero exit codes.
   }
   ```
2. **Register it** from an `init()`: in `builtins_registry.go` for a builtin
   in `internal/shell`, or in the package that owns it:
   ```go
   func init() {
       shell.RegisterBuiltin("mycommand", handleMyCommand)
   }
   ```
   That is all the wiring: `builtinHandler()` is already part of
   `standardHandlers()`.
3. **Use the streams you are given**, not `os.Stdin`/`os.Stdout`, so the
   builtin works with pipes and redirections. `stdin` is nil when the shell
   has no standard input (for example `shell.Run` with a nil `Stdin`);
   treat that as empty input.
4. **Poll `ctx` in every unbounded loop.** Builtins that iterate over
   input, emit values in a generator-style loop, or do any other work
   that can exceed a few milliseconds MUST check `ctx.Err()` on each
   iteration and return it verbatim when non-nil. Hook timeouts rely on
   this: an unbounded builtin that never polls ctx cannot be interrupted
   by a hook's `timeout_sec`, and the hook runner will have to abandon
   the goroutine (see `internal/hooks/runner.go`). Returning `ctx.Err()`
   (not `interp.ExitStatus(n)`) lets callers distinguish "command exited
   non-zero" from "we ran out of time".
   ```go
   for _, item := range items {
       if err := ctx.Err(); err != nil {
           return err
       }
       // ... process item
   }
   ```
5. **Return values**: return `nil` for success, `interp.ExitStatus(n)` for
   non-zero exit codes, `ctx.Err()` on cancellation, or
   `shell.ErrPassThrough` to decline the command (see below). Write error
   messages to `stderr` before returning.

## Declining a Command

A registered builtin shadows any program of the same name, which is wrong
for one that shares its name with a real program and handles only some of
its invocations. `crush` is such a builtin: inside a plugin job it handles
`crush prompt`, `crush notify`, and `crush widget`, but `crush run ...`,
`crush --version`, and every call from the `bash` tool, hooks, or custom
tools must reach the real `crush` binary. For those it returns
`shell.ErrPassThrough`, and `builtinHandler()` hands the command to the
rest of the chain, which resolves it to a script or a program on `PATH` as
if no builtin were registered:

```go
func handleCrush(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
    rec, _ := ctx.Value(recorderCtxKey{}).(*recorder)
    if rec == nil || len(args) < 2 {
        return shell.ErrPassThrough
    }
    // ...
}
```

Decline before reading `stdin` or writing anything: the program that runs
instead gets the same streams, so input already read is lost to it and
output already written stays. A builtin that returns `nil` instead, as the
config builtins do without a `ConfigBuilder`, swallows the command.

## Existing Builtins

| Command | File | Description |
|---------|------|-------------|
| `jq` | `internal/shell/jq.go` | JSON processor using `github.com/itchyny/gojq` |
| `provider`, `model`, `tool`, … | `internal/shellconfig/register.go` | crushrc config builtins; no-ops without a `ConfigBuilder` on the context |
| `crush` | `internal/pluginhost/builtin.go` | Lets a plugin job call back into Crush (`prompt`, `notify`, `widget`); passes everything else through to the real `crush` |

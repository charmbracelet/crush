package shell

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/credprompt"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"

	"github.com/charmbracelet/crush/internal/pinentry"
)

// RunOptions configures a single stateless shell execution via [Run].
//
// The zero value is not useful; at minimum Command must be set. Stdin,
// Stdout, and Stderr may be nil (nil readers/writers are treated as
// empty/discard). BlockFuncs may be nil to disable block-list enforcement —
// hooks use this to run user-authored commands with the same trust level as
// a shell alias.
type RunOptions struct {
	// Command is the shell source to parse and execute.
	Command string
	// Cwd is the working directory for the execution. Required: callers
	// must supply a non-empty value. Run does not silently fall back to
	// the Crush process cwd — hooks and the bash tool have different
	// notions of "default" and each owns that decision.
	Cwd string
	// Env is the full environment visible to the command. The caller is
	// responsible for inheriting from os.Environ() if that's desired.
	Env []string
	// Stdin is the command's standard input. nil is equivalent to an empty
	// input stream.
	Stdin io.Reader
	// Stdout receives the command's standard output. nil discards output.
	Stdout io.Writer
	// Stderr receives the command's standard error. nil discards output.
	Stderr io.Writer
	// BlockFuncs is an optional list of deny-list matchers applied before
	// each command reaches the exec layer. nil disables blocking entirely.
	BlockFuncs []BlockFunc
	// Coreutils selects how core utilities execute. The zero value runs
	// Turtle, used where no workspace configuration is available.
	Coreutils CoreutilsMode
	// TermWidth is the terminal width in columns for PTY execution.
	// Zero uses a default of 200.
	TermWidth int
	// Live, if set, gets a copy of what [RunAndCapture] captures: both
	// outputs, in the order they are written.
	Live io.Writer
	// Exports, if set, is called after a successful run for each variable
	// the command exported or changed while exported.
	Exports func(name, value string)
}

// Run parses and executes a shell command using the same mvdan.cc/sh
// interpreter stack that the stateful [Shell] type uses (builtins,
// optional block list, optional Turtle coreutils). It is safe to call
// concurrently from multiple goroutines: each call builds its own
// [interp.Runner] and shares no state with other callers or with any
// [Shell] instance.
//
// Errors returned from the command itself (non-zero exit, context
// cancellation, parse failures) follow the same conventions as
// [Shell.Exec]: inspect with [IsInterrupt] and [ExitCode].
func Run(ctx context.Context, opts RunOptions) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = panicError("", r)
		}
	}()

	if opts.Cwd == "" {
		return fmt.Errorf("shell.Run: Cwd is required")
	}

	// Let the pinentry watcher poll at full rate for the lifetime of the
	// command so a gpg-agent passphrase prompt gets the terminal quickly.
	defer pinentry.TrackCommand()()

	stdout := opts.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}

	line, err := syntax.NewParser().Parse(strings.NewReader(opts.Command), "")
	if err != nil {
		return fmt.Errorf("could not parse command: %w", err)
	}

	runner, err := newRunner(ctx, &Options{
		WorkingDir: opts.Cwd,
		Env:        opts.Env,
		BlockFuncs: opts.BlockFuncs,
		Coreutils:  opts.Coreutils,
	}, opts.Stdin, stdout, stderr)
	if err != nil {
		return fmt.Errorf("could not run command: %w", err)
	}

	if opts.Exports == nil {
		_, err := runStoppingJobs(ctx, runner, line)
		return err
	}

	// Reset seeds interpreter defaults (IFS, OPTIND, ...) so they land in
	// the snapshot and are not mistaken for the script's own exports.
	runner.Reset()
	before := maps.Collect(runner.Env.Each)
	maps.Copy(before, runner.Vars)

	if _, err := runStoppingJobs(ctx, runner, line); err != nil {
		return err
	}
	reportExports(before, runner.Vars, opts.Exports)
	return nil
}

// jobsStopTimeout bounds how long a command waits for its & jobs to stop:
// an external job gets SIGINT, SIGKILL after defaultKillTimeout, then the
// exec handler's WaitDelay to release its pipes, plus a margin.
var jobsStopTimeout = defaultKillTimeout + waitDelay(defaultKillTimeout) + time.Second

// jobsGrace is how long & jobs get to finish by themselves once their command
// returned, so one that was just killed or is about done is not reported.
const jobsGrace = 100 * time.Millisecond

// runStoppingJobs runs node, then stops the & jobs it started, which the
// interpreter otherwise leaves running on goroutines nobody can kill. It
// reports whether any were still running.
func runStoppingJobs(ctx context.Context, runner *interp.Runner, node syntax.Node) (stopped bool, err error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop() // Run may panic.
	err = runner.Run(ctx, node)

	done := make(chan struct{})
	go func() {
		runner.WaitBackground()
		close(done)
	}()
	select {
	case <-done:
		return false, err
	case <-ctx.Done():
	case <-time.After(jobsGrace):
		stopped = true
	}
	stop()
	select {
	case <-done:
	case <-time.After(jobsStopTimeout):
		slog.Warn("Backgrounded jobs did not stop after their command returned", "timeout", jobsStopTimeout)
	}
	return stopped, err
}

// reportExports calls report for each exported string variable in after
// that is new or changed relative to before. PWD and OLDPWD are skipped
// because cd changes them as a side effect, not as an export.
func reportExports(before, after map[string]expand.Variable, report func(name, value string)) {
	for _, name := range slices.Sorted(maps.Keys(after)) {
		v := after[name]
		if name == "PWD" || name == "OLDPWD" || !v.Exported || !v.IsSet() || v.Kind != expand.String {
			continue
		}
		if prev, ok := before[name]; ok && prev.Exported && prev.Str == v.Str {
			continue
		}
		report(name, v.Str)
	}
}

// CaptureResult holds the combined output and exit code from a
// captured shell execution.
type CaptureResult struct {
	Output   string
	ExitCode int
}

// PersistFunc is a callback that persists a shell command result.
// Used by RunAndPersist to decouple execution from storage.
type PersistFunc func(command, output string, exitCode int) error

// RunAndPersist executes a shell command via PTY and optionally
// persists the result through the provided callback. This unifies
// the run-and-save pattern used by both AppWorkspace and Backend.
func RunAndPersist(ctx context.Context, opts RunOptions, persist PersistFunc) (CaptureResult, error) {
	result, err := RunAndCapturePTY(ctx, opts)
	if err != nil {
		return CaptureResult{}, err
	}

	if persist != nil {
		if persistErr := persist(opts.Command, result.Output, result.ExitCode); persistErr != nil {
			slog.Error("Failed to persist shell command output", "error", persistErr, "command", opts.Command)
		}
	}

	return result, nil
}

// RunAndCapture executes a shell command and returns its combined
// stdout/stderr output along with the exit code. It inherits the
// current process environment when opts.Env is nil.
func RunAndCapture(ctx context.Context, opts RunOptions) (CaptureResult, error) {
	if opts.Env == nil {
		opts.Env = os.Environ()
	}

	stdout, stderr := newCappedBuffer(maxKeptOutput), newCappedBuffer(maxKeptOutput)
	opts.Stdout = stdout
	opts.Stderr = stderr
	if opts.Live != nil {
		opts.Stdout = io.MultiWriter(stdout, opts.Live)
		opts.Stderr = io.MultiWriter(stderr, opts.Live)
	}

	runErr := Run(ctx, opts)

	exitCode := 0
	if runErr != nil {
		exitCode = ExitCode(runErr)
	}

	output := stdout.String()
	if errOutput := stderr.String(); errOutput != "" {
		if output != "" {
			output += "\n"
		}
		output += errOutput
	}

	return CaptureResult{
		Output:   output,
		ExitCode: exitCode,
	}, nil
}

// ptyColorEnvVars force color output for programs running inside a
// PTY. These are only applied in RunAndCapturePTY, not in the plain
// Run/RunAndCapture paths where ANSI codes would be noise.
var ptyColorEnvVars = []string{
	"COLORTERM=truecolor",
	"CLICOLOR_FORCE=1",
	"FORCE_COLOR=1",
}

// RunAndCapturePTY executes a shell command through the mvdan.cc/sh
// interpreter with color-forcing environment variables set. Programs
// that respect FORCE_COLOR or CLICOLOR_FORCE (git, cargo, npm, eza,
// bat, ripgrep, etc.) will emit ANSI color sequences even without a
// real PTY. This approach is fully cross-platform — no /bin/sh or
// unix PTY required.
//
// The name is preserved for API compatibility; the PTY path has been
// replaced by the portable interpreter + env-var approach.
func RunAndCapturePTY(ctx context.Context, opts RunOptions) (CaptureResult, error) {
	if opts.Env == nil {
		opts.Env = os.Environ()
	}
	opts.Env = append(opts.Env, ptyColorEnvVars...)
	return RunAndCapture(ctx, opts)
}

// newRunner constructs an [interp.Runner] configured with the standard
// Crush handler stack. Shared by the stateless [Run] entrypoint and the
// stateful [Shell] so the two surfaces cannot drift. opts.WorkingDir and
// opts.Env are used as given, under the overrides ctx carries (see
// [WithEnv]); opts.Logger is ignored.
func newRunner(ctx context.Context, opts *Options, stdin io.Reader, stdout, stderr io.Writer) (*interp.Runner, error) {
	environ := forcedEnv(ctx, opts.Env, opts.HardenGit)
	return interp.New(
		interp.StdIO(stdin, stdout, stderr),
		interp.Interactive(false),
		interp.Env(expand.ListEnviron(environ...)),
		interp.Dir(opts.WorkingDir),
		execHandlerOption(opts.BlockFuncs, opts.Coreutils),
	)
}

// forcedEnv returns base under the variables Crush forces on every command,
// the overrides ctx carries and, with hardenGit, the git config overrides.
func forcedEnv(ctx context.Context, base []string, hardenGit bool) []string {
	environ := withNonInteractiveEnv(base)
	if extra, _ := ctx.Value(envKey{}).([]string); len(extra) > 0 {
		environ = env.Merge(environ, env.Parse(extra))
	}
	if hardenGit {
		environ = withGitHardening(environ)
	}
	environ = normalizeHomeForPOSIXShell(environ)
	return environ
}

// CommandEnv returns the environment a command run outside Crush's shell,
// as in an editor's terminal, needs on top of the one it starts with to run
// as it would in Crush: vars, under what Crush sets for its own commands.
func CommandEnv(ctx context.Context, vars []string, hardenGit bool) []string {
	return forcedEnv(ctx, append(slices.Clone(vars), CrushEnvMarkers()...), hardenGit)
}

// execHandlerOption returns an interp.RunnerOption that installs the
// standard Crush middleware chain (builtins, script dispatch, block list)
// on top of a process-group-isolated base exec handler.
//
// We use interp.ExecHandler (singular) with a manually-built chain rather
// than interp.ExecHandlers because the latter always appends
// interp.DefaultExecHandler as the final handler, which lacks process group
// isolation. Without isolation, shells like zsh that set up job control
// when sourcing framework files can send SIGINT/SIGTERM to Crush's process
// group and crash the parent.
func execHandlerOption(blockFuncs []BlockFunc, coreutils CoreutilsMode) interp.RunnerOption {
	base := processGroupExecHandler(defaultKillTimeout)
	handler := base
	for _, mw := range slices.Backward(standardHandlers(base, blockFuncs, coreutils)) {
		handler = mw(handler)
	}
	// ExecHandlers always appends DefaultExecHandler which lacks process
	// group isolation, so we use the deprecated ExecHandler instead.
	return interp.ExecHandler(recoverExecPanic(handler))
}

// recoverExecPanic turns a panic on the goroutine invoking the exec-handler
// chain into a plain error (which mvdan treats as fatal) so panics inside
// mvdan worker goroutines (pipelines, `&`, process substitutions) abort the
// shell or subshell instead of crashing.
func recoverExecPanic(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(ctx context.Context, args []string) (err error) {
		defer func() {
			if r := recover(); r != nil {
				var cmd string
				if len(args) > 0 {
					cmd = args[0]
				}
				err = panicError(cmd, r)
			}
		}()
		return next(ctx, args)
	}
}

func panicError(cmd string, r any) error {
	attrs := []any{"panic", r, "stack", string(debug.Stack())}
	if cmd != "" {
		attrs = append(attrs, "cmd", cmd)
	}
	slog.Error("Shell command panic", attrs...)
	return fmt.Errorf("command execution panic: %v", r)
}

// nonInteractiveEnvVars are forced on every shell execution to prevent
// commands from hanging on a nonexistent TTY. These are always applied
// regardless of the caller's environment because Crush shells are never
// interactive — preserving user preferences like EDITOR=nvim only causes
// hangs, not useful behavior.
var nonInteractiveEnvVars = []string{
	"TERM=xterm-256color",
	"GIT_EDITOR=false",
	"EDITOR=false",
	"VISUAL=false",
	"JJ_EDITOR=false",
	"JJ_PAGER=cat",
	"GIT_PAGER=cat",
	"PAGER=cat",
}

// withNonInteractiveEnv returns env with nonInteractiveEnvVars forced in,
// replacing any existing values for those keys. The integrated pinentry
// and ssh askpass vars, and the prompt scope, are also replaced so stale
// values from a parent process never leak through. The returned slice is
// a new allocation safe to use concurrently with the input.
func withNonInteractiveEnv(base []string) []string {
	overrides := append(slices.Clone(nonInteractiveEnvVars), credprompt.ScopeEnv+"=")
	overrides = append(overrides, pinentry.GitWrapperEnv(base)...)
	overrides = append(overrides, sshaskpass.AskpassEnv()...)
	return env.Merge(base, env.Parse(overrides))
}

type envKey struct{}

// WithEnv returns ctx carrying "KEY=value" entries that override the environment of every command run under it.
func WithEnv(ctx context.Context, env ...string) context.Context {
	if len(env) == 0 {
		return ctx
	}
	if prev, _ := ctx.Value(envKey{}).([]string); len(prev) > 0 {
		env = append(slices.Clone(prev), env...)
	}
	return context.WithValue(ctx, envKey{}, env)
}

// herdrEnvVars are the environment variables herdr injects into panes
// so agents can report state over its Unix socket API. Subprocesses
// must not inherit these: a child process that calls herdr.Init()
// would attach to the parent's pane and, on exit, release its agent
// authority — making the status vanish. Stripping them here closes
// that gap for every command the bash tool runs.
var herdrEnvVars = []string{
	"HERDR_ENV",
	"HERDR_SOCKET_PATH",
	"HERDR_PANE_ID",
}

// withoutHerdrEnv returns env with all HERDR_* variables removed.
// The returned slice is a new allocation safe to use concurrently
// with the input.
func withoutHerdrEnv(env []string) []string {
	strip := make(map[string]bool, len(herdrEnvVars))
	for _, k := range herdrEnvVars {
		strip[k] = true
	}
	result := make([]string, 0, len(env))
	for _, e := range env {
		if key, _, ok := strings.Cut(e, "="); ok && strip[key] {
			continue
		}
		result = append(result, e)
	}
	return result
}

// execMiddleware wraps a base [interp.ExecHandlerFunc], composing like HTTP
// middleware: each layer either handles a command itself or delegates to the
// next handler in the chain.
type execMiddleware = func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc

// standardHandlers returns the exec-handler middleware chain used by both
// [Run] and [Shell]. base is the handler the chain ends in; script dispatch
// also runs shebang interpreters on it directly. Order matters:
//  1. block list first, so nothing downstream can route around it. A
//     builtin, a shebang script, and a binary are all subject to the same
//     rules, and a script named after a denied command is caught by the
//     name it was invoked under;
//  2. builtins (so Crush's in-process jq wins over any PATH binary);
//  3. script dispatch (shebang / binary / shell-source for path-prefixed
//     argv[0], no-op for bare commands). The shell-source branch builds a
//     nested runner carrying the same block list, so deny rules keep
//     applying to commands an in-process script invokes;
//  4. the integrated pinentry, which drives credential-relevant gpg
//     invocations through loopback pinentry (the TUI prompts for the
//     passphrase/PIN) instead of an external terminal pinentry. It runs
//     after the block list so deny rules still apply to gpg;
//  5. optional Turtle coreutils (skipped when coreutils is off).
//
// What this chain can and cannot see is worth stating plainly, because it
// is easy to assume more: it observes commands this interpreter dispatches
// itself. The script an `sh -c` or `bash -c` is handed is parsed and
// checked against the block list too, but a command that runs inside any
// other *child process* — a shebang script's interpreter, make, a language
// runtime — is invisible to it. The block list is a guardrail against
// invoking something dangerous by accident, not a sandbox.
func standardHandlers(base interp.ExecHandlerFunc, blockFuncs []BlockFunc, coreutils CoreutilsMode) []execMiddleware {
	handlers := []execMiddleware{
		blockHandler(blockFuncs),
		builtinHandler(),
		scriptDispatchHandler(base, blockFuncs, coreutils),
		gpgHandler(),
	}
	if mw := coreutilsHandler(coreutils); mw != nil {
		handlers = append(handlers, mw)
	}
	return handlers
}

// builtinHandler returns middleware that dispatches recognized Crush
// builtins to their in-process Go implementations. All builtins (jq plus the
// config builtins registered by shellconfig) live in the builtins map; config
// builtins are no-ops without a ConfigBuilder on the context.
func builtinHandler() execMiddleware {
	return func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
		return func(ctx context.Context, args []string) error {
			if len(args) == 0 {
				return next(ctx, args)
			}
			if h, ok := builtins[args[0]]; ok {
				hc := interp.HandlerCtx(ctx)
				return h(ctx, args, hc.Stdin, hc.Stdout, hc.Stderr)
			}
			return next(ctx, args)
		}
	}
}

// blockHandler returns middleware that rejects commands matched by any of
// the provided [BlockFunc]s before they reach the underlying exec path.
// A nil or empty blockFuncs slice is a no-op.
func blockHandler(blockFuncs []BlockFunc) execMiddleware {
	return func(next interp.ExecHandlerFunc) interp.ExecHandlerFunc {
		return func(ctx context.Context, args []string) error {
			if len(args) == 0 {
				return next(ctx, args)
			}
			for _, blockFunc := range blockFuncs {
				if blockFunc(args) {
					// Name what the static check would have named.
					return fmt.Errorf("blocked: %s", blockSentence(blockedName(args, blockFunc)))
				}
			}
			if err := checkShellBody(args, blockFuncs); err != nil {
				return err
			}
			return next(ctx, args)
		}
	}
}

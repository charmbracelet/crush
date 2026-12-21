// Package shell provides cross-platform shell execution capabilities.
//
// This package provides Shell instances for executing commands with their own
// working directory and environment. Each shell execution is independent.
//
// WINDOWS COMPATIBILITY:
// This implementation provides POSIX shell emulation (mvdan.cc/sh/v3) even on
// Windows. Commands should use forward slashes (/) as path separators to work
// correctly on all platforms.
package shell

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/x/exp/slice"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

// ShellType represents the type of shell to use
type ShellType int

const (
	ShellTypePOSIX ShellType = iota
	ShellTypeCmd
	ShellTypePowerShell
)

// CrushEnvMarkers returns a fresh slice of the environment variables that
// Crush unconditionally sets on every shell it spawns — both the interactive
// bash tool's [Shell] and the hook runner's [Run] calls. Tools that want to
// detect "am I being invoked by an AI agent?" can check any of these.
// Keeping them in one place guarantees the two shell surfaces cannot drift.
// A fresh slice is returned on every call so callers may append freely.
func CrushEnvMarkers() []string {
	return []string{
		"CRUSH=1",
		"AGENT=crush",
		"AI_AGENT=crush",
	}
}

// Logger interface for optional logging
type Logger interface {
	InfoPersist(msg string, keysAndValues ...any)
}

// noopLogger is a logger that does nothing
type noopLogger struct{}

func (noopLogger) InfoPersist(msg string, keysAndValues ...any) {}

// BlockFunc is a function that determines if a command should be blocked
type BlockFunc func(args []string) bool

// Shell provides cross-platform shell execution with optional state persistence
type Shell struct {
	env        []string
	cwd        string
	mu         sync.Mutex
	logger     Logger
	blockFuncs []BlockFunc
	coreutils  CoreutilsMode
	hardenGit  bool
}

// Options for creating a new shell
type Options struct {
	WorkingDir string
	Env        []string
	Logger     Logger
	BlockFuncs []BlockFunc
	// Coreutils selects how core utilities execute. The zero value runs
	// Turtle, used where no workspace configuration is available.
	Coreutils CoreutilsMode
	// HardenGit forces the git config overrides Crush applies to commands
	// run without the user's approval, so a repository's own config cannot
	// make git run a program. Set it only for such commands: it also
	// switches off hooks, which approved commands such as `git commit`
	// should keep.
	HardenGit bool
}

// NewShell creates a new shell instance with the given options
func NewShell(opts *Options) *Shell {
	if opts == nil {
		opts = &Options{}
	}

	cwd := opts.WorkingDir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}

	env := opts.Env
	if env == nil {
		env = os.Environ()
	}

	// Strip herdr pane-ownership vars so subprocesses (including test
	// binaries and nested crush instances) can't attach to or release
	// the parent pane's agent authority.
	env = withoutHerdrEnv(env)

	// Allow tools to detect execution by Crush.
	env = append(env, CrushEnvMarkers()...)

	logger := opts.Logger
	if logger == nil {
		logger = noopLogger{}
	}

	return &Shell{
		cwd:        cwd,
		env:        env,
		logger:     logger,
		blockFuncs: opts.BlockFuncs,
		coreutils:  opts.Coreutils,
		hardenGit:  opts.HardenGit,
	}
}

// Exec executes a command in the shell
func (s *Shell) Exec(ctx context.Context, command string) (string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.exec(ctx, command)
}

// ExecStream executes a command in the shell with streaming output to provided writers
func (s *Shell) ExecStream(ctx context.Context, command string, stdout, stderr io.Writer) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.execStream(ctx, command, stdout, stderr)
}

// GetWorkingDir returns the current working directory
func (s *Shell) GetWorkingDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cwd
}

// SetWorkingDir sets the working directory
func (s *Shell) SetWorkingDir(dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Verify the directory exists
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("directory does not exist: %w", err)
	}

	s.cwd = dir
	return nil
}

// GetEnv returns a copy of the environment variables
func (s *Shell) GetEnv() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	env := make([]string, len(s.env))
	copy(env, s.env)
	return env
}

// SetEnv sets an environment variable
func (s *Shell) SetEnv(key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Update or add the environment variable
	keyPrefix := key + "="
	for i, env := range s.env {
		if strings.HasPrefix(env, keyPrefix) {
			s.env[i] = keyPrefix + value
			return
		}
	}
	s.env = append(s.env, keyPrefix+value)
}

// SetBlockFuncs sets the command block functions for the shell
func (s *Shell) SetBlockFuncs(blockFuncs []BlockFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blockFuncs = blockFuncs
}

// CommandsBlocker creates a BlockFunc that blocks a command by name,
// regardless of any leading path (so "/bin/curl" is blocked the same as
// "curl").
func CommandsBlocker(cmds []string) BlockFunc {
	bannedSet := make(map[string]struct{}, len(cmds))
	for _, cmd := range cmds {
		bannedSet[normalizeCommand(cmd)] = struct{}{}
	}

	// `nice curl` runs curl, so the command behind any wrappers is judged.
	return innermost(func(args []string) bool {
		_, ok := bannedSet[normalizeCommand(args[0])]
		return ok
	})
}

// OpaqueWrapperBlocker blocks a wrapper that hides the command it runs, such
// as `env -S 'curl x'` or `nice -5 curl`, or changes where its name is looked
// up, such as `env -i git`, since no other check can vouch for it.
func OpaqueWrapperBlocker() BlockFunc {
	return func(args []string) bool {
		_, opaque, _ := ResolveArgv(args)
		return opaque
	}
}

// Approve lifts blockFuncs for exactly what check showed a user, so an
// approved command runs while the rest of the block list stays on. Each
// named command in check.Names passes whichever rule names it; each opaque
// wrapper argv in check.Wrappers passes whichever rule flagged it, the
// opaque rule or a name rule on the wrapper itself. Anything else, such as a
// command only a glob or a variable reveals at run time, is still refused.
func Approve(blockFuncs []BlockFunc, check CommandCheck) []BlockFunc {
	if len(check.Names) == 0 && len(check.Wrappers) == 0 {
		return blockFuncs
	}
	out := make([]BlockFunc, len(blockFuncs))
	for i, blockFunc := range blockFuncs {
		out[i] = func(args []string) bool {
			if !blockFunc(args) || slices.ContainsFunc(check.Wrappers, func(a []string) bool { return slices.Equal(a, args) }) {
				return false
			}
			name, hidden := blockedName(args, blockFunc)
			return hidden || !slices.Contains(check.Names, name)
		}
	}
	return out
}

// innermost lifts a check on one command into a BlockFunc that judges the
// command an argv runs behind any wrappers.
func innermost(match func(args []string) bool) BlockFunc {
	return func(args []string) bool {
		inner, _, _ := ResolveArgv(args)
		return len(inner) > 0 && match(inner)
	}
}

// Rule blocks a single command invocation. It matches when the command name
// (with any leading path stripped) equals Command, the leading positional
// arguments match Args in order, and every flag in Flags is present.
type Rule struct {
	// Command is the command name to match, without a path, e.g. "npm".
	Command string
	// Args are the required leading positional arguments, e.g. ["install"].
	Args []string
	// Flags are flags that must all be present for the rule to match, e.g.
	// ["--global"]. Clustered short flags are matched too, so a rule naming
	// "-S" matches "pacman -Syu".
	Flags []string
}

// Match reports whether the given expanded argument list is blocked by the
// rule. The command behind any wrappers is judged, so a rule about
// `npm install -g` catches `nice npm install -g` too.
func (r Rule) Match(args []string) bool {
	return innermost(r.matchLayer)(args)
}

func (r Rule) matchLayer(args []string) bool {
	if normalizeCommand(args[0]) != normalizeCommand(r.Command) {
		return false
	}

	pos, flags := splitArgsFlags(args[1:])
	if len(pos) < len(r.Args) || !slices.Equal(pos[:len(r.Args)], r.Args) {
		return false
	}
	return slice.IsSubset(r.Flags, flags)
}

// ArgumentsBlocker creates a BlockFunc that blocks a specific subcommand
// invocation. It is a thin adapter over [Rule].
func ArgumentsBlocker(cmd string, args []string, flags []string) BlockFunc {
	return Rule{Command: cmd, Args: args, Flags: flags}.Match
}

// normalizeCommand reduces a command word to a bare command name for matching:
// it strips any directory prefix and a Windows executable extension, so
// "/usr/bin/rm", "rm.exe" and "RM.EXE" all normalize to "rm".
//
// Matching folds case everywhere. Windows and macOS both resolve command
// names case-insensitively, so on those platforms `SUDO` runs the very same
// binary as `sudo` and a case-sensitive list simply misses it. Linux can tell
// the two apart, but a machine carrying a `CURL` that is genuinely a
// different program from `curl` is not a real scenario, and folding there too
// costs at most one unnecessary prompt. Not folding costs a silent bypass.
func normalizeCommand(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		// filepath.Base("") is ".", which would be a command name nobody
		// meant and which matches a real directory reference.
		return ""
	}
	cmd = strings.ToLower(filepath.Base(filepath.FromSlash(cmd)))
	for _, ext := range []string{".exe", ".bat", ".cmd"} {
		if len(cmd) > len(ext) && cmd[len(cmd)-len(ext):] == ext {
			return cmd[:len(cmd)-len(ext)]
		}
	}
	return cmd
}

// NormalizeCommandName reduces a command name to the form the block list
// matches on. Configuration goes through this too, so an entry written
// "/usr/bin/CURL " lines up with the "curl" the list already holds instead of
// quietly matching nothing.
func NormalizeCommandName(cmd string) string {
	return normalizeCommand(cmd)
}

// splitArgsFlags separates positional arguments from flags. It understands the
// "--" end-of-options marker, "--flag=value" (matched as "--flag"), and
// clustered short flags ("-Syu" also yields "-S", "-y", "-u") so that rules
// naming a single short flag still match it inside a cluster.
func splitArgsFlags(parts []string) (args []string, flags []string) {
	args = make([]string, 0, len(parts))
	flags = make([]string, 0, len(parts))
	endOfFlags := false
	for _, part := range parts {
		if endOfFlags || part == "-" || !strings.HasPrefix(part, "-") {
			args = append(args, part)
			continue
		}
		if part == "--" {
			endOfFlags = true
			continue
		}
		name := part
		if before, _, ok := strings.Cut(part, "="); ok {
			name = before
		}
		flags = append(flags, name)
		// Expand clustered short flags (e.g. "-Syu"). Long ("--") flags and
		// single-character shorts need no expansion.
		if !strings.HasPrefix(name, "--") && len(name) > 2 {
			for _, c := range name[1:] {
				flags = append(flags, "-"+string(c))
			}
		}
	}
	return args, flags
}

// IsCommandBlocked reports whether a command string would likely be blocked
// by the given block functions. See [BlockedCommandReason] for the details.
func IsCommandBlocked(command string, blockFuncs []BlockFunc) bool {
	return BlockedCommandReason(command, blockFuncs) != ""
}

// CommandCheck is the verdict of the static command check.
//
// Reason and Matched answer different questions, and conflating them is the
// mistake this type exists to prevent. Reason says "there is something here
// worth warning about", which covers both a command on the deny list and a
// command nobody could analyse. Matched says specifically "a named command on
// the deny list was recognised", which is the only case where a user can be
// shown what they are approving and meaningfully approve it. Treating an
// unanalysable command as though it had been approved lets an unrelated
// $(date) anywhere on the line waive the run-time checks for everything else
// on it.
type CommandCheck struct {
	// Matched reports that a command was recognised on the deny list by
	// name, or as an opaque wrapper. Reason then names it.
	Matched bool
	// Reason is a short human-readable explanation, or empty when nothing
	// looked wrong.
	Reason string
	// Names lists every command on the line that matched the deny list by
	// name, in order. Approving the command approves exactly these names;
	// see [Approve].
	Names []string
	// Hidden reports that the match is a wrapper hiding its command, and
	// that no command on the line matched by name.
	Hidden bool
	// Wrappers lists every opaque wrapper argv on the line, as expanded
	// statically. Approving the command approves exactly these argvs.
	Wrappers [][]string
	// wrapperReason explains the first of Wrappers.
	wrapperReason string
}

// Dangerous reports whether the check found anything worth warning about.
func (c CommandCheck) Dangerous() bool { return c.Reason != "" }

// Blocked is the sentence the runtime block reports for a match, such as
// "curl is a dangerous command".
func (c CommandCheck) Blocked() string {
	if len(c.Names) == 0 {
		if c.Hidden {
			return c.Reason
		}
		return blockSentence(c.Reason, false)
	}
	sentence := blockSentence(c.Names[0], false)
	if len(c.Names) > 1 {
		sentence = strings.Join(c.Names, ", ") + " are dangerous commands"
	}
	if c.wrapperReason != "" {
		sentence += "; " + c.wrapperReason
	}
	return sentence
}

// CheckCommand statically inspects a command string for anything dangerous.
//
// It is used to warn about dangerous commands before they run and to gate
// auto-approval. Each command in the script is expanded to fields the way the
// shell would (quotes are removed, word parts joined, globbing disabled), but
// nothing is executed: a command substitution or any other expansion that
// would require running a command is treated as dangerous rather than
// resolved. A command name that is itself built from an expansion
// ("$CMD example.com") is dangerous for the same reason: what it resolves to
// is unknowable until it runs. Unparseable input is likewise treated as
// dangerous. This fails safe, but it cannot see the results of runtime
// expansion, so it is a conservative approximation of the authoritative
// blockHandler check.
func CheckCommand(command string, blockFuncs []BlockFunc) CommandCheck {
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		// If we can't parse it, consider it potentially dangerous.
		// A command the shell cannot parse will not run either way: Run
		// and execCommon refuse it with a parse error of their own. Warning
		// about danger here would dress a typo up as a threat.
		return CommandCheck{}
	}

	// Empty environment, nil CmdSubst, and erroring ProcSubst: variables
	// resolve to empty and command/process substitutions error out instead
	// of executing. The ProcSubst handler is required: mvdan.cc/sh calls
	// cfg.ProcSubst directly without a nil guard (unlike CmdSubst), so any
	// command containing <(...) or >(...) would otherwise panic with a nil
	// function call.
	cfg := &expand.Config{
		Env: expand.FuncEnviron(func(string) string { return "" }),
		ProcSubst: func(*syntax.ProcSubst) (string, error) {
			return "", errors.New("process substitution requires execution")
		},
	}

	// Every node is visited: a named match anywhere on the line outranks an
	// opaque wrapper, which outranks a vaguer finding, and a substitution
	// that cannot be expanded is still searched, so `echo "$(curl x)"`
	// reports curl. Each finding is recorded so approving the command can
	// waive exactly what the user was shown.
	var result CommandCheck
	var vague string
	syntax.Walk(file, func(node syntax.Node) bool {
		switch node := node.(type) {
		case *syntax.CallExpr:
			if len(node.Args) == 0 {
				return true
			}
			if isDynamicWord(node.Args[0]) {
				vague = cmp.Or(vague, "expansion in command name")
				return true
			}
			args, err := expand.Fields(cfg, node.Args...)
			if err != nil {
				// A substitution or expansion we can't resolve without running
				// something. Be conservative and treat it as dangerous.
				vague = cmp.Or(vague, "substitution in arguments")
				return true
			}
			for _, blockFunc := range blockFuncs {
				if !blockFunc(args) {
					continue
				}
				name, hidden := blockedName(args, blockFunc)
				if !hidden {
					if !slices.Contains(result.Names, name) {
						result.Names = append(result.Names, name)
					}
					continue
				}
				result.wrapperReason = cmp.Or(result.wrapperReason, blockSentence(name, true))
				if !slices.ContainsFunc(result.Wrappers, func(a []string) bool { return slices.Equal(a, args) }) {
					result.Wrappers = append(result.Wrappers, args)
				}
			}
			// The script a shell is handed is checked like the line itself.
			if inner, _, _ := ResolveArgv(args); len(inner) > 0 {
				if body, ok := shellBody(inner); ok {
					sub := CheckCommand(body, blockFuncs)
					for _, name := range sub.Names {
						if !slices.Contains(result.Names, name) {
							result.Names = append(result.Names, name)
						}
					}
					for _, wrapper := range sub.Wrappers {
						if !slices.ContainsFunc(result.Wrappers, func(a []string) bool { return slices.Equal(a, wrapper) }) {
							result.Wrappers = append(result.Wrappers, wrapper)
						}
					}
					result.wrapperReason = cmp.Or(result.wrapperReason, sub.wrapperReason)
					if !sub.Matched {
						vague = cmp.Or(vague, sub.Reason)
					}
				}
			}
		case *syntax.Redirect:
			// Process substitutions in redirect position (cmd > >(...),
			// cmd < <(...)) hang off the redirect word rather than a call
			// argument, so expand it too: the ProcSubst handler errors and
			// the command fails closed as dangerous. Plain filenames and
			// variable expansions resolve without error and are ignored.
			if node.Word == nil {
				return true
			}
			if _, err := expand.Fields(cfg, node.Word); err != nil {
				vague = cmp.Or(vague, "process substitution in redirect position")
			}
		}
		return true
	})

	switch {
	case len(result.Names) > 0:
		// A named match is the most specific thing that can be said about
		// the command, and the only finding a user can act on, so it
		// leads. Any opaque wrapper follows, since approving the command
		// approves it too.
		result.Matched = true
		result.Reason = strings.Join(result.Names, ", ")
		if result.wrapperReason != "" {
			result.Reason += "; " + result.wrapperReason
		}
	case len(result.Wrappers) > 0:
		result.Matched = true
		result.Hidden = true
		result.Reason = result.wrapperReason
	default:
		result.Reason = vague
	}
	return result
}

// BlockedCommandReason returns a short human-readable reason why a command
// string would likely be blocked by the given block functions, or an empty
// string if it looks safe. See [CheckCommand] when the distinction between a
// named deny-list match and an unanalysable command matters.
func BlockedCommandReason(command string, blockFuncs []BlockFunc) string {
	return CheckCommand(command, blockFuncs).Reason
}

// isDynamicWord reports whether a word's value depends on runtime state, i.e.
// whether it contains a parameter expansion, a command or process
// substitution, or an arithmetic expansion.
func isDynamicWord(word *syntax.Word) bool {
	dynamic := false
	syntax.Walk(word, func(node syntax.Node) bool {
		switch node.(type) {
		case *syntax.ParamExp, *syntax.CmdSubst, *syntax.ProcSubst, *syntax.ArithmExp:
			dynamic = true
			return false
		}
		return true
	})
	return dynamic
}

// newInterp creates a new interpreter with the current shell state. A nil
// stdin is equivalent to an empty input stream.
func (s *Shell) newInterp(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) (*interp.Runner, error) {
	return newRunner(ctx, &Options{
		WorkingDir: s.cwd,
		Env:        s.env,
		BlockFuncs: s.blockFuncs,
		Coreutils:  s.coreutils,
		HardenGit:  s.hardenGit,
	}, stdin, stdout, stderr)
}

// updateShellFromRunner updates the shell from the interpreter after execution.
func (s *Shell) updateShellFromRunner(runner *interp.Runner) {
	s.cwd = runner.Dir
	s.env = s.env[:0]
	for name, vr := range runner.Vars {
		if vr.Exported {
			s.env = append(s.env, name+"="+vr.Str)
		}
	}
}

// execCommon is the shared implementation for executing commands
func (s *Shell) execCommon(ctx context.Context, command string, stdout, stderr io.Writer) (err error) {
	// Let the pinentry watcher poll at full rate for the lifetime of the
	// command so a gpg-agent passphrase prompt gets the terminal quickly.
	defer pinentry.TrackCommand()()

	var runner *interp.Runner
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("command execution panic: %v", r)
		}
		if runner != nil {
			s.updateShellFromRunner(runner)
		}
		s.logger.InfoPersist("command finished", "command", command, "err", err)
	}()

	line, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return fmt.Errorf("could not parse command: %w", err)
	}

	runner, err = s.newInterp(ctx, nil, stdout, stderr)
	if err != nil {
		return fmt.Errorf("could not run command: %w", err)
	}

	return runStoppingJobs(ctx, runner, line)
}

// exec executes commands using a cross-platform shell interpreter.
func (s *Shell) exec(ctx context.Context, command string) (string, string, error) {
	stdout, stderr := newCappedBuffer(maxKeptOutput), newCappedBuffer(maxKeptOutput)
	err := s.execCommon(ctx, command, stdout, stderr)
	return stdout.String(), stderr.String(), err
}

// execStream executes commands using POSIX shell emulation with streaming output
func (s *Shell) execStream(ctx context.Context, command string, stdout, stderr io.Writer) error {
	return s.execCommon(ctx, command, stdout, stderr)
}

// IsInterrupt checks if an error is due to interruption
func IsInterrupt(err error) bool {
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

// ExitCode extracts the exit code from an error
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if exitErr, ok := errors.AsType[interp.ExitStatus](err); ok {
		return int(exitErr)
	}
	return 1
}

// Describe says how a finished command ended, or "" when it succeeded.
func Describe(err error) string {
	if err == nil {
		return ""
	}
	if IsInterrupt(err) {
		return "Command was aborted before completion"
	}
	if status, ok := errors.AsType[interp.ExitStatus](err); ok {
		if status == 0 {
			return ""
		}
		return fmt.Sprintf("Exit code %d", status)
	}
	return "Error: " + err.Error()
}

// ContainsCommandChaining reports whether command does anything beyond
// running a single simple command with redirections: pipelines, `&&`/`||`,
// `;`, backgrounding, subshells, and command or process substitution all
// count.
//
// Callers use it to decide whether a command is simple enough for its leading
// words to be matched against a safe-command list. Matching a prefix is only
// meaningful when the prefix is the whole command, so anything that can smuggle
// a second command past the prefix has to report true.
//
// Redirection alone (`ls > out`, `ls &> /dev/null`) is not chaining: it changes
// where output goes, not which commands run.
//
// Unparseable input reports true: if we cannot tell what the command does, we
// do not get to call it simple. Note this differs from [CheckCommand], which
// reports nothing for unparseable input, because that answers a different
// question — such a command never runs, so there is no danger to name.
func ContainsCommandChaining(command string) bool {
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return true
	}
	if len(file.Stmts) == 0 {
		return false
	}
	if len(file.Stmts) > 1 {
		return true
	}

	stmt := file.Stmts[0]
	// `ls &` backgrounds ls and lets whatever follows run on its own; the
	// parser reports it as one statement, so check the flag directly.
	if stmt.Background || stmt.Negated {
		return true
	}
	// Anything that is not a plain call (pipelines, `&&`, subshells, blocks,
	// loops, conditionals, function definitions) can run more than one thing.
	if _, ok := stmt.Cmd.(*syntax.CallExpr); !ok {
		return true
	}

	// A substitution anywhere in the arguments or redirections runs a command
	// whose text we cannot see.
	chained := false
	syntax.Walk(stmt, func(node syntax.Node) bool {
		switch node.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst:
			chained = true
			return false
		}
		return !chained
	})
	return chained
}

// StartsUnwaitedJobs reports whether command starts a job with & that it
// does not wait for. Such a job is stopped when the command returns, so it
// cannot do what was meant. It parses rather than matching text, so &&,
// |&, &>, 2>&1 and a quoted or heredoc & are not jobs. A command that does
// not parse never runs, so it reports false and is left to fail on its own.
func StartsUnwaitedJobs(command string) bool {
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return false
	}
	// A job counts as waited only if a later plain `wait` statement runs in
	// the same shell; subshells, pipeline elements and & jobs are not.
	type frame struct {
		node    syntax.Node
		pending bool
	}
	stack := []frame{{}}
	var lost bool
	syntax.Walk(file, func(node syntax.Node) bool {
		if node != nil {
			stack = append(stack, frame{node: node})
			return true
		}
		done := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		parent := &stack[len(stack)-1]
		stmt, _ := done.node.(*syntax.Stmt)
		switch done.node.(type) {
		case *syntax.Subshell, *syntax.CmdSubst, *syntax.ProcSubst:
			lost = lost || done.pending
			return true
		}
		// A job's own jobs, and a pipeline element's, run in a subshell.
		if stmt != nil && (stmt.Background || isPipeElem(parent.node)) {
			lost = lost || done.pending
			done.pending = false
		}
		switch {
		case stmt != nil && stmt.Background:
			parent.pending = true
		case stmt != nil && isWait(stmt):
			parent.pending = false
		case done.pending:
			parent.pending = true
		}
		return true
	})
	return lost || stack[0].pending
}

// isPipeElem reports whether parent runs its statements as pipeline elements.
func isPipeElem(parent syntax.Node) bool {
	b, ok := parent.(*syntax.BinaryCmd)
	return ok && (b.Op == syntax.Pipe || b.Op == syntax.PipeAll)
}

// isWait reports whether stmt runs the wait builtin.
func isWait(stmt *syntax.Stmt) bool {
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	return ok && len(call.Args) > 0 && call.Args[0].Lit() == "wait"
}

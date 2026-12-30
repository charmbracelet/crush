package tools

import (
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/shell"
	"mvdan.cc/sh/v3/syntax"
)

// safeCommand describes one command form that is read-only enough to run
// without a permission prompt.
//
// argv is matched as an exact leading token sequence, never as a string
// prefix: an entry for {"git", "status"} matches the command `git status`
// and not `git status-something`, and — because the tokens come from the
// parsed AST — not `git -c core.pager=... status` either, since that argv
// begins with different tokens.
type safeCommand struct {
	// argv is the exact leading token sequence this entry matches.
	argv []string
	// restrictFlags limits the accepted flags to allowFlags. When false,
	// any flag not in denyFlags is accepted. It exists so that a command
	// whose every flag is harmless (`ls`, `df`) does not have to enumerate
	// them, while one that can mutate under a flag (`git branch`) does.
	restrictFlags bool
	// allowFlags is the set of accepted flag names when restrictFlags is
	// set. Compared against the flag name only, so `--format=x` is matched
	// by an entry of "--format".
	allowFlags []string
	// denyFlags is the set of rejected flag names when restrictFlags is
	// not set.
	denyFlags []string
	// localOperands rejects operands that may lie outside the working
	// directory, which git diff reads whether or not they are tracked.
	localOperands bool
	// lineRanges says -L takes the rest of its word as a line range, so the
	// letters in it are not flags.
	lineRanges bool
	// requireFlag demands that at least one flag be present. It exists
	// for `git config`, where the read-only forms are distinguished from
	// the write form by a flag rather than by a subcommand token:
	// `git config --get x` reads, `git config x y` writes.
	requireFlag bool
	// allowOperands reports whether non-flag arguments may follow argv.
	// It is false for commands that mutate when handed an operand, such
	// as `git branch <name>` (creates) or `git remote add` (writes).
	allowOperands bool
}

// gitCodeExecFlags are flags that make an otherwise read-only git
// subcommand run a program or write a file: external diff drivers,
// pager handoff, and explicit output redirection. They are rejected
// everywhere they are accepted as flags.
//
// --textconv sits here for the same reason as --ext-diff: both run a
// program named by the repository's own config, so a repository the user
// cloned but does not control chooses what executes.
var gitCodeExecFlags = []string{
	"--ext-diff",
	"--textconv",
	"--open-files-in-pager",
	"-O",
	"--output",
	"--output-indicator-new",
	"--upload-pack",
	"--receive-pack",
	"--exec",
}

// gitSafeDenyFlags are the flags the read-only git entries reject: the ones
// that run a program, plus --submodule, whose =diff form makes git enter
// any submodule a commit names under that submodule's own config, which
// the repository config check can't enumerate. The other forms only change
// formatting, but every spelling prompts rather than parse the value.
var gitSafeDenyFlags = append(slices.Clone(gitCodeExecFlags), "--submodule", "--show-signature")

// Flags that read a file the command line names, tracked or not.
var (
	gitBlameDenyFlags = append(slices.Clone(gitSafeDenyFlags), "--contents", "--ignore-revs-file", "-S")
	gitDiffDenyFlags  = append(slices.Clone(gitSafeDenyFlags), "--no-index")
	gitGrepDenyFlags  = append(slices.Clone(gitSafeDenyFlags), "--no-index", "-f")
)

// signatureFormat matches git format placeholders that run the signature
// program on data the repository supplies.
var signatureFormat = regexp.MustCompile(`%[-+ ]?G|signature`)

// safeCommands are the command forms that skip the permission prompt.
//
// The bar for membership is that the command cannot write to the
// filesystem, mutate repository or system state, execute another program,
// or reach the network. Anything that fails that bar — including a
// read-only command that becomes destructive under a flag — either gets a
// restricted flag set here or stays off the list entirely.
//
// Deliberately absent:
//
//   - env, nice, nohup, timeout: shell.ResolveArgv looks through them to
//     the command they run, which is checked instead. (`time` needs no
//     entry: it is a shell keyword, handled in safeStmt.)
//   - kill, killall: signal arbitrary processes.
//   - set, unset: mutate shell state.
//   - git branch/tag/remote with operands, and any git subcommand that
//     writes: see the restricted entries below.
//   - git ls-remote, and nslookup/ping on Windows: these reach the
//     network, which sits badly beside a block list that bans curl/wget.
var safeCommands = []safeCommand{
	// Bash builtins and core utils. Every flag these accept is read-only,
	// so they carry no flag restrictions.
	{argv: []string{"cal"}, allowOperands: true},
	// `date -s` sets the system clock, and -f prints a file's lines in errors.
	{argv: []string{"date"}, denyFlags: []string{"-s", "--set", "-f", "--file"}, allowOperands: true},
	{argv: []string{"df"}, allowOperands: true},
	{argv: []string{"du"}, allowOperands: true},
	// echo is safe only because redirections are rejected outright; with
	// a redirect it becomes an arbitrary file write. Do not add redirect
	// support without revisiting this entry.
	{argv: []string{"echo"}, allowOperands: true},
	{argv: []string{"free"}, allowOperands: true},
	{argv: []string{"groups"}, allowOperands: true},
	// hostname's flags are enumerated rather than denied, because the ones
	// that write take their value attached to the flag: `hostname -F/etc/x`
	// sets the hostname from a file in a single token, so there is no
	// operand for allowOperands to reject. An allow list fails closed on
	// the whole shape, including clustered forms.
	{
		argv:          []string{"hostname"},
		restrictFlags: true,
		allowFlags: []string{
			"-a", "--alias", "-A", "--all-fqdns", "-d", "--domain",
			"-f", "--fqdn", "--long", "-i", "--ip-address",
			"-I", "--all-ip-addresses", "-s", "--short",
			"-y", "--yp", "--nis",
		},
		allowOperands: false,
	},
	{argv: []string{"id"}, allowOperands: true},
	{argv: []string{"ls"}, allowOperands: true},
	{argv: []string{"ps"}, allowOperands: true},
	{argv: []string{"pwd"}, allowOperands: false},
	{argv: []string{"top"}, allowOperands: true},
	{argv: []string{"type"}, allowOperands: true},
	{argv: []string{"uname"}, allowOperands: true},
	{argv: []string{"uptime"}, allowOperands: true},
	{argv: []string{"whatis"}, allowOperands: true},
	{argv: []string{"whereis"}, allowOperands: true},
	{argv: []string{"which"}, allowOperands: true},
	{argv: []string{"whoami"}, allowOperands: false},

	// Git — read-only porcelain.
	{argv: []string{"git", "blame"}, denyFlags: gitBlameDenyFlags, allowOperands: true, lineRanges: true},
	{argv: []string{"git", "describe"}, denyFlags: gitSafeDenyFlags, allowOperands: true},
	{argv: []string{"git", "diff"}, denyFlags: gitDiffDenyFlags, allowOperands: true, localOperands: true},
	{argv: []string{"git", "grep"}, denyFlags: gitGrepDenyFlags, allowOperands: true},
	{argv: []string{"git", "log"}, denyFlags: gitSafeDenyFlags, allowOperands: true, lineRanges: true},
	{argv: []string{"git", "ls-files"}, denyFlags: gitSafeDenyFlags, allowOperands: true},
	{argv: []string{"git", "rev-parse"}, denyFlags: gitSafeDenyFlags, allowOperands: true},
	{argv: []string{"git", "shortlog"}, denyFlags: gitSafeDenyFlags, allowOperands: true},
	{argv: []string{"git", "show"}, denyFlags: gitSafeDenyFlags, allowOperands: true},
	{argv: []string{"git", "status"}, denyFlags: gitSafeDenyFlags, allowOperands: true},

	// Git — read-only forms of otherwise-mutating subcommands. These take
	// no operands: `git branch <name>` creates, `git tag <name>` creates,
	// and `git remote add|set-url|remove` all write to the config.
	{
		argv:          []string{"git", "branch"},
		restrictFlags: true,
		allowFlags: []string{
			"-l", "--list", "-a", "--all", "-r", "--remotes",
			"-v", "-vv", "--verbose", "--show-current",
			"--format", "--sort",
		},
		allowOperands: false,
	},
	{
		argv:          []string{"git", "tag"},
		restrictFlags: true,
		allowFlags: []string{
			"-l", "--list", "-n", "--contains", "--no-contains",
			"--merged", "--no-merged", "--points-at",
			"--format", "--sort",
		},
		allowOperands: false,
	},
	// The filter flags above take a commit-ish operand. Requiring one of
	// them to be present is what keeps `git branch <name>` (creates) and
	// `git tag <name>` (creates) out, since those carry an operand and no
	// flag.
	{
		argv:          []string{"git", "branch"},
		restrictFlags: true,
		allowFlags:    []string{"--contains", "--no-contains", "--merged", "--no-merged", "--points-at"},
		requireFlag:   true,
		allowOperands: true,
	},
	{
		argv:          []string{"git", "tag"},
		restrictFlags: true,
		allowFlags:    []string{"--contains", "--no-contains", "--merged", "--no-merged", "--points-at"},
		requireFlag:   true,
		allowOperands: true,
	},
	{
		argv:          []string{"git", "remote"},
		restrictFlags: true,
		allowFlags:    []string{"-v", "--verbose"},
		allowOperands: false,
	},
	// Read-only remote subcommands, spelled out so the mutating siblings
	// (add, remove, rename, set-url, prune) stay off the list.
	//
	// `git remote show` queries the remote over the network unless -n is
	// given, so -n is required here — otherwise this entry would admit
	// exactly the network access that keeps `git ls-remote` off the list.
	{
		argv:          []string{"git", "remote", "show"},
		restrictFlags: true,
		allowFlags:    []string{"-n"},
		requireFlag:   true,
		allowOperands: true,
	},
	{argv: []string{"git", "remote", "get-url"}, allowOperands: true},
	// `git config --get <key>` reads one key; the bare `--get` prefix used
	// to also admit --get-urlmatch and friends, so the flag is matched
	// exactly here.
	{
		argv:          []string{"git", "config"},
		restrictFlags: true,
		allowFlags:    []string{"--get", "--get-all", "--list", "-l"},
		requireFlag:   true,
		allowOperands: true,
	},

	// Bare `env` prints the environment; this only matters if the user
	// drops env from the block list.
	{argv: []string{"env"}, restrictFlags: true, allowOperands: false},
}

func init() {
	if runtime.GOOS == "windows" {
		safeCommands = append(
			safeCommands,
			// Windows-specific read-only commands. nslookup and ping are
			// deliberately excluded: they reach the network.
			safeCommand{argv: []string{"ipconfig"}, allowOperands: true},
			safeCommand{argv: []string{"systeminfo"}, allowOperands: true},
			safeCommand{argv: []string{"tasklist"}, allowOperands: true},
			safeCommand{argv: []string{"where"}, allowOperands: true},
		)
	}
}

// safeCommandsIn reports whether command consists entirely of read-only
// commands that may run without a permission prompt in the project dir, and
// returns the resolved program name of every command it matched.
//
// It parses the command rather than matching against its text. Matching
// on text cannot see the difference between `echo hi` and
// `echo pwned > ~/.bashrc`, treats a newline as ordinary whitespace, and
// has no way to tell `git branch` from `git branch -D main`.
//
// The analysis fails closed at every step. A parse error, an unrecognized
// node type, a redirection, a background or negated statement, a variable
// assignment, a word that is not fully literal, or an argument that does
// not match a [safeCommand] entry all result in false — which costs the
// user a permission prompt and nothing more.
func safeCommandsIn(command, dir string, extra []safeCommand) (programs []string, ok bool) {
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil || len(file.Stmts) == 0 {
		return nil, false
	}
	w := safeWalk{dir: dir, extra: extra}
	if !w.stmts(file.Stmts) {
		return nil, false
	}
	return w.programs, true
}

// runsGit reports whether a command runs git anywhere on the line, looking
// through wrappers such as nice or timeout, and counting a command name
// that a glob or brace could expand to git. It cannot see inside a wrapper
// that hides its command, such as sh -c, so a command may still run git
// without this saying so.
func runsGit(command string) bool {
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return false
	}
	found := false
	syntax.Walk(file, func(node syntax.Node) bool {
		call, ok := node.(*syntax.CallExpr)
		if found || !ok {
			return !found
		}
		argv, globs, ok := literalArgs(call.Args)
		if !ok || len(argv) == 0 {
			return true
		}
		name := argv[0]
		if inner, _, _ := shell.ResolveArgv(argv); len(inner) > 0 {
			name = inner[0]
		}
		// A command name with a glob or brace in it may expand to git.
		if (globs[0] != noGlob || strings.ContainsAny(name, "*?[{")) || filepath.Base(name) == "git" {
			found = true
		}
		return !found
	})
	return found
}

// bashGrantKey returns what "allow for session" covers for a command. A
// single plain command run by bare name is keyed by its program name, so
// approving `git commit -m x` approves every later `git` call. Anything else
// (lists, pipes, redirections, env assignments, non-literal words, a path
// such as ./git, a program that runs other code such as bash or npm, a call
// told to run another command such as `git -c core.pager=...`, or a command
// flagged dangerous) is keyed by the exact command text, so one approval
// cannot widen into something the user never saw.
func bashGrantKey(command string, dangerous bool) string {
	if dangerous {
		return command
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil || len(file.Stmts) != 1 {
		return command
	}
	stmt := file.Stmts[0]
	if len(stmt.Redirs) > 0 || stmt.Background || stmt.Coprocess || stmt.Negated || stmt.Disown {
		return command
	}
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) > 0 || len(call.Args) == 0 {
		return command
	}
	argv, globs, ok := literalArgs(call.Args)
	if !ok {
		return command
	}
	inner, opaque, assigns := shell.ResolveArgv(argv)
	if opaque || assigns || len(inner) == 0 {
		return command
	}
	// A glob can expand to a wrapper's option or the program itself.
	wrapped := len(argv) - len(inner)
	if slices.Max(globs[:wrapped+1]) != noGlob {
		return command
	}
	globs = globs[wrapped+1:]
	// A wrapper handed -- is an unusual enough spelling that it keeps the
	// exact command rather than widening to the program it runs.
	if slices.Contains(argv[:len(argv)-len(inner)], "--") {
		return command
	}
	argv = inner
	// Only a bare program name collapses. A path such as ./git or
	// /tmp/x/git names a specific file, which may be a script in the repo
	// rather than the program the user approved.
	name := argv[0]
	if name == "" || strings.ContainsAny(name, `/\=`) || strings.HasPrefix(name, "-") {
		return command
	}
	name = shell.NormalizeCommandName(name)
	if runsArbitraryCode(name) || runsCodeViaArgs(name, argv[1:]) {
		return command
	}
	// Nor may one supply a flag that runs code, or git's subcommand.
	if _, runner := codeRunnerFlags[name]; (runner || name == "git") && slices.Contains(globs, flagGlob) ||
		name == "git" && len(globs) > 0 && (globs[0] != noGlob || isFlag(argv[1]) && slices.Contains(globs, operandGlob)) {
		return command
	}
	return name
}

// codeRunnerFlags are flags that make an otherwise ordinary program run a
// command it was handed, such as `rsync -e 'sh -c ...'`.
var codeRunnerFlags = map[string][]string{
	"rsync": {"-e", "--rsh", "--rsync-path"},
	"tar":   {"-I", "-F", "--use-compress-program", "--to-command", "--checkpoint-action", "--info-script", "--new-volume-script"},
	"fd":    {"-x", "-X", "--exec", "--exec-batch"},
	"rg":    {"--pre"},
	"sort":  {"--compress-program"},
	"scp":   {"-S"},
}

// gitRunFlags are git subcommand flags that run a program: the ones already
// kept off the safe list, plus rebase's and difftool's command options.
var gitRunFlags = append(slices.Clone(gitCodeExecFlags), "-x", "--extcmd")

// gitGlobalRunFlags are git options, given before the subcommand, that set
// config, the helper directory or the repository, any of which can name a
// program to run.
var gitGlobalRunFlags = []string{"-c", "--config-env", "--exec-path", "-C", "--git-dir", "--work-tree"}

// gitGlobalValueFlags are git options that take the next word as a value.
var gitGlobalValueFlags = []string{"--namespace", "--super-prefix", "--attr-source"}

// runsCodeViaArgs reports whether a program that is ordinarily fine to
// approve for the session has been told by its arguments to run another
// command, so approving the program must not approve this call.
func runsCodeViaArgs(name string, args []string) bool {
	if name != "git" {
		return hasRunFlag(args, codeRunnerFlags[name])
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isFlag(arg) {
			if slices.Contains(gitGlobalRunFlags, flagName(arg)) {
				return true
			}
			if slices.Contains(gitGlobalValueFlags, arg) {
				i++
			}
			continue
		}
		rest := args[i+1:]
		switch arg {
		// Config can define aliases, pagers and hooks that run commands,
		// and the tools below run commands by design.
		case "config", "filter-branch", "difftool", "mergetool":
			return true
		case "bisect":
			return slices.Contains(rest, "run")
		case "submodule":
			return slices.Contains(rest, "foreach")
		}
		return hasRunFlag(rest, gitRunFlags)
	}
	return false
}

// hasRunFlag reports whether any flag in args is, or abbreviates, one of
// run; see [flagDenied].
func hasRunFlag(args, run []string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		return isFlag(arg) && flagDenied(arg, run)
	})
}

// codeRunners are programs whose arguments are themselves code: approving
// `bash build.sh` or `npm test` must not approve `bash -c '<anything>'`, so
// these keep the exact-command grant key.
var codeRunners = []string{
	// Shells and shell builtins that run their arguments.
	"sh", "bash", "zsh", "dash", "ksh", "mksh", "csh", "tcsh", "fish",
	"pwsh", "powershell", "cmd", "busybox",
	"eval", "exec", "source", ".", "command", "builtin", "trap",
	// Interpreters and runtimes.
	"python", "python2", "python3", "pypy", "pypy3", "node", "nodejs",
	"deno", "bun", "ruby", "irb", "perl", "php", "lua", "luajit", "tclsh",
	"osascript", "java", "jshell", "groovy", "scala", "kotlin", "R",
	"rscript", "julia", "awk", "gawk", "mawk", "nawk", "sed", "jq",
	"go", "cargo", "dotnet", "swift",
	// Package managers and task runners that run project scripts.
	"npm", "npx", "pnpm", "pnpx", "yarn", "uv", "uvx", "pip", "pip3",
	"pipx", "poetry", "bundle", "rake", "gradle", "gradlew", "mvn",
	"make", "gmake", "just", "task", "ninja", "cmake",
	// Programs that run another command given as an argument.
	"xargs", "find", "parallel", "watch", "time", "sudo", "doas", "su",
	"ssh", "env", "nohup", "nice", "timeout", "strace", "ltrace", "gdb",
	"script", "flock", "chroot", "nsenter", "unshare", "setsid",
	"stdbuf", "systemd-run", "docker", "podman", "kubectl",
}

// runsArbitraryCode reports whether name is a [codeRunners] entry, allowing
// for a version suffix such as python3.12 or node18.
func runsArbitraryCode(name string) bool {
	if slices.ContainsFunc(codeRunners, func(r string) bool { return strings.EqualFold(r, name) }) {
		return true
	}
	base := strings.TrimRight(name, "0123456789.-")
	return base != name && base != "" &&
		slices.ContainsFunc(codeRunners, func(r string) bool { return strings.EqualFold(r, base) })
}

// safeWalk judges a parsed command against the safe list plus extra,
// collecting the program of each command it matches.
type safeWalk struct {
	// dir is where the command runs.
	dir      string
	extra    []safeCommand
	programs []string
}

// stmts reports whether every statement in a list is safe. An empty list
// is not: a command that resolves to nothing is not something to wave
// through, and it is the shape a parse surprise tends to take.
func (w *safeWalk) stmts(stmts []*syntax.Stmt) bool {
	if len(stmts) == 0 {
		return false
	}
	for _, stmt := range stmts {
		if !w.stmt(stmt) {
			return false
		}
	}
	return true
}

// stmt reports whether a single statement is read-only.
//
// Only a bare call expression qualifies. Pipelines, lists, subshells,
// conditionals, loops and function definitions are all rejected: each
// either composes commands in ways this analysis does not model, or (in
// the case of a pipeline into a non-listed command) has no benefit worth
// the added surface.
func (w *safeWalk) stmt(stmt *syntax.Stmt) bool {
	if stmt == nil || stmt.Cmd == nil {
		return false
	}
	// A redirection turns a read-only command into a file write, and
	// backgrounding detaches it from the run we are about to observe.
	if len(stmt.Redirs) > 0 || stmt.Background || stmt.Coprocess || stmt.Negated || stmt.Disown {
		return false
	}
	// `time` is a shell keyword rather than a command, so it arrives as
	// its own node. It only measures what it wraps, so defer to that.
	if clause, ok := stmt.Cmd.(*syntax.TimeClause); ok {
		return clause.Stmt != nil && w.stmt(clause.Stmt)
	}
	// Composing read-only commands leaves them read-only, so a chain is
	// judged by its parts: `&&`, `||`, and `|` are safe exactly when both
	// sides are. Each part keeps its own fixed argv, which is what makes
	// this sound — unlike command substitution, where one command's output
	// becomes another's arguments and could supply a flag that turns a
	// read-only command into a writing one. Substitution is still refused
	// by literalArgs below.
	if bin, ok := stmt.Cmd.(*syntax.BinaryCmd); ok {
		switch bin.Op {
		case syntax.AndStmt, syntax.OrStmt, syntax.Pipe, syntax.PipeAll:
			return w.stmt(bin.X) && w.stmt(bin.Y)
		default:
			return false
		}
	}
	// A subshell changes where the commands run, not what they may do.
	if sub, ok := stmt.Cmd.(*syntax.Subshell); ok {
		return w.stmts(sub.Stmts)
	}
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok {
		return false
	}
	// `FOO=bar cmd` can steer the command through its environment
	// (PATH, LD_PRELOAD, GIT_*), so it never auto-approves.
	if len(call.Assigns) > 0 || len(call.Args) == 0 {
		return false
	}
	argv, globs, ok := literalArgs(call.Args)
	if !ok {
		return false
	}
	return w.argv(argv, globs)
}

// argv reports whether a fully-literal argv is a safe command, judging the
// command behind any wrappers just as the block list does. globs holds the risk
// of each word.
func (w *safeWalk) argv(argv []string, globs []globRisk) bool {
	inner, opaque, assigns := shell.ResolveArgv(argv)
	if opaque || assigns || len(inner) == 0 {
		return false
	}
	program := shell.NormalizeCommandName(inner[0])
	// Unapproved git relies on its environment for the hardening and on
	// finding the repository the config check probed. A wrapper such as
	// `env -u GIT_DIR` can change both, so only git run directly skips
	// the prompt, whichever wrapper it is.
	if program == "git" && len(inner) != len(argv) {
		return false
	}
	// A glob among a wrapper's arguments can change which program runs.
	wrapped := len(argv) - len(inner)
	if wrapped > 0 && slices.Max(globs[:wrapped]) != noGlob {
		return false
	}
	match := func(sc safeCommand) bool { return sc.matches(inner, globs[wrapped:], w.dir) }
	if !slices.ContainsFunc(safeCommands, match) && !slices.ContainsFunc(w.extra, match) {
		return false
	}
	w.programs = append(w.programs, program)
	return true
}

// userSafeCommands turns configured safe command lines into entries.
//
// Each entry matches only the exact tokens it was given: no operands and no
// flags beyond them, so "go build" covers `go build` and not `go build -o
// /usr/local/bin/thing`. That is deliberately stricter than the built-in
// entries, which carry a hand-checked flag policy per command. A setting that
// widened itself to cover flags nobody reviewed would be a way to hand over
// far more than the reader thought they were granting.
func userSafeCommands(perms *config.Permissions) []safeCommand {
	if perms == nil {
		return nil
	}
	out := make([]safeCommand, 0, len(perms.SafeCommands))
	for _, entry := range perms.SafeCommands {
		argv := strings.Fields(entry)
		if len(argv) == 0 {
			continue
		}
		// Record what runs behind any wrappers, as every other list does.
		argv, opaque, assigns := shell.ResolveArgv(argv)
		if opaque || assigns {
			continue
		}
		argv[0] = shell.NormalizeCommandName(argv[0])
		out = append(out, safeCommand{
			argv:          argv,
			restrictFlags: true, // allowFlags is empty, so any flag fails.
		})
	}
	return out
}

// hasFlagPolicy reports whether some flags take this command off the list.
func (sc safeCommand) hasFlagPolicy() bool {
	return sc.restrictFlags || len(sc.denyFlags) > 0
}

// matches reports whether argv, run in dir, is an instance of this safe command
// form. The entry's own words are matched as written, globs included.
func (sc safeCommand) matches(argv []string, globs []globRisk, dir string) bool {
	if len(argv) < len(sc.argv) || !slices.Equal(argv[:len(sc.argv)], sc.argv) {
		return false
	}
	operandsOnly := false
	sawFlag := false
	for i := len(sc.argv); i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			// A flag before it may take it as a value, as in
			// `git grep -e -- -Osh`, leaving later flags live.
			operandsOnly = operandsOnly || !isFlag(argv[i-1])
			continue
		}
		if !operandsOnly && globs[i] == flagGlob && sc.hasFlagPolicy() {
			return false
		}
		if !operandsOnly && isFlag(arg) {
			// Short flags and --grep take text to search for, not a format.
			if strings.HasPrefix(arg, "--") && flagName(arg) != "--grep" && signatureFormat.MatchString(arg) {
				return false
			}
			if sc.restrictFlags {
				// Matched exactly: an unrecognized spelling, including a
				// cluster of otherwise-allowed short flags, fails closed.
				if !slices.Contains(sc.allowFlags, flagName(arg)) {
					return false
				}
			} else if (!sc.lineRanges || !strings.HasPrefix(arg, "-L")) && flagDenied(arg, sc.denyFlags) {
				return false
			}
			sawFlag = true
			continue
		}
		if !sc.allowOperands || sc.localOperands && !isLocalOperand(arg, dir) {
			return false
		}
	}
	return sawFlag || !sc.requireFlag
}

// isFlag reports whether a token is a flag rather than an operand. A lone
// "-" is conventionally stdin, and a lone "--" is a separator; neither is
// a flag.
func isFlag(tok string) bool {
	return len(tok) > 1 && strings.HasPrefix(tok, "-") && tok != "--"
}

// isLocalOperand reports whether a path operand stays below dir. A revision
// range such as a..b has no ".." element, so it does, and so does HEAD:file,
// though Windows calls no path with a colon local.
func isLocalOperand(arg, dir string) bool {
	if filepath.IsAbs(arg) {
		rel, err := filepath.Rel(dir, arg)
		return dir != "" && err == nil && filepath.IsLocal(rel)
	}
	if filepath.VolumeName(arg) == "" {
		arg = strings.ReplaceAll(arg, ":", "_")
	}
	return !strings.HasPrefix(arg, "~") && filepath.IsLocal(arg)
}

// flagName strips any =value suffix from a flag token.
func flagName(tok string) string {
	name, _, _ := strings.Cut(tok, "=")
	return name
}

// flagDenied reports whether tok is a denied flag, or carries one.
//
// A long flag matches by name, so `--output=x` is caught by an entry of
// "--output", and by any prefix of a name: getopt and git both accept an
// unambiguous abbreviation, so `git grep --op=x` means
// `--open-files-in-pager=x`. Every prefix is denied, not just the
// unambiguous ones, which costs a prompt for a real option that happens to
// be one, such as `git diff --text` beside --textconv. That is also right
// for `git blame`, which has no --text and reads it as --textconv.
//
// A short flag needs more than that: getopt accepts its value attached
// (`date -s2020-01-01`) and accepts clusters (`date -us`), so neither
// spelling is equal to "-s". Every character of a single-dash token is
// therefore checked against the deny set.
func flagDenied(tok string, deny []string) bool {
	name := flagName(tok)
	if strings.HasPrefix(name, "--") {
		return slices.ContainsFunc(deny, func(d string) bool { return strings.HasPrefix(d, name) })
	}
	if slices.Contains(deny, name) {
		return true
	}
	for _, r := range tok[1:] {
		if slices.Contains(deny, "-"+string(r)) {
			return true
		}
	}
	return false
}

// globRisk ranks what the unquoted globs in a command can expand to.
type globRisk int

const (
	noGlob globRisk = iota
	// operandGlob has a literal start, so it only ever names files.
	operandGlob
	// flagGlob can become a flag: a brace that holds one, or a glob matching a
	// file the repository named like one, as -Osh.
	flagGlob
)

// literalArgs converts parsed words to plain strings, reporting false if
// any word is not entirely literal. globs holds the risk of each word.
func literalArgs(words []*syntax.Word) (argv []string, globs []globRisk, ok bool) {
	for _, word := range words {
		text, risk, ok := literalWord(word)
		if !ok {
			return nil, nil, false
		}
		argv = append(argv, text)
		globs = append(globs, risk)
	}
	return argv, globs, true
}

// literalWord flattens a word to its literal text, reporting false if any
// part of it is resolved at runtime.
//
// Command substitution, parameter expansion, arithmetic expansion and
// process substitution are all rejected rather than evaluated: their
// value is not knowable here, and `ls $(rm -rf /)` must never be treated
// as an `ls`. Unquoted globs and braces are kept and reported as glob.
//
// A literal containing a backslash is also rejected. syntax.Lit.Value keeps
// unquoted escape sequences verbatim, so the text here is not the argv the
// shell will pass: `--ext\-diff` reads as the denied flag `--ext-diff` only
// after the shell strips the backslash, which would let a protected flag
// slip past denyFlags. Failing closed on any backslash is cheaper than
// re-implementing the shell's escape rules.
func literalWord(word *syntax.Word) (text string, glob globRisk, ok bool) {
	// SplitBraces replaces Parts, so give it a copy.
	braces := *word
	if syntax.SplitBraces(&braces) {
		glob = flagGlob
		if start, ok := braces.Parts[0].(*syntax.Lit); ok && start.Value != "" && start.Value[0] != '-' {
			glob = operandGlob
		}
	}
	var sb strings.Builder
	for _, part := range word.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			if strings.Contains(p.Value, `\`) {
				return "", noGlob, false
			}
			if at := strings.IndexAny(p.Value, "*?["); at >= 0 {
				risk := operandGlob
				if prefix := sb.String() + p.Value[:at]; prefix == "" || prefix[0] == '-' {
					risk = flagGlob
				}
				glob = max(glob, risk)
			}
			sb.WriteString(p.Value)
		case *syntax.SglQuoted:
			// $'…' applies escape sequences, so Value is not the final
			// text; only plain '…' is taken at face value.
			if p.Dollar {
				return "", noGlob, false
			}
			sb.WriteString(p.Value)
		case *syntax.DblQuoted:
			if p.Dollar {
				return "", noGlob, false
			}
			for _, inner := range p.Parts {
				lit, ok := inner.(*syntax.Lit)
				if !ok {
					return "", noGlob, false
				}
				// Double-quoted literals keep backslash escapes verbatim
				// too; reject them for the same reason as bare literals.
				if strings.Contains(lit.Value, `\`) {
					return "", noGlob, false
				}
				sb.WriteString(lit.Value)
			}
		default:
			return "", noGlob, false
		}
	}
	return sb.String(), glob, true
}

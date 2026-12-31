package shell

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCommandBlocking(t *testing.T) {
	tests := []struct {
		name        string
		blockFuncs  []BlockFunc
		command     string
		shouldBlock bool
	}{
		{
			name: "block simple command",
			blockFuncs: []BlockFunc{
				func(args []string) bool {
					return len(args) > 0 && args[0] == "curl"
				},
			},
			command:     "curl https://example.com",
			shouldBlock: true,
		},
		{
			name: "allow non-blocked command",
			blockFuncs: []BlockFunc{
				func(args []string) bool {
					return len(args) > 0 && args[0] == "curl"
				},
			},
			command:     "echo hello",
			shouldBlock: false,
		},
		{
			name: "block subcommand",
			blockFuncs: []BlockFunc{
				func(args []string) bool {
					return len(args) >= 2 && args[0] == "brew" && args[1] == "install"
				},
			},
			command:     "brew install wget",
			shouldBlock: true,
		},
		{
			name: "allow different subcommand",
			blockFuncs: []BlockFunc{
				func(args []string) bool {
					return len(args) >= 2 && args[0] == "brew" && args[1] == "install"
				},
			},
			command:     "brew list",
			shouldBlock: false,
		},
		{
			name: "block npm global install with -g",
			blockFuncs: []BlockFunc{
				ArgumentsBlocker("npm", []string{"install"}, []string{"-g"}),
			},
			command:     "npm install -g typescript",
			shouldBlock: true,
		},
		{
			name: "block npm global install with --global",
			blockFuncs: []BlockFunc{
				ArgumentsBlocker("npm", []string{"install"}, []string{"--global"}),
			},
			command:     "npm install --global typescript",
			shouldBlock: true,
		},
		{
			name: "allow npm local install",
			blockFuncs: []BlockFunc{
				ArgumentsBlocker("npm", []string{"install"}, []string{"-g"}),
				ArgumentsBlocker("npm", []string{"install"}, []string{"--global"}),
			},
			command:     "npm install typescript",
			shouldBlock: false,
		},
		{
			name:        "block touch behind env assignments",
			blockFuncs:  []BlockFunc{CommandsBlocker([]string{"touch"})},
			command:     "env X=1 touch canary",
			shouldBlock: true,
		},
		{
			name:        "block npm global install behind env",
			blockFuncs:  []BlockFunc{ArgumentsBlocker("npm", []string{"install"}, []string{"-g"})},
			command:     "env NODE_ENV=x npm install -g typescript",
			shouldBlock: true,
		},
		{
			// A custom check can refuse env with no command at all; naming
			// it must not need a command behind the assignments.
			name: "custom block on bare env with assignments",
			blockFuncs: []BlockFunc{func(args []string) bool {
				return len(args) == 2 && args[0] == "env"
			}},
			command:     "env X=1",
			shouldBlock: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a temporary directory for each test
			tmpDir := t.TempDir()

			shell := NewShell(&Options{
				WorkingDir: tmpDir,
				BlockFuncs: tt.blockFuncs,
			})

			_, _, err := shell.Exec(t.Context(), tt.command)

			if tt.shouldBlock {
				if err == nil {
					t.Errorf("Expected command to be blocked, but it was allowed")
				} else if !strings.Contains(err.Error(), "is a dangerous command") {
					t.Errorf("Expected security error, got: %v", err)
				}
			} else {
				// For non-blocked commands, we might get other errors (like command not found)
				// but we shouldn't get the security error
				if err != nil && strings.Contains(err.Error(), "is a dangerous command") {
					t.Errorf("Command was unexpectedly blocked: %v", err)
				}
			}
		})
	}
}

func TestArgumentsBlocker(t *testing.T) {
	tests := []struct {
		name        string
		cmd         string
		args        []string
		flags       []string
		input       []string
		shouldBlock bool
	}{
		// Basic command blocking
		{
			name:        "block exact command match",
			cmd:         "npm",
			args:        []string{"install"},
			flags:       nil,
			input:       []string{"npm", "install", "package"},
			shouldBlock: true,
		},
		{
			name:        "allow different command",
			cmd:         "npm",
			args:        []string{"install"},
			flags:       nil,
			input:       []string{"yarn", "install", "package"},
			shouldBlock: false,
		},
		{
			name:        "allow different subcommand",
			cmd:         "npm",
			args:        []string{"install"},
			flags:       nil,
			input:       []string{"npm", "list"},
			shouldBlock: false,
		},

		// Flag-based blocking
		{
			name:        "block with single flag",
			cmd:         "npm",
			args:        []string{"install"},
			flags:       []string{"-g"},
			input:       []string{"npm", "install", "-g", "typescript"},
			shouldBlock: true,
		},
		{
			name:        "block with flag in different position",
			cmd:         "npm",
			args:        []string{"install"},
			flags:       []string{"-g"},
			input:       []string{"npm", "install", "typescript", "-g"},
			shouldBlock: true,
		},
		{
			name:        "allow without required flag",
			cmd:         "npm",
			args:        []string{"install"},
			flags:       []string{"-g"},
			input:       []string{"npm", "install", "typescript"},
			shouldBlock: false,
		},
		{
			name:        "block with multiple flags",
			cmd:         "pip",
			args:        []string{"install"},
			flags:       []string{"--user"},
			input:       []string{"pip", "install", "--user", "--upgrade", "package"},
			shouldBlock: true,
		},

		// Complex argument patterns
		{
			name:        "block multi-arg subcommand",
			cmd:         "yarn",
			args:        []string{"global", "add"},
			flags:       nil,
			input:       []string{"yarn", "global", "add", "typescript"},
			shouldBlock: true,
		},
		{
			name:        "allow partial multi-arg match",
			cmd:         "yarn",
			args:        []string{"global", "add"},
			flags:       nil,
			input:       []string{"yarn", "global", "list"},
			shouldBlock: false,
		},

		// Edge cases
		{
			name:        "handle empty input",
			cmd:         "npm",
			args:        []string{"install"},
			flags:       nil,
			input:       []string{},
			shouldBlock: false,
		},
		{
			name:        "handle command only",
			cmd:         "npm",
			args:        []string{"install"},
			flags:       nil,
			input:       []string{"npm"},
			shouldBlock: false,
		},
		{
			name:        "block pacman with -S flag",
			cmd:         "pacman",
			args:        nil,
			flags:       []string{"-S"},
			input:       []string{"pacman", "-S", "package"},
			shouldBlock: true,
		},
		{
			name:        "allow pacman without -S flag",
			cmd:         "pacman",
			args:        nil,
			flags:       []string{"-S"},
			input:       []string{"pacman", "-Q", "package"},
			shouldBlock: false,
		},

		// `go test -exec`
		{
			name:        "go test exec",
			cmd:         "go",
			args:        []string{"test"},
			flags:       []string{"-exec"},
			input:       []string{"go", "test", "-exec", "bash -c 'echo hello'"},
			shouldBlock: true,
		},
		// Command name with a leading path must still match.
		{
			name:        "block path-qualified command",
			cmd:         "pacman",
			args:        nil,
			flags:       []string{"-S"},
			input:       []string{"/usr/bin/pacman", "-S", "package"},
			shouldBlock: true,
		},
		// A short flag inside a cluster must still match.
		{
			name:        "block clustered short flag",
			cmd:         "pacman",
			args:        nil,
			flags:       []string{"-S"},
			input:       []string{"pacman", "-Syu", "package"},
			shouldBlock: true,
		},
		// A single-dash long flag must not be split into short flags.
		{
			name:        "go test exec is not split",
			cmd:         "go",
			args:        []string{"test"},
			flags:       []string{"-exec"},
			input:       []string{"go", "test", "-exec", "./mal"},
			shouldBlock: true,
		},
		// Args after "--" are positional, not flags.
		{
			name:        "double dash ends flags",
			cmd:         "pacman",
			args:        nil,
			flags:       []string{"-S"},
			input:       []string{"pacman", "--", "-S"},
			shouldBlock: false,
		},
		{
			name:        "go test exec",
			cmd:         "go",
			args:        []string{"test"},
			flags:       []string{"-exec"},
			input:       []string{"go", "test", `-exec="bash -c 'echo hello'"`},
			shouldBlock: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			blocker := ArgumentsBlocker(tt.cmd, tt.args, tt.flags)
			result := blocker(tt.input)
			require.Equal(t, tt.shouldBlock, result,
				"Expected block=%v for input %v", tt.shouldBlock, tt.input)
		})
	}
}

func TestCommandsBlocker(t *testing.T) {
	tests := []struct {
		name        string
		banned      []string
		input       []string
		shouldBlock bool
	}{
		{
			name:        "block single banned command",
			banned:      []string{"curl"},
			input:       []string{"curl", "https://example.com"},
			shouldBlock: true,
		},
		{
			name:        "allow non-banned command",
			banned:      []string{"curl", "wget"},
			input:       []string{"echo", "hello"},
			shouldBlock: false,
		},
		{
			name:        "block from multiple banned",
			banned:      []string{"curl", "wget", "nc"},
			input:       []string{"wget", "https://example.com"},
			shouldBlock: true,
		},
		{
			name:        "handle empty input",
			banned:      []string{"curl"},
			input:       []string{},
			shouldBlock: false,
		},
		{
			// Windows and macOS both resolve command names case
			// insensitively, so `CURL` runs the same binary as `curl`.
			// Matching has to fold case or the list is trivially dodged.
			name:        "case insensitive matching",
			banned:      []string{"curl"},
			input:       []string{"CURL", "https://example.com"},
			shouldBlock: true,
		},
		{
			name:        "case insensitive matching with mixed case",
			banned:      []string{"sudo"},
			input:       []string{"SuDo", "rm", "-rf", "/"},
			shouldBlock: true,
		},
		{
			name:        "case insensitive matching through a path",
			banned:      []string{"sudo"},
			input:       []string{"/usr/bin/SUDO", "rm"},
			shouldBlock: true,
		},
		{
			// The assignments env takes must not hide the command after
			// them from the list.
			name:        "block behind env assignments",
			banned:      []string{"curl"},
			input:       []string{"env", "X=1", "Y=2", "curl", "x"},
			shouldBlock: true,
		},
		{
			name:        "block behind env assignments and another wrapper",
			banned:      []string{"curl"},
			input:       []string{"env", "X=1", "nice", "env", "Y=2", "curl"},
			shouldBlock: true,
		},
		{
			name:        "env assignments before a harmless command",
			banned:      []string{"curl"},
			input:       []string{"env", "X=1", "ls"},
			shouldBlock: false,
		},
		{
			name:        "env with only assignments",
			banned:      []string{"curl"},
			input:       []string{"env", "X=1"},
			shouldBlock: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			blocker := CommandsBlocker(tt.banned)
			result := blocker(tt.input)
			require.Equal(t, tt.shouldBlock, result,
				"Expected block=%v for input %v", tt.shouldBlock, tt.input)
		})
	}
}

func TestSplitArgsFlags(t *testing.T) {
	tests := []struct {
		name      string
		input     []string
		wantArgs  []string
		wantFlags []string
	}{
		{
			name:      "only args",
			input:     []string{"install", "package", "another"},
			wantArgs:  []string{"install", "package", "another"},
			wantFlags: []string{},
		},
		{
			name:      "only flags",
			input:     []string{"-g", "--verbose", "-f"},
			wantArgs:  []string{},
			wantFlags: []string{"-g", "--verbose", "-f"},
		},
		{
			name:      "mixed args and flags",
			input:     []string{"install", "-g", "package", "--verbose"},
			wantArgs:  []string{"install", "package"},
			wantFlags: []string{"-g", "--verbose"},
		},
		{
			name:      "empty input",
			input:     []string{},
			wantArgs:  []string{},
			wantFlags: []string{},
		},
		{
			name:      "single dash flag",
			input:     []string{"-S", "package"},
			wantArgs:  []string{"package"},
			wantFlags: []string{"-S"},
		},
		{
			name:      "flag with equals sign",
			input:     []string{"-exec=bash", "package"},
			wantArgs:  []string{"package"},
			wantFlags: []string{"-exec", "-e", "-x", "-e", "-c"},
		},
		{
			name:      "long flag with equals sign",
			input:     []string{"--config=/path/to/config", "run"},
			wantArgs:  []string{"run"},
			wantFlags: []string{"--config"},
		},
		{
			name:      "flag with complex value",
			input:     []string{`-exec="bash -c 'echo hello'"`, "test"},
			wantArgs:  []string{"test"},
			wantFlags: []string{"-exec", "-e", "-x", "-e", "-c"},
		},
		{
			name:      "clustered short flags expand",
			input:     []string{"-Syu", "package"},
			wantArgs:  []string{"package"},
			wantFlags: []string{"-Syu", "-S", "-y", "-u"},
		},
		{
			name:      "double dash ends flag parsing",
			input:     []string{"-g", "--", "-f", "file"},
			wantArgs:  []string{"-f", "file"},
			wantFlags: []string{"-g"},
		},
		{
			name:      "bare dash is a positional arg",
			input:     []string{"-"},
			wantArgs:  []string{"-"},
			wantFlags: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args, flags := splitArgsFlags(tt.input)
			require.Equal(t, tt.wantArgs, args, "args mismatch")
			require.Equal(t, tt.wantFlags, flags, "flags mismatch")
		})
	}
}

func TestIsCommandBlocked(t *testing.T) {
	t.Parallel()

	blockedCurl := CommandsBlocker([]string{"curl"})

	tests := []struct {
		name     string
		command  string
		funcs    []BlockFunc
		expected bool
	}{
		{
			name:     "plain blocked command",
			command:  "curl https://example.com",
			funcs:    []BlockFunc{blockedCurl},
			expected: true,
		},
		{
			name:     "plain allowed command",
			command:  "ls -la",
			funcs:    []BlockFunc{blockedCurl},
			expected: false,
		},
		{
			// A command the shell cannot parse never reaches execution:
			// Run refuses it with a parse error of its own. There is no
			// danger to report, only a typo.
			name:     "unparseable input is not reported as dangerous",
			command:  "echo 'unterminated",
			funcs:    []BlockFunc{blockedCurl},
			expected: false,
		},
		{
			name:     "command substitution is dangerous",
			command:  "echo $(curl https://example.com)",
			funcs:    []BlockFunc{blockedCurl},
			expected: true,
		},
		{
			// Regression: expand.Config.ProcSubst is called by mvdan.cc/sh
			// without a nil guard, so process substitution used to panic
			// here instead of failing closed. Crash of 2026-07-30.
			name:     "process substitution is dangerous, not a panic",
			command:  `diff -r /tmp/a /tmp/b <(true) 2>/dev/null`,
			funcs:    []BlockFunc{blockedCurl},
			expected: true,
		},
		{
			// Output process substitution hangs off a Redirect node rather
			// than a CallExpr argument; the walker expands redirect words
			// too, so it fails closed like the argument form.
			name:     "output process substitution is dangerous",
			command:  `echo hi > >(cat)`,
			funcs:    []BlockFunc{blockedCurl},
			expected: true,
		},
		{
			name:     "input process substitution via redirect is dangerous",
			command:  `cat < <(echo hello)`,
			funcs:    []BlockFunc{blockedCurl},
			expected: true,
		},
		{
			name:     "blocked command hidden in redirect proc subst is caught",
			command:  `echo data > >(curl https://example.com)`,
			funcs:    []BlockFunc{blockedCurl},
			expected: true,
		},
		{
			name:     "plain redirect is fine",
			command:  `echo hi > /tmp/out.txt`,
			funcs:    []BlockFunc{blockedCurl},
			expected: false,
		},
		{
			name:     "redirect with variable filename is fine",
			command:  `echo hi > "$OUT"`,
			funcs:    []BlockFunc{blockedCurl},
			expected: false,
		},
		{
			// The exact shape of the command that crashed in production:
			// proc subst combined with a command substitution and a loop.
			name: "full crash repro command",
			command: `cd /somewhere && echo "=== verify ===" && diff -r /tmp/a/docs /tmp/a/internal <(true) 2>/dev/null; for f in $(cd /tmp/a && find . -type f | sed 's|^\./||'); do
  if ! diff -q "/tmp/a/$f" "$f" >/dev/null 2>&1; then echo "DIFFERS: $f"; fi
done; echo "=== done ==="`,
			funcs:    []BlockFunc{blockedCurl},
			expected: true,
		},
		{
			name:     "command name from a variable is dangerous",
			command:  "CMD=curl; $CMD https://example.com",
			funcs:    []BlockFunc{blockedCurl},
			expected: true,
		},
		{
			name:     "command name from a substitution is dangerous",
			command:  "$(which curl) https://example.com",
			funcs:    []BlockFunc{blockedCurl},
			expected: true,
		},
		{
			name:     "variables in arguments are still fine",
			command:  "echo $HOME/$USER",
			funcs:    []BlockFunc{blockedCurl},
			expected: false,
		},
		{
			name:     "windows executable extension is matched case-insensitively",
			command:  `CURL.EXE https://example.com`,
			funcs:    []BlockFunc{blockedCurl},
			expected: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.expected, IsCommandBlocked(tc.command, tc.funcs))
		})
	}
}

func TestBlockedCommandReason(t *testing.T) {
	t.Parallel()

	funcs := []BlockFunc{CommandsBlocker([]string{"curl"})}

	tests := []struct {
		command string
		reason  string
	}{
		{"ls -la", ""},
		{"curl https://example.com", "curl"},
		{"/usr/bin/curl https://example.com", "curl"},
		{"env X=1 curl https://example.com", "curl"},
		{"env -i X=1 nice curl https://example.com", "curl"},
		{"env X=1 ls", ""},
		{"$CMD https://example.com", "expansion in command name"},
		// The substitution is searched, so the command inside is named.
		{"echo $(curl https://example.com)", "curl"},
		{"echo $(date)", "substitution in arguments"},
		// A command the shell cannot parse never runs, so there is
		// nothing to warn about: it fails with a parse error instead.
		{"echo 'unterminated", ""},
	}

	for _, tc := range tests {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.reason, BlockedCommandReason(tc.command, funcs))
		})
	}
}

func TestCommandLayers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input []string
		want  [][]string
	}{
		{"plain", []string{"ls"}, [][]string{{"ls"}}},
		{"env assignments are skipped", []string{"env", "X=1", "Y=2", "curl", "x"}, [][]string{
			{"env", "X=1", "Y=2", "curl", "x"}, {"curl", "x"},
		}},
		{"env flags and double dash", []string{"env", "-v", "--", "X=1", "curl"}, [][]string{
			{"env", "-v", "--", "X=1", "curl"}, {"curl"},
		}},
		{"nested", []string{"env", "X=1", "nice", "env", "Y=2", "curl"}, [][]string{
			{"env", "X=1", "nice", "env", "Y=2", "curl"}, {"nice", "env", "Y=2", "curl"}, {"env", "Y=2", "curl"}, {"curl"},
		}},
		{"env with only assignments", []string{"env", "X=1"}, [][]string{{"env", "X=1"}}},
		{"empty", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, opaque, _ := commandLayers(tt.input)
			require.False(t, opaque)
			require.Equal(t, tt.want, got)
		})
	}

	// A wrapper that hides what it runs is refused by policy, not by name.
	hidden := OpaqueWrapperBlocker()
	curl := CommandsBlocker([]string{"curl"})
	for _, argv := range [][]string{
		{"env", "-", "curl", "x"},
		{"env", "-P", "/usr/bin", "curl", "x"},
		{"env", "-iu", "FOO", "curl", "x"},
		{"env", "-uFOO", "curl", "x"},
		{"env", "-S", "curl x"},
		{"env", "--split-string=curl x"},
		{"env", "-iS", "curl x"},
		{"env", "--split", "curl x"},
		{"env", "-a", "x", "curl", "y"},
		{"env", "--argv0", "x", "curl", "y"},
		{"env", "--uns", "FOO", "curl", "x"},
		{"env", "--ch", "/tmp", "curl", "x"},
		{"nice", "--adj", "5", "curl", "x"},
		{"timeout", "--sig", "KILL", "5", "curl", "x"},
	} {
		require.True(t, curl(argv) || hidden(argv), "%v", argv)
	}
	require.True(t, hidden([]string{"nice", "-5", "ls"}))
	require.False(t, curl([]string{"nice", "-5", "ls"}), "opaque is not a name match")
	require.False(t, ArgumentsBlocker("npm", []string{"install"}, []string{"-g"})([]string{"nice", "-5", "ls"}))
	require.False(t, hidden([]string{"env", "X=1", "nice", "ls"}))
	require.False(t, curl([]string{"nohup", "ls"}))
	inner, _, _ := ResolveArgv([]string{"timeout", "5", "-s", "KILL", "ls"})
	require.Equal(t, []string{"-s", "KILL", "ls"}, inner)
	require.False(t, curl([]string{"env", "X=1", "ls"}))

	// Nesting has no depth limit.
	deep := append(slices.Repeat([]string{"nice"}, 10), "curl")
	require.True(t, curl(deep))
}

func TestOpaqueWrapperReason(t *testing.T) {
	t.Parallel()

	funcs := []BlockFunc{CommandsBlocker([]string{"curl"}), OpaqueWrapperBlocker()}
	check := CheckCommand("nice -5 ls", funcs)
	require.True(t, check.Matched)
	require.True(t, check.Hidden)
	require.Equal(t, "nice hides the command it runs", check.Reason)
	require.Equal(t, "nice hides the command it runs", check.Blocked())

	check = CheckCommand("env X=1 curl x", funcs)
	require.False(t, check.Hidden)
	require.Equal(t, "curl", check.Reason)
	require.Equal(t, "curl is a dangerous command", check.Blocked())

	sh := NewShell(&Options{WorkingDir: t.TempDir(), BlockFuncs: funcs})
	_, _, err := sh.Exec(t.Context(), "env -S 'ls'")
	require.ErrorContains(t, err, "blocked: env hides the command it runs")
}

// A named match anywhere on the line outranks an opaque wrapper, so the
// warning names the command a user can judge, whichever comes first. Any
// opaque wrapper is still listed, since approving the line approves it.
func TestCheckCommandNamedMatchOutranksOpaque(t *testing.T) {
	t.Parallel()

	funcs := []BlockFunc{
		CommandsBlocker([]string{"curl", "wget"}),
		OpaqueWrapperBlocker(),
		ArgumentsBlocker("npm", []string{"install"}, []string{"-g"}),
	}
	tests := []struct {
		command  string
		reason   string
		names    []string
		hidden   bool
		wrappers [][]string
	}{
		{"nice -5 ls; curl https://x", "curl; nice hides the command it runs", []string{"curl"}, false, [][]string{{"nice", "-5", "ls"}}},
		{"curl https://x; nice -5 ls", "curl; nice hides the command it runs", []string{"curl"}, false, [][]string{{"nice", "-5", "ls"}}},
		{"nice -5 ls && curl https://x", "curl; nice hides the command it runs", []string{"curl"}, false, [][]string{{"nice", "-5", "ls"}}},
		{"curl x; wget y; curl z", "curl, wget", []string{"curl", "wget"}, false, nil},
		{"env -i npm install -g x", "npm; env hides the command it runs", []string{"npm"}, false, [][]string{{"env", "-i", "npm", "install", "-g", "x"}}},
		{"env -i curl https://x", "curl; env hides the command it runs", []string{"curl"}, false, [][]string{{"env", "-i", "curl", "https://x"}}},
		{"env -i git status", "env hides the command it runs", nil, true, [][]string{{"env", "-i", "git", "status"}}},
		{"env -u PATH git status", "env hides the command it runs", nil, true, [][]string{{"env", "-u", "PATH", "git", "status"}}},
		{"env PATH=. git status", "env hides the command it runs", nil, true, [][]string{{"env", "PATH=.", "git", "status"}}},
		{"nice -5 ls; env -S 'ls'", "nice hides the command it runs", nil, true, [][]string{
			{"nice", "-5", "ls"}, {"env", "-S", "ls"},
		}},
		{"$CMD x; nice -5 ls", "nice hides the command it runs", nil, true, [][]string{{"nice", "-5", "ls"}}},
		{"env -u FOO git status", "", nil, false, nil},
		// A substitution that cannot be expanded is still searched.
		{`nice -5 true; echo "$(curl --version)"`, "curl; nice hides the command it runs", []string{"curl"}, false, [][]string{{"nice", "-5", "true"}}},
		{"nice -5 true; echo `curl --version`", "curl; nice hides the command it runs", []string{"curl"}, false, [][]string{{"nice", "-5", "true"}}},
		{`echo "$(curl --version)"`, "curl", []string{"curl"}, false, nil},
		{`$(curl x) arg`, "curl", []string{"curl"}, false, nil},
		{`cat <(curl x)`, "curl", []string{"curl"}, false, nil},
		{`echo "$(date)"`, "substitution in arguments", nil, false, nil},
		// -- does not end timeout's duration operand.
		{"timeout -- 5 curl x", "curl", []string{"curl"}, false, nil},
		{"timeout -k 1 -- 5 curl x", "curl", []string{"curl"}, false, nil},
		{"timeout 5 -- curl x", "", nil, false, nil},
		// A wrapper named by path is looked through for named commands.
		{"/usr/bin/nice curl x", "curl; nice hides the command it runs", []string{"curl"}, false, [][]string{{"/usr/bin/nice", "curl", "x"}}},
		{"./env git status", "env hides the command it runs", nil, true, [][]string{{"./env", "git", "status"}}},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			t.Parallel()
			check := CheckCommand(tt.command, funcs)
			require.Equal(t, tt.names != nil || tt.wrappers != nil, check.Matched)
			require.Equal(t, tt.reason, check.Reason)
			require.Equal(t, tt.names, check.Names)
			require.Equal(t, tt.hidden, check.Hidden)
			require.Equal(t, tt.wrappers, check.Wrappers)
		})
	}
}

// Approving a command waives exactly what the check showed: the names it
// listed and the opaque wrapper argvs it listed, under whichever rule
// flagged them, and nothing else.
func TestApprove(t *testing.T) {
	t.Parallel()

	funcs := []BlockFunc{
		CommandsBlocker([]string{"curl", "wget", "env"}),
		OpaqueWrapperBlocker(),
		ArgumentsBlocker("npm", []string{"install"}, []string{"-g"}),
	}
	blocked := func(funcs []BlockFunc, argv []string) bool {
		return slices.ContainsFunc(funcs, func(f BlockFunc) bool { return f(argv) })
	}
	tests := []struct {
		name    string
		command string
		argv    []string
		blocked bool
	}{
		{"approved name", "curl x", []string{"curl", "y"}, false},
		{"approved name behind a wrapper", "curl x", []string{"nice", "curl", "y"}, false},
		{"unapproved name", "curl x", []string{"wget", "y"}, true},
		{"argument rule name", "npm install -g x", []string{"npm", "install", "-g", "y"}, false},
		{"name does not waive opaque", "curl x", []string{"nice", "-5", "ls"}, true},
		{"approved opaque argv", "nice -5 ls", []string{"nice", "-5", "ls"}, false},
		{"same wrapper, other command", "nice -5 ls", []string{"nice", "-5", "curl"}, true},
		{"other opaque wrapper", "nice -5 ls", []string{"env", "-i", "git", "status"}, true},
		{"opaque does not waive names", "nice -5 ls", []string{"curl", "x"}, true},
		// env is on the name list, and peeling stops at -S, so the name
		// rule flags it as well as the opaque rule. Both are waived.
		{"opaque env on the name list", "env -S 'echo ok'", []string{"env", "-S", "echo ok"}, false},
		{"bare env stays blocked", "env -S 'echo ok'", []string{"env"}, true},
		{"path-named wrapper", "./env git status", []string{"./env", "git", "status"}, false},
		{"path-named wrapper, other argv", "./env git status", []string{"./env", "curl", "x"}, true},
		{"nothing approved", "ls", []string{"curl", "x"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			check := CheckCommand(tt.command, funcs)
			require.Equal(t, tt.blocked, blocked(Approve(funcs, check), tt.argv))
		})
	}
}

// An approved line keeps the block list for what it did not show, and the
// runtime error still names what was refused.
func TestApproveAtRuntime(t *testing.T) {
	t.Parallel()

	funcs := []BlockFunc{CommandsBlocker([]string{"curl", "env"}), OpaqueWrapperBlocker()}
	tests := []struct {
		command string
		err     string
	}{
		{"env -S 'echo ok'", ""},
		// The static check sees `env 'echo no'`; only at run time does
		// $W turn it into another opaque env, which was never shown.
		{"env -S 'echo ok'; W=-S; env $W 'echo no'", "blocked: env hides the command it runs"},
		{"env -S 'echo ok'; CMD=curl; $CMD x", "blocked: curl is a dangerous command"},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			t.Parallel()
			check := CheckCommand(tt.command, funcs)
			require.True(t, check.Matched)
			sh := NewShell(&Options{WorkingDir: t.TempDir(), BlockFuncs: Approve(funcs, check)})
			stdout, _, err := sh.Exec(t.Context(), tt.command)
			if tt.err == "" {
				require.NoError(t, err)
				require.Equal(t, "ok\n", stdout)
				return
			}
			require.ErrorContains(t, err, tt.err)
		})
	}
}

// env -i and friends clear PATH, so at run time they are refused as opaque
// before the inner name can resolve to a ./git in the working directory.
func TestPathClearingEnvBlockedAtRuntime(t *testing.T) {
	t.Parallel()

	tests := []string{
		"env -i git status",
		"env - git status",
		"env -u PATH git status",
		"env --unset=PATH git status",
		"env PATH=. git status",
	}
	for _, command := range tests {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			sh := NewShell(&Options{WorkingDir: dir, BlockFuncs: []BlockFunc{OpaqueWrapperBlocker()}})
			_, _, err := sh.Exec(t.Context(), command)
			require.ErrorContains(t, err, "blocked: env hides the command it runs")
		})
	}
}

// A shell's script is judged like the line itself, so `sh -c` cannot carry
// a denied command past the block list, statically or at run time.
func TestShellBodyBlocked(t *testing.T) {
	t.Parallel()

	funcs := []BlockFunc{CommandsBlocker([]string{"curl"}), OpaqueWrapperBlocker()}
	tests := []struct {
		command string
		names   []string
	}{
		{"sh -c 'curl x'", []string{"curl"}},
		{"bash -lc 'echo ok; curl x'", []string{"curl"}},
		{"/bin/sh -c 'curl x'", []string{"curl"}},
		{"nice env X=1 bash -c 'curl x'", []string{"curl"}},
		{"sh -c \"sh -c 'curl x'\"", []string{"curl"}},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			t.Parallel()
			check := CheckCommand(tt.command, funcs)
			require.True(t, check.Matched)
			require.Equal(t, tt.names, check.Names)

			sh := NewShell(&Options{WorkingDir: t.TempDir(), BlockFuncs: funcs})
			_, _, err := sh.Exec(t.Context(), tt.command)
			require.ErrorIs(t, err, ErrCommandBlocked)
		})
	}

	t.Run("runtime expansion", func(t *testing.T) {
		t.Parallel()
		sh := NewShell(&Options{WorkingDir: t.TempDir(), BlockFuncs: funcs})
		_, _, err := sh.Exec(t.Context(), `CMD=curl; sh -c "$CMD x"`)
		require.ErrorIs(t, err, ErrCommandBlocked)
	})

	t.Run("harmless script", func(t *testing.T) {
		t.Parallel()
		check := CheckCommand("sh -c 'echo curl'", funcs)
		require.False(t, check.Matched)
		sh := NewShell(&Options{WorkingDir: t.TempDir(), BlockFuncs: funcs})
		stdout, _, err := sh.Exec(t.Context(), "sh -c 'echo curl'")
		require.NoError(t, err)
		require.Equal(t, "curl\n", stdout)
	})

	t.Run("unanalysable script is not blocked", func(t *testing.T) {
		t.Parallel()
		for command, want := range map[string]string{
			"bash -c 'x=echo; $x ok'":      "ok\n",
			`sh -c 'exec "$@"' sh echo ok`: "ok\n",
		} {
			check := CheckCommand(command, funcs)
			require.False(t, check.Matched, command)
			sh := NewShell(&Options{WorkingDir: t.TempDir(), BlockFuncs: funcs})
			stdout, _, err := sh.Exec(t.Context(), command)
			require.NoError(t, err, command)
			require.Equal(t, want, stdout, command)
		}
	})

	t.Run("approved nested script", func(t *testing.T) {
		t.Parallel()
		funcs := []BlockFunc{CommandsBlocker([]string{"echo"})}
		command := `bash -c "sh -c 'echo ok'"`
		approved := Approve(funcs, CheckCommand(command, funcs))
		sh := NewShell(&Options{WorkingDir: t.TempDir(), BlockFuncs: approved})
		stdout, _, err := sh.Exec(t.Context(), command)
		require.NoError(t, err)
		require.Equal(t, "ok\n", stdout)
	})

	t.Run("approved", func(t *testing.T) {
		t.Parallel()
		funcs := []BlockFunc{CommandsBlocker([]string{"echo", "printf"})}
		approved := Approve(funcs, CheckCommand("sh -c 'echo ok'", funcs))
		sh := NewShell(&Options{WorkingDir: t.TempDir(), BlockFuncs: approved})
		stdout, _, err := sh.Exec(t.Context(), "sh -c 'echo ok'")
		require.NoError(t, err)
		require.Equal(t, "ok\n", stdout)

		_, _, err = sh.Exec(t.Context(), "sh -c 'echo ok; printf no'")
		require.ErrorIs(t, err, ErrCommandBlocked)
	})
}

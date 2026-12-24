package shell

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPeel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   []string
		want    []string
		wrapped bool
	}{
		{"not a wrapper", []string{"ls", "-la"}, nil, false},
		{"nohup", []string{"nohup", "ls", "-la"}, []string{"ls", "-la"}, true},
		{"timeout skips duration", []string{"timeout", "5", "ls"}, []string{"ls"}, true},
		{"timeout with value flag", []string{"timeout", "-s", "TERM", "5", "ls"}, []string{"ls"}, true},
		{"timeout with equals flag", []string{"timeout", "--signal=TERM", "5", "ls"}, []string{"ls"}, true},
		{"nice with adjustment", []string{"nice", "-n", "10", "ls"}, []string{"ls"}, true},
		// peel leaves assignments for commandLayers to skip.
		{"env with assignment", []string{"env", "FOO=bar", "ls"}, []string{"FOO=bar", "ls"}, true},
		{"env with multiple assignments", []string{"env", "A=1", "B=2", "ls", "-l"}, []string{"A=1", "B=2", "ls", "-l"}, true},
		{"env alone is not wrapping", []string{"env"}, nil, false},
		{"env with only flags is not wrapping", []string{"env", "-v"}, nil, false},
		{"double dash", []string{"nohup", "--", "ls"}, []string{"ls"}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := peel(tt.input)
			require.False(t, p.hidden)
			require.False(t, p.rehomed)
			require.Equal(t, tt.wrapped, p.ok, "peel(%v) wrapped", tt.input)
			if tt.wrapped {
				require.Equal(t, tt.want, p.inner, "peel(%v)", tt.input)
			}
		})
	}
}

// ResolveArgv is what both the safe list and the block list consult, so the
// two cannot disagree about which command an argv actually runs.
func TestResolveArgv(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		input           []string
		want            []string
		opaque, assigns bool
	}{
		{"plain command resolves to itself", []string{"ls", "-la"}, []string{"ls", "-la"}, false, false},
		{"single wrapper", []string{"nice", "curl", "x"}, []string{"curl", "x"}, false, false},
		{"nested wrappers", []string{"nohup", "nice", "curl"}, []string{"curl"}, false, false},
		{"deep nest", []string{"nohup", "nohup", "nohup", "nohup", "nohup", "ls"}, []string{"ls"}, false, false},
		{"wrapper with operand", []string{"timeout", "5", "sudo", "rm"}, []string{"sudo", "rm"}, false, false},
		{"wrapper name folds case", []string{"NICE", "curl"}, []string{"curl"}, false, false},
		{"bare wrapper resolves to itself", []string{"env"}, []string{"env"}, false, false},
		{"env assignments are skipped", []string{"env", "A=1", "ls"}, []string{"ls"}, false, true},
		{"assignments through a nested wrapper", []string{"nice", "env", "A=1", "ls"}, []string{"ls"}, false, true},
		{"env with only assignments", []string{"env", "A=1"}, []string{"env", "A=1"}, false, true},
		{"opaque wrapper resolves to itself", []string{"nohup", "nice", "-5", "ls"}, []string{"nice", "-5", "ls"}, true, false},
		// Clearing PATH changes which program a name runs, so these are
		// opaque even though the command is still known.
		{"env -i clears PATH", []string{"env", "-i", "git", "status"}, []string{"git", "status"}, true, false},
		{"env --ignore-environment", []string{"env", "--ignore-environment", "git"}, []string{"git"}, true, false},
		{"env lone dash", []string{"env", "-", "git"}, []string{"git"}, true, false},
		{"env -i in a cluster", []string{"env", "-vi", "git"}, []string{"git"}, true, false},
		{"env -u PATH", []string{"env", "-u", "PATH", "git", "status"}, []string{"git", "status"}, true, false},
		{"env -uPATH", []string{"env", "-uPATH", "git"}, []string{"git"}, true, false},
		{"env -vu PATH", []string{"env", "-vu", "PATH", "git"}, []string{"git"}, true, false},
		{"env --unset=PATH", []string{"env", "--unset=PATH", "git"}, []string{"git"}, true, false},
		{"env --unset PATH", []string{"env", "--unset", "PATH", "git"}, []string{"git"}, true, false},
		{"env -u Path folds case", []string{"env", "-u", "Path", "git"}, []string{"git"}, true, false},
		{"env PATH assignment", []string{"env", "PATH=.", "git"}, []string{"git"}, true, true},
		{"env PATH assignment after others", []string{"env", "A=1", "PATH=.", "git"}, []string{"git"}, true, true},
		{"env -i behind another wrapper", []string{"nohup", "env", "-i", "git"}, []string{"git"}, true, false},
		{"wrapper behind env -i", []string{"env", "-i", "nice", "git"}, []string{"git"}, true, false},
		{"env -u of another variable", []string{"env", "-u", "FOO", "git"}, []string{"git"}, false, false},
		{"env -0 leaves PATH", []string{"env", "-0", "git"}, []string{"git"}, false, false},
		{"env -S hides the command", []string{"env", "-S", "git status"}, []string{"env", "-S", "git status"}, true, false},
		{"env -C changes directory", []string{"env", "-C", "/tmp", "git"}, []string{"env", "-C", "/tmp", "git"}, true, false},
		{"env --chdir changes directory", []string{"env", "--chdir=/tmp", "git"}, []string{"env", "--chdir=/tmp", "git"}, true, false},
		// GNU env still reads a lone - after --: `env -- - git` clears PATH.
		{"env lone dash after double dash", []string{"env", "--", "-", "git"}, []string{"git"}, true, false},
		{"env flags, double dash, lone dash", []string{"env", "-v", "--", "-", "git"}, []string{"git"}, true, false},
		{"nohup does not read a lone dash", []string{"nohup", "--", "-"}, []string{"-"}, false, false},
		// PATHEXT picks the executable on Windows, so it counts as PATH does.
		{"env PATHEXT assignment", []string{"env", "PATHEXT=.SH", "git"}, []string{"git"}, true, true},
		{"env pathext assignment folds case", []string{"env", "pathext=.SH", "git"}, []string{"git"}, true, true},
		{"env -u PATHEXT", []string{"env", "-u", "PATHEXT", "git"}, []string{"git"}, true, false},
		{"env --unset=PathExt", []string{"env", "--unset=PathExt", "git"}, []string{"git"}, true, false},
		// A wrapper named by path is whatever file is there: looked through
		// so the block list sees what it names, but opaque so it is never
		// vouched for.
		{"relative path wrapper", []string{"./env", "git", "status"}, []string{"git", "status"}, true, false},
		{"absolute path wrapper", []string{"/usr/bin/nice", "curl"}, []string{"curl"}, true, false},
		{"path wrapper behind a bare one", []string{"nohup", "./env", "git"}, []string{"git"}, true, false},
		// -- ends the options, not the wrapper's own operands.
		{"timeout double dash before duration", []string{"timeout", "--", "5", "curl", "x"}, []string{"curl", "x"}, false, false},
		{"timeout flags then double dash", []string{"timeout", "-k", "1", "--", "5", "curl", "x"}, []string{"curl", "x"}, false, false},
		{"timeout double dash after duration runs --", []string{"timeout", "5", "--", "x"}, []string{"--", "x"}, false, false},
		{"timeout double dash without duration", []string{"timeout", "--"}, []string{"timeout", "--"}, false, false},
		{"timeout double dash with only duration", []string{"timeout", "--", "5"}, []string{"timeout", "--", "5"}, false, false},
		{"nice double dash", []string{"nice", "-n", "5", "--", "curl"}, []string{"curl"}, false, false},
		{"nohup double dash", []string{"nohup", "--", "curl"}, []string{"curl"}, false, false},
		{"empty argv", nil, nil, false, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, opaque, assigns := ResolveArgv(tt.input)
			require.Equal(t, tt.want, got)
			require.Equal(t, tt.opaque, opaque, "opaque")
			require.Equal(t, tt.assigns, assigns, "assigns")
		})
	}
}

func TestIsPathQualified(t *testing.T) {
	t.Parallel()

	tests := []struct {
		cmd  string
		want bool
	}{
		{"env", false},
		{"./env", true},
		{"/usr/bin/env", true},
		{`.\env.exe`, true},
		{`C:\Windows\env.exe`, true},
		{"C:env", true},
	}
	for _, tt := range tests {
		t.Run(tt.cmd, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, isPathQualified(tt.cmd))
		})
	}
}

// OpaqueOnlyByPath tells a wrapper that would be fine by bare name from one
// that hides its command however it is called.
func TestOpaqueOnlyByPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		argv []string
		want bool
	}{
		{[]string{"/usr/bin/env", "git", "status"}, true},
		{[]string{"./nice", "curl", "x"}, true},
		{[]string{"nohup", "./env", "git"}, true},
		{[]string{"/usr/bin/env", "-i", "git"}, false},
		{[]string{"./nice", "-5", "ls"}, false},
		{[]string{"env", "-i", "git"}, false},
		{[]string{"env", "git"}, false},
		{[]string{"./git", "status"}, false},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.argv, " "), func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, OpaqueOnlyByPath(tt.argv))
		})
	}
}

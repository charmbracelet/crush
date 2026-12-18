package shell

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStartsUnwaitedJobs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		command string
		want    bool
	}{
		{"sleep 1 &", true},
		{"x & echo hi", true},
		{"(x &)", true},
		{"echo $(x &)", true},
		{"echo `x &`", true},
		{"cat <(x &)", true},
		{"if true; then x & fi", true},
		{"f() { x & }; f", true},
		{"case a in a) x & ;; esac", true},
		{"wait; x &", true},
		{"(a & b); wait", true},
		{"(a &); wait", true},
		{"echo $(x &); wait", true},
		{"cat <(x &); wait", true},
		{"f() { x & }; f; wait", false},
		{"a & b & wait", false},
		{"a & b; wait", false},
		{"a & wait $!", false},
		{"(a & wait)", false},
		{"echo hi | { x & }; wait", true},
		{"{ x & } & wait", true},
		{"true && echo and", false},
		{"echo hi |& cat", false},
		{"echo hi >&2", false},
		{"echo hi # &", false},
		{"echo $((1&2))", false},
		{"case a in a) echo a ;& b) echo b ;; esac", false},
		{"echo hi &>> out", false},
		{"echo hi 2>&1", false},
		{"echo hi &> out", false},
		{`echo "a & b"`, false},
		{"cat <<EOF\nheredoc & more\nEOF\n", false},
		{"echo 'unterminated &", false},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, StartsUnwaitedJobs(tc.command))
		})
	}
}

// TestStartsUnwaitedJobsMatchesWait runs each command and checks that its
// job finished exactly when StartsUnwaitedJobs says it was waited for.
func TestStartsUnwaitedJobsMatchesWait(t *testing.T) {
	t.Parallel()
	const job = "{ sleep 0.2; echo done > out; } &"
	for _, command := range []string{
		"(" + job + "); wait",
		"echo $(" + job + "); wait",
		"cat <(" + job + "); wait",
		"(" + job + " wait)",
		"f() { " + job + " }; f; wait",
		job + " wait",
		"echo hi | { " + job + " }; wait",
		"{ " + job + " } & wait",
	} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			require.NoError(t, Run(t.Context(), RunOptions{Command: command, Cwd: dir}))
			out := filepath.Join(dir, "out")
			if StartsUnwaitedJobs(command) {
				// Outlive the job, so a job left running would show.
				require.Never(t, func() bool {
					_, err := os.Stat(out)
					return err == nil
				}, 400*time.Millisecond, 20*time.Millisecond)
			} else {
				require.FileExists(t, out)
			}
		})
	}
}

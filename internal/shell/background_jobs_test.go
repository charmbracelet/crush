package shell

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// goroutineRunning reports whether any goroutine's stack contains frame.
func goroutineRunning(frame string) bool {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return strings.Contains(string(buf[:n]), frame)
		}
		buf = make([]byte, 2*len(buf))
	}
}

// startLikeBashTool runs command the way the bash tool does: on a shell
// whose context outlives the call. The context is cancelled at cleanup so
// a failing run does not leave work spinning for the rest of the tests.
func startLikeBashTool(t *testing.T, opts *Options, command string) *BackgroundShell {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	manager := newBackgroundShellManager()
	bgShell, err := manager.Start(ctx, JobScope{}, opts, command, "", testMaxJobs)
	require.NoError(t, err)
	waitCtx, waitCancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer waitCancel()
	require.True(t, bgShell.WaitContext(waitCtx), "command never returned")
	return bgShell
}

// A builtin started with & runs on a goroutine inside Crush, with no PID for
// anything to find, so it must stop when the command that started it does.
func TestBackgroundedBuiltinStopsWithCommand(t *testing.T) {
	for _, tc := range []struct{ command, frame string }{
		{"yes > /dev/null & sleep 0.2", "coreutils/programs/yes.(*Prog).repeat"},
		{"yes | cat > /dev/null & sleep 0.2", "coreutils/programs/cat.(*Prog).cat"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			bgShell := startLikeBashTool(t, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, tc.command)
			_, _, _, err := bgShell.GetOutput()
			require.NoError(t, err)
			require.False(t, goroutineRunning(tc.frame), "%q still running after its command returned", tc.command)
		})
	}
}

// Jobs a command waits for still finish normally.
func TestBackgroundedJobsCanBeWaitedFor(t *testing.T) {
	t.Parallel()
	bgShell := startLikeBashTool(t, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "(sleep 0.2; echo a) & echo b; wait")
	stdout, stderr, _, err := bgShell.GetOutput()
	require.NoError(t, err, "stderr=%q", stderr)
	require.Equal(t, "b\na\n", stdout)
}

// A run_in_background job keeps what it started with & for as long as the
// job runs, and stops it when the job is killed.
func TestBackgroundJobKeepsItsJobsUntilKilled(t *testing.T) {
	manager := newBackgroundShellManager()
	bgShell, err := manager.Start(context.Background(), JobScope{}, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "yes > /dev/null & wait", "", testMaxJobs)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Kill(context.Background(), bgShell.ID) })

	const frame = "coreutils/programs/yes.(*Prog).repeat"
	require.Eventually(t, func() bool { return goroutineRunning(frame) }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	require.False(t, bgShell.IsDone())

	require.NoError(t, manager.Kill(t.Context(), bgShell.ID))
	require.False(t, goroutineRunning(frame), "yes still running after its job was killed")
}

// A config value's $(...) must not leave its & jobs running either.
func TestExpandValueStopsBackgroundedJobs(t *testing.T) {
	value, err := ExpandValue(t.Context(), "$(yes > /dev/null & sleep 0.2; echo hi)", os.Environ())
	require.NoError(t, err)
	require.Equal(t, "hi", value)
	require.False(t, goroutineRunning("coreutils/programs/yes.(*Prog).repeat"), "yes still running after its value was expanded")
}

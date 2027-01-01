package shell

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBackgroundShellManager_Start(t *testing.T) {
	t.Skip("Skipping this until I figure out why its flaky")
	t.Parallel()

	ctx := t.Context()
	workingDir := t.TempDir()
	manager := newBackgroundShellManager()

	bgShell, err := manager.Start(ctx, JobScope{}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "echo 'hello world'", "", testMaxJobs)
	if err != nil {
		t.Fatalf("failed to start background shell: %v", err)
	}

	if bgShell.ID == "" {
		t.Error("expected shell ID to be non-empty")
	}

	// Wait for the command to complete
	bgShell.Wait()

	stdout, stderr, done, err := bgShell.GetOutput()
	if !done {
		t.Error("expected shell to be done")
	}

	if err != nil {
		t.Errorf("expected no error, got: %v", err)
	}

	if !strings.Contains(stdout, "hello world") {
		t.Errorf("expected stdout to contain 'hello world', got: %s", stdout)
	}

	if stderr != "" {
		t.Errorf("expected empty stderr, got: %s", stderr)
	}
}

func TestBackgroundShellManager_Get(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	workingDir := t.TempDir()
	manager := newBackgroundShellManager()

	bgShell, err := manager.Start(ctx, JobScope{}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "echo 'test'", "", testMaxJobs)
	if err != nil {
		t.Fatalf("failed to start background shell: %v", err)
	}

	// Retrieve the shell
	retrieved, ok := manager.Get(bgShell.ID)
	if !ok {
		t.Error("expected to find the background shell")
	}

	if retrieved.ID != bgShell.ID {
		t.Errorf("expected shell ID %s, got %s", bgShell.ID, retrieved.ID)
	}

	// Clean up
	manager.Kill(ctx, bgShell.ID)
}

func TestBackgroundShellManager_Kill(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	workingDir := t.TempDir()
	manager := newBackgroundShellManager()

	// Start a long-running command
	bgShell, err := manager.Start(ctx, JobScope{}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "sleep 10", "", testMaxJobs)
	if err != nil {
		t.Fatalf("failed to start background shell: %v", err)
	}

	// Kill it
	err = manager.Kill(ctx, bgShell.ID)
	if err != nil {
		t.Errorf("failed to kill background shell: %v", err)
	}

	// Verify it's no longer in the manager
	_, ok := manager.Get(bgShell.ID)
	if ok {
		t.Error("expected shell to be removed after kill")
	}

	// Verify the shell is done
	if !bgShell.IsDone() {
		t.Error("expected shell to be done after kill")
	}
}

func TestBackgroundShellManager_KillNonExistent(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()

	err := manager.Kill(t.Context(), "non-existent-id")
	if err == nil {
		t.Error("expected error when killing non-existent shell")
	}
}

func TestBackgroundShell_IsDone(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	workingDir := t.TempDir()
	manager := newBackgroundShellManager()

	bgShell, err := manager.Start(ctx, JobScope{}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "echo 'quick'", "", testMaxJobs)
	if err != nil {
		t.Fatalf("failed to start background shell: %v", err)
	}

	// Wait for the command to complete (Windows is slower to spin up).
	require.Eventually(t, bgShell.IsDone, 5*time.Second, 50*time.Millisecond, "expected shell to be done")

	// Clean up
	manager.Kill(ctx, bgShell.ID)
}

func TestBackgroundShell_WithBlockFuncs(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	workingDir := t.TempDir()
	manager := newBackgroundShellManager()

	blockFuncs := []BlockFunc{
		CommandsBlocker([]string{"curl", "wget"}),
	}

	bgShell, err := manager.Start(ctx, JobScope{}, &Options{WorkingDir: workingDir, BlockFuncs: blockFuncs, Coreutils: CoreutilsTurtle}, "curl example.com", "", testMaxJobs)
	if err != nil {
		t.Fatalf("failed to start background shell: %v", err)
	}

	// Wait for the command to complete
	bgShell.Wait()

	stdout, stderr, done, execErr := bgShell.GetOutput()
	if !done {
		t.Error("expected shell to be done")
	}

	// The command should have been blocked
	output := stdout + stderr
	if !strings.Contains(output, "is a dangerous command") && execErr == nil {
		t.Errorf("expected command to be blocked, got stdout: %s, stderr: %s, err: %v", stdout, stderr, execErr)
	}

	// Clean up
	manager.Kill(ctx, bgShell.ID)
}

func TestBackgroundShellManager_List(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping flacky test on windows")
	}

	t.Parallel()

	ctx := t.Context()
	workingDir := t.TempDir()
	manager := newBackgroundShellManager()

	// Start two shells
	bgShell1, err := manager.Start(ctx, JobScope{}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "sleep 1", "", testMaxJobs)
	if err != nil {
		t.Fatalf("failed to start first background shell: %v", err)
	}

	bgShell2, err := manager.Start(ctx, JobScope{}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "sleep 1", "", testMaxJobs)
	if err != nil {
		t.Fatalf("failed to start second background shell: %v", err)
	}

	ids := manager.List()

	// Check that both shells are in the list
	found1 := false
	found2 := false
	for _, id := range ids {
		if id == bgShell1.ID {
			found1 = true
		}
		if id == bgShell2.ID {
			found2 = true
		}
	}

	if !found1 {
		t.Errorf("expected to find shell %s in list", bgShell1.ID)
	}
	if !found2 {
		t.Errorf("expected to find shell %s in list", bgShell2.ID)
	}

	// Clean up
	manager.Kill(ctx, bgShell1.ID)
	manager.Kill(ctx, bgShell2.ID)
}

func TestBackgroundShellManager_KillAll(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	workingDir := t.TempDir()
	manager := newBackgroundShellManager()

	// Start multiple long-running shells
	shell1, err := manager.Start(ctx, JobScope{}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "sleep 10", "", testMaxJobs)
	if err != nil {
		t.Fatalf("failed to start shell 1: %v", err)
	}

	shell2, err := manager.Start(ctx, JobScope{}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "sleep 10", "", testMaxJobs)
	if err != nil {
		t.Fatalf("failed to start shell 2: %v", err)
	}

	shell3, err := manager.Start(ctx, JobScope{}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "sleep 10", "", testMaxJobs)
	if err != nil {
		t.Fatalf("failed to start shell 3: %v", err)
	}

	// Verify shells are running
	if shell1.IsDone() || shell2.IsDone() || shell3.IsDone() {
		t.Error("shells should not be done yet")
	}

	// Kill all shells
	manager.KillAll(t.Context())

	// Verify all shells are done
	if !shell1.IsDone() {
		t.Error("shell1 should be done after KillAll")
	}
	if !shell2.IsDone() {
		t.Error("shell2 should be done after KillAll")
	}
	if !shell3.IsDone() {
		t.Error("shell3 should be done after KillAll")
	}

	// Verify they're removed from the manager
	if _, ok := manager.Get(shell1.ID); ok {
		t.Error("shell1 should be removed from manager")
	}
	if _, ok := manager.Get(shell2.ID); ok {
		t.Error("shell2 should be removed from manager")
	}
	if _, ok := manager.Get(shell3.ID); ok {
		t.Error("shell3 should be removed from manager")
	}

	// Verify list is empty (or doesn't contain our shells)
	ids := manager.List()
	for _, id := range ids {
		if id == shell1.ID || id == shell2.ID || id == shell3.ID {
			t.Errorf("shell %s should not be in list after KillAll", id)
		}
	}
}

func TestBackgroundShellManager_KillAll_Timeout(t *testing.T) {
	t.Parallel()

	// XXX: can't use synctest here - causes --race to trip.

	workingDir := t.TempDir()
	manager := newBackgroundShellManager()

	// Start a shell that traps signals and ignores cancellation.
	_, err := manager.Start(t.Context(), JobScope{}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "trap '' TERM INT; sleep 60", "", testMaxJobs)
	require.NoError(t, err)

	// Short timeout to test the timeout path.
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	t.Cleanup(cancel)

	start := time.Now()
	manager.KillAll(ctx)

	elapsed := time.Since(start)

	// Must return promptly after timeout, not hang for 60 seconds.
	require.Less(t, elapsed, 2*time.Second)
}

// TestBackgroundShellManager_KillOwned guards that tearing down one
// workspace kills only the shells it owns.
func TestBackgroundShellManager_KillOwned(t *testing.T) {
	t.Parallel()

	workingDir := t.TempDir()
	manager := newBackgroundShellManager()

	shellA, err := manager.Start(t.Context(), JobScope{Owner: "a"}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "sleep 10", "", testMaxJobs)
	require.NoError(t, err)
	shellB, err := manager.Start(t.Context(), JobScope{Owner: "b"}, &Options{WorkingDir: workingDir, Coreutils: CoreutilsTurtle}, "sleep 10", "", testMaxJobs)
	require.NoError(t, err)

	manager.KillOwned(t.Context(), "a")

	require.True(t, shellA.IsDone())
	require.False(t, shellB.IsDone())
	require.Equal(t, []string{shellB.ID}, manager.List())
	require.NoError(t, manager.Kill(t.Context(), shellB.ID))
}

func TestBackgroundShell_WaitContext_Completed(t *testing.T) {
	t.Parallel()

	done := make(chan struct{})
	close(done)

	bgShell := &BackgroundShell{done: done}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	t.Cleanup(cancel)

	require.True(t, bgShell.WaitContext(ctx))
}

func TestBackgroundShell_WaitContext_Canceled(t *testing.T) {
	t.Parallel()

	bgShell := &BackgroundShell{done: make(chan struct{})}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.False(t, bgShell.WaitContext(ctx))
}

const testMaxJobs = 50

// track registers a fake job with the manager. completedAt is in Unix
// seconds; when it is zero the job counts as still running.
func track(m *BackgroundShellManager, id string, completedAt int64) {
	bgShell := &BackgroundShell{
		ID:     id,
		done:   make(chan struct{}),
		stdout: newCappedBuffer(maxKeptOutput),
		stderr: newCappedBuffer(maxKeptOutput),
		cancel: func() {},
	}
	if completedAt > 0 {
		bgShell.completedAt.Store(completedAt * int64(time.Second))
		close(bgShell.done)
	}
	m.shells[id] = bgShell
}

func TestBackgroundShellManager_FinishedJobsDoNotBlockStart(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	for i := range testMaxJobs {
		track(manager, fmt.Sprintf("done-%d", i), time.Now().Unix())
	}

	bgShell, err := manager.Start(t.Context(), JobScope{}, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "echo hi", "", testMaxJobs)
	require.NoError(t, err)
	require.NotEmpty(t, bgShell.ID)
	bgShell.Wait()
}

func TestBackgroundShellManager_RunningJobsBlockStart(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	track(manager, "running-0", 0)
	track(manager, "running-1", 0)

	_, err := manager.Start(t.Context(), JobScope{}, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "echo hi", "", 2)
	require.ErrorContains(t, err, "maximum number of running background jobs in this session (2)")

	bgShell, err := manager.Start(t.Context(), JobScope{}, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "echo hi", "", 3)
	require.NoError(t, err, "a higher limit admits the job")
	bgShell.Wait()
}

// Output stays readable for the retention period and no longer.
func TestBackgroundShellManager_DropsStaleFinishedJobs(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	now := time.Now()
	track(manager, "stale", now.Add(-CompletedJobRetention).Unix()-1)
	track(manager, "fresh", now.Unix())

	bgShell, err := manager.Start(t.Context(), JobScope{}, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "echo hi", "", testMaxJobs)
	require.NoError(t, err)
	bgShell.Wait()

	_, ok := manager.Get("stale")
	require.False(t, ok, "a job past its retention window is dropped")
	_, ok = manager.Get("fresh")
	require.True(t, ok, "a recently finished job stays readable")
}

func TestBackgroundShellManager_PruneDropsOldestFinished(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	now := time.Now().Unix()
	for i := range MaxFinishedJobs + 1 {
		track(manager, fmt.Sprintf("done-%d", i), now+int64(i))
	}
	track(manager, "running", 0)

	bgShell, err := manager.Start(t.Context(), JobScope{}, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 1", "", testMaxJobs)
	require.NoError(t, err)

	require.Len(t, manager.List(), MaxFinishedJobs+2)
	_, ok := manager.Get("done-0")
	require.False(t, ok, "oldest finished job should have been dropped")
	_, ok = manager.Get("done-1")
	require.True(t, ok, "only the excess is dropped")
	_, ok = manager.Get("running")
	require.True(t, ok, "running jobs must never be dropped")

	require.NoError(t, manager.Kill(t.Context(), bgShell.ID))
}

func TestBackgroundShellManager_PruneBoundsFinishedOutput(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	manager.maxFinishedOutput = 2*1024 + 512
	out := []byte(strings.Repeat("x", 1024))
	now := time.Now().Unix()
	for i := range 4 {
		id := fmt.Sprintf("done-%d", i)
		track(manager, id, now+int64(i))
		_, err := manager.shells[id].stdout.Write(out)
		require.NoError(t, err)
	}
	track(manager, "running", 0)
	_, err := manager.shells["running"].stdout.Write([]byte(strings.Repeat("x", 4096)))
	require.NoError(t, err)

	manager.mu.Lock()
	manager.prune()
	require.Equal(t, 1, manager.runningTotal())
	manager.mu.Unlock()

	for _, id := range []string{"done-0", "done-1"} {
		_, ok := manager.Get(id)
		require.False(t, ok, "oldest finished jobs beyond the byte budget are dropped")
	}
	for _, id := range []string{"done-2", "done-3", "running"} {
		_, ok := manager.Get(id)
		require.True(t, ok, "newer finished jobs and running jobs are kept")
	}
}

func TestBackgroundShellManager_PrunesWhenJobFinishes(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	bgShell, err := manager.Start(t.Context(), JobScope{}, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 0.5", "", testMaxJobs)
	require.NoError(t, err)

	manager.mu.Lock()
	track(manager, "stale", time.Now().Add(-CompletedJobRetention).Unix()-1)
	manager.mu.Unlock()

	bgShell.Wait()
	_, ok := manager.Get("stale")
	require.False(t, ok, "finishing a job prunes without waiting for the next Start")
	_, ok = manager.Get(bgShell.ID)
	require.True(t, ok, "the job that just finished stays readable")
}

func TestBackgroundShellManager_Scoped(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	t.Cleanup(func() { manager.KillAll(context.Background()) })
	mine := JobScope{Owner: "app", Session: "a"}
	theirs := JobScope{Owner: "app", Session: "b"}

	running, err := manager.Start(t.Context(), mine, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 10", "", testMaxJobs)
	require.NoError(t, err)
	finished, err := manager.Start(t.Context(), mine, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "true", "", testMaxJobs)
	require.NoError(t, err)
	finished.Wait()
	other, err := manager.Start(t.Context(), theirs, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 10", "", testMaxJobs)
	require.NoError(t, err)
	foreground, err := manager.Start(t.Context(), mine, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 10", "", testMaxJobs)
	require.NoError(t, err)
	for _, job := range []*BackgroundShell{running, finished, other} {
		job.MarkBackground("")
	}

	_, ok := manager.Lookup(mine, other.ID)
	require.False(t, ok)
	got, ok := manager.Lookup(mine, running.ID)
	require.True(t, ok)
	require.Same(t, running, got)
	_, ok = manager.Lookup(mine, foreground.ID)
	require.False(t, ok, "a foreground shell is not reachable by ID")

	// Compare identities: require.Equal would deep-read the shells while
	// the running one is still writing to itself.
	jobs := manager.Jobs(mine)
	require.Len(t, jobs, 2)
	require.Same(t, running, jobs[0])
	require.Same(t, finished, jobs[1])
	require.Equal(t, 1, manager.Running(mine))
	require.Equal(t, 1, manager.Running(theirs))
}

// TestBackgroundShellManager_JobsKeepStartOrderOnEqualTimes guards that jobs
// started within one clock tick, as on Windows, still list in start order.
func TestBackgroundShellManager_JobsKeepStartOrderOnEqualTimes(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	now := time.Now()
	var want []*BackgroundShell
	for i := range 20 {
		track(manager, fmt.Sprintf("%03X", i), 0)
		job := manager.shells[fmt.Sprintf("%03X", i)]
		job.StartedAt = now
		job.seq = uint64(i)
		job.background.Store(true)
		want = append(want, job)
	}

	for range 20 {
		got := manager.Jobs(JobScope{})
		require.Len(t, got, len(want))
		for i := range want {
			require.Same(t, want[i], got[i])
		}
	}
}

// stubbornCommand outlives a cancel until the SIGKILL after the grace
// period. It must be a real process: the in-process sleep ends at once.
const stubbornCommand = `sh -c 'trap "" INT; exec sleep 31'`

// requireStubbornProcesses skips where a cancel cannot be ignored.
func requireStubbornProcesses(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no SIGINT to ignore")
	}
}

// TestBackgroundShellManager_KillTracksUntilExit guards that a shell whose
// kill gave up waiting stays visible to shutdown until it exits, and is
// forgotten once it does.
func TestBackgroundShellManager_KillTracksUntilExit(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	t.Cleanup(func() { manager.KillAll(context.Background()) })
	scope := JobScope{Owner: "app", Session: "a"}
	requireStubbornProcesses(t)
	job, err := manager.Start(t.Context(), scope, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, stubbornCommand, "", testMaxJobs)
	require.NoError(t, err)
	job.MarkBackground("")
	time.Sleep(200 * time.Millisecond)

	gaveUp, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorContains(t, manager.Kill(gaveUp, job.ID), "may still be exiting")

	_, tracked := manager.Get(job.ID)
	require.True(t, tracked, "shutdown must still find a shell that is exiting")
	require.Empty(t, manager.Jobs(scope), "a killed shell is no longer listed")
	require.Zero(t, manager.Running(scope))

	_, ok := manager.Lookup(scope, job.ID)
	require.True(t, ok, "a kill that gave up can be retried by ID")

	next, err := manager.Start(t.Context(), scope, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "true", "", 1)
	require.NoError(t, err, "a killed shell gives its session slot back")
	next.Wait()

	require.True(t, job.WaitContext(t.Context()))
	require.Eventually(t, func() bool {
		_, tracked := manager.Get(job.ID)
		return !tracked
	}, time.Second, 10*time.Millisecond, "an exited shell must be forgotten")
}

func TestBackgroundShellManager_KillForgetsExitedShell(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	job, err := manager.Start(t.Context(), JobScope{}, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 30", "", testMaxJobs)
	require.NoError(t, err)

	require.NoError(t, manager.Kill(t.Context(), job.ID))
	_, tracked := manager.Get(job.ID)
	require.False(t, tracked)
}

// TestBackgroundShellManager_JobCapPerSession guards that the running-job
// cap is counted per session, so one session filling it does not block
// another.
func TestBackgroundShellManager_JobCapPerSession(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	t.Cleanup(func() { manager.KillAll(context.Background()) })
	busy := JobScope{Owner: "app", Session: "busy"}
	idle := JobScope{Owner: "app", Session: "idle"}

	for range 2 {
		_, err := manager.Start(t.Context(), busy, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 10", "", 2)
		require.NoError(t, err)
	}
	_, err := manager.Start(t.Context(), busy, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 10", "", 2)
	require.ErrorContains(t, err, "in this session (2)")

	job, err := manager.Start(t.Context(), idle, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "true", "", 2)
	require.NoError(t, err, "another session still has its own slots")
	job.Wait()
}

// TestBackgroundShellManager_TotalCap guards that the running-job ceiling
// across every session holds even when each session stays under its own
// limit, and that a killed shell still exiting counts against it.
func TestBackgroundShellManager_TotalCap(t *testing.T) {
	t.Parallel()

	manager := newBackgroundShellManager()
	manager.maxTotal = 2
	t.Cleanup(func() { manager.KillAll(context.Background()) })
	a := JobScope{Owner: "app", Session: "a"}
	b := JobScope{Owner: "app", Session: "b"}

	_, err := manager.Start(t.Context(), a, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 10", "", 2)
	require.NoError(t, err)
	requireStubbornProcesses(t)
	stubborn, err := manager.Start(t.Context(), b, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, stubbornCommand, "", 2)
	require.NoError(t, err)
	stubborn.MarkBackground("")
	time.Sleep(200 * time.Millisecond)

	_, err = manager.Start(t.Context(), b, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 10", "", 2)
	require.ErrorContains(t, err, "across all sessions (2)")

	gaveUp, cancel := context.WithCancel(t.Context())
	cancel()
	require.Error(t, manager.Kill(gaveUp, stubborn.ID))
	if !stubborn.IsDone() {
		_, err = manager.Start(t.Context(), b, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 10", "", 2)
		require.ErrorContains(t, err, "across all sessions", "a shell still exiting is a live process")
	}

	_, err = manager.Start(t.Context(), a, &Options{WorkingDir: t.TempDir(), Coreutils: CoreutilsTurtle}, "sleep 10", "", 5)
	require.NoError(t, err, "a higher per-session limit raises the ceiling")
}

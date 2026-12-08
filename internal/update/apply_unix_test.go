//go:build !windows

package update

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/lock"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestRunOutlivesCrush verifies that a package manager running in the
// background can outlive Crush without harm: it leads a session of its
// own, which closing the terminal does not hang up, and it holds the
// update lock until it is done, so another Crush cannot start a second
// update meanwhile.
func TestRunOutlivesCrush(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	lockPath := filepath.Join(dir, "update.lock")
	held, _, err := lock.TryFileHandle(lockPath)
	require.NoError(t, err)

	// The command prints its pid, which reaches the test as progress.
	pids := make(chan int, 1)
	report := func(p Progress) {
		if s, ok := strings.CutPrefix(p.Status, "pid "); ok {
			if pid, err := strconv.Atoi(s); err == nil {
				select {
				case pids <- pid:
				default:
				}
			}
		}
	}
	j := job{report: report, work: dir, held: held}
	done := make(chan error, 1)
	go func() { done <- j.run(t.Context(), []string{"sh", "-c", "echo pid $$; sleep 1"}, "Installing") }()

	var pid int
	select {
	case pid = <-pids:
	case <-time.After(5 * time.Second):
		t.Fatal("the command never started")
	}
	sid, err := unix.Getsid(pid)
	require.NoError(t, err)
	require.Equal(t, pid, sid, "the command leads a session of its own")

	// Crush exiting closes its copy of the lock without unlocking it.
	require.NoError(t, held.Close())
	_, err = lock.TryFile(lockPath)
	require.ErrorIs(t, err, lock.ErrContended, "the command still holds the lock")

	require.NoError(t, <-done)
	release, err := lock.TryFile(lockPath)
	require.NoError(t, err, "the lock is free once the command is done")
	release()
}

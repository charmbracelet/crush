//go:build !windows

package lock

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestTryFileHandle_ChildKeepsLock verifies that a child process that
// inherits the locked file keeps the lock after this process lets go of
// it, as it would by exiting, and frees it when the child exits.
func TestTryFileHandle_ChildKeepsLock(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "test.lock")
	f, _, err := TryFileHandle(path)
	require.NoError(t, err)

	child := exec.CommandContext(t.Context(), "sleep", "30")
	child.ExtraFiles = []*os.File{f}
	require.NoError(t, child.Start())
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})

	// Closing the file without unlocking it is what exiting does.
	require.NoError(t, f.Close())
	_, err = TryFile(path)
	require.ErrorIs(t, err, ErrContended, "the child holds the lock")

	require.NoError(t, child.Process.Kill())
	_ = child.Wait()
	release, err := TryFile(path)
	require.NoError(t, err, "the lock is free once the child is gone")
	release()
}

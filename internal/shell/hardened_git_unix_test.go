//go:build !windows

package shell

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeGit puts a git that runs script first on PATH.
func fakeGit(t *testing.T, script string) {
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A git that is interrupted must not leave its children behind,
// such as a credential helper or hook that git started.
func TestHardenedGitInterruptKillsChildren(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	fakeGit(t, "sleep 60 >/dev/null 2>&1 &\necho $! > '"+pidFile+"'\nwait\n")

	// Interrupt git only once its child runs: starting a new script can take
	// longer than any timeout worth waiting for.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := HardenedGit(ctx, dir, "status")
		done <- err
	}()
	var pid int
	require.Eventually(t, func() bool {
		raw, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		return pid > 0
	}, 4*time.Second, 5*time.Millisecond, "git's child did not start")
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	require.Eventually(t, func() bool {
		return syscall.Kill(pid, 0) == syscall.ESRCH
	}, 2*time.Second, 20*time.Millisecond, "git's child outlived the interrupt")
}

// Crush's own git reads must not take optional locks such as the index
// refresh lock, which would make the user's concurrent git fail.
func TestHardenedGitSkipsOptionalLocks(t *testing.T) {
	fakeGit(t, "echo \"$GIT_OPTIONAL_LOCKS\"\n")
	out, err := HardenedGit(t.Context(), t.TempDir(), "status")
	require.NoError(t, err)
	require.Equal(t, "0\n", out)
}

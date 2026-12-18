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

// A git that hangs past the timeout must not leave its children behind,
// such as a credential helper or hook that git started.
func TestHardenedGitTimeoutKillsChildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	fakeGit(t, "sleep 60 >/dev/null 2>&1 &\necho $! > '"+pidFile+"'\nwait\n")

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := HardenedGit(ctx, t.TempDir(), "status")
	require.ErrorIs(t, err, context.DeadlineExceeded)

	raw, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	require.Eventually(t, func() bool {
		return syscall.Kill(pid, 0) == syscall.ESRCH
	}, 2*time.Second, 20*time.Millisecond, "git's child outlived the timeout")
}

// Crush's own git reads must not take optional locks such as the index
// refresh lock, which would make the user's concurrent git fail.
func TestHardenedGitSkipsOptionalLocks(t *testing.T) {
	fakeGit(t, "echo \"$GIT_OPTIONAL_LOCKS\"\n")
	out, err := HardenedGit(t.Context(), t.TempDir(), "status")
	require.NoError(t, err)
	require.Equal(t, "0\n", out)
}

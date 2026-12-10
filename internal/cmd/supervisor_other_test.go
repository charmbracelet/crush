//go:build !windows

package cmd

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/server"
	"github.com/stretchr/testify/require"
)

// TestStartDetachedServer_RustSpawnTarget covers the spawn seam named
// in the brief: with CRUSH_SUPERVISOR=rust and CRUSH_SUPERVISOR_BIN
// set, the detached spawn execs that binary directly (no `crush
// server` prefix), forwards --host, and marks the child spawned so
// the supervisor keeps its idle shutdown.
func TestStartDetachedServer_RustSpawnTarget(t *testing.T) {
	// Not parallel: it swaps startDetached and sets env vars and the
	// package-level clientHost.
	bin := filepath.Join(t.TempDir(), "fake-supervisor")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755))
	t.Setenv(supervisorEnv, "rust")
	t.Setenv(supervisorBinEnv, bin)
	t.Setenv("CRUSH_CACHE_DIR", t.TempDir())

	origHost := clientHost
	t.Cleanup(func() { clientHost = origHost })
	clientHost = "tcp://127.0.0.1:9"
	require.NotEqual(t, server.DefaultHost(), clientHost)

	hostURL, err := url.Parse(clientHost)
	require.NoError(t, err)

	orig := startDetached
	t.Cleanup(func() { startDetached = orig })
	var got *exec.Cmd
	startDetached = func(newCmd func() *exec.Cmd) (*exec.Cmd, error) {
		got = newCmd()
		return got, nil
	}

	_, err = startDetachedServer(commandWithContext(t.Context()), hostURL)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, bin, got.Path)
	require.Equal(t, []string{"--host", "tcp://127.0.0.1:9"}, got.Args[1:])
	require.Contains(t, got.Env, spawnedServerEnv+"=1",
		"the supervisor must know it was spawned so it keeps idle shutdown")
}

//go:build !windows

package cmd

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// TestEnsureServer_WedgedServer guards a stopped (SIGSTOP) or deadlocked
// server making the client spawn a replacement that can never bind the
// address, failing after ~10s with "address already in use". The kernel
// accepts connections on the wedged server's behalf, so the socket looks
// live; only the version check times out.
func TestEnsureServer_WedgedServer(t *testing.T) {
	// Not parallel: it swaps package vars and sets env vars.
	dir := t.TempDir()
	t.Setenv("CRUSH_CACHE_DIR", filepath.Join(dir, "cache"))

	origTimeout := versionCheckTimeout
	versionCheckTimeout = 100 * time.Millisecond
	t.Cleanup(func() { versionCheckTimeout = origTimeout })

	var spawns atomic.Int32
	origSpawn := startDetachedServer
	startDetachedServer = func(*cobra.Command, *url.URL) (*spawnedServer, error) {
		spawns.Add(1)
		return nil, nil
	}
	t.Cleanup(func() { startDetachedServer = origSpawn })

	// A listener that is never accepted from stands in for the wedged
	// server.
	sock := filepath.Join(dir, "c.sock")
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sock)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	err = ensureServer(commandWithContext(t.Context()), &url.URL{Scheme: "unix", Host: sock})
	require.ErrorContains(t, err, "is not responding")
	require.Zero(t, spawns.Load(), "a replacement cannot bind the wedged server's address")
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		require.ErrorContains(t, err, "kill -CONT "+strconv.Itoa(os.Getpid()),
			"the error must name the process to resume or stop")
	}
	_, statErr := os.Stat(sock)
	require.NoError(t, statErr, "the live server's socket must not be removed")
}

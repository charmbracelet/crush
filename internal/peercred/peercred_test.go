//go:build !windows

package peercred

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPID checks that the peer's process ID is read even from a listener that never accepts, as a wedged server would.
func TestPID(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("peer process IDs are only read on Linux and macOS")
	}

	// Keep it short: macOS caps socket paths at 104 bytes.
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", path) //nolint:noctx
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	conn, err := net.Dial("unix", path) //nolint:noctx
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	pid, err := PID(conn)
	require.NoError(t, err)
	require.Equal(t, os.Getpid(), pid)
}

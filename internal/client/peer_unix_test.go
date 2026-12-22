//go:build !windows

package client

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/stretchr/testify/require"
)

// serveLocal serves h on a unix socket owned by the current user.
func serveLocal(t *testing.T, h http.Handler) (network, addr string) {
	t.Helper()
	// Not t.TempDir(), which holds the test's name: macOS caps socket paths
	// at 104 bytes.
	dir, err := os.MkdirTemp("/tmp", "crush-test-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", path) //nolint:noctx
	require.NoError(t, err)
	srv := &http.Server{Handler: h, Protocols: clienttest.Protocols()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "unix", path
}

// pretendOtherUser makes the client expect a server run by a uid other
// than ours, as if our own sockets belonged to another user.
func pretendOtherUser(t *testing.T) {
	t.Helper()
	realEUID := geteuid
	geteuid = func() int { return realEUID() + 1 }
	t.Cleanup(func() { geteuid = realEUID })
}

//go:build !windows

package sdk

import (
	"net"
	"net/http"
	"path/filepath"
	"testing"
)

// serveLocal serves h on a unix socket owned by the current user and
// returns its host.
func serveLocal(t *testing.T, h http.Handler) string {
	t.Helper()
	// Keep it short: macOS caps socket paths at 104 bytes.
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", path) //nolint:noctx
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "unix://" + path
}

// pretendOtherUser makes the client expect a server run by a uid other
// than ours, as if our own sockets belonged to another user.
func pretendOtherUser(t *testing.T) {
	t.Helper()
	realEUID := geteuid
	geteuid = func() int { return realEUID() + 1 }
	t.Cleanup(func() { geteuid = realEUID })
}

//go:build windows

package sdk

import (
	"net/http"
	"testing"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// serveLocal serves h on a named pipe created by the current user and
// returns its host.
func serveLocal(t *testing.T, h http.Handler) string {
	t.Helper()
	addr := `\\.\pipe\crush-sdk-test-` + newID()
	ln, err := winio.ListenPipe(addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "npipe://" + addr
}

// pretendOtherUser makes the client expect a pipe server run by a SID no
// process runs as, as if our own pipes belonged to another user.
func pretendOtherUser(t *testing.T) {
	t.Helper()
	realUser := currentUser
	currentUser = func() (*windows.SID, error) {
		return windows.CreateWellKnownSid(windows.WinWorldSid)
	}
	t.Cleanup(func() { currentUser = realUser })
}

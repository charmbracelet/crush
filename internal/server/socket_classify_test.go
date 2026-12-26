package server

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestIsStaleSocketErr_RefusedTCP covers a TCP server that died, which the TUI
// then has to start again. Windows has an error of its own for that.
func TestIsStaleSocketErr_RefusedTCP(t *testing.T) {
	t.Parallel()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, ln.Close())
	_, err = (&net.Dialer{}).DialContext(t.Context(), "tcp", ln.Addr().String())
	require.True(t, IsStaleSocketErr(err), "got %v", err)
}

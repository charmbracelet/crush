package client

import (
	"net"
	"testing"

	"github.com/charmbracelet/crush/internal/server"
	"github.com/stretchr/testify/require"
)

const testToken = "s3cret-token-for-tests"

// startTCPServer serves a real server over TCP on a loopback port, with
// token required when it is not empty, and returns its address.
func startTCPServer(t *testing.T, token string) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := server.NewServer(nil, "tcp", ln.Addr().String())
	srv.SetAuthToken(token)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

func TestClientAuthEndToEnd(t *testing.T) {
	t.Parallel()
	addr := startTCPServer(t, testToken)

	t.Run("without token", func(t *testing.T) {
		t.Parallel()
		c, err := NewClient("", "tcp", addr)
		require.NoError(t, err)

		// Health is open, so readiness probing works without a token.
		require.NoError(t, c.Health(t.Context()))

		_, err = c.VersionInfo(t.Context())
		require.ErrorIs(t, err, ErrUnauthorized)
		_, err = c.ListWorkspaces(t.Context())
		require.Error(t, err)
		_, err = c.SubscribeEvents(t.Context(), "ws")
		require.ErrorIs(t, err, ErrUnauthorized)
	})

	t.Run("wrong token", func(t *testing.T) {
		t.Parallel()
		c, err := NewClient("", "tcp", addr)
		require.NoError(t, err)
		c.SetAuthToken("wrong-token")
		_, err = c.VersionInfo(t.Context())
		require.ErrorIs(t, err, ErrUnauthorized)
	})

	t.Run("right token", func(t *testing.T) {
		t.Parallel()
		c, err := NewClient("", "tcp", addr)
		require.NoError(t, err)
		c.SetAuthToken(testToken)
		vi, err := c.VersionInfo(t.Context())
		require.NoError(t, err)
		require.NotEmpty(t, vi.Version)
		_, err = c.ListWorkspaces(t.Context())
		require.NoError(t, err)

		// The event stream carries the token too: an unknown workspace
		// is a 404, not a 401.
		_, err = c.SubscribeEvents(t.Context(), "missing")
		require.ErrorIs(t, err, ErrNotFound)
	})
}

func TestClientNoAuthServer(t *testing.T) {
	t.Parallel()
	addr := startTCPServer(t, "")
	c, err := NewClient("", "tcp", addr)
	require.NoError(t, err)
	_, err = c.VersionInfo(t.Context())
	require.NoError(t, err)
}

package cmd

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hostid"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// newVersionServer returns an unstarted server of this version that says it
// runs on hostID, and its address.
func newVersionServer(t *testing.T, hostID string) (*httptest.Server, *url.URL) {
	t.Helper()
	srv := clienttest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/version" {
			_ = json.NewEncoder(w).Encode(proto.VersionInfo{
				Version: version.Version, BuildID: version.BuildID, HostID: hostID,
			})
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &url.URL{Scheme: "tcp", Host: srv.Listener.Addr().String()}
}

// startAt starts srv at addr, where nothing listens.
func startAt(t *testing.T, srv *httptest.Server, addr string) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", addr)
	require.NoError(t, err)
	srv.Listener = ln
	srv.Start()
}

// inChildWithToken reruns the calling test in a child process, as
// ensureServer sets up logging (see runChildTest), with a token and a cache
// directory of its own. It reports whether this is that child.
func inChildWithToken(t *testing.T) bool {
	t.Helper()
	if os.Getenv(childTestEnv) == "1" {
		return true
	}
	t.Parallel()
	runChildTest(t, "CRUSH_CACHE_DIR="+t.TempDir(), config.ServerTokenEnv+"=a-token-for-tests-only")
	return false
}

// stubServerStart makes clients run start instead of starting a server.
func stubServerStart(t *testing.T, start func()) {
	t.Helper()
	orig := startDetachedServer
	t.Cleanup(func() { startDetachedServer = orig })
	startDetachedServer = func(*cobra.Command, *url.URL) (*spawnedServer, error) {
		start()
		return nil, nil
	}
}

// TestCheckMayStart covers where a client may start a server on its own:
// over TCP only on this machine, and only one that takes a token.
func TestCheckMayStart(t *testing.T) {
	const token = "a-token-for-tests-only"
	for _, tc := range []struct {
		name, scheme, addr, token string
		elsewhere                 bool
		want                      string // Part of the error, or empty for none.
	}{
		{name: "unix socket", scheme: "unix", addr: "/tmp/crush.sock"},
		{name: "loopback with a token", scheme: "tcp", addr: "127.0.0.1:1", token: token},
		{name: "loopback without a token", scheme: "tcp", addr: "127.0.0.1:1", want: config.ServerTokenEnv},
		{name: "another machine", scheme: "tcp", addr: "192.0.2.1:1", token: token, want: "on that machine"},
		{name: "tunnel that is down", scheme: "tcp", addr: "127.0.0.1:1", token: token, elsewhere: true, want: "tunnel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CRUSH_CACHE_DIR", t.TempDir())
			t.Setenv(config.ServerTokenEnv, tc.token)
			hostURL := &url.URL{Scheme: tc.scheme, Host: tc.addr}
			if tc.elsewhere {
				rememberWhere(hostURL, false)
			}
			err := checkMayStart(t.Context(), hostURL)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// TestEnsureServer_TCPStartsServer covers a client starting a server at a
// loopback address nothing listens on, and then using it.
func TestEnsureServer_TCPStartsServer(t *testing.T) {
	if !inChildWithToken(t) {
		return
	}
	srv, hostURL := newVersionServer(t, hostid.Get())
	require.NoError(t, srv.Listener.Close())

	starts := 0
	stubServerStart(t, func() {
		starts++
		startAt(t, srv, hostURL.Host)
	})
	for range 2 {
		require.NoError(t, ensureServer(commandWithContext(t.Context()), hostURL))
	}
	require.Equal(t, 1, starts)
}

// TestEnsureServer_TCPReplacesExitingServer covers a server that has
// committed to exiting: it still tells its version, but takes no workspace.
func TestEnsureServer_TCPReplacesExitingServer(t *testing.T) {
	if !inChildWithToken(t) {
		return
	}
	if hostid.Get() == "" {
		t.Skip("this machine has no ID, so no server can be told to run on it")
	}

	exiting, hostURL := newVersionServer(t, hostid.Get())
	version := exiting.Config.Handler
	exiting.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			time.AfterFunc(50*time.Millisecond, exiting.Close)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		version.ServeHTTP(w, r)
	})
	exiting.Start()

	starts := 0
	stubServerStart(t, func() {
		starts++
		next, _ := newVersionServer(t, hostid.Get())
		require.NoError(t, next.Listener.Close())
		startAt(t, next, hostURL.Host)
	})
	require.NoError(t, ensureServer(commandWithContext(t.Context()), hostURL))
	require.Equal(t, 1, starts)
}

// TestEnsureServer_TCPTunnelDown covers an SSH tunnel to a server on another
// machine going down: a server started here instead would run the agent on
// the wrong machine, and keep the tunnel from coming back.
func TestEnsureServer_TCPTunnelDown(t *testing.T) {
	if !inChildWithToken(t) {
		return
	}
	stubServerStart(t, func() { t.Error("started a server on this machine") })

	srv, hostURL := newVersionServer(t, "another-host")
	srv.Start()
	require.NoError(t, ensureServer(commandWithContext(t.Context()), hostURL))

	srv.Close()
	require.ErrorContains(t, ensureServer(commandWithContext(t.Context()), hostURL), "tunnel")
}

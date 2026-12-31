package cmd

import (
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/stretchr/testify/require"
)

func TestServerRunning(t *testing.T) {
	orig := clientHost
	t.Cleanup(func() { clientHost = orig })

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/health" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	addr := strings.TrimPrefix(srv.URL, "http://")

	clientHost = "tcp://" + addr
	running, err := serverRunning(t.Context())
	require.NoError(t, err)
	require.True(t, running)

	srv.Close()
	running, err = serverRunning(t.Context())
	require.NoError(t, err, "no server must mean local mode, not an error")
	require.False(t, running)
}

// TestServerRunning_UnresponsiveServer guards `crush run` falling back to
// local mode, and opening the database a live server holds, when the
// server is stopped (SIGSTOP) or wedged: the kernel still accepts its
// connections, but nothing answers.
func TestServerRunning_UnresponsiveServer(t *testing.T) {
	orig := clientHost
	t.Cleanup(func() { clientHost = orig })
	origTimeout := versionCheckTimeout
	versionCheckTimeout = 100 * time.Millisecond
	t.Cleanup(func() { versionCheckTimeout = origTimeout })

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	clientHost = "tcp://" + ln.Addr().String()
	running, err := serverRunning(t.Context())
	require.False(t, running)
	require.ErrorAs(t, err, new(errServerNotResponding))
	require.ErrorContains(t, err, ln.Addr().String())
}

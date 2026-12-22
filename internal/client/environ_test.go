package client

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/hostid"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// TestCreateWorkspace_KeepsEnvironmentOnItsHost covers a client handing its
// environment, secrets included, only to a server on the same machine, where
// the paths in it mean something.
func TestCreateWorkspace_KeepsEnvironmentOnItsHost(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// version answers the request for the server's version.
		version http.HandlerFunc
		local   bool // Serve on a socket rather than over TCP.
		want    bool
	}{
		{name: "same host over TCP", version: versionOn(hostid.Get()), want: hostid.Get() != ""},
		{name: "other host over TCP", version: versionOn("another-host")},
		{name: "unknown host over TCP", version: versionOn("")},
		{name: "no answer over TCP", version: http.NotFound},
		{name: "unknown host over a socket", version: versionOn(""), local: true, want: true},
		{name: "other host over a forwarded socket", version: versionOn("another-host"), local: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got proto.Workspace
			mux := http.NewServeMux()
			mux.HandleFunc("GET /v1/version", tc.version)
			mux.HandleFunc("POST /v1/workspaces", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&got)
				_ = json.NewEncoder(w).Encode(proto.Workspace{ID: "ws"})
			})
			network, addr := "tcp", ""
			if tc.local {
				network, addr = serveLocal(t, mux)
			} else {
				srv := clienttest.NewServer(mux)
				t.Cleanup(srv.Close)
				u, err := url.Parse(srv.URL)
				require.NoError(t, err)
				addr = u.Host
			}
			c, err := NewClient(t.TempDir(), network, addr)
			require.NoError(t, err)

			_, err = c.CreateWorkspace(t.Context(), proto.Workspace{Env: []string{"SECRET=x"}, FullEnv: true})
			require.NoError(t, err)
			if tc.want {
				require.Equal(t, []string{"SECRET=x"}, got.Env)
			} else {
				require.Empty(t, got.Env)
			}
			require.Equal(t, tc.want, got.FullEnv)
		})
	}
}

func versionOn(hostID string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(proto.VersionInfo{HostID: hostID})
	}
}

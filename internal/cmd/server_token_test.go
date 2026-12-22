package cmd

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"testing"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/server"
	"github.com/stretchr/testify/require"
)

// TestNewClient_Token covers where a client gets the token of a TCP server,
// that it sends nothing without one, and that the token stays out of the
// environment it hands the server.
func TestNewClient_Token(t *testing.T) {
	t.Setenv("CRUSH_CACHE_DIR", t.TempDir())
	t.Setenv(server.TokenEnv, "")

	var auth []string
	var env []string
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		var ws proto.Workspace
		if json.NewDecoder(r.Body).Decode(&ws) == nil {
			env = ws.Env
		}
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	hostURL, err := server.ParseHostURL("tcp://" + u.Host)
	require.NoError(t, err)
	c, err := newClient("", hostURL)
	require.NoError(t, err)

	create := func() error {
		_, err := c.CreateWorkspace(t.Context(), proto.Workspace{Env: []string{"A=1", server.TokenEnv + "=secret"}})
		return err
	}

	require.ErrorContains(t, create(), server.TokenEnv)
	require.Empty(t, auth, "a client without a token must not contact the server")

	_, err = perHostServerDir(hostURL)
	require.NoError(t, err)
	for _, token := range []string{"first", "after-restart"} {
		require.NoError(t, os.WriteFile(serverTokenFile(hostURL), []byte(token), 0o600))
		require.NoError(t, create())
	}
	t.Setenv(server.TokenEnv, "from-env")
	require.NoError(t, create())

	require.Equal(t, []string{"Bearer first", "Bearer after-restart", "Bearer from-env"}, auth)
	require.Equal(t, []string{"A=1"}, env)
}

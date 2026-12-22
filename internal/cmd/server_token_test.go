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

// TestNewClient_Token covers a client sending the token only when one is
// set, and keeping it out of the environment it hands the server.
func TestNewClient_Token(t *testing.T) {
	var auth, env []string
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

	for _, token := range []string{"", "a-token-for-tests-only"} {
		t.Setenv(server.TokenEnv, token)
		c, err := newClient("", hostURL)
		require.NoError(t, err)
		_, err = c.CreateWorkspace(t.Context(), proto.Workspace{Env: []string{"A=1", server.TokenEnv + "=" + token}})
		require.NoError(t, err)
		require.Equal(t, []string{"A=1"}, env)
	}
	require.Equal(t, []string{"", "Bearer a-token-for-tests-only"}, auth)
}

// TestTakeServerToken covers telling an empty token from none, so that it is
// refused rather than taken for a server without authentication.
func TestTakeServerToken(t *testing.T) {
	t.Setenv(server.TokenEnv, " a-token-for-tests-only\n")
	token, set := takeServerToken()
	require.True(t, set)
	require.Equal(t, "a-token-for-tests-only", token)
	_, inherited := os.LookupEnv(server.TokenEnv)
	require.False(t, inherited, "the agent's commands must not inherit the token")

	_, set = takeServerToken()
	require.False(t, set)

	t.Setenv(server.TokenEnv, "")
	token, set = takeServerToken()
	require.True(t, set)
	require.Empty(t, token)
}

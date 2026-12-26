package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/config"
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
		t.Setenv(config.ServerTokenEnv, token)
		c, err := newClient("", hostURL)
		require.NoError(t, err)
		_, err = c.CreateWorkspace(t.Context(), proto.Workspace{Env: []string{"A=1", config.ServerTokenEnv + "=" + token}})
		require.NoError(t, err)
		require.Equal(t, []string{"A=1"}, env)
	}
	require.Equal(t, []string{"", "Bearer a-token-for-tests-only"}, auth)
}

// TestTakeServerToken covers telling an empty token from none, so that it is
// refused rather than taken for a server without authentication.
func TestTakeServerToken(t *testing.T) {
	t.Setenv(config.ServerTokenEnv, " a-token-for-tests-only\n")
	token, set := takeServerToken()
	require.True(t, set)
	require.Equal(t, "a-token-for-tests-only", token)
	_, inherited := os.LookupEnv(config.ServerTokenEnv)
	require.False(t, inherited, "the agent's commands must not inherit the token")

	_, set = takeServerToken()
	require.False(t, set)

	t.Setenv(config.ServerTokenEnv, "")
	token, set = takeServerToken()
	require.True(t, set)
	require.Empty(t, token)
}

// TestServer_RefusesTokenInConfig covers a token set only in the config,
// which clients do not read: ignoring it would leave the server open.
func TestServer_RefusesTokenInConfig(t *testing.T) {
	if os.Getenv(childTestEnv) == "1" {
		// Test processes start with these cleared.
		t.Setenv("CRUSH_GLOBAL_CONFIG", os.Getenv("CRUSH_TEST_CONFIG_DIR"))
		t.Setenv("CRUSH_GLOBAL_DATA", os.Getenv("CRUSH_TEST_CONFIG_DIR"))
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		rootCmd.SetArgs([]string{"server", "--host", "tcp://127.0.0.1:0"})
		require.ErrorContains(t, rootCmd.ExecuteContext(ctx), "not in the Crush config")
		return
	}
	t.Parallel()

	configDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "crush.json"),
		[]byte(`{"env": {"CRUSH_SERVER_AUTH_TOKEN": "a-token-for-tests-only"}}`), 0o600))
	runChildTest(t,
		"CRUSH_CACHE_DIR="+t.TempDir(),
		"CRUSH_TEST_CONFIG_DIR="+configDir,
		"CRUSH_DISABLE_PROVIDER_AUTO_UPDATE=1",
		"CRUSH_DISABLE_METRICS=1",
	)
}

// TestServer_LeavesPluginsToWorkspaces covers the server running the user's
// plugins at its own start, before a project is open. It may well have no
// provider without them.
func TestServer_LeavesPluginsToWorkspaces(t *testing.T) {
	const host = "tcp://127.0.0.1:0"
	if os.Getenv(childTestEnv) == "1" {
		// Test processes start with these cleared.
		t.Setenv("CRUSH_GLOBAL_CONFIG", os.Getenv("CRUSH_TEST_CONFIG_DIR"))
		t.Setenv("CRUSH_GLOBAL_DATA", os.Getenv("CRUSH_TEST_CONFIG_DIR"))
		hostURL, err := server.ParseHostURL(host)
		require.NoError(t, err)
		ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
		defer stop()
		go func() {
			for ctx.Err() == nil {
				if log, _ := os.ReadFile(serverLogFile(hostURL)); strings.Contains(string(log), "Starting Crush server") {
					stop()
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
		rootCmd.SetArgs([]string{"server", "--host", host})
		require.NoError(t, rootCmd.ExecuteContext(ctx))
		require.ErrorIs(t, ctx.Err(), context.Canceled, "the server did not start")
		return
	}
	t.Parallel()

	configDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "crush.json"),
		[]byte(`{"options": {"disable_default_providers": true}}`), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(configDir, "plugins"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "plugins", "test.lua"), []byte(`
		local file = assert(io.open([[`+filepath.Join(configDir, "ran")+`]], "w"))
		file:close()
		crush.provider("echo", { models = { { id = "echo-1" } }, run = function() return "Hi" end })`), 0o600))
	runChildTest(t,
		"CRUSH_CACHE_DIR="+t.TempDir(),
		"CRUSH_TEST_CONFIG_DIR="+configDir,
		"CRUSH_DISABLE_PROVIDER_AUTO_UPDATE=1",
		"CRUSH_DISABLE_METRICS=1",
	)
	require.NoFileExists(t, filepath.Join(configDir, "ran"))
}

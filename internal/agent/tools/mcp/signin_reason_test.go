package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// TestSignIn_SaysWhyItStopped guards that a sign-in the user cancelled is not
// reported as a server that took too long.
func TestSignIn_SaysWhyItStopped(t *testing.T) {
	t.Parallel()
	const name = "slow"
	for reason, timeout := range map[string]int{"cancelled": 0, "timed out after 1s": 1} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			asked := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Mcp-Method") != "server/discover" {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				close(asked)
				<-t.Context().Done()
			}))
			t.Cleanup(srv.Close)
			t.Cleanup(srv.CloseClientConnections)
			mgr := NewManager(config.NewTestStore(&config.Config{MCP: config.MCPs{name: {
				Type: config.MCPHttp, URL: srv.URL, OAuth: true, OAuthCallbackPort: 40704, Timeout: timeout,
			}}}))

			finish, _, err := mgr.BeginAuth(name)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if timeout == 0 {
				go func() {
					<-asked
					cancel()
				}()
			}
			require.Error(t, finish(ctx))
			state, _ := mgr.GetState(name)
			require.Equal(t, StateError, state.State)
			require.EqualError(t, state.Error, reason)
		})
	}
}

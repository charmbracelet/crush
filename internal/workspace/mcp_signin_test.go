package workspace

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/proto"
)

// What the TUI needs to take a sign-in over survives the way from the server.
func TestClientWorkspaceSignInRequests(t *testing.T) {
	t.Parallel()
	declined := make(chan proto.MCPDeclineAuthRequest, 1)
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/mcp/states"):
			_ = json.NewEncoder(w).Encode(map[string]proto.MCPClientInfo{"srv": {Name: "srv", SignInID: "1"}})
		case strings.HasSuffix(r.URL.Path, "/mcp/auth"):
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(proto.Error{Message: "busy", Code: proto.CodeAuthInProgress})
		case strings.HasSuffix(r.URL.Path, "/mcp/decline-auth"):
			var req proto.MCPDeclineAuthRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			declined <- req
		default:
			_, _ = w.Write([]byte("{}"))
		}
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws"})

	require.Equal(t, "1", ws.MCPGetStates()["srv"].SignInID)
	require.ErrorIs(t, ws.MCPAuthenticate(t.Context(), "srv"), mcp.ErrAuthInProgress)
	require.NoError(t, ws.MCPDeclineAuth(t.Context(), "srv", "1"))
	require.Equal(t, proto.MCPDeclineAuthRequest{Name: "srv", ID: "1"}, <-declined)
}

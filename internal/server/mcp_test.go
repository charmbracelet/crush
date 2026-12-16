package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMCPEndpoints_UnknownWorkspace guards against the MCP endpoints
// ignoring the workspace ID: each must resolve the workspace's own MCP
// clients and report an unknown workspace as 404 instead of answering
// with process-wide state.
func TestMCPEndpoints_UnknownWorkspace(t *testing.T) {
	t.Parallel()
	c := newTestController()

	for _, tc := range []struct {
		method  string
		path    string
		body    string
		handler http.HandlerFunc
	}{
		{http.MethodGet, "mcp/states", "", c.handleGetWorkspaceMCPStates},
		{http.MethodGet, "mcp/auth-url?name=srv", "", c.handleGetWorkspaceMCPAuthURL},
		{http.MethodPost, "mcp/refresh-prompts", `{"name":"srv"}`, c.handlePostWorkspaceMCPRefreshPrompts},
		{http.MethodPost, "mcp/refresh-resources", `{"name":"srv"}`, c.handlePostWorkspaceMCPRefreshResources},
	} {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), tc.method,
				"/v1/workspaces/nope/"+tc.path, strings.NewReader(tc.body))
			req.SetPathValue("id", "nope")
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
		})
	}
}

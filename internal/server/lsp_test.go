package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestLSPEndpoints_UnknownWorkspace guards against the LSP endpoints
// answering with process-wide state: an unknown workspace is a 404.
func TestLSPEndpoints_UnknownWorkspace(t *testing.T) {
	t.Parallel()
	c := newTestController()

	for _, tc := range []struct {
		path    string
		handler http.HandlerFunc
	}{
		{"lsps", c.handleGetWorkspaceLSPs},
		{"lsps/gopls/diagnostics", c.handleGetWorkspaceLSPDiagnostics},
		{"lsps/gopls/diagnostic-counts", c.handleGetWorkspaceLSPDiagnosticCounts},
	} {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
				"/v1/workspaces/nope/"+tc.path, nil)
			req.SetPathValue("id", "nope")
			req.SetPathValue("lsp", "gopls")
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
		})
	}
}

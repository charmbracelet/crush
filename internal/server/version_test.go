package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

func TestGetVersion_ReportsProtocolVersion(t *testing.T) {
	t.Parallel()
	c := newTestController()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/version", nil)
	rec := httptest.NewRecorder()
	c.handleGetVersion(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
	require.Contains(t, raw, "protocol_version")

	var vi proto.VersionInfo
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &vi))
	require.Equal(t, proto.ProtocolVersion, vi.ProtocolVersion)
}

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestGetPromptList_EmptyQueueIsEmptyArray verifies that a session with no
// queued prompts reports an empty list, which is what the endpoint documents
// and what typed clients can decode, rather than null.
func TestGetPromptList_EmptyQueueIsEmptyArray(t *testing.T) {
	t.Parallel()

	c, wsID := buildAgentWorkspace(t, newRunCoordinator(func(context.Context) error { return nil }))

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/workspaces/"+wsID+"/agent/sessions/S1/prompts/list", nil)
	req.SetPathValue("id", wsID)
	req.SetPathValue("sid", "S1")
	rec := httptest.NewRecorder()
	c.handleGetWorkspaceAgentSessionPromptList(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `[]`, rec.Body.String())
}

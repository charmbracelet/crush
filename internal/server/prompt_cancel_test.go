package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// cancelCoordinator records the queued prompt it is asked to cancel.
type cancelCoordinator struct {
	*runCoordinator
	sessionID, prompt string
	nth               int
}

func (c *cancelCoordinator) CancelQueuedPrompt(sessionID, prompt string, nth int) bool {
	c.sessionID, c.prompt, c.nth = sessionID, prompt, nth
	return prompt == "queued"
}

// The cancel endpoint takes the named prompt out of the session's queue
// and answers whether it was still there.
func TestPostPromptCancel(t *testing.T) {
	t.Parallel()

	coord := &cancelCoordinator{runCoordinator: newRunCoordinator(nil)}
	c, wsID := buildAgentWorkspace(t, coord)
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/v1/workspaces/"+wsID+"/agent/sessions/S1/prompts/cancel", strings.NewReader(body))
		req.SetPathValue("id", wsID)
		req.SetPathValue("sid", "S1")
		rec := httptest.NewRecorder()
		c.handlePostWorkspaceAgentSessionPromptCancel(rec, req)
		return rec
	}

	rec := post(`{"prompt":"queued","nth":2}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `true`, rec.Body.String())
	require.Equal(t, []any{"S1", "queued", 2}, []any{coord.sessionID, coord.prompt, coord.nth})

	rec = post(`{"prompt":"gone","nth":0}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `false`, rec.Body.String())

	require.Equal(t, http.StatusBadRequest, post(`{"prompt":"queued","nth":-1}`).Code)
	require.Equal(t, http.StatusBadRequest, post(`not json`).Code)
}

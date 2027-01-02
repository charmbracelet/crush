package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// previewCoordinator records what the preview endpoints hand the agent.
type previewCoordinator struct {
	*runCoordinator
	preview      compaction.Preview
	err          error
	instructions string
	confirmed    compaction.Preview
	discarded    string
}

func (p *previewCoordinator) SummarizePreview(_ context.Context, _, instructions string) (compaction.Preview, error) {
	p.instructions = instructions
	return p.preview, p.err
}

func (p *previewCoordinator) SuggestCompactInstructions(_ context.Context, sessionID string) (string, error) {
	return "focus on " + sessionID, p.err
}

func (p *previewCoordinator) ConfirmSummarize(_ context.Context, _ string, preview compaction.Preview) error {
	p.confirmed = preview
	return nil
}

func (p *previewCoordinator) DiscardSummarize(_ context.Context, _, checkpointID string) error {
	p.discarded = checkpointID
	return nil
}

// TestSummarizePreviewRoundTrip verifies a remote client can preview, accept
// and discard a checkpoint, and that the preview survives the wire intact.
// Previously every preview call over the server failed with "checkpoint
// preview requires a local workspace".
func TestSummarizePreviewRoundTrip(t *testing.T) {
	t.Parallel()

	coord := &previewCoordinator{
		runCoordinator: newRunCoordinator(func(context.Context) error { return nil }),
		preview: compaction.Preview{
			CheckpointID: "cp-1",
			CutID:        "msg-9",
			Text:         "summary",
			Replaced:     12,
			Kept:         3,
			PromptTokens: 4242,
			DecayBudget:  800,
		},
	}
	c, wsID := buildAgentWorkspace(t, coord)
	base := "/v1/workspaces/" + wsID + "/agent/sessions/s-1/summarize/preview"
	request := func(method, path string, body any) *http.Request {
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.NewEncoder(&buf).Encode(body))
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, &buf)
		req.SetPathValue("id", wsID)
		req.SetPathValue("sid", "s-1")
		return req
	}

	rec := httptest.NewRecorder()
	c.handlePostWorkspaceAgentSessionSummarizePreview(rec, request(http.MethodPost, base, proto.SessionSummarizeRequest{Instructions: "tests"}))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "tests", coord.instructions)
	var got proto.SummarizePreview
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	require.Equal(t, coord.preview, got.Compaction())

	rec = httptest.NewRecorder()
	c.handlePostWorkspaceAgentSessionSummarizePreviewAccept(rec, request(http.MethodPost, base+"/accept", got))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, coord.preview, coord.confirmed)

	rec = httptest.NewRecorder()
	req := request(http.MethodDelete, base+"/cp-1", nil)
	req.SetPathValue("cid", "cp-1")
	c.handleDeleteWorkspaceAgentSessionSummarizePreview(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "cp-1", coord.discarded)

	rec = httptest.NewRecorder()
	c.handlePostWorkspaceAgentSessionSummarizePreviewAccept(rec, request(http.MethodPost, base+"/accept", proto.SummarizePreview{}))
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

// TestSummarizeSuggestion verifies a remote client can ask what a compaction
// should emphasize.
func TestSummarizeSuggestion(t *testing.T) {
	t.Parallel()

	coord := &previewCoordinator{runCoordinator: newRunCoordinator(func(context.Context) error { return nil })}
	c, wsID := buildAgentWorkspace(t, coord)
	c.server.installHandler()
	rec := request(t, c, http.MethodPost, "/v1/workspaces/"+wsID+"/agent/sessions/s-1/summarize/suggestion", "")
	require.Equal(t, http.StatusOK, rec.Code)
	var got proto.SummarizeSuggestion
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	require.Equal(t, "focus on s-1", got.Instructions)
}

// TestSummarizePreviewWithoutCheckpoint verifies that a client can tell why it
// gets no preview, and that none of the reasons looks like a server failure.
func TestSummarizePreviewWithoutCheckpoint(t *testing.T) {
	t.Parallel()

	for err, status := range map[error]int{
		agent.ErrPreviewCanceled:  http.StatusConflict,
		agent.ErrPreviewDropped:   http.StatusConflict,
		agent.ErrNothingToCompact: http.StatusBadRequest,
	} {
		coord := &previewCoordinator{runCoordinator: newRunCoordinator(func(context.Context) error { return nil }), err: err}
		c, wsID := buildAgentWorkspace(t, coord)
		c.server.installHandler()
		rec := request(t, c, http.MethodPost, "/v1/workspaces/"+wsID+"/agent/sessions/s-1/summarize/preview", "")
		require.Equal(t, status, rec.Code)
		require.Contains(t, rec.Body.String(), err.Error())
	}
}

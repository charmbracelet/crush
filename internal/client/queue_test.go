package client

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/stretchr/testify/require"
)

func TestCancelAgentSessionQueuedPrompt(t *testing.T) {
	t.Parallel()

	var gotPath, gotBody string
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotPath, gotBody = r.Method+" "+r.URL.Path, string(body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(true)
	}))
	defer srv.Close()

	canceled, err := captureClient(t, srv).CancelAgentSessionQueuedPrompt(t.Context(), "ws1", "s1", "Then open a PR", 1)
	require.NoError(t, err)
	require.True(t, canceled)
	require.Equal(t, "POST /v1/workspaces/ws1/agent/sessions/s1/prompts/cancel", gotPath)
	require.JSONEq(t, `{"prompt":"Then open a PR","nth":1}`, gotBody)
}

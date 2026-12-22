package backend

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestDeleteSession_StopsRunFirst guards against a run that carries on for a
// session that was deleted: it kept asking the model, streaming updates, and
// holding the workspace busy.
func TestDeleteSession_StopsRunFirst(t *testing.T) {
	xdgIsolated(t)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")

	// The model never finishes its reply.
	replying := make(chan struct{}, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"c","object":"chat.completion.chunk","created":0,"model":"m",`+
			`"choices":[{"index":0,"delta":{"role":"assistant","content":"hm"},"finish_reason":null}]}`+"\n\n")
		w.(http.Flusher).Flush()
		select {
		case replying <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	t.Cleanup(provider.Close)

	cwd := t.TempDir()
	cfg := fmt.Sprintf(`{"providers": {"mock": {"type": "openai-compat", "base_url": %q, "api_key": "k",
  "models": [{"id": "m", "context_window": 200000, "default_max_tokens": 128}]}},
  "models": {"large": {"provider": "mock", "model": "m"}, "small": {"provider": "mock", "model": "m"}}}`, provider.URL)
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "crush.json"), []byte(cfg), 0o644))
	b := New(t.Context(), nil, "", func() {})
	t.Cleanup(func() { drainBackend(t, b) })
	ws, _, err := b.CreateWorkspace(protoWS(cwd, filepath.Join(cwd, ".crush"), uuid.NewString()))
	require.NoError(t, err)
	require.NoError(t, b.InitAgent(t.Context(), ws.ID, true))

	sess, err := b.CreateSession(t.Context(), ws.ID, "busy")
	require.NoError(t, err)
	require.NoError(t, b.SendMessage(ws.ID, proto.AgentMessage{SessionID: sess.ID, Prompt: "hi"}))
	select {
	case <-replying:
	case <-time.After(10 * time.Second):
		t.Fatal("the run never reached the model")
	}
	require.True(t, ws.Coordinator().IsSessionBusy(sess.ID))

	require.NoError(t, b.DeleteSession(t.Context(), ws.ID, sess.ID))
	require.False(t, ws.Coordinator().IsSessionBusy(sess.ID), "the run outlived its session")
	_, err = b.GetSession(t.Context(), ws.ID, sess.ID)
	require.ErrorIs(t, err, session.ErrNotFound)
}

// stuckCoordinator is an agent.Coordinator whose runs do not stop.
type stuckCoordinator struct{ agent.Coordinator }

func (stuckCoordinator) StopSession(ctx context.Context, _ string) error {
	<-ctx.Done()
	return ctx.Err()
}

// TestDeleteSession_KeepsSessionWhoseRunWillNotStop: a session must not be
// removed from under a run that is still going.
func TestDeleteSession_KeepsSessionWhoseRunWillNotStop(t *testing.T) {
	t.Parallel()
	b, _ := newTestBackend(t)
	ws, sessions, _ := insertMessageWorkspace(t, b, stuckCoordinator{})
	sess, err := sessions.Create(t.Context(), "stuck")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, b.DeleteSession(ctx, ws.ID, sess.ID), context.DeadlineExceeded)
	_, err = b.GetSession(t.Context(), ws.ID, sess.ID)
	require.NoError(t, err)
}

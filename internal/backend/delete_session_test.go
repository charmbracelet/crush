package backend

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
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

// TestDeleteSession_EndsHostedTerminals guards against a program that runs on
// after its session is deleted. Nobody sees it any more, and as a server runs
// one terminal at a time, no other session could open one.
func TestDeleteSession_EndsHostedTerminals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	for _, subagent := range []bool{false, true} {
		t.Run(fmt.Sprintf("subagent=%t", subagent), func(t *testing.T) {
			b, _ := newTestBackend(t)
			ws := hostedWorkspace(t, b, time.Hour)
			conn, err := db.Connect(t.Context(), t.TempDir())
			require.NoError(t, err)
			t.Cleanup(func() { conn.Close() })
			ws.Sessions = session.NewService(db.New(conn), conn)
			events := ws.terminalBroker().Subscribe(t.Context())

			chat, err := ws.Sessions.Create(t.Context(), "chat")
			require.NoError(t, err)
			owner := chat
			if subagent {
				owner, err = ws.Sessions.CreateTaskSession(t.Context(), "message$$call", chat.ID, "task")
				require.NoError(t, err)
			}
			ended := openTerminal(t, ws, owner.ID, "exit 3")
			waitDone(t, ended)
			running := openTerminal(t, ws, owner.ID, "sleep 30")
			for ev := nextTerminalEvent(t, events); ev.Payload.ID != running.ID(); ev = nextTerminalEvent(t, events) {
			}

			other, err := ws.Sessions.Create(t.Context(), "other")
			require.NoError(t, err)
			require.NoError(t, b.DeleteSession(t.Context(), ws.ID, other.ID))
			listed, err := b.ListTerminals(ws.ID)
			require.NoError(t, err)
			require.Len(t, listed, 2, "another session's terminals are not touched")

			require.NoError(t, b.DeleteSession(t.Context(), ws.ID, chat.ID))
			listed, err = b.ListTerminals(ws.ID)
			require.NoError(t, err)
			require.Empty(t, listed)
			openTerminal(t, ws, "next", "sleep 30")

			gone := map[string]int{}
			for len(gone) < 2 {
				if ev := nextTerminalEvent(t, events); ev.Type == pubsub.DeletedEvent {
					require.True(t, ev.Payload.Exited)
					gone[ev.Payload.ID]++
				}
			}
			require.Equal(t, map[string]int{ended.ID(): 1, running.ID(): 1}, gone)
		})
	}
}

// TestDeleteSession_WhileUserHoldsTerminal deletes a session whose run waits
// for the user in a terminal the server hosts, and checks on the way that the
// program got the project's env settings.
func TestDeleteSession_WhileUserHoldsTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	xdgIsolated(t)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")

	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		delta, finish := `{"content":"A title"}`, "stop"
		if strings.Contains(string(body), `"tools":`) {
			delta, finish = `{"tool_calls":[{"index":0,"id":"call","type":"function","function":{"name":"terminal",`+
				`"arguments":"{\"action\":\"start\",\"command\":\"echo setting: $PROJECT_SETTING; read line\"}"}}]}`, "tool_calls"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		const chunk = `data: {"id":"c","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}` + "\n\n"
		fmt.Fprintf(w, chunk+chunk+"data: [DONE]\n\n", delta, "null", "{}", strconv.Quote(finish))
	}))
	t.Cleanup(provider.Close)

	cwd := t.TempDir()
	cfg := fmt.Sprintf(`{"env": {"PROJECT_SETTING": "from the project"},
  "providers": {"mock": {"type": "openai-compat", "base_url": %q, "api_key": "k",
  "models": [{"id": "m", "context_window": 200000, "default_max_tokens": 128}]}},
  "models": {"large": {"provider": "mock", "model": "m"}, "small": {"provider": "mock", "model": "m"}}}`, provider.URL)
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "crush.json"), []byte(cfg), 0o644))
	b := New(t.Context(), nil, "", func() {})
	t.Cleanup(func() { drainBackend(t, b) })
	ws, _, err := b.CreateWorkspace(protoWS(cwd, filepath.Join(cwd, ".crush"), uuid.NewString()))
	require.NoError(t, err)
	require.NoError(t, b.InitAgent(t.Context(), ws.ID, true))
	require.NoError(t, b.SetPermissionMode(ws.ID, permission.PermissionModeYolo))
	attachViewer(t, b, ws)
	events := ws.terminalBroker().Subscribe(t.Context())

	chat, err := b.CreateSession(t.Context(), ws.ID, "chat")
	require.NoError(t, err)
	require.NoError(t, b.SendMessage(ws.ID, proto.AgentMessage{SessionID: chat.ID, Prompt: "log in"}))
	opened := nextTerminalEvent(t, events).Payload
	require.Equal(t, chat.ID, opened.SessionID)
	require.True(t, opened.UserControlled)
	waitScreen(t, b, ws, opened.ID, "setting: from the project")

	require.NoError(t, b.DeleteSession(t.Context(), ws.ID, chat.ID))
	require.False(t, ws.Coordinator().IsSessionBusy(chat.ID))
	listed, err := b.ListTerminals(ws.ID)
	require.NoError(t, err)
	require.Empty(t, listed)
	_, running := shell.GetInteractiveSessionManager().Active()
	require.False(t, running)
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

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

// runServer is a fake server for runNonInteractive in workspace "w" and
// session "s". It records the other POSTs the client sends.
type runServer struct {
	sent chan struct{} // Closed once POST /agent has the prompt.
	mu   sync.Mutex
	reqs []string
}

func (s *runServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

// newRunServer starts a runServer. With holdSend, POST /agent never
// answers. Once the prompt is accepted, stream (if set) writes the event
// stream; it is otherwise held open.
func newRunServer(t *testing.T, holdSend bool, stream func(http.ResponseWriter, *http.Request, string)) (*client.Client, *runServer) {
	t.Helper()
	rs := &runServer{sent: make(chan struct{})}
	accepted := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/workspaces/w/agent", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(proto.AgentInfo{IsReady: true})
	})
	mux.HandleFunc("GET /v1/workspaces/w/config", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(config.Config{Providers: csync.NewMapFrom(map[string]config.ProviderConfig{
			"p": {ID: "p", Models: []catwalk.Model{{ID: "big"}}},
		})})
	})
	mux.HandleFunc("GET /v1/workspaces/w/agent/default-small-model", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(config.SelectedModel{Provider: r.URL.Query().Get("provider_id"), Model: "tiny"})
	})
	mux.HandleFunc("POST /v1/workspaces/w/agent/update", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("POST /v1/workspaces/w/sessions", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(proto.Session{ID: "s"})
	})
	mux.HandleFunc("POST /", func(_ http.ResponseWriter, r *http.Request) {
		rs.mu.Lock()
		defer rs.mu.Unlock()
		rs.reqs = append(rs.reqs, strings.TrimPrefix(r.URL.Path, "/v1/workspaces/w/"))
	})
	mux.HandleFunc("POST /v1/workspaces/w/agent", func(w http.ResponseWriter, r *http.Request) {
		var msg proto.AgentMessage
		_ = json.NewDecoder(r.Body).Decode(&msg)
		if holdSend {
			close(rs.sent)
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusAccepted)
		w.(http.Flusher).Flush()
		accepted <- msg.RunID
		close(rs.sent)
	})
	mux.HandleFunc("GET /v1/workspaces/w/events", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("session_id") != "s" {
			http.Error(w, "the run would be sent other sessions' prompts", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case runID := <-accepted:
			if stream != nil {
				stream(w, r, runID)
				return
			}
		case <-r.Context().Done():
		}
		<-r.Context().Done()
	})
	srv := clienttest.NewServer(mux)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	return c, rs
}

func runAgainst(ctx context.Context, c *client.Client) error {
	return runModelAgainst(ctx, c, "")
}

func runModelAgainst(ctx context.Context, c *client.Client, model string) error {
	ws := &proto.Workspace{ID: "w", Config: &config.Config{Options: &config.Options{}}}
	return runNonInteractive(ctx, c, ws, "hi", model, "", "", true, "", false)
}

// runComplete writes rc as the run's RunComplete event.
func runComplete(rc proto.RunComplete) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, runID string) {
		rc.SessionID, rc.RunID = "s", runID
		inner, _ := json.Marshal(pubsub.Event[proto.RunComplete]{Type: pubsub.UpdatedEvent, Payload: rc})
		data, _ := json.Marshal(pubsub.Payload{Type: pubsub.PayloadTypeRunComplete, Payload: inner})
		fmt.Fprintf(w, "data: %s\n\n", data)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
}

// TestRunNonInteractive_RunOutcome guards `crush run` exiting 0 when the
// server dropped or cancelled the run, and checks that every run asks the
// server to auto-approve its session (it hung on permission prompts) and
// reports it as the session it views, so the run is not cancelled when
// another client viewing it leaves.
func TestRunNonInteractive_RunOutcome(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		stream  func(http.ResponseWriter, *http.Request, string)
		wantErr string
	}{
		{name: "completed", stream: runComplete(proto.RunComplete{Text: "answer"})},
		{name: "stream ends", stream: func(http.ResponseWriter, *http.Request, string) {}, wantErr: "lost connection"},
		{name: "cancelled on server", stream: runComplete(proto.RunComplete{
			Text: "partial", Error: "context canceled", Cancelled: true,
		}), wantErr: "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, srv := newRunServer(t, false, tc.stream)
			err := runAgainst(t.Context(), c)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
			require.Equal(t, []string{"sessions/s/auto-approve", "current-session"}, srv.requests())
		})
	}
}

// The workspace's model is shared with other clients and saved to the
// project's config, so --model may only pin the run's own session.
func TestRunNonInteractive_ModelStaysInTheSession(t *testing.T) {
	t.Parallel()

	c, srv := newRunServer(t, false, runComplete(proto.RunComplete{Text: "answer"}))
	require.NoError(t, runModelAgainst(t.Context(), c, "p/big"))
	require.Equal(t, []string{"agent/sessions/s/model", "agent/sessions/s/small-model", "sessions/s/auto-approve", "current-session"}, srv.requests())
}

// TestRunNonInteractive_InterruptCancelsServerRun guards Ctrl+C on `crush
// run` leaving its agent run going on the server.
func TestRunNonInteractive_InterruptCancelsServerRun(t *testing.T) {
	t.Parallel()

	for _, holdSend := range []bool{false, true} {
		t.Run(fmt.Sprintf("holdSend=%v", holdSend), func(t *testing.T) {
			t.Parallel()
			c, srv := newRunServer(t, holdSend, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			errc := make(chan error, 1)
			go func() { errc <- runAgainst(ctx, c) }()

			<-srv.sent
			cancel()
			select {
			case <-errc:
			case <-time.After(10 * time.Second):
				t.Fatal("runNonInteractive did not return after the interrupt")
			}
			require.Contains(t, srv.requests(), "agent/sessions/s/cancel")
		})
	}
}

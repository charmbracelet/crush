package backend

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// newProviderWorkspace opens a workspace whose only model is served by
// baseURL. No client has initialized its coder agent yet.
func newProviderWorkspace(t *testing.T, baseURL string) (*Backend, *Workspace) {
	t.Helper()
	xdgIsolated(t)
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")
	cwd := t.TempDir()
	cfg := fmt.Sprintf(`{"providers": {"mock": {"type": "openai-compat",
  "base_url": %q, "api_key": "k", "models": [{"id": "m"}]}},
  "models": {"large": {"provider": "mock", "model": "m"}, "small": {"provider": "mock", "model": "m"}}}`, baseURL)
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "crush.json"), []byte(cfg), 0o644))
	b := New(t.Context(), nil, "", func() {})
	t.Cleanup(func() { drainBackend(t, b) })
	ws, _, err := b.CreateWorkspace(protoWS(cwd, filepath.Join(cwd, ".crush"), uuid.NewString()))
	require.NoError(t, err)
	return b, ws
}

// TestInitAgent_JoiningClientsShareCoordinator guards against a joining
// client's InitAgent replacing the workspace's shared coordinator, which
// orphaned the first client's live run, and against readers of the
// coordinator racing its creation. Run with -race.
func TestInitAgent_JoiningClientsShareCoordinator(t *testing.T) {
	for _, existing := range []bool{true, false} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			b, ws := newProviderWorkspace(t, "http://127.0.0.1:1")

			// A new workspace has no coordinator, so the first client
			// decides whether it is interactive.
			require.Nil(t, ws.Coordinator())
			if existing {
				require.NoError(t, b.InitAgent(t.Context(), ws.ID, true))
			}
			first := ws.Coordinator()

			stop := make(chan struct{})
			var readers sync.WaitGroup
			readers.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
						_, _ = b.GetAgentInfo(ws.ID)
						_, _ = b.QueuedPrompts(ws.ID, "s")
						_ = b.CancelSession(ws.ID, "s")
						_ = b.AddNote(t.Context(), ws.ID, "s", "")
						_ = b.RestoreSummarizeSession(t.Context(), ws.ID, "s")
						ws.cancelUnwatchedRun("s")
					}
				}
			})
			const joins = 4
			seen := make(chan agent.Coordinator, joins)
			var joiners sync.WaitGroup
			for i := range joins {
				joiners.Go(func() {
					if err := b.InitAgent(t.Context(), ws.ID, i%2 == 0); err != nil {
						t.Error(err)
					}
					seen <- ws.Coordinator()
				})
			}
			joiners.Wait()
			close(stop)
			readers.Wait()
			close(seen)

			want := ws.Coordinator()
			require.NotNil(t, want)
			if existing {
				require.True(t, want == first, "a joining client replaced the coordinator")
			}
			for got := range seen {
				require.True(t, got == want, "every client must share one coordinator")
			}
		})
	}
}

// TestInitAgent_InteractiveClientJoinsHeadlessAgent guards against an
// interactive client being left without the interactive-only tools because an
// editor, `crush run`, or a channel push started the agent. A headless run
// still going keeps the tools it has: nobody is there to use the others with.
func TestInitAgent_InteractiveClientJoinsHeadlessAgent(t *testing.T) {
	for _, tt := range []struct {
		name         string
		asking, busy bool
	}{
		{name: "idle"},
		{name: "asking", asking: true},
		{name: "in a run", busy: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// offered names, for each step of a run, the interactive-only tools
			// the model could use. The first step of the headless run lasts
			// until the interactive client joined, and calls a tool so that
			// another step follows.
			offered := make(chan []string, 8)
			joined := make(chan struct{})
			var steps atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				reply, finish := `{"role":"assistant","content":"done"}`, "stop"
				if bytes.Contains(body, []byte(`"tools":`)) { // Not a title request.
					var names []string
					for _, name := range []string{"agent_dispatch", "question", "terminal"} {
						if bytes.Contains(body, []byte(`"name":"`+name+`"`)) {
							names = append(names, name)
						}
					}
					offered <- names
					if steps.Add(1) == 1 && tt.busy {
						select {
						case <-joined:
						case <-r.Context().Done():
							return
						}
						reply, finish = `{"role":"assistant","tool_calls":[{"index":0,"id":"c1","type":"function",`+
							`"function":{"name":"glob","arguments":"{\"pattern\":\"*\"}"}}]}`, "tool_calls"
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, `data: {"id":"c","object":"chat.completion.chunk","created":0,"model":"m",`+
					`"choices":[{"index":0,"delta":%s,"finish_reason":%q}]}`+"\n\ndata: [DONE]\n\n", reply, finish)
			}))
			t.Cleanup(provider.Close)
			nextStep := func() []string {
				t.Helper()
				select {
				case names := <-offered:
					return names
				case <-time.After(10 * time.Second):
					t.Fatal("the model was not asked")
					return nil
				}
			}

			b, ws := newProviderWorkspace(t, provider.URL)
			if tt.asking {
				require.NoError(t, b.InitAskingAgent(t.Context(), ws.ID))
			} else {
				require.NoError(t, b.InitAgent(t.Context(), ws.ID, false))
			}
			shared := ws.Coordinator()
			sess, err := b.CreateSession(t.Context(), ws.ID, "s")
			require.NoError(t, err)
			if tt.busy {
				require.NoError(t, b.SendMessage(ws.ID, proto.AgentMessage{SessionID: sess.ID, Prompt: "headless"}))
				require.Empty(t, nextStep())
			}

			require.NoError(t, b.InitAgent(t.Context(), ws.ID, true))
			close(joined)
			if tt.busy {
				require.Empty(t, nextStep(), "a headless run was handed interactive tools halfway")
				require.Eventually(t, func() bool { return !shared.IsBusy() }, 10*time.Second, 5*time.Millisecond)
			}
			require.NoError(t, b.SendMessage(ws.ID, proto.AgentMessage{SessionID: sess.ID, Prompt: "interactive"}))
			require.Equal(t, []string{"agent_dispatch", "question", "terminal"}, nextStep(),
				"the interactive client was left without tools")
			require.True(t, ws.Coordinator() == shared, "the agent every client shares was replaced")
		})
	}
}

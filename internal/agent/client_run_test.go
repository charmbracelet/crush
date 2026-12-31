package agent

import (
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/pubsub"
)

// CancelClient stops only what one client started in a session, and what
// the others queued behind it still runs.
func TestCancelClient(t *testing.T) {
	t.Parallel()
	// start runs a turn for client that lasts until gate closes, and queues
	// a prompt for each of queued behind it.
	start := func(t *testing.T, client string, queued ...string) (*sessionAgent, string, *gatedStreamModel, func(runID string) notify.RunComplete) {
		t.Helper()
		env := testEnv(t)
		broker := pubsub.NewBroker[notify.RunComplete]()
		t.Cleanup(broker.Shutdown)
		large := &gatedStreamModel{text: "done", gate: make(chan struct{}), entered: make(chan struct{})}
		limits := catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}
		sa := NewSessionAgent(SessionAgentOptions{
			MCP:         mcp.NewManager(nil),
			Cfg:         testConfigStore(),
			Models:      fixedModels(Model{Model: large, CatwalkCfg: limits}, Model{Model: &finishStreamModel{text: "title"}, CatwalkCfg: limits}),
			Sessions:    env.sessions,
			Messages:    env.messages,
			RunComplete: broker,
		}).(*sessionAgent)
		sess, err := env.sessions.Create(t.Context(), "session")
		require.NoError(t, err)
		ch := broker.Subscribe(t.Context())
		ran := make(chan struct{})
		go func() {
			defer close(ran)
			_, _ = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, RunID: "active", ClientID: client, Prompt: "active"})
		}()
		t.Cleanup(func() { <-ran })
		<-large.entered
		for _, c := range queued {
			_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, RunID: "queued-" + c, ClientID: c, Prompt: "queued"})
			require.NoError(t, err)
		}
		got := map[string]notify.RunComplete{}
		return sa, sess.ID, large, func(runID string) notify.RunComplete {
			for {
				if rc, ok := got[runID]; ok {
					return rc
				}
				select {
				case ev := <-ch:
					got[ev.Payload.RunID] = ev.Payload
				case <-time.After(10 * time.Second):
					t.Fatalf("run %q never completed", runID)
				}
			}
		}
	}

	t.Run("its running turn", func(t *testing.T) {
		t.Parallel()
		sa, id, _, completed := start(t, "editor", "editor", "tui")
		sa.CancelClient(id, "editor")
		require.True(t, completed("active").Cancelled)
		require.True(t, completed("queued-editor").Cancelled)
		rc := completed("queued-tui")
		require.False(t, rc.Cancelled)
		require.Equal(t, "done", rc.Text)
	})

	t.Run("not another client's turn", func(t *testing.T) {
		t.Parallel()
		sa, id, model, completed := start(t, "tui", "editor")
		sa.CancelClient(id, "editor")
		require.True(t, completed("queued-editor").Cancelled)
		close(model.gate)
		require.False(t, completed("active").Cancelled)
	})

	t.Run("prompts accepted but not running yet", func(t *testing.T) {
		t.Parallel()
		sa, id, model, completed := start(t, "tui")
		before, other := sa.BeginAccepted(id), sa.BeginAccepted(id)
		sa.CancelClient(id, "editor")
		after := sa.BeginAccepted(id)
		for _, call := range []SessionAgentCall{
			{RunID: "before", ClientID: "editor", Accepted: before},
			{RunID: "other", ClientID: "tui", Accepted: other},
			{RunID: "after", ClientID: "editor", Accepted: after},
		} {
			call.SessionID, call.Prompt = id, call.RunID
			_, err := sa.Run(t.Context(), call)
			require.NoError(t, err)
		}
		require.True(t, completed("before").Cancelled)
		close(model.gate)
		require.False(t, completed("other").Cancelled)
		require.False(t, completed("after").Cancelled)
	})
}

package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

func requireSessionCost(t *testing.T, env fakeEnv, want float64, sessionID string) {
	t.Helper()
	sess, err := env.sessions.Get(t.Context(), sessionID)
	require.NoError(t, err)
	require.InDelta(t, want, sess.Cost, 1e-9)
}

// spendingAgent spends cost on every run and then ends it with finish.
func spendingAgent(env fakeEnv, providerID string, cost float64, finish func() (*fantasy.AgentResult, error)) *mockSessionAgent {
	return newMockAgent(providerID, 4096, func(ctx context.Context, call SessionAgentCall) (*fantasy.AgentResult, error) {
		if _, err := env.sessions.AddCost(ctx, call.SessionID, cost); err != nil {
			return nil, err
		}
		return finish()
	})
}

// Crush was killed while its subagents ran, so their sessions hold costs that
// no run is left to bill: plan mode does not resume the writer, a search
// cannot resume, and a call killed before it moved to the background has no
// dispatch on record.
func TestPromptBillsWhatAKilledCrushLeftBehind(t *testing.T) {
	for _, interactive := range []bool{true, false} {
		t.Run(fmt.Sprintf("interactive=%t", interactive), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, `data: {"id":"1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(srv.Close)
			c, env := newProviderCoordinator(t, srv.URL)
			c.interactive = interactive
			c.dispatched = csync.NewMap[string, *dispatchedAgent]()
			c.cfg.Config().Options.DataDirectory = t.TempDir()
			me := NewInstance(c.cfg.Config().Options.DataDirectory)
			t.Cleanup(me.Release)
			c.instance = me.ID
			c.mainAgentName = config.AgentPlan

			parent, err := env.sessions.Create(t.Context(), "parent")
			require.NoError(t, err)
			call, err := env.messages.Create(t.Context(), parent.ID, message.CreateMessageParams{
				Role: message.Assistant, Parts: []message.ContentPart{dispatchCall(t, "c1", "writer", accessWrite)},
			})
			require.NoError(t, err)
			_, err = env.messages.Create(t.Context(), parent.ID, message.CreateMessageParams{
				Role: message.Tool, Parts: []message.ContentPart{startedDispatch(t, "c1", "writer", "gone")},
			})
			require.NoError(t, err)
			writer := env.sessions.CreateAgentToolSessionID(call.ID, "c1")
			for _, child := range []struct{ id, parent string }{
				{writer, parent.ID}, {"search", writer}, {"blocking", parent.ID},
			} {
				_, err := env.sessions.CreateTaskSession(t.Context(), child.id, child.parent, child.id)
				require.NoError(t, err)
				_, err = env.sessions.AddCost(t.Context(), child.id, 1)
				require.NoError(t, err)
			}

			for range 3 {
				_, err = c.Run(t.Context(), parent.ID, "go on")
				require.NoError(t, err)
				requireSessionCost(t, env, 3, parent.ID)
				requireSessionCost(t, env, 2, writer)
			}
			require.Zero(t, c.dispatched.Len(), "nothing was resumed")
		})
	}
}

func TestBlockingSubAgentIsBilledHoweverItEnds(t *testing.T) {
	t.Parallel()
	const providerID = "test-provider"
	for name, finish := range map[string]func(cancel func()) (*fantasy.AgentResult, error){
		"finished": func(func()) (*fantasy.AgentResult, error) { return agentResultWithText("ok"), nil },
		"failed":   func(func()) (*fantasy.AgentResult, error) { return nil, errors.New("provider request failed") },
		"cancelled": func(cancel func()) (*fantasy.AgentResult, error) {
			cancel()
			return nil, context.Canceled
		},
		"cancelled after its answer": func(cancel func()) (*fantasy.AgentResult, error) {
			cancel()
			return agentResultWithText("ok"), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			c := newTestCoordinator(t, env, providerID, config.ProviderConfig{ID: providerID})
			parent, err := env.sessions.Create(t.Context(), "parent")
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			_, err = c.runSubAgent(ctx, subAgentParams{
				Agent: spendingAgent(env, providerID, 0.05, func() (*fantasy.AgentResult, error) {
					return finish(cancel)
				}),
				SessionID: parent.ID, AgentMessageID: "msg-1", ToolCallID: "call-1", Prompt: "go",
			})
			require.NoError(t, err)
			requireSessionCost(t, env, 0.05, parent.ID)
		})
	}
}

// cancellingSessions cancels the prompt when its roll-up starts.
type cancellingSessions struct {
	session.Service
	cancel context.CancelFunc
	err    error
}

func (s *cancellingSessions) RollUpCost(ctx context.Context, id string) error {
	s.cancel()
	s.err = ctx.Err()
	return s.Service.RollUpCost(ctx, id)
}

// What a cancelled prompt does not settle, the next one can, so its roll-up
// ends with it.
func TestCancellingAPromptStopsItsRollUp(t *testing.T) {
	c, env := newProviderCoordinator(t, "http://127.0.0.1:0")
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sessions := &cancellingSessions{Service: env.sessions, cancel: cancel}
	c.sessions = sessions
	_, err = c.Run(ctx, parent.ID, "go on")
	require.Error(t, err)
	require.ErrorIs(t, sessions.err, context.Canceled)
}

// Deleting a session while its subagent runs is not worth a warning.
func TestRollUpOfADeletedSessionIsNotLogged(t *testing.T) {
	env := testEnv(t)
	c := &coordinator{sessions: env.sessions}
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	c.rollUpCost(t.Context(), "deleted")
	require.NotContains(t, logs.String(), "Failed to roll up")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	c.rollUpCost(cancelled, "deleted")
	require.Contains(t, logs.String(), "Failed to roll up")
}

// A reopened subagent does not go through runSubAgent.
func TestReopenedSubAgentIsBilledForEachRun(t *testing.T) {
	t.Parallel()
	c, env, parent := recoveryFixture(t, "gone", "")
	msgs, err := env.messages.List(t.Context(), parent)
	require.NoError(t, err)
	child := env.sessions.CreateAgentToolSessionID(msgs[0].ID, "c1")
	var entry *dispatchedAgent
	runs := 0
	runner := spendingAgent(env, "", 0.05, func() (*fantasy.AgentResult, error) {
		if runs++; runs == 2 {
			// Stopped after it spent.
			entry.cancel()
			return nil, context.Canceled
		}
		return agentResultWithText("ok"), nil
	})
	runner.model = c.mainModels().Large
	c.mainAgent = newMockAgent("", 4096, nil)
	entry = newDispatchedAgent("cut-off", accessRead, child, parent, runner)
	for i := range 2 {
		require.True(t, c.reopen(entry, "more", nil))
		require.True(t, entry.awaitSettled(10*time.Second))
		requireSessionCost(t, env, 0.05*float64(i+1), parent)
	}
}

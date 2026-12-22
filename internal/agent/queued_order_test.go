package agent

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

// publishFunc is a notification sink that runs in the publishing goroutine,
// so a test can act at the exact moment a turn announces something.
type publishFunc func(notify.Notification)

func (f publishFunc) Publish(_ pubsub.EventType, n notify.Notification) { f(n) }

func (f publishFunc) PublishMustDeliver(_ context.Context, _ pubsub.EventType, n notify.Notification) {
	f(n)
}

// heldSessions blocks the lookups made for a prompt whose context has a
// holdKey, which stands in for one that is slow to prepare.
type heldSessions struct {
	session.Service
	release chan struct{}
}

type holdKey struct{}

func (s *heldSessions) Get(ctx context.Context, id string) (session.Session, error) {
	if ctx.Value(holdKey{}) != nil {
		<-s.release
	}
	return s.Service.Get(ctx, id)
}

// TestRunAccepted_QueuesInAcceptOrder guards that a prompt waits for the one
// accepted before it, however long that one takes to prepare.
func TestRunAccepted_QueuesInAcceptOrder(t *testing.T) {
	t.Parallel()
	coord := newGateTestCoordinator(t, true)
	require.NoError(t, coord.readyWg.Wait())
	held := &heldSessions{Service: coord.sessions, release: make(chan struct{})}
	coord.sessions = held

	const sessionID = "busy"
	sa := coord.mainAgent.(*sessionAgent)
	sa.activeRequests.Set(sessionID, &activeCancel{cancel: func() {}})

	var wg sync.WaitGroup
	send := func(ctx context.Context, prompt string) {
		accept := coord.BeginAccepted(sessionID)
		wg.Go(func() {
			defer accept.Close()
			_, _ = coord.RunAccepted(ctx, accept, sessionID, prompt)
		})
	}
	send(context.WithValue(t.Context(), holdKey{}, true), "first")
	send(t.Context(), "second")

	require.Never(t, func() bool { return sa.QueuedPrompts(sessionID) > 0 },
		200*time.Millisecond, 5*time.Millisecond, "the second prompt overtook the first")
	close(held.release)
	wg.Wait()
	require.Equal(t, []string{"first", "second"}, sa.QueuedPromptsList(sessionID))
}

// TestAwaitTurn_StopsWithItsContext guards that a prompt waiting for the one
// before it does not outlive the workspace.
func TestAwaitTurn_StopsWithItsContext(t *testing.T) {
	t.Parallel()
	sa, _ := newCancelTestAgent(t)
	first := sa.BeginAccepted("s")
	defer first.Close()
	second := sa.BeginAccepted("s")
	defer second.Close()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	second.awaitTurn(ctx)
}

// TestRun_PromptsSentAsATurnEnds acts between a turn announcing its end and
// the queued prompt taking over, when the session must not look idle.
func TestRun_PromptsSentAsATurnEnds(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, sa *sessionAgent, sessionID, prompt string) {
		_, err := sa.Run(t.Context(), SessionAgentCall{
			SessionID: sessionID, Prompt: prompt, Accepted: sa.BeginAccepted(sessionID),
		})
		require.NoError(t, err)
	}
	for _, tt := range []struct {
		name string
		act  func(t *testing.T, sa *sessionAgent, sessionID string)
		want []string
	}{
		{"new prompt waits behind the queue", func(t *testing.T, sa *sessionAgent, sessionID string) {
			send(t, sa, sessionID, "three")
		}, []string{"one", "two", "three"}},
		{"new prompt runs after a cancel empties the queue", func(t *testing.T, sa *sessionAgent, sessionID string) {
			sa.Cancel(sessionID)
			send(t, sa, sessionID, "three")
		}, []string{"one", "three"}},
		{"cleared prompt does not run", func(t *testing.T, sa *sessionAgent, sessionID string) {
			require.Equal(t, []string{"two"}, sa.QueuedPromptsList(sessionID))
			sa.ClearQueue(sessionID)
		}, []string{"one"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			model := &gatedStreamModel{text: "done", gate: make(chan struct{}), entered: make(chan struct{})}
			var (
				sa        *sessionAgent
				sessionID string
				acted     atomic.Bool
			)
			sa = testSessionAgentWithNotifier(env, model, fastModel{}, "system", publishFunc(func(n notify.Notification) {
				if n.Type == notify.TypeAgentFinished && acted.CompareAndSwap(false, true) {
					tt.act(t, sa, sessionID)
				}
			})).(*sessionAgent)
			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			sessionID = sess.ID

			go func() {
				<-model.entered
				_, _ = sa.Run(t.Context(), SessionAgentCall{SessionID: sessionID, Prompt: "two"})
				close(model.gate)
			}()
			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sessionID, Prompt: "one"})
			require.NoError(t, err)

			require.Equal(t, tt.want, userPrompts(t, env, sessionID))
			require.Zero(t, sa.QueuedPrompts(sessionID), "a prompt was left in the queue")
			require.False(t, sa.IsBusy())
		})
	}
}

func userPrompts(t *testing.T, env fakeEnv, sessionID string) []string {
	t.Helper()
	msgs, err := env.messages.List(t.Context(), sessionID)
	require.NoError(t, err)
	var prompts []string
	for _, msg := range msgs {
		if msg.Role == message.User {
			prompts = append(prompts, msg.Content().Text)
		}
	}
	return prompts
}

// TestRun_EndingTurnLeavesTheNextTurnsQueue starts another turn, with prompts
// queued behind it, before the one that ended looks for work. The queue
// belongs to the running turn by then, so its order must not change.
func TestRun_EndingTurnLeavesTheNextTurnsQueue(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	next := &gatedStreamModel{text: "done", gate: make(chan struct{}), entered: make(chan struct{})}
	nextModel := Model{Model: next, CatwalkCfg: catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}}
	var (
		sa        *sessionAgent
		sessionID string
		acted     atomic.Bool
		nextDone  = make(chan error, 1)
	)
	// The prompts carry run IDs, so each waits for a turn of its own.
	call := func(prompt string) SessionAgentCall {
		return SessionAgentCall{SessionID: sessionID, RunID: prompt, Prompt: prompt}
	}
	sa = testSessionAgentWithNotifier(env, fastModel{}, fastModel{}, "system", publishFunc(func(n notify.Notification) {
		if n.Type != notify.TypeAgentFinished || !acted.CompareAndSwap(false, true) {
			return
		}
		go func() {
			two := call("two")
			two.Model = nextModel
			_, err := sa.Run(t.Context(), two)
			nextDone <- err
		}()
		<-next.entered
		for _, prompt := range []string{"three", "four"} {
			_, err := sa.Run(t.Context(), call(prompt))
			require.NoError(t, err)
		}
	})).(*sessionAgent)
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	sessionID = sess.ID

	_, err = sa.Run(t.Context(), call("one"))
	require.NoError(t, err)
	require.Equal(t, []string{"three", "four"}, sa.QueuedPromptsList(sessionID))

	close(next.gate)
	require.NoError(t, <-nextDone)
	require.Equal(t, []string{"one", "two", "three", "four"}, userPrompts(t, env, sessionID))
}

// TestRun_StaysBusyWhileCompacting guards that a turn stopping to compact
// keeps the session. A prompt sent as it began used to start a second turn
// alongside the compaction, ahead of any queued ones.
func TestRun_StaysBusyWhileCompacting(t *testing.T) {
	t.Parallel()
	done := finishStreamModel{text: "done"}
	for _, tt := range []struct {
		name  string
		model fantasy.LanguageModel
	}{
		{"context nearly full", &repeatedCompactionModel{finishStreamModel: done, limit: 1}},
		{"request too large", &overflowModel{finishStreamModel: done, limit: 1, err: &fantasy.ProviderError{
			StatusCode: http.StatusBadRequest, Message: "too long", ContextTooLargeErr: true,
		}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			var (
				sa        *sessionAgent
				sessionID string
				busy      []bool
			)
			probe := fantasy.NewAgentTool("probe", "Return a test result.", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
				return fantasy.NewTextResponse("ok"), nil
			})
			sa = testSessionAgentWithNotifier(env, tt.model, fastModel{}, "system", publishFunc(func(n notify.Notification) {
				if n.Type == notify.TypeSummarizing && !n.Done {
					busy = append(busy, sa.HasActiveTurn(sessionID))
				}
			}), probe).(*sessionAgent)
			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			sessionID = sess.ID

			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sessionID, Prompt: "one"})
			require.NoError(t, err)
			require.NotEmpty(t, busy, "the turn never compacted")
			require.NotContains(t, busy, false)
		})
	}
}

// TestRun_CompactedTurnStillCompletes lets another prompt take the session
// between a turn's compaction and the rest of that turn, which then runs
// after it. Whoever waits for the first prompt must still hear of its end.
func TestRun_CompactedTurnStillCompletes(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	late := &gatedStreamModel{text: "done", gate: make(chan struct{}), entered: make(chan struct{})}
	lateModel := Model{Model: late, CatwalkCfg: catwalk.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}}
	var (
		sa        *sessionAgent
		sessionID string
		acted     atomic.Bool
		lateDone  = make(chan error, 1)
	)
	probe := fantasy.NewAgentTool("probe", "Return a test result.", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.NewTextResponse("ok"), nil
	})
	model := &repeatedCompactionModel{finishStreamModel: finishStreamModel{text: "done"}, limit: 1}
	sa = testSessionAgentWithNotifier(env, model, fastModel{}, "system", publishFunc(func(n notify.Notification) {
		if n.Type != notify.TypeSummarizing || !n.Done || !acted.CompareAndSwap(false, true) {
			return
		}
		go func() {
			_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sessionID, RunID: "late", Prompt: "late", Model: lateModel})
			lateDone <- err
		}()
		<-late.entered
	}), probe).(*sessionAgent)
	broker := pubsub.NewBroker[notify.RunComplete]()
	t.Cleanup(broker.Shutdown)
	sa.runComplete = broker
	completions := broker.Subscribe(t.Context())
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	sessionID = sess.ID

	// As the coordinator does, take the first prompt's completion through its
	// hook for as long as its Run lasts.
	var ended []string
	_, err = sa.Run(t.Context(), SessionAgentCall{
		SessionID: sessionID, RunID: "one", Prompt: "one",
		OnComplete: func(rc notify.RunComplete) { ended = append(ended, rc.RunID) },
	})
	require.NoError(t, err)
	require.Empty(t, ended, "the first prompt is not over yet")
	require.Equal(t, 1, sa.QueuedPrompts(sessionID), "the rest of it waits behind the late prompt")

	close(late.gate)
	require.NoError(t, <-lateDone)
	for _, want := range []string{"late", "one"} {
		select {
		case ev := <-completions:
			require.Equal(t, want, ev.Payload.RunID)
		case <-time.After(5 * time.Second):
			t.Fatalf("nobody was told that prompt %q is over", want)
		}
	}
}

// TestCancelClient_NewPromptWaitsBehindTheQueue sends a prompt as the turn of
// a client that left ends, with another client's prompt queued behind it.
func TestCancelClient_NewPromptWaitsBehindTheQueue(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &gatedStreamModel{text: "done", gate: make(chan struct{}), entered: make(chan struct{})}
	sa := testSessionAgent(env, model, fastModel{}, "system").(*sessionAgent)
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	var wg sync.WaitGroup
	send := func(client, prompt string) {
		_, _ = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, RunID: prompt, ClientID: client, Prompt: prompt})
	}
	wg.Go(func() { send("editor", "one") })
	<-model.entered
	send("tui", "two")

	// With the session locked while the cancelled turn ends, the new prompt
	// is first in line for it.
	mu := sa.sessionMu(sess.ID)
	sa.CancelClient(sess.ID, "editor")
	mu.Lock()
	wg.Go(func() { send("tui", "three") })
	time.Sleep(200 * time.Millisecond)
	mu.Unlock()
	wg.Wait()

	require.Equal(t, []string{"one", "two", "three"}, userPrompts(t, env, sess.ID))
	require.False(t, sa.IsBusy())
}

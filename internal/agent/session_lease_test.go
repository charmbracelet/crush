package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

// scriptedModel answers turns, which offer tools, and compactions, which do
// not, with the test's own functions. A nil one finishes with "done".
type scriptedModel struct {
	finishStreamModel
	turn, summary func(context.Context) (fantasy.StreamResponse, error)
}

func (m *scriptedModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	answer := m.turn
	if len(call.Tools) == 0 {
		answer = m.summary
	}
	if answer != nil {
		if resp, err := answer(ctx); resp != nil || err != nil {
			return resp, err
		}
	}
	return m.finishStreamModel.Stream(ctx, call)
}

// fullWindowToolCall is a step that calls the probe tool and leaves the
// window too full to go on without compacting.
func fullWindowToolCall(context.Context) (fantasy.StreamResponse, error) {
	return func(yield func(fantasy.StreamPart) bool) {
		if yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: "call-1", ToolCallName: "probe", ToolCallInput: "{}"}) {
			yield(fantasy.StreamPart{
				Type:         fantasy.StreamPartTypeFinish,
				FinishReason: fantasy.FinishReasonToolCalls,
				Usage:        fantasy.Usage{InputTokens: 190_000, OutputTokens: 1},
			})
		}
	}, nil
}

func rejectTooLarge(context.Context) (fantasy.StreamResponse, error) {
	return nil, &fantasy.ProviderError{StatusCode: http.StatusBadRequest, Message: "too long", ContextTooLargeErr: true}
}

// holdUntilCanceled reports each call on entered and answers once canceled.
func holdUntilCanceled(entered chan<- struct{}) func(context.Context) (fantasy.StreamResponse, error) {
	return func(ctx context.Context) (fantasy.StreamResponse, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
}

// failWhenReleased is a request that fails, but not before the test says so.
func failWhenReleased(entered chan<- struct{}, release <-chan struct{}) func(context.Context) (fantasy.StreamResponse, error) {
	return func(context.Context) (fantasy.StreamResponse, error) {
		entered <- struct{}{}
		<-release
		return nil, errors.New("the provider fell over")
	}
}

// newLeaseTestAgent returns an agent with one tool, an empty session, and the
// RunComplete events it publishes.
func newLeaseTestAgent(t *testing.T, model *scriptedModel) (*sessionAgent, fakeEnv, string, <-chan pubsub.Event[notify.RunComplete]) {
	t.Helper()
	model.text = "done"
	env := testEnv(t)
	broker := pubsub.NewBroker[notify.RunComplete]()
	t.Cleanup(broker.Shutdown)
	info := catwalk.Model{ContextWindow: 200_000, DefaultMaxTokens: 10_000}
	sa := NewSessionAgent(SessionAgentOptions{
		MCP:         mcp.NewManager(nil),
		Cfg:         testConfigStore(),
		Models:      fixedModels(Model{Model: model, CatwalkCfg: info}, Model{Model: &finishStreamModel{text: "title"}, CatwalkCfg: info}),
		Sessions:    env.sessions,
		Messages:    env.messages,
		RunComplete: broker,
		Tools: []fantasy.AgentTool{fantasy.NewAgentTool("probe", "Return a test result.", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("ok"), nil
		})},
	}).(*sessionAgent)
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	return sa, env, sess.ID, broker.Subscribe(t.Context())
}

func receive[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

func requireNoCheckpoint(t *testing.T, env fakeEnv, sessionID string) {
	t.Helper()
	msgs, err := env.messages.List(t.Context(), sessionID)
	require.NoError(t, err)
	for _, msg := range msgs {
		require.False(t, msg.IsSummaryMessage, "a canceled compaction leaves no checkpoint")
	}
}

func TestRun_CancelDuringAutoCompactionEndsTurnCanceled(t *testing.T) {
	t.Parallel()

	for name, firstTurn := range map[string]func(context.Context) (fantasy.StreamResponse, error){
		"window filled":    fullWindowToolCall,
		"request too long": rejectTooLarge,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			entered := make(chan struct{}, 1)
			turns := 0
			model := &scriptedModel{summary: holdUntilCanceled(entered)}
			model.turn = func(ctx context.Context) (fantasy.StreamResponse, error) {
				turns++
				return firstTurn(ctx)
			}
			sa, env, sid, completes := newLeaseTestAgent(t, model)
			readHooks := recordingHooks(t, sa, turnEvents...)

			done := make(chan error, 1)
			go func() {
				_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, RunID: "run", Prompt: "go"})
				done <- err
			}()
			receive(t, entered, "the compaction")
			sa.Cancel(sid)
			require.ErrorIs(t, receive(t, done, "the run"), context.Canceled)

			require.Equal(t, 1, turns, "a canceled compaction must not resume the turn")
			require.False(t, sa.HasActiveTurn(sid))
			require.Zero(t, sa.QueuedPrompts(sid))
			require.Equal(t, []string{"TurnStart", "Interrupt"}, readHooks())
			requireSingleCancelledRunComplete(t, completes, sid, "run")
			requireNoCheckpoint(t, env, sid)
			msgs, err := env.messages.List(t.Context(), sid)
			require.NoError(t, err)
			for _, msg := range msgs {
				if msg.Role == message.Assistant {
					require.Equal(t, message.FinishReasonCanceled, msg.FinishReason())
				}
			}
		})
	}
}

// A turn whose reply fills the window compacts the session last. Canceling
// that is no reason to call the reply canceled.
func TestRun_CancelAutoCompactionKeepsTheReply(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{}, 1)
	model := &scriptedModel{summary: holdUntilCanceled(entered)}
	model.turn = func(context.Context) (fantasy.StreamResponse, error) {
		return func(yield func(fantasy.StreamPart) bool) {
			_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"}) &&
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: "the reply"}) &&
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"}) &&
				yield(fantasy.StreamPart{
					Type:         fantasy.StreamPartTypeFinish,
					FinishReason: fantasy.FinishReasonStop,
					Usage:        fantasy.Usage{InputTokens: 190_000, OutputTokens: 1},
				})
		}, nil
	}
	sa, env, sid, completes := newLeaseTestAgent(t, model)
	readHooks := recordingHooks(t, sa, turnEvents...)

	done := make(chan error, 1)
	go func() {
		_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, RunID: "run", Prompt: "go"})
		done <- err
	}()
	receive(t, entered, "the compaction")
	sa.Cancel(sid)
	require.NoError(t, receive(t, done, "the run"))

	require.Equal(t, []string{"TurnStart", "TurnEnd the reply"}, readHooks())
	complete := receive(t, completes, "the turn's end").Payload
	require.Equal(t, "the reply", complete.Text)
	require.False(t, complete.Cancelled)
	requireNoCheckpoint(t, env, sid)
	msgs, err := env.messages.List(t.Context(), sid)
	require.NoError(t, err)
	require.Equal(t, message.FinishReasonEndTurn, msgs[len(msgs)-1].FinishReason())
}

func TestSummarize_CancelIsQuiet(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{}, 1)
	sa, env, sid, _ := newLeaseTestAgent(t, &scriptedModel{summary: holdUntilCanceled(entered)})
	seedSizedTurns(t, env, sid, 6, 5_000)

	done := make(chan error, 1)
	go func() { done <- sa.Summarize(t.Context(), sid, sa.Model(), "", nil, nil) }()
	receive(t, entered, "the compaction")
	sa.Cancel(sid)
	require.NoError(t, receive(t, done, "Summarize"))
	requireNoCheckpoint(t, env, sid)
}

// A prompt queued behind work that fails must still run, or `crush run`
// waits for its RunComplete forever.
func TestQueuedPromptRunsAfterFailure(t *testing.T) {
	t.Parallel()

	run := func(sa *sessionAgent, sid string) error {
		_, err := sa.Run(context.Background(), SessionAgentCall{SessionID: sid, RunID: "first", Prompt: "go"})
		return err
	}
	for _, tt := range []struct {
		name  string
		model func(fail func(context.Context) (fantasy.StreamResponse, error)) *scriptedModel
		work  func(sa *sessionAgent, sid string) error
	}{
		{"turn", func(fail func(context.Context) (fantasy.StreamResponse, error)) *scriptedModel {
			return &scriptedModel{turn: once(fail)}
		}, run},
		{"auto-compaction", func(fail func(context.Context) (fantasy.StreamResponse, error)) *scriptedModel {
			return &scriptedModel{turn: once(fullWindowToolCall), summary: fail}
		}, run},
		{"manual compaction", func(fail func(context.Context) (fantasy.StreamResponse, error)) *scriptedModel {
			return &scriptedModel{summary: fail}
		}, func(sa *sessionAgent, sid string) error {
			return sa.Summarize(context.Background(), sid, sa.Model(), "", nil, nil)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			entered, release := make(chan struct{}, 1), make(chan struct{})
			sa, env, sid, completes := newLeaseTestAgent(t, tt.model(failWhenReleased(entered, release)))
			seedSizedTurns(t, env, sid, 6, 5_000)

			done := make(chan error, 1)
			go func() { done <- tt.work(sa, sid) }()
			receive(t, entered, "the request")
			_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, RunID: "queued", Prompt: "next"})
			require.NoError(t, err)
			require.Equal(t, 1, sa.QueuedPrompts(sid))
			close(release)

			require.ErrorContains(t, receive(t, done, "the failed work"), "fell over",
				"a queued turn that succeeds must not hide the failure")
			for {
				rc := receive(t, completes, "the queued prompt's RunComplete").Payload
				if rc.RunID == "queued" {
					require.Equal(t, "done", rc.Text)
					require.Empty(t, rc.Error)
					break
				}
				require.Contains(t, rc.Error, "fell over")
			}
			require.False(t, sa.HasActiveTurn(sid))
		})
	}
}

// once answers the first call with f and leaves the rest to the default.
func once(f func(context.Context) (fantasy.StreamResponse, error)) func(context.Context) (fantasy.StreamResponse, error) {
	called := false
	return func(ctx context.Context) (fantasy.StreamResponse, error) {
		if called {
			return nil, nil
		}
		called = true
		return f(ctx)
	}
}

// A PreCompact hook runs before the compaction's request, which is when the
// session used to look idle.
func TestSessionStaysBusyBeforeCompactionStarts(t *testing.T) {
	t.Parallel()

	for name, work := range map[string]func(sa *sessionAgent, sid string) error{
		"auto": func(sa *sessionAgent, sid string) error {
			_, err := sa.Run(context.Background(), SessionAgentCall{SessionID: sid, Prompt: "go"})
			return err
		},
		"manual": func(sa *sessionAgent, sid string) error {
			return sa.Summarize(context.Background(), sid, sa.Model(), "", nil, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			summaries := 0
			model := &scriptedModel{turn: once(fullWindowToolCall)}
			model.summary = func(context.Context) (fantasy.StreamResponse, error) {
				summaries++
				return nil, nil
			}
			sa, env, sid, _ := newLeaseTestAgent(t, model)
			seedSizedTurns(t, env, sid, 6, 5_000)
			dir := t.TempDir()
			started := filepath.Join(dir, "started")
			sa.hooks = hooks.NewRunner(hooks.Static(map[string][]config.HookConfig{
				hooks.EventPreCompact: {{Command: `touch ` + filepath.ToSlash(started) + `; sleep 20`}},
			}), dir, dir)

			done := make(chan error, 1)
			go func() { done <- work(sa, sid) }()
			require.Eventually(t, func() bool {
				_, err := os.Stat(started)
				return err == nil
			}, 10*time.Second, 5*time.Millisecond)

			require.True(t, sa.HasActiveTurn(sid), "a session being compacted is busy")
			require.ErrorIs(t, sa.Summarize(t.Context(), sid, sa.Model(), "", nil, nil), ErrSessionBusy)
			_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, Prompt: "too"})
			require.NoError(t, err)
			require.Equal(t, 1, sa.QueuedPrompts(sid), "a second turn must queue, not start")

			sa.Cancel(sid)
			err = receive(t, done, "the canceled work")
			if name == "auto" {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.NoError(t, err)
			}
			require.Zero(t, summaries, "canceling must stop the compaction before its request")
		})
	}
}

// Prompts queued behind a turn whose context died cannot run. The one a
// caller waits on is settled; the other waits for the session's next turn.
func TestNextCall_DeadContext(t *testing.T) {
	t.Parallel()
	sa, _, sid, completes := newLeaseTestAgent(t, &scriptedModel{})
	ctx, cancel := context.WithCancel(t.Context())
	lease := sa.lease(ctx, sid, "")
	sa.enqueueCall(SessionAgentCall{SessionID: sid, RunID: "waited-on", Prompt: "a"})
	sa.enqueueCall(SessionAgentCall{SessionID: sid, Prompt: "typed"})
	cancel()

	require.Nil(t, sa.nextCall(ctx, lease))
	require.False(t, sa.HasActiveTurn(sid))
	require.Equal(t, []string{"typed"}, sa.QueuedPromptsList(sid))
	requireSingleCancelledRunComplete(t, completes, sid, "waited-on")
}

// A turn's end is reported when it ends, not once the prompts queued behind
// it are through too.
func TestCoordinatorReportsATurnBeforeTheQueueRuns(t *testing.T) {
	t.Parallel()

	entered, release := make(chan string, 2), make(chan struct{})
	var turns atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, _ := io.ReadAll(r.Body); !strings.Contains(string(body), "Generate a concise title") {
			entered <- "turn"
			if turns.Add(1) == 1 {
				<-release
			} else {
				<-r.Context().Done()
			}
		}
		http.Error(w, `{"error":{"message":"no"}}`, http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)
	coord, env := newProviderCoordinator(t, srv.URL)
	broker := pubsub.NewBroker[notify.RunComplete]()
	t.Cleanup(broker.Shutdown)
	coord.runComplete = broker
	coord.mainAgent.(*sessionAgent).runComplete = broker
	completes := broker.Subscribe(t.Context())
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	run := func(id string) {
		_, _ = coord.run(WithRunCompleteMarker(WithRunID(t.Context(), id)), nil, nil, sess.ID, id)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		run("one")
	}()
	receive(t, entered, "the first turn")
	run("two")
	close(release)
	receive(t, entered, "the second turn")
	require.Equal(t, "one", receive(t, completes, "the first turn's end").Payload.RunID)
	coord.mainAgent.Cancel(sess.ID)
	require.Equal(t, "two", receive(t, completes, "the second turn's end").Payload.RunID)
	receive(t, done, "the run")
	require.Empty(t, completes)
}

// A turn that stops halfway to compact goes on before the prompts that wait
// for it to end.
func TestRun_FinishesACompactedTurnBeforeTheQueue(t *testing.T) {
	t.Parallel()

	for name, runID := range map[string]string{"a turn of its own": "two", "joins the turn": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			entered, release := make(chan struct{}, 1), make(chan struct{})
			model := &scriptedModel{turn: once(fullWindowToolCall)}
			model.summary = func(context.Context) (fantasy.StreamResponse, error) {
				entered <- struct{}{}
				<-release
				return nil, nil
			}
			sa, env, sid, completes := newLeaseTestAgent(t, model)

			done := make(chan error, 1)
			go func() {
				_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, RunID: "one", Prompt: "one"})
				done <- err
			}()
			receive(t, entered, "the compaction")
			_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, RunID: runID, Prompt: "two"})
			require.NoError(t, err)
			close(release)
			require.NoError(t, receive(t, done, "the run"))

			require.Equal(t, "one", receive(t, completes, "the first prompt's end").Payload.RunID)
			prompts := userPrompts(t, env, sid)
			require.Len(t, prompts, 3)
			require.Equal(t, "one", prompts[0])
			require.Contains(t, prompts[1], "the initial user request was: `one`")
			require.Equal(t, "two", prompts[2])
		})
	}
}

// A report that arrives while a cancelled turn unwinds must not keep Crush
// from quitting.
func TestCancelAllStopsTurnsQueuedMeanwhile(t *testing.T) {
	t.Parallel()

	entered := make(chan struct{}, 2)
	var queued atomic.Bool
	model := &scriptedModel{}
	sa, _, sid, _ := newLeaseTestAgent(t, model)
	model.turn = func(ctx context.Context) (fantasy.StreamResponse, error) {
		entered <- struct{}{}
		<-ctx.Done()
		if queued.CompareAndSwap(false, true) {
			sa.enqueueCall(SessionAgentCall{SessionID: sid, Prompt: "report", Model: sa.models().Large})
		}
		return nil, ctx.Err()
	}
	go func() { _, _ = sa.Run(context.Background(), SessionAgentCall{SessionID: sid, Prompt: "go"}) }()
	receive(t, entered, "the turn")

	start := time.Now()
	sa.CancelAll()
	require.False(t, sa.IsBusy())
	require.Less(t, time.Since(start), 4*time.Second)
}

func textStreamResponse(text string, usage fantasy.Usage) fantasy.StreamResponse {
	return func(yield func(fantasy.StreamPart) bool) {
		_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: text}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"}) &&
			yield(fantasy.StreamPart{
				Type:         fantasy.StreamPartTypeFinish,
				FinishReason: fantasy.FinishReasonStop,
				Usage:        usage,
			})
	}
}

func TestRun_QueuedTurnKeepsPreviousAnswer(t *testing.T) {
	t.Parallel()

	t.Run("single turn control", func(t *testing.T) {
		t.Parallel()
		model := &scriptedModel{
			turn: func(context.Context) (fantasy.StreamResponse, error) {
				return textStreamResponse("FINDINGS-A", fantasy.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}), nil
			},
		}
		sa, _, sid, _ := newLeaseTestAgent(t, model)

		result, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, Prompt: "find A"})
		require.NoError(t, err)
		require.Equal(t, "FINDINGS-A", result.Response.Content.Text())
		require.Len(t, result.Steps, 1)
		require.Equal(t, int64(15), result.TotalUsage.TotalTokens)

		resp := subAgentResponse(subAgentTurn{result: result})
		require.False(t, resp.IsError)
		require.Equal(t, "FINDINGS-A", resp.Content)
	})

	t.Run("queued call during last step keeps both answers in order", func(t *testing.T) {
		t.Parallel()
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		var turnNum atomic.Int32
		model := &scriptedModel{
			turn: func(context.Context) (fantasy.StreamResponse, error) {
				switch turnNum.Add(1) {
				case 1:
					entered <- struct{}{}
					<-release
					return textStreamResponse("FINDINGS-A", fantasy.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}), nil
				case 2:
					return textStreamResponse("ANSWER-B", fantasy.Usage{InputTokens: 20, OutputTokens: 7, TotalTokens: 27}), nil
				default:
					return nil, errors.New("unexpected turn")
				}
			},
		}
		sa, _, sid, _ := newLeaseTestAgent(t, model)

		type runOut struct {
			result *fantasy.AgentResult
			err    error
		}
		done := make(chan runOut, 1)
		go func() {
			res, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, Prompt: "find A"})
			done <- runOut{result: res, err: err}
		}()

		receive(t, entered, "the first turn")
		// Queue a follow-up while the first turn is on its last step, as agent_send does.
		qRes, qErr := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, Prompt: "ask B", QueueOnly: true})
		require.NoError(t, qErr)
		require.Nil(t, qRes)
		close(release)

		out := receive(t, done, "the run")
		require.NoError(t, out.err)
		require.NotNil(t, out.result)

		text := out.result.Response.Content.Text()
		idxA := strings.Index(text, "FINDINGS-A")
		idxB := strings.Index(text, "ANSWER-B")
		require.NotEqual(t, -1, idxA, "missing FINDINGS-A in %q", text)
		require.NotEqual(t, -1, idxB, "missing ANSWER-B in %q", text)
		require.Less(t, idxA, idxB, "FINDINGS-A must appear before ANSWER-B in %q", text)

		require.Len(t, out.result.Steps, 2)
		require.Equal(t, int64(30), out.result.TotalUsage.InputTokens)
		require.Equal(t, int64(12), out.result.TotalUsage.OutputTokens)
		require.Equal(t, int64(42), out.result.TotalUsage.TotalTokens)

		resp := subAgentResponse(subAgentTurn{result: out.result})
		require.False(t, resp.IsError)
		require.Equal(t, text, resp.Content)
	})
}

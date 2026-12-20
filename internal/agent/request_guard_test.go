package agent

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// drain consumes a model stream and returns the event kinds and last error.
func drain(t *testing.T, ctx context.Context, model fantasy.Model) ([]fantasy.EventKind, error) {
	t.Helper()
	var kinds []fantasy.EventKind
	var lastErr error
	for ev, err := range model.Stream(ctx, &fantasy.Request{}) {
		if err != nil {
			lastErr = err
		}
		kinds = append(kinds, ev.Kind)
	}
	return kinds, lastErr
}

// A disabled timeout drops every budget but still guards the model, since
// cancellation must stop a stream either way.
func TestNewRequestGuardModel_Disabled(t *testing.T) {
	t.Parallel()

	require.Nil(t, newRequestGuardModel(nil, time.Second))
	for _, timeout := range []time.Duration{0, -time.Second} {
		var streamCtx context.Context
		inner := &fantasytest.Fake{Reply: func(ctx context.Context, _ int, _ *fantasy.Request) fantasytest.Turn {
			streamCtx = ctx
			return fantasytest.Turn{}
		}}
		_, err := drain(t, t.Context(), newRequestGuardModel(inner, timeout))
		require.NoError(t, err)
		_, ok := streamCtx.Deadline()
		require.False(t, ok, "a disabled timeout must not impose a deadline")
	}
}

// newTestRequestGuardModel builds a model whose first-part budget equals
// the idle window, so deadline tests fire in milliseconds instead of
// waiting out [defaultFirstPartTimeout].
func newTestRequestGuardModel(m fantasy.Model, timeout time.Duration) requestGuardModel {
	return requestGuardModel{next: m, timeout: timeout, firstPart: timeout}
}

func TestNewRequestGuardModel_FirstPartBudget(t *testing.T) {
	t.Parallel()

	// A tight idle window still grants the full first-part floor: prefill
	// before the first token must not be mistaken for a stalled provider.
	short := newRequestGuardModel(&fantasytest.Fake{}, time.Second).(requestGuardModel)
	require.Equal(t, time.Second, short.timeout)
	require.Equal(t, defaultFirstPartTimeout, short.firstPart)

	// A budget larger than the floor is used as configured.
	long := newRequestGuardModel(&fantasytest.Fake{}, 10*time.Minute).(requestGuardModel)
	require.Equal(t, 10*time.Minute, long.firstPart)
}

func TestRequestGuardModel_StreamDeadlineOutlivesCall(t *testing.T) {
	t.Parallel()

	var streamCtx context.Context
	inner := &fantasytest.Fake{Reply: func(ctx context.Context, _ int, _ *fantasy.Request) fantasytest.Turn {
		streamCtx = ctx
		return fantasytest.Turn{}
	}}
	m := newRequestGuardModel(inner, 5*time.Minute)

	for range m.Stream(t.Context(), &fantasy.Request{}) {
	}
	require.ErrorIs(t, streamCtx.Err(), context.Canceled, "the stream context should be released after the stream ends")
}

func TestRequestGuardModel_StreamAbortsWhenIdle(t *testing.T) {
	t.Parallel()

	inner := &fakeModel{}
	// A stream that outlives the idle window: it waits for the context to
	// be done and reports what it observed.
	streamObserved := make(chan error, 1)
	inner.stream = func(yield func(fantasy.Event, error) bool) {
		<-inner.streamCtx.Done()
		streamObserved <- inner.streamCtx.Err()
	}
	m := newTestRequestGuardModel(inner, 10*time.Millisecond)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = drain(t, t.Context(), m)
	}()

	select {
	case err := <-streamObserved:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("stream was not aborted by the idle timeout")
	}
	<-done
}

// The bubble's fake clock keeps a busy CI runner's scheduling delays out of
// the gaps between parts, which real sleeps could stretch past the window.
func TestRequestGuardModel_ActiveStreamSurvives(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		inner := &fakeModel{}
		// A stream that keeps sending data: total runtime exceeds the timeout,
		// but every gap is shorter than the idle window, so it must finish.
		inner.stream = func(yield func(fantasy.Event, error) bool) {
			for range 6 {
				time.Sleep(40 * time.Millisecond)
				if !yield(fantasy.Event{Kind: fantasy.EventTextDelta}, nil) {
					return
				}
			}
		}
		m := newRequestGuardModel(inner, 150*time.Millisecond)

		parts := 0
		for ev, err := range m.Stream(t.Context(), &fantasy.Request{}) {
			require.NoError(t, err)
			require.Equal(t, fantasy.EventTextDelta, ev.Kind)
			parts++
		}
		require.Equal(t, 6, parts)
	})
}

// blockingModel blocks until the context is done and then returns the
// context error, the way a hung provider request would.
type blockingModel struct {
	fakeModel
}

func (b *blockingModel) Stream(ctx context.Context, _ *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	return func(yield func(fantasy.Event, error) bool) {
		<-ctx.Done()
		yield(fantasy.Event{}, ctx.Err())
	}
}

func TestRequestGuardModel_StreamReportsTimeout(t *testing.T) {
	t.Parallel()

	m := newTestRequestGuardModel(&blockingModel{}, 10*time.Millisecond)

	_, err := drain(t, t.Context(), m)
	require.Error(t, err)

	var timeoutErr *requestTimeoutError
	require.ErrorAs(t, err, &timeoutErr)
	require.Equal(t, 10*time.Millisecond, timeoutErr.timeout)
	// Retry logic treats a context error as a deliberate abort, so a
	// timeout must not match one: losing the network is worth retrying.
	require.NotErrorIs(t, err, context.DeadlineExceeded)
	require.NotErrorIs(t, err, context.Canceled)
	require.Contains(t, err.Error(), "sent no first part within 10ms")
}

// TestWrapTimedOutBreaksCycle guards against a cyclic error chain: a
// provider that reports the context cause hands this very sentinel back, and
// linking the sentinel to itself makes every errors.Is/As walk of it, in
// fantasy's retry classification and in our own, spin forever.
func TestWrapTimedOutBreaksCycle(t *testing.T) {
	t.Parallel()

	timeoutErr := &requestTimeoutError{timeout: time.Minute, kind: timeoutIdle}
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(timeoutErr)

	err := wrapTimedOut(ctx, fmt.Errorf("stream aborted: %w", context.Cause(ctx)))

	terminated := make(chan bool, 1)
	go func() { terminated <- errors.Is(err, context.DeadlineExceeded) }()
	select {
	case matched := <-terminated:
		require.False(t, matched, "a timeout must not read as the caller giving up")
	case <-time.After(2 * time.Second):
		t.Fatal("errors.Is never returned: the error chain is cyclic")
	}
}

func TestRequestGuardModel_StreamReportsFirstPartTimeout(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		inner := &fakeModel{}
		// A provider stream that fails with the context error once the deadline
		// fires, mirroring how SDKs surface mid-stream aborts.
		inner.stream = func(yield func(fantasy.Event, error) bool) {
			<-inner.streamCtx.Done()
			yield(fantasy.Event{}, inner.streamCtx.Err())
		}
		m := newTestRequestGuardModel(inner, 10*time.Millisecond)

		_, err := drain(t, t.Context(), m)

		var timeoutErr *requestTimeoutError
		require.ErrorAs(t, err, &timeoutErr)
		require.Equal(t, timeoutFirstPart, timeoutErr.kind, "nothing arrived, so this is a no-data timeout")
		require.NotErrorIs(t, err, context.DeadlineExceeded)
		require.NotErrorIs(t, err, context.Canceled)
	})
}

func TestRequestGuardModel_ParentCancelPassesThrough(t *testing.T) {
	t.Parallel()

	m := newRequestGuardModel(&blockingModel{}, 5*time.Minute)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()

	_, err := drain(t, ctx, m)
	require.ErrorIs(t, err, context.Canceled)

	var timeoutErr *requestTimeoutError
	require.NotErrorAs(t, err, &timeoutErr, "user cancellation must not be reported as a timeout")
}

func TestRequestTimeoutErrorMessages(t *testing.T) {
	t.Parallel()

	err := &requestTimeoutError{timeout: time.Second}
	require.Equal(t, "LLM request timed out after 1s", err.Error())
	require.Contains(t, err.userMessage(), "1s")
	require.Contains(t, err.userMessage(), "request-timeout")

	err.cause = errors.New("connection reset")
	require.Equal(t, "LLM request timed out after 1s: connection reset", err.Error())

	first := &requestTimeoutError{timeout: 5 * time.Minute, kind: timeoutFirstPart}
	require.Equal(t, "LLM stream sent no first part within 5m0s", first.Error())

	idle := &requestTimeoutError{timeout: 2 * time.Second, kind: timeoutIdle}
	require.Equal(t, "LLM stream received no data for 2s", idle.Error())
	require.Contains(t, idle.userMessage(), "stopped sending data for 2s")
	require.Contains(t, idle.userMessage(), "request-timeout")

	stalled := &requestTimeoutError{timeout: 20 * time.Second, kind: timeoutStalled}
	require.Equal(t, "LLM stream sent only keepalives for 20s", stalled.Error())
	require.Contains(t, stalled.userMessage(), "model sent nothing for 20s")
	require.Contains(t, stalled.userMessage(), "request-timeout")
}

// timeoutOnlyModel streams a single error event shaped exactly like the one
// requestGuardModel produces when its deadline fires.
type timeoutOnlyModel struct {
	fakeModel
	attempts atomic.Int32
}

func (m *timeoutOnlyModel) Stream(context.Context, *fantasy.Request) iter.Seq2[fantasy.Event, error] {
	m.attempts.Add(1)
	timeoutErr := &requestTimeoutError{timeout: time.Second, kind: timeoutIdle}
	return func(yield func(fantasy.Event, error) bool) {
		yield(fantasy.Event{}, timeoutErr)
	}
}

// A timeout ends the run with "Request timed out" once its retries run out;
// the bubble fakes the backoff clock.
func TestRequestTimeoutRunFinishMessage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping on windows for now")
	}
	synctest.Test(t, testRequestTimeoutRunFinishMessage)
}

func testRequestTimeoutRunFinishMessage(t *testing.T) {
	env := testEnv(t)
	model := &timeoutOnlyModel{}
	agent, err := coderAgent(env, model, textModel("title"), "fake", "fake-model", nil)
	require.NoError(t, err)

	session, err := env.sessions.Create(t.Context(), "timeout session")
	require.NoError(t, err)

	_, err = agent.Run(t.Context(), SessionAgentCall{
		Prompt:          "Hello",
		SessionID:       session.ID,
		MaxOutputTokens: 10000,
	})
	require.Error(t, err)

	msgs, err := env.messages.List(t.Context(), session.ID)
	require.NoError(t, err)

	var finish *message.Finish
	for _, msg := range msgs {
		if msg.Role != message.Assistant {
			continue
		}
		if part := msg.FinishPart(); part != nil {
			finish = part
		}
	}
	require.NotNil(t, finish, "the assistant message should carry a finish part")
	require.Equal(t, message.FinishReasonError, finish.Reason)
	require.Equal(t, "Request timed out", finish.Message)
	require.Contains(t, finish.Details, "stopped sending data for 1s")
	require.Contains(t, finish.Details, "request-timeout")
	require.EqualValues(t, defaultRetryAttempts+1, model.attempts.Load(), "a timeout must be retried")
}

func TestRequestGuardModel_FirstPartWindowOutlivesIdle(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		inner := &fakeModel{}
		// Silence longer than the inter-part window but within the budget
		// granted to the first part: a model still prefilling a large context,
		// or thinking before its first token, is not a hung provider.
		inner.stream = func(yield func(fantasy.Event, error) bool) {
			time.Sleep(80 * time.Millisecond)
			yield(fantasy.Event{Kind: fantasy.EventTextDelta, Delta: "hello"}, nil)
		}
		m := requestGuardModel{
			next:      inner,
			timeout:   20 * time.Millisecond,
			firstPart: 200 * time.Millisecond,
		}
		parts := 0
		for _, err := range m.Stream(t.Context(), &fantasy.Request{}) {
			require.NoError(t, err)
			parts++
		}
		require.Equal(t, 1, parts, "the first part must not be cut off by the idle window")
	})
}

func TestRequestGuardModel_AbortsOnInterPartGap(t *testing.T) {
	t.Parallel()

	inner := &fakeModel{}
	// One part, then silence for the rest of the stream: the abort must be
	// charged to the inter-part window, not to the first-part budget.
	inner.stream = func(yield func(fantasy.Event, error) bool) {
		if !yield(fantasy.Event{Kind: fantasy.EventTextDelta, Delta: "first"}, nil) {
			return
		}
		<-inner.streamCtx.Done()
		yield(fantasy.Event{}, inner.streamCtx.Err())
	}
	m := requestGuardModel{
		next:      inner,
		timeout:   10 * time.Millisecond,
		firstPart: time.Hour,
	}
	_, err := drain(t, t.Context(), m)

	var timeoutErr *requestTimeoutError
	require.ErrorAs(t, err, &timeoutErr)
	require.Equal(t, timeoutIdle, timeoutErr.kind, "data already arrived, so this is not a first-part timeout")
	require.Equal(t, 10*time.Millisecond, timeoutErr.timeout)
	require.Contains(t, err.Error(), "received no data for 10ms")
	require.Contains(t, timeoutErr.userMessage(), "stopped sending data for 10ms")
}

func TestRequestGuardModel_SlowConsumerDoesNotAbort(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		inner := &fakeModel{}
		// A provider that has everything ready to hand over. A consumer that
		// takes longer per part than the idle window used to read as provider
		// silence and killed healthy streams.
		inner.stream = func(yield func(fantasy.Event, error) bool) {
			for i := range 5 {
				if !yield(fantasy.Event{Kind: fantasy.EventTextDelta, Delta: fmt.Sprint(i)}, nil) {
					return
				}
			}
		}
		m := newTestRequestGuardModel(inner, 100*time.Millisecond)

		var got []string
		for ev, err := range m.Stream(t.Context(), &fantasy.Request{}) {
			time.Sleep(200 * time.Millisecond)
			require.NoError(t, err, "work on this side must not be reported as a timeout")
			got = append(got, ev.Delta)
		}

		require.Len(t, got, 5)
		for i, delta := range got {
			require.Equal(t, fmt.Sprint(i), delta, "parts must arrive in order")
		}
	})
}

// slowTool blocks for its delay, mirroring a tool that waits on a
// long-running job, and records whether the context it was handed carries a
// deadline.
type slowTool struct {
	delay       time.Duration
	ran         bool
	hadDeadline bool
}

func (t *slowTool) run(ctx context.Context, _ fantasy.ToolCall) (fantasyagent.Result, error) {
	t.ran = true
	_, t.hadDeadline = ctx.Deadline()
	select {
	case <-time.After(t.delay):
		return fantasyagent.Text("slept"), nil
	case <-ctx.Done():
		return fantasyagent.Result{}, ctx.Err()
	}
}

// newOneToolCallModel streams a single tool call on the first step that
// offers tools and ends the turn afterwards. Side calls (title generation)
// carry no tools and must not consume the scripted tool call.
func newOneToolCallModel() *fantasytest.Fake {
	var sent atomic.Bool
	return &fantasytest.Fake{Reply: func(_ context.Context, _ int, req *fantasy.Request) fantasytest.Turn {
		if len(req.Tools) > 0 && sent.CompareAndSwap(false, true) {
			return toolCallTurn("sleeper", "{}")
		}
		return textTurn("done")
	}}
}

// TestRequestGuardModel_DoesNotBoundToolCalls pins the invariant that
// request_timeout covers LLM requests only: a tool that waits far past the
// timeout for its job must finish normally, and its context must carry no
// deadline.
func TestRequestGuardModel_DoesNotBoundToolCalls(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping on windows for now")
	}

	env := testEnv(t)

	inner := newOneToolCallModel()
	slow := &slowTool{delay: 500 * time.Millisecond}
	agent := testSessionAgent(env, newRequestGuardModel(inner, 100*time.Millisecond), inner, "",
		fantasyagent.Tool{Name: "sleeper", Run: slow.run})

	session, err := env.sessions.Create(t.Context(), "tool timeout session")
	require.NoError(t, err)

	_, err = agent.Run(t.Context(), SessionAgentCall{
		Prompt:          "Hello",
		SessionID:       session.ID,
		MaxOutputTokens: 1000,
	})
	require.NoError(t, err)
	require.True(t, slow.ran, "the tool call should have run")
	require.False(t, slow.hadDeadline, "a tool call must not inherit the request timeout deadline")
}

// An idle timeout usually means the connection died rather than the model
// thinking, since provider keepalives reset the budget, so it is worth
// another attempt whatever failure it wraps.
func TestRequestTimeoutIsRetryable(t *testing.T) {
	t.Parallel()

	err := error(&requestTimeoutError{
		timeout: time.Minute,
		kind:    timeoutIdle,
		cause:   &fantasy.Error{Status: 400},
	})

	var retryable interface{ IsRetryable() bool }
	require.ErrorAs(t, err, &retryable)
	require.True(t, retryable.IsRetryable())

	// These are what retry logic reads as "the caller gave up".
	require.NotErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, context.DeadlineExceeded)
}

// A keepalive-only stretch longer than the idle budget is a model thinking,
// not a dead connection.
func TestRequestTimeoutSurvivesKeepaliveOnlyStretch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const idle = time.Minute
		inner := &fakeModel{stream: func(yield func(fantasy.Event, error) bool) {
			for range 4 {
				time.Sleep(idle * 3 / 4)
				if !yield(fantasy.Event{Kind: fantasy.EventKeepalive}, nil) {
					return
				}
			}
			yield(fantasy.Event{Kind: fantasy.EventTextDelta, Delta: "done"}, nil)
			yield(fantasy.Event{Kind: fantasy.EventFinish, Finish: fantasy.FinishStop}, nil)
		}}

		kinds, err := drain(t, t.Context(), newTestRequestGuardModel(inner, idle))
		require.NoError(t, err, "keepalives should have kept the stream alive")
		require.Contains(t, kinds, fantasy.EventTextDelta)
	})
}

// The first-part budget still fires on a stream that is genuinely silent.
func TestRequestTimeoutStillFiresOnRealSilence(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const idle = time.Minute
		inner := &fakeModel{stream: func(yield func(fantasy.Event, error) bool) {
			time.Sleep(idle * 4)
			yield(fantasy.Event{Kind: fantasy.EventTextDelta, Delta: "too late"}, nil)
		}}

		kinds, err := drain(t, t.Context(), newTestRequestGuardModel(inner, idle))
		var timeoutErr *requestTimeoutError
		require.ErrorAs(t, err, &timeoutErr)
		require.Equal(t, timeoutFirstPart, timeoutErr.kind)
		require.NotContains(t, kinds, fantasy.EventTextDelta, "a part after the timeout must not reach the consumer")
	})
}

// Keepalives alone must not hold a turn open forever: the laptop-sleep case,
// where the connection survives but nothing is being generated behind it.
func TestRequestTimeoutFiresOnKeepaliveOnlyStream(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const idle = time.Minute
		inner := &fakeModel{stream: func(yield func(fantasy.Event, error) bool) {
			for {
				time.Sleep(idle / 2)
				if !yield(fantasy.Event{Kind: fantasy.EventKeepalive}, nil) {
					return
				}
			}
		}}

		start := time.Now()
		_, err := drain(t, t.Context(), newTestRequestGuardModel(inner, idle))
		var timeoutErr *requestTimeoutError
		require.ErrorAs(t, err, &timeoutErr)
		require.Equal(t, timeoutStalled, timeoutErr.kind)
		require.Less(t, time.Since(start), idle*keepaliveGraceFactor+idle, "the stall budget, not the idle one, must end it")
	})
}

// Content resets the stall budget, so an active stream outlives it.
func TestRequestTimeoutStallBudgetResetsOnContent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const idle = time.Minute
		inner := &fakeModel{stream: func(yield func(fantasy.Event, error) bool) {
			for range keepaliveGraceFactor * 2 {
				time.Sleep(idle / 2)
				if !yield(fantasy.Event{Kind: fantasy.EventTextDelta, Delta: "."}, nil) {
					return
				}
			}
			yield(fantasy.Event{Kind: fantasy.EventFinish, Finish: fantasy.FinishStop}, nil)
		}}

		_, err := drain(t, t.Context(), newTestRequestGuardModel(inner, idle))
		require.NoError(t, err, "an actively streaming response must never be cut off")
	})
}

// A cancelled run must stop consuming a stream whose parts are already
// buffered locally, where cancelling the context reaches nothing, and must
// say why it stopped: a quiet stop reads as a finished stream.
func TestStreamStopsDrainingBufferedPartsOnCancel(t *testing.T) {
	t.Parallel()

	for _, timeout := range []time.Duration{0, time.Minute} {
		t.Run(timeout.String(), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			delivered := 0
			inner := &fakeModel{stream: func(yield func(fantasy.Event, error) bool) {
				for range 5000 {
					if delivered++; delivered == 10 {
						cancel()
					}
					if !yield(fantasy.Event{Kind: fantasy.EventTextDelta, Delta: "x"}, nil) {
						return
					}
				}
			}}

			kinds, err := drain(t, ctx, newRequestGuardModel(inner, timeout))
			require.Len(t, kinds, 10, "iteration must stop once the run is cancelled: 9 parts and the cancel error")
			require.Equal(t, fantasy.EventKind(0), kinds[len(kinds)-1], "the last item is an error event")
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

// A provider that notices the cancel and returns without an error event
// still leaves the consumer with a reason.
func TestStreamReportsQuietStopOnCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	inner := &fakeModel{stream: func(yield func(fantasy.Event, error) bool) {
		yield(fantasy.Event{Kind: fantasy.EventPartStart, Index: 0, Part: &fantasy.Part{Kind: fantasy.PartToolCall}}, nil)
		cancel()
	}}

	kinds, err := drain(t, ctx, newRequestGuardModel(inner, 0))
	require.Equal(t, []fantasy.EventKind{fantasy.EventPartStart, fantasy.EventKind(0)}, kinds)
	require.ErrorIs(t, err, context.Canceled)
}

// cancelAwareTool answers a cancelled context the way MCP tools do: a text
// error naming the cancellation, with no Go error to match on.
type cancelAwareTool struct {
	slowTool
	started chan struct{}
}

func (t *cancelAwareTool) run(ctx context.Context, _ fantasy.ToolCall) (fantasyagent.Result, error) {
	close(t.started)
	<-ctx.Done()
	return fantasyagent.Text("context canceled"), errors.New("context canceled")
}

// A tool cut off by a cancelled turn is recorded as interrupted, so the model
// reads it as retryable rather than as the tool failing.
func TestCancelledTurnRecordsToolAsInterrupted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping on windows for now")
	}

	env := testEnv(t)
	inner := newOneToolCallModel()
	tool := &cancelAwareTool{slowTool: slowTool{}, started: make(chan struct{})}
	agent := testSessionAgent(env, newRequestGuardModel(inner, 0), inner, "",
		fantasyagent.Tool{Name: "sleeper", Run: tool.run})

	session, err := env.sessions.Create(t.Context(), "cancelled tool session")
	require.NoError(t, err)

	go func() {
		<-tool.started
		agent.Cancel(session.ID)
	}()
	_, err = agent.Run(t.Context(), SessionAgentCall{Prompt: "Hello", SessionID: session.ID, MaxOutputTokens: 1000})
	require.ErrorIs(t, err, context.Canceled)

	msgs, err := env.messages.List(t.Context(), session.ID)
	require.NoError(t, err)
	var results []message.ToolResult
	var calls []message.ToolCall
	for _, msg := range msgs {
		results = append(results, msg.ToolResults()...)
		calls = append(calls, msg.ToolCalls()...)
	}
	require.Len(t, results, 1)
	require.True(t, results[0].IsError)
	require.Equal(t, interruptedToolCallResult, results[0].Content)
	require.Equal(t, message.ToolResultOutcomeInterrupted, results[0].Outcome)
	// The stored call and reply bracket the run, so a reloaded session
	// shows the same duration the live one did.
	require.Len(t, calls, 1)
	require.Positive(t, calls[0].StartedAtMs, "the call must record when it started")
	require.GreaterOrEqual(t, results[0].FinishedAtMs, calls[0].StartedAtMs)
}

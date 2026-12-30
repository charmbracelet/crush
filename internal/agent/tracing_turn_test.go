package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
	oteltest "go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// gatedModel streams a reply once release is closed. It says on started that
// a request arrived, and gives up when the request is cancelled.
type gatedModel struct {
	finishStreamModel
	started chan struct{}
	release chan struct{}
	err     error
}

func (m *gatedModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.started <- struct{}{}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.release:
	}
	if m.err != nil {
		return nil, m.err
	}
	return m.finishStreamModel.Stream(ctx, call)
}

func newGatedModel(text string) *gatedModel {
	return &gatedModel{
		finishStreamModel: finishStreamModel{text: text},
		started:           make(chan struct{}, 8),
		release:           make(chan struct{}),
	}
}

// awaitStart waits for the model to receive a request.
func (m *gatedModel) awaitStart(t *testing.T) {
	t.Helper()

	select {
	case <-m.started:
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the model received no request")
	}
}

// tracedSession is a session agent on model whose turns are recorded, and a
// session for it.
func tracedSession(t *testing.T, model fantasy.LanguageModel) (*sessionAgent, *oteltest.SpanRecorder, string) {
	t.Helper()

	env := testEnv(t)
	sa := testSessionAgent(env, newTracingModel(model, "claude-test"), &finishStreamModel{text: "title"}, "system").(*sessionAgent)
	tracer, rec := testTracing(t)
	sa.tracer = tracer
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	return sa, rec, sess.ID
}

// A prompt sent while a turn runs waits for it, then runs as a turn of its
// own: two runs side by side, each with its step, not one inside the other.
func TestQueuedTurnsAreRunsOfTheirOwn(t *testing.T) {
	model := newGatedModel("done")
	sa, rec, sessionID := tracedSession(t, model)
	ended := make(chan error, 1)
	go func() {
		_, err := sa.Run(t.Context(), SessionAgentCall{Prompt: "first", SessionID: sessionID, MaxOutputTokens: 1000})
		ended <- err
	}()
	model.awaitStart(t)
	_, err := sa.Run(t.Context(), SessionAgentCall{Prompt: "second", SessionID: sessionID, MaxOutputTokens: 1000})
	require.NoError(t, err)
	require.Empty(t, rec.Ended(), "the running turn is still open")
	close(model.release)
	require.NoError(t, <-ended)

	spans := rec.Ended()
	require.Len(t, spans, 4, "two runs, each with its step")
	for _, name := range []string{"Turn 1: first", "Turn 2: second"} {
		turn := spanByName(t, spans, name)
		require.False(t, turn.Parent().IsValid(), "%s is a root", name)
		require.Equal(t, "done", spanAttr(t, turn, "output.value"))
		require.Equal(t, sessionID, spanAttr(t, turn, "session.id"))
		require.Equal(t, "Ok", turn.Status().Code.String())
		steps := 0
		for _, span := range stepSpans(rec) {
			if span.Parent().SpanID() == turn.SpanContext().SpanID() {
				steps++
			}
		}
		require.Equal(t, 1, steps, "%s has its own step", name)
	}
}

// A turn the user cancels closes its span as cancelled, not as a failure.
func TestCancelledTurnIsTracedAsCancelled(t *testing.T) {
	model := newGatedModel("done")
	sa, rec, sessionID := tracedSession(t, model)
	ended := make(chan error, 1)
	go func() {
		_, err := sa.Run(t.Context(), SessionAgentCall{Prompt: "go", SessionID: sessionID, MaxOutputTokens: 1000})
		ended <- err
	}()
	model.awaitStart(t)
	sa.Cancel(sessionID)
	require.ErrorIs(t, <-ended, context.Canceled)

	turn := spanByName(t, rec.Ended(), "Turn 1: go")
	require.Equal(t, "true", spanAttr(t, turn, "crush.cancelled"))
	require.Equal(t, "Unset", turn.Status().Code.String())
}

// A turn whose request fails closes its span with the error.
func TestFailedTurnIsTracedAsAnError(t *testing.T) {
	model := newGatedModel("")
	model.err = errors.New("the provider broke")
	close(model.release)
	sa, rec, sessionID := tracedSession(t, model)

	_, err := sa.Run(t.Context(), SessionAgentCall{Prompt: "go", SessionID: sessionID, MaxOutputTokens: 1000})
	require.ErrorIs(t, err, model.err)

	turn := spanByName(t, rec.Ended(), "Turn 1: go")
	require.Equal(t, "Error", turn.Status().Code.String())
	require.Contains(t, turn.Status().Description, "the provider broke")
}

// The turn that asks a step-limited subagent for a report traces under the
// same conversation as the turn it follows.
func TestSubAgentWrapUpKeepsTheConversation(t *testing.T) {
	c, env := newOverrideTestCoordinator(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)

	calls := make(chan SessionAgentCall, 2)
	agent := newMockAgent("mock", 4096, func(_ context.Context, call SessionAgentCall) (*fantasy.AgentResult, error) {
		calls <- call
		return hitStepLimit(call, stepLimitedResult()), nil
	})
	_, err = c.runSubAgent(t.Context(), subAgentParams{
		Agent:          agent,
		SessionID:      parent.ID,
		ConversationID: "conv-9",
		AgentMessageID: "msg-1",
		ToolCallID:     "call-1",
		Prompt:         "look around",
	})
	require.NoError(t, err)

	first, wrapUp := <-calls, <-calls
	require.Equal(t, "look around", first.Prompt)
	require.Equal(t, "conv-9", first.ConversationID)
	require.Equal(t, subAgentWrapUpPrompt, wrapUp.Prompt)
	require.Equal(t, "conv-9", wrapUp.ConversationID)
}

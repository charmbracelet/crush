package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

func TestActivityAcceptedCancelAndFailure(t *testing.T) {
	t.Parallel()
	sa, env := newCancelTestAgent(t)
	sess, err := env.sessions.Create(t.Context(), "activity")
	require.NoError(t, err)
	tracker := session.Activities(env.sessions)
	accept := sa.BeginAccepted(sess.ID)
	require.Equal(t, session.ActivityWorking, tracker.Snapshot()[sess.ID].State)
	sa.Cancel(sess.ID)
	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "cancel", Accepted: accept})
	require.NoError(t, err)
	accept.Close()
	require.Empty(t, tracker.Snapshot())

	// Coordinator setup failures happen before sessionAgent.Run is entered.
	// They must still be visible to a client attaching after the error event.
	c := &coordinator{sessions: env.sessions}
	wantErr := errors.New("agent setup failed")
	c.readyWg.Go(func() error { return wantErr })
	accept = sa.BeginAccepted(sess.ID)
	_, err = c.RunAccepted(t.Context(), accept, sess.ID, "fail")
	require.ErrorIs(t, err, wantErr)
	accept.Close()
	require.Equal(t, session.ActivityError, tracker.Snapshot()[sess.ID].State)
}

func TestActivityQueuedRunKeepsStart(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &concurrencyProbeModel{
		entered: make(chan struct{}, 2),
		release: make(chan struct{}),
	}
	sa := testSessionAgent(env, model, fastModel{}, "system")
	sess, err := env.sessions.Create(t.Context(), "queued activity")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer close(done)
		_, runErr := sa.Run(ctx, SessionAgentCall{SessionID: sess.ID, Prompt: "first", RunID: "first"})
		done <- runErr
	}()
	t.Cleanup(func() {
		close(model.release)
		<-done
	})
	select {
	case <-model.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	tracker := session.Activities(env.sessions)
	initial := tracker.Snapshot()[sess.ID]
	require.Equal(t, session.ActivityWorking, initial.State)
	_, err = sa.Run(ctx, SessionAgentCall{SessionID: sess.ID, Prompt: "second", RunID: "second"})
	require.NoError(t, err)
	require.Equal(t, initial, tracker.Snapshot()[sess.ID])
	model.release <- struct{}{}
	select {
	case <-model.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Equal(t, initial, tracker.Snapshot()[sess.ID])
	model.release <- struct{}{}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Empty(t, tracker.Snapshot())
}

func TestActivityAutoCompactionKeepsStart(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	model := &concurrencyProbeModel{entered: make(chan struct{}, 2), release: make(chan struct{})}
	sa := testSessionAgent(env, model, fastModel{}, "system").(*sessionAgent)
	models := sa.models()
	models.Large.CatwalkCfg.ContextWindow = 1
	sa.models = func() ModelSet { return models }
	sess, err := env.sessions.Create(t.Context(), "compact activity")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer close(done)
		_, err := sa.Run(ctx, SessionAgentCall{SessionID: sess.ID, Prompt: "compact this turn"})
		done <- err
	}()
	t.Cleanup(func() {
		close(model.release)
		<-done
	})
	tracker := session.Activities(env.sessions)
	var initial session.Activity
	for step := range 2 {
		select {
		case <-model.entered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		current := tracker.Snapshot()[sess.ID]
		require.Equal(t, session.ActivityWorking, current.State)
		if step == 0 {
			initial = current
		} else {
			require.Equal(t, initial, current, "compaction must not start a new activity period")
		}
		model.release <- struct{}{}
	}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Empty(t, tracker.Snapshot())
	saved, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.NotEmpty(t, saved.SummaryMessageID)
}

func TestActivityProviderFailureAndCancel(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		err  error
		want session.ActivityState
	}{
		{name: "failure", err: errors.New("provider failed"), want: session.ActivityError},
		{name: "canceled", err: context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			model := &errorStreamModel{err: test.err}
			sa := testSessionAgent(env, model, fastModel{}, "system")
			sess, err := env.sessions.Create(t.Context(), "provider outcome")
			require.NoError(t, err)
			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hello"})
			require.ErrorIs(t, err, test.err)
			require.Equal(t, test.want, session.Activities(env.sessions).Snapshot()[sess.ID].State)
		})
	}
}

func TestActivityIgnoresInvalidPrompt(t *testing.T) {
	t.Parallel()
	env := testEnv(t)
	sa := testSessionAgent(env, fastModel{}, fastModel{}, "system")
	sess, err := env.sessions.Create(t.Context(), "empty prompt")
	require.NoError(t, err)
	tracker := session.Activities(env.sessions)

	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: ""})
	require.ErrorIs(t, err, ErrEmptyPrompt)
	require.Empty(t, tracker.Snapshot())

	c := &coordinator{sessions: env.sessions}
	_, err = c.Run(t.Context(), sess.ID, "")
	require.ErrorIs(t, err, ErrEmptyPrompt)
	require.Empty(t, tracker.Snapshot())
}

func TestActivityDispatchedSubagentHoldsParent(t *testing.T) {
	t.Parallel()
	c, env := newDispatchTestCoordinator(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	tracker := session.Activities(env.sessions)

	entry := startBlockingDispatch(t, c, parent.ID, "worker")
	require.Equal(t, session.ActivityWorking, tracker.Snapshot()[parent.ID].State)
	_, err = env.sessions.SetArchived(t.Context(), parent.ID, true)
	require.ErrorIs(t, err, session.ErrSessionActive)

	require.True(t, entry.stop("done"))
	require.True(t, entry.awaitSettled(2*time.Second))
	require.Eventually(t, func() bool {
		return len(tracker.Snapshot()) == 0
	}, 2*time.Second, 5*time.Millisecond)
}

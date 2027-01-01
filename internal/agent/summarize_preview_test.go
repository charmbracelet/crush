package agent

import (
	"context"
	"fmt"
	"iter"
	"strings"
	"testing"

	"charm.land/fantasy/v2"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/stretchr/testify/require"
)

// TestSummarizePreviewLeavesTheSessionAlone is the promise that makes
// previewing safe to offer: the checkpoint is written for reading, and nothing
// about the session changes until it is accepted.
func TestSummarizePreviewLeavesTheSessionAlone(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "the previewed checkpoint"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 8, 5_000)

	preview, err := sa.SummarizePreview(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil)
	require.NoError(t, err)
	require.NotEmpty(t, preview.CheckpointID)
	require.Contains(t, preview.Text, "the previewed checkpoint")
	require.Positive(t, preview.Replaced)

	staged, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.Empty(t, staged.SummaryMessageID, "a preview must not adopt itself")
	require.Empty(t, staged.SummaryCutMessageID)

	view, err := sa.getSessionMessages(ctx, staged)
	require.NoError(t, err)
	require.Contains(t, textOf(view), "user turn 0",
		"the session still reads its whole history while a preview waits")
	require.NotContains(t, textOf(view), "the previewed checkpoint",
		"an unadopted preview must never be sent to the model")

	// Accepting applies exactly what the preview computed, without a second
	// model call, so the checkpoint the user read is the one that lands.
	require.NoError(t, sa.ConfirmSummarize(ctx, sess.ID, preview))
	accepted, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.Equal(t, preview.CheckpointID, accepted.SummaryMessageID)
	require.Equal(t, preview.CutID, accepted.SummaryCutMessageID)
	require.Equal(t, preview.PromptTokens, accepted.PromptTokens)

	after, err := sa.getSessionMessages(ctx, accepted)
	require.NoError(t, err)
	require.NotContains(t, textOf(after), "user turn 0", "accepting is what drops the older turns")
	require.True(t, after[0].IsSummaryMessage)
	require.Len(t, model.calls, 1, "accepting must not summarize a second time")
}

// TestDiscardSummarizeChangesNothing is the other half: rejecting costs the row
// and leaves the session exactly as it was.
func TestDiscardSummarizeChangesNothing(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "unwanted"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 6, 5_000)

	preview, err := sa.SummarizePreview(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil)
	require.NoError(t, err)
	require.NoError(t, sa.DiscardSummarize(ctx, sess.ID, preview.CheckpointID))

	after, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.Empty(t, after.SummaryMessageID)

	view, err := sa.getSessionMessages(ctx, after)
	require.NoError(t, err)
	require.Contains(t, textOf(view), "user turn 0")
	for _, msg := range view {
		require.False(t, msg.IsSummaryMessage, "the discarded preview leaves no card behind")
	}
}

// TestDiscardSummarizeRefusesAnAcceptedCheckpoint keeps a late discard from
// deleting the live checkpoint and sending the whole raw history again.
func TestDiscardSummarizeRefusesAnAcceptedCheckpoint(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "accepted"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 6, 5_000)

	preview, err := sa.SummarizePreview(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil)
	require.NoError(t, err)
	require.NoError(t, sa.ConfirmSummarize(ctx, sess.ID, preview))
	require.ErrorContains(t, sa.DiscardSummarize(ctx, sess.ID, preview.CheckpointID), "already in use")

	_, err = env.messages.Get(ctx, preview.CheckpointID)
	require.NoError(t, err, "the live checkpoint must survive")
	after, err := env.sessions.Get(ctx, sess.ID)
	require.NoError(t, err)
	require.Equal(t, preview.CheckpointID, after.SummaryMessageID)
}

// TestConfirmSummarizeWithoutAPreview refuses rather than corrupting counters
// with an empty pointer pair.
func TestConfirmSummarizeWithoutAPreview(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "unused"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)

	require.ErrorContains(t, sa.ConfirmSummarize(ctx, sess.ID, compaction.Preview{}), "nothing to accept")
}

func TestAbandonedPreviewIsCleanedUpOnNextTurnAndShutdown(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "stray preview text"}
	sa := testSessionAgent(env, model, nil, "test prompt").(*sessionAgent)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 6, 5_000)

	preview, err := sa.SummarizePreview(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil)
	require.NoError(t, err)

	// Continuing to chat without answering discards the staged preview and
	// never sends it to the model.
	_, err = sa.Run(ctx, SessionAgentCall{SessionID: sess.ID, Prompt: "keep going"})
	require.NoError(t, err)
	_, err = env.messages.Get(ctx, preview.CheckpointID)
	require.Error(t, err, "abandoned preview row must be removed on next turn")
	require.NotContains(t, model.calls[len(model.calls)-1], "stray preview text")

	// Shutting down while a preview is staged cleans it up too.
	preview2, err := sa.SummarizePreview(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil)
	require.NoError(t, err)
	sa.CancelAll()
	_, err = env.messages.Get(ctx, preview2.CheckpointID)
	require.Error(t, err, "abandoned preview row must be removed on shutdown")
}

func TestConfirmSummarizeRunsPostCompactHookAndMemoryDecay(t *testing.T) {
	env := testEnv(t)
	model := &recordingModel{text: "previewed checkpoint"}
	sa := attachMemory(testSessionAgent(env, model, nil, "test prompt"), env)
	readHooks := recordingHooks(t, sa, hooks.EventPreCompact, hooks.EventPostCompact)
	ctx := t.Context()

	sess, err := env.sessions.Create(ctx, "test")
	require.NoError(t, err)
	seedSizedTurns(t, env, sess.ID, 6, 5_000)

	// Seed enough low-relevance memory entries to exceed the memory budget
	// so decay retires some when the checkpoint is accepted.
	big := strings.Repeat("filler ", 400)
	entries := make([]compaction.Entry, 0, 25)
	for i := range 25 {
		entries = append(entries, compaction.Entry{
			Kind:      compaction.KindObservation,
			Relevance: compaction.RelevanceContext,
			Text:      fmt.Sprintf("low-value note %d %s", i, big),
		})
	}
	_, err = env.ledger.Append(ctx, sess.ID, entries)
	require.NoError(t, err)
	beforeCount, err := env.ledger.Count(ctx, sess.ID)
	require.NoError(t, err)

	preview, err := sa.SummarizePreview(ctx, sess.ID, sa.Model(), "", ProviderOptions{}, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"PreCompact manual"}, readHooks(),
		"PostCompact must wait until the preview is accepted")
	stagedCount, err := env.ledger.Count(ctx, sess.ID)
	require.NoError(t, err)
	require.Equal(t, beforeCount, stagedCount, "previewing must not decay memory")

	require.NoError(t, sa.ConfirmSummarize(ctx, sess.ID, preview))
	require.Equal(t, []string{"PreCompact manual", "PostCompact manual"}, readHooks(),
		"accepting a preview must fire PostCompact")
	afterCount, err := env.ledger.Count(ctx, sess.ID)
	require.NoError(t, err)
	require.Greater(t, afterCount, beforeCount, "accepting a preview must record memory decay")
}

// TestSummarizePreview_SaysWhyThereIsNone pins that a preview without a
// checkpoint is an error: clients took the empty one for a summary to accept.
func TestSummarizePreview_SaysWhyThereIsNone(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{}, 1)
	sa, env, sid, _ := newLeaseTestAgent(t, &scriptedModel{summary: holdUntilCanceled(entered)})

	_, err := sa.SummarizePreview(t.Context(), sid, sa.Model(), "", ProviderOptions{}, nil)
	require.ErrorIs(t, err, ErrNothingToCompact)

	seedSizedTurns(t, env, sid, 6, 5_000)
	done := make(chan error, 1)
	go func() {
		_, err := sa.SummarizePreview(t.Context(), sid, sa.Model(), "", ProviderOptions{}, nil)
		done <- err
	}()
	receive(t, entered, "the compaction")
	sa.Cancel(sid)
	require.ErrorIs(t, receive(t, done, "the preview"), ErrPreviewCanceled)
	requireNoCheckpoint(t, env, sid)
}

// TestCompaction_QueuedPromptsOutliveItsCaller hangs up on a compaction, as a
// client does that goes away. A prompt somebody else sent meanwhile must run
// all the same, whether it still waits then or is running already.
func TestCompaction_QueuedPromptsOutliveItsCaller(t *testing.T) {
	t.Parallel()
	for name, compact := range map[string]func(ctx context.Context, sa *sessionAgent, sid string) error{
		"compaction": func(ctx context.Context, sa *sessionAgent, sid string) error {
			return sa.Summarize(ctx, sid, sa.Model(), "", ProviderOptions{}, nil)
		},
		"preview": func(ctx context.Context, sa *sessionAgent, sid string) error {
			_, err := sa.SummarizePreview(ctx, sid, sa.Model(), "", ProviderOptions{}, nil)
			return err
		},
	} {
		for _, running := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, prompt running %v", name, running), func(t *testing.T) {
				t.Parallel()
				compacting, prompted, release := make(chan struct{}, 1), make(chan struct{}, 2), make(chan struct{})
				model := &scriptedModel{summary: func(ctx context.Context) iter.Seq2[fantasy.Event, error] {
					compacting <- struct{}{}
					select {
					case <-release:
						return nil
					case <-ctx.Done():
						return errStream(ctx.Err())
					}
				}}
				hungUp := make(chan struct{})
				model.turn = func(ctx context.Context) iter.Seq2[fantasy.Event, error] {
					prompted <- struct{}{}
					<-hungUp
					if err := ctx.Err(); err != nil {
						return errStream(err)
					}
					return nil
				}
				sa, env, sid, completes := newLeaseTestAgent(t, model)
				seedSizedTurns(t, env, sid, 6, 5_000)

				ctx, hangUp := context.WithCancel(t.Context())
				done := make(chan error, 1)
				go func() { done <- compact(ctx, sa, sid) }()
				receive(t, compacting, "the compaction")
				_, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sid, RunID: "run", Prompt: "next"})
				require.NoError(t, err)
				_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sid, Prompt: "typed"})
				require.NoError(t, err)

				if running {
					close(release)
					receive(t, prompted, "the prompt")
				}
				hangUp()
				close(hungUp)
				receive(t, done, "the caller")

				require.Zero(t, sa.QueuedPrompts(sid), "a prompt was left behind")
				complete := receive(t, completes, "the prompt's end").Payload
				require.Equal(t, "run", complete.RunID)
				require.False(t, complete.Cancelled, "the prompt went with the client that hung up")
				require.Equal(t, "done", complete.Text)
			})
		}
	}
}

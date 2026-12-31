package agent

import (
	"context"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

// pricedSummary is a checkpoint that costs a dollar.
func pricedSummary(context.Context) (fantasy.StreamResponse, error) {
	return func(yield func(fantasy.StreamPart) bool) {
		_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: "checkpoint"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"}) &&
			yield(fantasy.StreamPart{
				Type:         fantasy.StreamPartTypeFinish,
				FinishReason: fantasy.FinishReasonStop,
				Usage:        fantasy.Usage{InputTokens: 1_000_000},
			})
	}, nil
}

func pricedModel(sa *sessionAgent) Model {
	model := sa.Model()
	model.CatwalkCfg.Pricing = catwalk.Pricing{Input: 1}
	return model
}

func TestSummarizeKeepsConcurrentSessionChanges(t *testing.T) {
	t.Parallel()
	model := &scriptedModel{}
	sa, env, sid, _ := newLeaseTestAgent(t, model)
	seedSizedTurns(t, env, sid, 6, 5_000)
	model.summary = func(ctx context.Context) (fantasy.StreamResponse, error) {
		sess, err := env.sessions.Rename(ctx, sid, "renamed")
		if err != nil {
			return nil, err
		}
		sess.Cost += 5 // A subagent's cost, rolled up while the checkpoint is written.
		if _, err := env.sessions.Save(ctx, sess); err != nil {
			return nil, err
		}
		return pricedSummary(ctx)
	}

	require.NoError(t, sa.Summarize(t.Context(), sid, pricedModel(sa), "", nil, nil))
	sess, err := env.sessions.Get(t.Context(), sid)
	require.NoError(t, err)
	require.NotEmpty(t, sess.SummaryMessageID)
	require.Equal(t, "renamed", sess.Title)
	require.InDelta(t, 6, sess.Cost, 1e-9)
}

func TestSummarizePreviewIsBilledOnce(t *testing.T) {
	t.Parallel()
	sa, env, sid, _ := newLeaseTestAgent(t, &scriptedModel{summary: pricedSummary})
	seedSizedTurns(t, env, sid, 6, 5_000)
	requireCost := func(want float64) {
		t.Helper()
		sess, err := env.sessions.Get(t.Context(), sid)
		require.NoError(t, err)
		require.InDelta(t, want, sess.Cost, 1e-9)
	}

	preview, err := sa.SummarizePreview(t.Context(), sid, pricedModel(sa), "", nil, nil)
	require.NoError(t, err)
	requireCost(1)
	require.NoError(t, sa.DiscardSummarize(t.Context(), sid, preview.CheckpointID))
	requireCost(1)

	preview, err = sa.SummarizePreview(t.Context(), sid, pricedModel(sa), "", nil, nil)
	require.NoError(t, err)
	require.NoError(t, sa.ConfirmSummarize(t.Context(), sid, preview))
	requireCost(2)
}

func TestCheckpointOfAnotherSessionIsRefused(t *testing.T) {
	t.Parallel()
	sa, env, owner, _ := newLeaseTestAgent(t, &scriptedModel{})
	seedSizedTurns(t, env, owner, 6, 5_000)
	other, err := env.sessions.Create(t.Context(), "other")
	require.NoError(t, err)

	preview, err := sa.SummarizePreview(t.Context(), owner, sa.Model(), "", nil, nil)
	require.NoError(t, err)
	require.ErrorContains(t, sa.ConfirmSummarize(t.Context(), other.ID, preview), "does not belong")
	require.ErrorContains(t, sa.DiscardSummarize(t.Context(), other.ID, preview.CheckpointID), "does not belong")

	other, err = env.sessions.Get(t.Context(), other.ID)
	require.NoError(t, err)
	require.Empty(t, other.SummaryMessageID)
	require.NoError(t, sa.ConfirmSummarize(t.Context(), owner, preview))
}

func TestPreviewDroppedByQueuedPromptIsAnError(t *testing.T) {
	t.Parallel()
	model := &scriptedModel{}
	sa, env, sid, _ := newLeaseTestAgent(t, model)
	seedSizedTurns(t, env, sid, 6, 5_000)
	model.summary = func(ctx context.Context) (fantasy.StreamResponse, error) {
		_, err := sa.Run(ctx, SessionAgentCall{SessionID: sid, Prompt: "meanwhile"})
		return nil, err
	}

	_, err := sa.SummarizePreview(t.Context(), sid, sa.Model(), "", nil, nil)
	require.ErrorContains(t, err, "queued prompt ran")
	require.Zero(t, sa.QueuedPrompts(sid))
}

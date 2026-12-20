package agent

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// newRefusingModel refuses its first refusals streams with a content filter
// finish, then answers.
func newRefusingModel(refusals int) *fantasytest.Fake {
	return &fantasytest.Fake{Reply: func(_ context.Context, n int, _ *fantasy.Request) fantasytest.Turn {
		if n < refusals {
			return fantasytest.Turn{
				Parts:  []fantasy.Part{fantasy.TextPart("answer")},
				Finish: fantasy.FinishContentFilter,
			}
		}
		return textTurn("answer")
	}}
}

// A refusal is retryable only while the turn has retries left.
func TestRefusalRetryModel_SpendsTheTurnsBudget(t *testing.T) {
	t.Parallel()
	ctx := withRefusalRetries(t.Context(), 1)
	model := newRefusalRetryModel(newRefusingModel(3))
	retryable := func(ctx context.Context) bool {
		_, err := fantasy.Collect(model.Stream(ctx, &fantasy.Request{}))
		require.Error(t, err)
		require.ErrorIs(t, err, errRefused)
		var refused *refusedError
		require.ErrorAs(t, err, &refused)
		return refused.IsRetryable()
	}
	require.True(t, retryable(ctx), "the first refusal is retried")
	require.False(t, retryable(ctx), "the budget is spent")
	require.False(t, retryable(t.Context()), "without a budget nothing is retried")
}

func TestRefusalRetryModel_PassesOtherFinishesThrough(t *testing.T) {
	resp, err := fantasy.Collect(newRefusalRetryModel(newRefusingModel(0)).Stream(t.Context(), &fantasy.Request{}))
	require.NoError(t, err)
	require.Equal(t, fantasy.FinishStop, resp.Finish)
	require.Equal(t, "answer", resp.Message.Text())
}

// refusalStep runs one guarded step through the production retry loop.
func refusalStep(ctx context.Context, model fantasy.Model, onRetry func(*fantasy.Error, time.Duration)) (*fantasy.Response, error) {
	m := withRetryModel(ctx, Model{Model: newRefusalRetryModel(model)}, withRetryNotice(onRetry))
	return fantasy.Generate(ctx, m, &fantasy.Request{})
}

// TestRefusalRetryModel_RetriesRefusal runs the production retry loop, so it
// waits out one retry backoff; the bubble fakes that clock.
func TestRefusalRetryModel_RetriesRefusal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		model := newRefusingModel(1)
		retries := 0
		ctx := withRefusalRetries(t.Context(), refusalRetriesPerTurn)
		result, err := refusalStep(ctx, model, func(*fantasy.Error, time.Duration) { retries++ })
		require.NoError(t, err)
		require.Equal(t, 1, retries)
		require.Len(t, model.Requests(), 2)
		require.Equal(t, "answer", result.Message.Text())
	})
}

// A second refusal in the turn is shown rather than retried again.
func TestRefusalRetryModel_StopsAfterOneRetry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		model := newRefusingModel(5)
		ctx := withRefusalRetries(t.Context(), refusalRetriesPerTurn)
		_, err := refusalStep(ctx, model, nil)
		require.ErrorIs(t, err, errRefused)
		require.Len(t, model.Requests(), 2)
	})
}

func TestTurnEndReason_Refused(t *testing.T) {
	t.Parallel()
	reason, outcome := turnEndReason(&message.Message{}, &refusedError{})
	require.Equal(t, refusedToolCallResult, reason)
	require.Empty(t, outcome)
}

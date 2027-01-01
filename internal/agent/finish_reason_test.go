package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// finishReasonModel streams a short text part and ends the step with
// the configured finish reason, counting streams so a test can prove
// an abnormal finish ends the turn instead of being re-requested.
type finishReasonModel struct {
	finishStreamModel
	reason  fantasy.FinishReason
	streams atomic.Int32
}

func (m *finishReasonModel) Stream(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
	m.streams.Add(1)
	text := m.text
	reason := m.reason
	return func(yield func(fantasy.StreamPart) bool) {
		if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"}) {
			return
		}
		if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: text}) {
			return
		}
		if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"}) {
			return
		}
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: reason})
	}, nil
}

// TestSummarizeAdoptsOnlyUsableSummaries covers the compaction path: a summary
// that failed or has no text is kept for diagnosis but never replaces the
// conversation or reaches the model, while one cut off by the token limit is
// adopted under its real finish reason.
func TestSummarizeAdoptsOnlyUsableSummaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		text    string
		reason  fantasy.FinishReason
		want    message.FinishReason
		adopted bool
	}{
		{"complete", "NEW_SUMMARY", fantasy.FinishReasonStop, message.FinishReasonEndTurn, true},
		{"truncated with text", "NEW_SUMMARY", fantasy.FinishReasonLength, message.FinishReasonMaxTokens, true},
		{"truncated and empty", "", fantasy.FinishReasonLength, message.FinishReasonError, false},
		{"complete but blank", " \n", fantasy.FinishReasonStop, message.FinishReasonError, false},
		{"error", "NEW_SUMMARY", fantasy.FinishReasonError, message.FinishReasonError, false},
		{"refused", "NEW_SUMMARY", fantasy.FinishReasonContentFilter, message.FinishReasonContentFilter, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			good := &recordingModel{text: "PRIOR_SUMMARY"}
			sa := testSessionAgent(env, good, &finishStreamModel{text: "title"}, "system").(*sessionAgent)
			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			seedSizedTurns(t, env, sess.ID, 8, 5_000)
			require.NoError(t, sa.Summarize(t.Context(), sess.ID, sa.Model(), "", nil, nil))
			before, err := env.sessions.Get(t.Context(), sess.ID)
			require.NoError(t, err)
			seedSizedTurns(t, env, sess.ID, 2, 5_000)

			model := sa.Model()
			model.Model = &finishReasonModel{finishStreamModel: finishStreamModel{text: tc.text}, reason: tc.reason}
			err = sa.Summarize(t.Context(), sess.ID, model, "", nil, nil)
			if tc.adopted {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrSummaryFailed)
			}

			msgs, err := env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			summary := msgs[len(msgs)-1]
			require.True(t, summary.IsSummaryMessage)
			require.Equal(t, tc.want, summary.FinishReason())

			after, err := env.sessions.Get(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Equal(t, tc.adopted, after.SummaryMessageID == summary.ID)
			if !tc.adopted {
				require.Equal(t, before.SummaryMessageID, after.SummaryMessageID)
			}

			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "next"})
			require.NoError(t, err)
			next := good.calls[len(good.calls)-1]
			require.Equal(t, tc.adopted, strings.Contains(next, "NEW_SUMMARY"))
			require.Equal(t, !tc.adopted, strings.Contains(next, "PRIOR_SUMMARY"))
		})
	}
}

// TestFailedSummaryIsBilled checks that a refused summary still costs what the
// provider charged for it.
func TestFailedSummaryIsBilled(t *testing.T) {
	t.Parallel()
	sa, env, sid, _ := newLeaseTestAgent(t, &scriptedModel{summary: func(context.Context) (fantasy.StreamResponse, error) {
		return func(yield func(fantasy.StreamPart) bool) {
			yield(fantasy.StreamPart{
				Type:         fantasy.StreamPartTypeFinish,
				FinishReason: fantasy.FinishReasonStop,
				Usage:        fantasy.Usage{InputTokens: 1_000_000},
			})
		}, nil
	}})
	seedSizedTurns(t, env, sid, 6, 5_000)

	require.ErrorIs(t, sa.Summarize(t.Context(), sid, pricedModel(sa), "", nil, nil), ErrSummaryFailed)
	sess, err := env.sessions.Get(t.Context(), sid)
	require.NoError(t, err)
	require.InDelta(t, 1, sess.Cost, 1e-9)
}

// TestFinishReasonMapping locks in the OnStepFinish mapping: the
// upstream finish reason must land on the assistant message, abnormal
// finishes must not be retried, and provider-side early stops (error /
// other) must surface as an error finish with banner copy rather than
// a turn that looks like it completed normally.
func TestFinishReasonMapping(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		reason      fantasy.FinishReason
		want        message.FinishReason
		wantMessage bool
	}{
		{"length maps to max_tokens", fantasy.FinishReasonLength, message.FinishReasonMaxTokens, false},
		{"error maps to error", fantasy.FinishReasonError, message.FinishReasonError, true},
		{"other maps to error", fantasy.FinishReasonOther, message.FinishReasonError, true},
		{"stop maps to end_turn", fantasy.FinishReasonStop, message.FinishReasonEndTurn, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			large := &finishReasonModel{finishStreamModel: finishStreamModel{text: "partial"}, reason: tc.reason}
			small := &finishStreamModel{text: "title"}
			sa := testSessionAgent(env, large, small, "system")

			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "hi"})
			require.NoError(t, err,
				"an abnormal finish is a completed turn, not a stream error")

			msgs, err := env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			var asst *message.Message
			for i := range msgs {
				if msgs[i].Role == message.Assistant {
					asst = &msgs[i]
				}
			}
			require.NotNil(t, asst, "the turn must persist an assistant message")

			finish := asst.FinishPart()
			require.NotNil(t, finish)
			require.Equal(t, tc.want, finish.Reason)
			require.Equal(t, "partial", asst.Content().Text,
				"streamed content up to the early stop is kept")
			require.EqualValues(t, 1, large.streams.Load(),
				"an abnormal finish is not retried")
			if tc.wantMessage {
				require.NotEmpty(t, finish.Message,
					"error-like finishes carry a banner title")
				require.NotEmpty(t, finish.Details,
					"error-like finishes carry banner details")
			}
		})
	}
}

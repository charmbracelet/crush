package agent

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// overflowModel rejects the first limit requests that offer tools as too
// large, then finishes. Summary requests offer no tools; they finish, unless
// summaryErr is set, and are counted in summaries.
type overflowModel struct {
	*fantasytest.Fake
	err        error
	summaryErr error
	limit      int
	rejected   int
	summaries  int
}

func newOverflowModel(err error, limit int) *overflowModel {
	m := &overflowModel{err: err, limit: limit}
	m.Fake = &fantasytest.Fake{Reply: m.reply}
	return m
}

func (m *overflowModel) reply(_ context.Context, _ int, req *fantasy.Request) fantasytest.Turn {
	if len(req.Tools) == 0 {
		m.summaries++
		if m.summaryErr != nil {
			return fantasytest.Turn{Err: m.summaryErr}
		}
		return textTurn("done")
	}
	if m.rejected == m.limit {
		return textTurn("done")
	}
	m.rejected++
	return fantasytest.Turn{Err: m.err}
}

func TestIsContextOverflow(t *testing.T) {
	t.Parallel()

	require.True(t, isContextOverflow(&fantasy.Error{Kind: fantasy.ErrContextOverflow}))
	require.True(t, isContextOverflow(&fantasy.Error{
		Status:  http.StatusBadRequest,
		Message: `invalid params, context window exceeds limit (2013)`,
	}))
	require.False(t, isContextOverflow(&fantasy.Error{Status: http.StatusBadRequest, Message: "bad request"}))
	require.False(t, isContextOverflow(errors.New("context window exceeds limit")))
}

func TestContextOverflowCompactsAndRetriesOnce(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		limit     int
		summaries int
		wantErr   bool
	}{
		{"recovers", 1, 1, false},
		{"persistent", 5, 1, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := testEnv(t)
			large := newOverflowModel(&fantasy.Error{Status: http.StatusBadRequest, Message: "too long", Kind: fantasy.ErrContextOverflow}, tt.limit)
			probe := fantasyagent.NewTool("probe", "Return a test result.", func(_ context.Context, _ struct{}) (string, error) {
				return "test result", nil
			})
			agent := testSessionAgent(env, large, textModel("title"), "system", probe)

			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "Inspect the workspace."})
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			msgs, err := env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			var summaries int
			for _, msg := range msgs {
				if msg.IsSummaryMessage {
					summaries++
				}
			}
			require.Equal(t, tt.summaries, summaries)
			require.Equal(t, min(tt.limit, 2), large.rejected)
			last := msgs[len(msgs)-1]
			require.Equal(t, message.Assistant, last.Role)
			if tt.wantErr {
				require.Equal(t, message.FinishReasonError, last.FinishPart().Reason)
			} else {
				require.Equal(t, "done", last.Content().Text)
			}
		})
	}
}

func TestContextOverflowReportsProviderErrorWhenNotRetried(t *testing.T) {
	t.Parallel()

	overflowErr := &fantasy.Error{Status: http.StatusBadRequest, Message: "prompt is too long", Kind: fantasy.ErrContextOverflow}
	for _, tt := range []struct {
		name          string
		setup         func(sa *sessionAgent, large *overflowModel)
		wantSummaries int
	}{
		{
			name: "PreCompact hook blocks",
			setup: func(sa *sessionAgent, _ *overflowModel) {
				dir := t.TempDir()
				sa.hooks = hooks.NewRunner(hooks.Static(map[string][]config.HookConfig{
					hooks.EventPreCompact: {{Command: `echo "not now" >&2; exit 2`}},
				}), dir, dir)
			},
		},
		{
			name: "summary also too large",
			setup: func(_ *sessionAgent, large *overflowModel) {
				large.summaryErr = overflowErr
			},
			wantSummaries: 1,
		},
		{
			name: "auto-summarize disabled",
			setup: func(sa *sessionAgent, _ *overflowModel) {
				sa.disableAutoSummarize = true
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := testEnv(t)
			large := newOverflowModel(overflowErr, 5)
			probe := fantasyagent.NewTool("probe", "Return a test result.", func(_ context.Context, _ struct{}) (string, error) {
				return "test result", nil
			})
			sa := testSessionAgent(env, large, textModel("title"), "system", probe).(*sessionAgent)
			tt.setup(sa, large)

			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			result, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "Inspect the workspace."})
			require.Nil(t, result)
			var providerErr *fantasy.Error
			require.ErrorAs(t, err, &providerErr)
			require.Equal(t, "prompt is too long", providerErr.Message)
			require.False(t, errors.Is(err, ErrCompactionBlocked))

			require.Equal(t, 1, large.rejected)
			require.Equal(t, tt.wantSummaries, large.summaries)

			msgs, err := env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			var assistants []message.Message
			for _, msg := range msgs {
				if msg.Role == message.Assistant && !msg.IsSummaryMessage {
					assistants = append(assistants, msg)
				}
			}
			require.Len(t, assistants, 1)
			finish := assistants[0].FinishPart()
			require.Equal(t, message.FinishReasonError, finish.Reason)
			require.Equal(t, "prompt is too long", finish.Details)
			require.NotContains(t, finish.Details, "retrying")
		})
	}
}

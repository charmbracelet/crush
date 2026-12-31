package agent

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// overflowModel rejects the first limit requests that offer tools as too
// large, then finishes. Summary requests offer no tools; they finish, unless
// summaryErr is set, and are counted in summaries.
type overflowModel struct {
	finishStreamModel
	err        error
	summaryErr error
	limit      int
	rejected   int
	summaries  int
}

func (m *overflowModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	if len(call.Tools) == 0 {
		m.summaries++
		if m.summaryErr != nil {
			return nil, m.summaryErr
		}
		return m.finishStreamModel.Stream(ctx, call)
	}
	if m.rejected == m.limit {
		return m.finishStreamModel.Stream(ctx, call)
	}
	m.rejected++
	return nil, m.err
}

func TestIsContextOverflow(t *testing.T) {
	t.Parallel()

	require.True(t, isContextOverflow(&fantasy.ProviderError{ContextTooLargeErr: true}))
	require.True(t, isContextOverflow(&fantasy.ProviderError{
		StatusCode: http.StatusBadRequest,
		Message:    `invalid params, context window exceeds limit (2013)`,
	}))
	require.False(t, isContextOverflow(&fantasy.ProviderError{StatusCode: http.StatusBadRequest, Message: "bad request"}))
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
			large := &overflowModel{
				finishStreamModel: finishStreamModel{text: "done"},
				err:               &fantasy.ProviderError{StatusCode: http.StatusBadRequest, Message: "too long", ContextTooLargeErr: true},
				limit:             tt.limit,
			}
			probe := fantasy.NewAgentTool("probe", "Return a test result.", func(_ context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				return fantasy.NewTextResponse("ok"), nil
			})
			agent := testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system", probe)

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

	overflowErr := &fantasy.ProviderError{StatusCode: http.StatusBadRequest, Message: "prompt is too long", ContextTooLargeErr: true}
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
			large := &overflowModel{
				finishStreamModel: finishStreamModel{text: "done"},
				err:               overflowErr,
				limit:             5,
			}
			probe := fantasy.NewAgentTool("probe", "Return a test result.", func(_ context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				return fantasy.NewTextResponse("ok"), nil
			})
			sa := testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system", probe).(*sessionAgent)
			tt.setup(sa, large)

			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			result, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "Inspect the workspace."})
			require.Nil(t, result)
			var providerErr *fantasy.ProviderError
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

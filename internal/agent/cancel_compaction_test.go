package agent

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/stretchr/testify/require"
)

// heldSummaryModel holds a compaction until it is cancelled, or for as long
// as takes says, and counts the requests of the turn that compacts.
type heldSummaryModel struct {
	fantasy.LanguageModel
	summarizing chan struct{}
	takes       time.Duration
	turns       atomic.Int32
}

func (m *heldSummaryModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	if len(call.Tools) > 0 {
		m.turns.Add(1)
		return m.LanguageModel.Stream(ctx, call)
	}
	select {
	case m.summarizing <- struct{}{}:
	default:
	}
	if m.takes > 0 {
		time.Sleep(m.takes)
		return m.LanguageModel.Stream(ctx, call)
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

// fullContextModel replies and leaves the context nearly full, so the turn
// ends with a compaction.
type fullContextModel struct{ finishStreamModel }

func (m *fullContextModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	reply, err := m.finishStreamModel.Stream(ctx, call)
	return func(yield func(fantasy.StreamPart) bool) {
		for part := range reply {
			if part.Type == fantasy.StreamPartTypeFinish {
				part.Usage = fantasy.Usage{InputTokens: 190_000, OutputTokens: 1}
			}
			if !yield(part) {
				return
			}
		}
	}, err
}

// compactionNotes is called with what is announced of a compaction.
type compactionNotes func(done bool)

func (f compactionNotes) Publish(_ pubsub.EventType, n notify.Notification) {
	if n.Type == notify.TypeSummarizing {
		f(n.Done)
	}
}

func (f compactionNotes) PublishMustDeliver(_ context.Context, t pubsub.EventType, n notify.Notification) {
	f.Publish(t, n)
}

func probeTool() fantasy.AgentTool {
	return fantasy.NewAgentTool("probe", "Return a test result.", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.NewTextResponse("ok"), nil
	})
}

func tooLargeOnce() fantasy.LanguageModel {
	return &overflowModel{
		finishStreamModel: finishStreamModel{text: "done"},
		err:               &fantasy.ProviderError{StatusCode: http.StatusBadRequest, Message: "too long", ContextTooLargeErr: true},
		limit:             1,
	}
}

// TestRun_CancelWhileCompacting cancels a turn while it compacts the
// session. The turn has work left, and must stop instead of going on with
// it once the compaction is out of the way.
func TestRun_CancelWhileCompacting(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		turn fantasy.LanguageModel
		// announced cancels as soon as the compaction is announced, and
		// not while its summary is written.
		announced bool
		cancel    func(sa *sessionAgent, sessionID string)
	}{
		{"context nearly full", &repeatedCompactionModel{limit: 1}, false, (*sessionAgent).Cancel},
		{"as the compaction starts", &repeatedCompactionModel{limit: 1}, true, (*sessionAgent).Cancel},
		{"request too large", tooLargeOnce(), false, (*sessionAgent).Cancel},
		{"its client leaves", &repeatedCompactionModel{limit: 1}, false, func(sa *sessionAgent, sessionID string) {
			sa.CancelClient(sessionID, "editor")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			model := &heldSummaryModel{LanguageModel: tt.turn, summarizing: make(chan struct{}, 1)}
			var sa *sessionAgent
			var busyAfter bool
			sa = testSessionAgentWithNotifier(env, model, fastModel{}, "system", compactionNotes(func(done bool) {
				if done {
					busyAfter = sa.HasActiveTurn(sess.ID)
				} else if tt.announced {
					tt.cancel(sa, sess.ID)
				}
			}), probeTool()).(*sessionAgent)
			if !tt.announced {
				go func() {
					<-model.summarizing
					tt.cancel(sa, sess.ID)
				}()
			}

			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			_, err = sa.Run(ctx, SessionAgentCall{SessionID: sess.ID, ClientID: "editor", Prompt: "one"})
			require.ErrorIs(t, err, context.Canceled)
			require.EqualValues(t, 1, model.turns.Load(), "the model was asked again after the cancel")
			require.True(t, busyAfter, "the session looked idle before the cancelled turn was over")
			require.False(t, sa.IsBusy())

			msgs, err := env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			for _, m := range msgs {
				require.False(t, m.IsSummaryMessage, "the unfinished summary stayed")
			}
			require.Equal(t, message.FinishReasonCanceled, msgs[len(msgs)-1].FinishReason(), "nothing shows that the turn was cancelled")
		})
	}
}

// TestRun_CancelCompactionAfterTheReply cancels the compaction a turn ends
// with. The turn has its reply, which stays as it is.
func TestRun_CancelCompactionAfterTheReply(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]string{
		"a reply":                     "done",
		"a tool call written as text": `probe("x")`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := testEnv(t)
			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)
			model := &heldSummaryModel{
				LanguageModel: &fullContextModel{finishStreamModel{text: reply}},
				summarizing:   make(chan struct{}, 1),
			}
			sa := testSessionAgent(env, model, fastModel{}, "system", probeTool()).(*sessionAgent)
			go func() {
				<-model.summarizing
				sa.Cancel(sess.ID)
			}()

			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			_, err = sa.Run(ctx, SessionAgentCall{SessionID: sess.ID, Prompt: "one"})
			require.NoError(t, err)
			require.EqualValues(t, 1, model.turns.Load(), "the model was asked again after the cancel")
			msgs, err := env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Equal(t, reply, msgs[len(msgs)-1].Content().Text)
			require.Equal(t, message.FinishReasonEndTurn, msgs[len(msgs)-1].FinishReason())
		})
	}
}

// TestRun_RetriesAfterALongCompaction guards the retry of a request that was
// too large: a compaction takes a model far longer than a write may.
func TestRun_RetriesAfterALongCompaction(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		env := testEnv(t)
		sess, err := env.sessions.Create(t.Context(), "session")
		require.NoError(t, err)
		model := &heldSummaryModel{LanguageModel: tooLargeOnce(), summarizing: make(chan struct{}, 1), takes: time.Minute}
		sa := testSessionAgent(env, model, fastModel{}, "system", probeTool()).(*sessionAgent)

		_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "one"})
		require.NoError(t, err)
		require.EqualValues(t, 2, model.turns.Load())
	})
}

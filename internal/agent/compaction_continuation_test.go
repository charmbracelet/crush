package agent

import (
	"cmp"
	"context"
	"fmt"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// repeatedCompactionModel overflows the context on the first limit turns
// that offer tools, then finishes. Summary requests offer no tools.
type repeatedCompactionModel struct {
	*fantasytest.Fake
	limit     int
	overflows int
	// inputTokens each tool turn reports; 0 reports 190k.
	inputTokens int64
}

func newRepeatedCompactionModel(limit int, inputTokens int64) *repeatedCompactionModel {
	m := &repeatedCompactionModel{limit: limit, inputTokens: inputTokens}
	m.Fake = &fantasytest.Fake{Reply: m.reply}
	return m
}

func (m *repeatedCompactionModel) reply(_ context.Context, _ int, req *fantasy.Request) fantasytest.Turn {
	if len(req.Tools) == 0 || m.overflows == m.limit {
		return textTurn("done")
	}
	m.overflows++
	return fantasytest.Turn{
		Parts: []fantasy.Part{fantasy.ToolCallPart(fantasy.ToolCall{
			ID:    fmt.Sprintf("call-%d", m.overflows),
			Name:  "probe",
			Input: []byte("{}"),
		})},
		Usage: fantasy.Usage{InputTokens: cmp.Or(m.inputTokens, 190_000), OutputTokens: 1},
	}
}

func TestAutoCompactionContinuationKeepsOriginalPrompt(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	large := newRepeatedCompactionModel(2, 0)
	small := textModel("title")
	probe := fantasyagent.NewTool("probe", "Return a test result.", func(_ context.Context, _ struct{}) (string, error) {
		return "test result", nil
	})
	agent := testSessionAgent(env, large, small, "system", probe)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	call := SessionAgentCall{SessionID: sess.ID, Prompt: "Inspect the workspace."}
	_, err = agent.Run(t.Context(), call)
	require.NoError(t, err)

	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var prompts []string
	var hidden []bool
	var summaries int
	for _, msg := range msgs {
		if msg.Role == message.User {
			prompts = append(prompts, msg.Content().Text)
			hidden = append(hidden, msg.Content().Hidden)
		}
		if msg.IsSummaryMessage {
			summaries++
		}
	}
	note := call.continueAs(continuationResumed).modelPrompt()
	require.Equal(t, 2, summaries)
	require.Equal(t, []string{"Inspect the workspace.", note, note}, prompts)
	require.Equal(t, []bool{false, true, true}, hidden, "only the user's prompt stays in the transcript")
}

func TestAutoSummarizeThreshold(t *testing.T) {
	t.Parallel()

	// 100k of a 200k window is used: under the default threshold, past 40%.
	for _, tt := range []struct {
		threshold int
		summaries int
	}{{0, 0}, {40, 1}, {60, 0}} {
		env := testEnv(t)
		large := newRepeatedCompactionModel(1, 100_000)
		probe := fantasyagent.NewTool("probe", "Return a test result.", func(_ context.Context, _ struct{}) (string, error) {
			return "test result", nil
		})
		agent := testSessionAgent(env, large, textModel("title"), "system", probe)
		agent.(*sessionAgent).autoSummarizeThreshold = tt.threshold

		sess, err := env.sessions.Create(t.Context(), "session")
		require.NoError(t, err)
		_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "Inspect the workspace."})
		require.NoError(t, err)

		msgs, err := env.messages.List(t.Context(), sess.ID)
		require.NoError(t, err)
		var summaries int
		for _, msg := range msgs {
			if msg.IsSummaryMessage {
				summaries++
			}
		}
		require.Equal(t, tt.summaries, summaries, "threshold %d%%", tt.threshold)
	}
}

// TestAutoCompactionStopsWhenContextTooSmall verifies a request that keeps
// overflowing on its first step after compacting ends with an explained
// error instead of compacting forever.
func TestAutoCompactionStopsWhenContextTooSmall(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	large := newRepeatedCompactionModel(100, 0)
	probe := fantasyagent.NewTool("probe", "Return a test result.", func(_ context.Context, _ struct{}) (string, error) {
		return "test result", nil
	})
	agent := testSessionAgent(env, large, textModel("title"), "system", probe)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	_, err = agent.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "Inspect the workspace."})
	var tooSmall *contextTooSmallError
	require.ErrorAs(t, err, &tooSmall)
	require.LessOrEqual(t, large.overflows, maxFirstStepCompactions+2)

	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var last message.Message
	for _, m := range msgs {
		if m.Role == message.Assistant {
			last = m
		}
	}
	require.Equal(t, message.FinishReasonError, last.FinishReason())
	require.Equal(t, "Context window too small", last.FinishPart().Message)
}

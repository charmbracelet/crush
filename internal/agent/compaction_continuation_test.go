package agent

import (
	"cmp"
	"context"
	"fmt"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// repeatedCompactionModel overflows the context on the first limit turns
// that offer tools, then finishes. Summary requests offer no tools.
type repeatedCompactionModel struct {
	finishStreamModel
	limit     int
	overflows int
	// inputTokens each tool turn reports; 0 reports 190k.
	inputTokens int64
}

func (m *repeatedCompactionModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	if len(call.Tools) == 0 || m.overflows == m.limit {
		return m.finishStreamModel.Stream(ctx, call)
	}
	m.overflows++
	id := fmt.Sprintf("call-%d", m.overflows)
	return func(yield func(fantasy.StreamPart) bool) {
		if !yield(fantasy.StreamPart{
			Type:          fantasy.StreamPartTypeToolCall,
			ID:            id,
			ToolCallName:  "probe",
			ToolCallInput: "{}",
		}) {
			return
		}
		yield(fantasy.StreamPart{
			Type:         fantasy.StreamPartTypeFinish,
			FinishReason: fantasy.FinishReasonToolCalls,
			Usage:        fantasy.Usage{InputTokens: cmp.Or(m.inputTokens, 190_000), OutputTokens: 1},
		})
	}, nil
}

func TestAutoCompactionContinuationKeepsOriginalPrompt(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	large := &repeatedCompactionModel{finishStreamModel: finishStreamModel{text: "done"}, limit: 2}
	small := &finishStreamModel{text: "title"}
	probe := fantasy.NewAgentTool("probe", "Return a test result.", func(_ context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.NewTextResponse("ok"), nil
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
		large := &repeatedCompactionModel{finishStreamModel: finishStreamModel{text: "done"}, limit: 1, inputTokens: 100_000}
		probe := fantasy.NewAgentTool("probe", "Return a test result.", func(_ context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("ok"), nil
		})
		agent := testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system", probe)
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
	large := &repeatedCompactionModel{finishStreamModel: finishStreamModel{text: "done"}, limit: 100}
	probe := fantasy.NewAgentTool("probe", "Return a test result.", func(_ context.Context, _ struct{}, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.NewTextResponse("ok"), nil
	})
	agent := testSessionAgent(env, large, &finishStreamModel{text: "title"}, "system", probe)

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

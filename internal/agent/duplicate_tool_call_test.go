package agent

import (
	"context"
	"sync/atomic"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestRun_ToolCallCompletionIDs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		batches  [][]string
		wantIDs  []string
		wantRuns int32
		wantErr  string
	}{
		{
			name:    "duplicate rejects the whole batch",
			batches: [][]string{{"call-a", "call-b", "call-a"}},
			wantIDs: []string{"call-a", "call-b"},
			wantErr: `duplicate tool call ID "call-a"`,
		},
		{
			name:     "distinct streamed calls",
			batches:  [][]string{{"call-a", "call-b"}},
			wantIDs:  []string{"call-a", "call-b"},
			wantRuns: 2,
		},
		{
			name:     "reuse across responses is allowed",
			batches:  [][]string{{"call-a"}, {"call-a"}},
			wantIDs:  []string{"call-a", "call-a"},
			wantRuns: 2,
		},
		{
			name:     "prior result does not settle a rejected call",
			batches:  [][]string{{"call-a"}, {"call-a", "call-a"}},
			wantIDs:  []string{"call-a", "call-a"},
			wantRuns: 1,
			wantErr:  `duplicate tool call ID "call-a"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testEnv(t)
			ctx := t.Context()
			sess, err := env.sessions.Create(ctx, "session")
			require.NoError(t, err)
			// Seed a user turn so title generation cannot consume a scripted step.
			_, err = env.messages.Create(ctx, sess.ID, message.CreateMessageParams{
				Role:  message.User,
				Parts: []message.ContentPart{message.TextContent{Text: "Hello"}},
			})
			require.NoError(t, err)

			var runs atomic.Int32
			probe := fantasy.NewAgentTool("probe", "Return a test result.", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
				runs.Add(1)
				return fantasy.NewTextResponse("ok"), nil
			})
			step := 0
			model := &fakeLanguageModel{stream: func(yield func(fantasy.StreamPart) bool) {
				if step >= len(tc.batches) {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
					return
				}
				ids := tc.batches[step]
				step++
				for _, id := range ids {
					for _, part := range []fantasy.StreamPart{
						{Type: fantasy.StreamPartTypeToolInputStart, ID: id, ToolCallName: "probe"},
						{Type: fantasy.StreamPartTypeToolInputDelta, ID: id, Delta: "{"},
						{Type: fantasy.StreamPartTypeToolInputDelta, ID: id, Delta: "}"},
						{Type: fantasy.StreamPartTypeToolInputEnd, ID: id},
						{Type: fantasy.StreamPartTypeToolCall, ID: id, ToolCallName: "probe", ToolCallInput: "{}"},
					} {
						if !yield(part) {
							return
						}
					}
				}
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
			}}
			agent := testSessionAgent(env, model, model, "system", probe).(*sessionAgent)
			_, err = agent.Run(ctx, SessionAgentCall{SessionID: sess.ID, Prompt: "Use the probe tool."})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantRuns, runs.Load())

			stored, err := env.messages.List(ctx, sess.ID)
			require.NoError(t, err)
			var callIDs, resultIDs []string
			var successfulResults int32
			for _, msg := range stored {
				for _, call := range msg.ToolCalls() {
					require.True(t, call.Finished)
					callIDs = append(callIDs, call.ID)
				}
				for _, result := range msg.ToolResults() {
					resultIDs = append(resultIDs, result.ToolCallID)
					if !result.IsError {
						successfulResults++
					}
				}
			}
			require.ElementsMatch(t, tc.wantIDs, callIDs)
			require.ElementsMatch(t, tc.wantIDs, resultIDs)
			require.Equal(t, tc.wantRuns, successfulResults)

			history, _ := agent.preparePrompt(stored, false, false)
			var replayedIDs []string
			for i, msg := range history {
				var ids []string
				for _, part := range msg.Content {
					if call, ok := part.(fantasy.ToolCallPart); ok {
						ids = append(ids, call.ToolCallID)
					}
				}
				if len(ids) == 0 {
					continue
				}
				require.Less(t, i+1, len(history))
				require.Equal(t, fantasy.MessageRoleTool, history[i+1].Role)
				require.Len(t, history[i+1].Content, len(ids))
				for j, part := range history[i+1].Content {
					result, ok := part.(fantasy.ToolResultPart)
					require.True(t, ok)
					require.Equal(t, ids[j], result.ToolCallID)
				}
				replayedIDs = append(replayedIDs, ids...)
			}
			require.ElementsMatch(t, tc.wantIDs, replayedIDs)
		})
	}
}

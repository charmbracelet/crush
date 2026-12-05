package agent

import (
	"context"
	"fmt"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

type toolNameStreamModel struct {
	finishStreamModel
	steps   [][]fantasy.StreamPart
	prompts [][]fantasy.Message
}

func (m *toolNameStreamModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	step := len(m.prompts)
	m.prompts = append(m.prompts, cloneFantasyMessages(call.Prompt))
	if step == len(m.steps) {
		return m.finishStreamModel.Stream(ctx, call)
	}
	if step > len(m.steps) {
		return nil, fmt.Errorf("unexpected continuation after request %d", step)
	}
	return func(yield func(fantasy.StreamPart) bool) {
		for _, part := range m.steps[step] {
			if !yield(part) {
				return
			}
		}
	}, nil
}

func TestRunRecoversFromEmptyToolName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, startName, finalName string
		providerExecuted           bool
	}{
		{name: "empty_start_and_finish"},
		{name: "named_start_and_whitespace_finish", startName: "echo", finalName: " \t"},
		{name: "provider_result_before_blank_call", startName: "echo", providerExecuted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const malformedID = "malformed"
			parts := []fantasy.StreamPart{{Type: fantasy.StreamPartTypeToolInputStart, ID: malformedID, ToolCallName: tc.startName}}
			if tc.providerExecuted {
				parts = append(parts, fantasy.StreamPart{Type: fantasy.StreamPartTypeToolResult, ID: malformedID, ToolCallName: "echo", ProviderExecuted: true})
			}
			parts = append(parts,
				fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: malformedID, ToolCallName: tc.finalName, ToolCallInput: `{}`, ProviderExecuted: tc.providerExecuted},
				fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls},
			)
			model := &toolNameStreamModel{finishStreamModel: finishStreamModel{text: "Recovered"}, steps: [][]fantasy.StreamPart{parts}}
			env := testEnv(t)
			tool := &fakeTool{name: "echo", resp: fantasy.NewTextResponse("echoed")}
			sa := testSessionAgent(env, model, &finishStreamModel{text: "Title"}, "system", tool)
			sess, err := env.sessions.Create(t.Context(), "session")
			require.NoError(t, err)

			_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "call a tool"})
			require.ErrorContains(t, err, "tool call with an empty name")
			require.Len(t, model.prompts, 1, "malformed call must not trigger a continuation")
			require.False(t, tool.called)
			msgs, err := env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Len(t, msgs, 2, "only the user and failed assistant messages should be stored")
			require.Equal(t, message.Assistant, msgs[1].Role)
			require.Equal(t, message.FinishReasonError, msgs[1].FinishReason())
			require.Empty(t, msgs[1].ToolCalls())
			require.Empty(t, msgs[1].ToolResults())

			result, err := sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "try again"})
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Len(t, model.prompts, 2)
			for _, msg := range model.prompts[1] {
				for _, part := range msg.Content {
					_, call := part.(fantasy.ToolCallPart)
					_, result := part.(fantasy.ToolResultPart)
					require.False(t, call || result, "malformed call or dangling result reached the provider: %v", part)
				}
			}
			msgs, err = env.messages.List(t.Context(), sess.ID)
			require.NoError(t, err)
			require.Equal(t, "Recovered", msgs[len(msgs)-1].Content().Text)
		})
	}
}

func TestRunAcceptsToolNameSuppliedAtCompletion(t *testing.T) {
	t.Parallel()
	model := &toolNameStreamModel{
		finishStreamModel: finishStreamModel{text: "Done"},
		steps: [][]fantasy.StreamPart{{
			{Type: fantasy.StreamPartTypeToolInputStart, ID: "known"},
			{Type: fantasy.StreamPartTypeToolInputDelta, ID: "known", Delta: `{}`},
			{Type: fantasy.StreamPartTypeToolInputEnd, ID: "known"},
			{Type: fantasy.StreamPartTypeToolCall, ID: "known", ToolCallName: "echo", ToolCallInput: `{}`},
			{Type: fantasy.StreamPartTypeToolInputStart, ID: "unknown", ToolCallName: "not_registered"},
			{Type: fantasy.StreamPartTypeToolCall, ID: "unknown", ToolCallName: "not_registered", ToolCallInput: `{}`},
			{Type: fantasy.StreamPartTypeToolCall, ID: "provider", ToolCallName: "web_search", ToolCallInput: `{}`, ProviderExecuted: true},
			{Type: fantasy.StreamPartTypeToolResult, ID: "provider", ToolCallName: "web_search", ProviderExecuted: true},
			{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls},
		}},
	}
	env := testEnv(t)
	tool := &fakeTool{name: "echo", resp: fantasy.NewTextResponse("echoed")}
	sa := testSessionAgent(env, model, &finishStreamModel{text: "Title"}, "system", tool)
	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	_, err = sa.Run(t.Context(), SessionAgentCall{SessionID: sess.ID, Prompt: "call a tool"})
	require.NoError(t, err)
	require.True(t, tool.called)
	require.Len(t, model.prompts, 2, "a valid tool step continues normally")
	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	results := make(map[string]message.ToolResult)
	for _, msg := range msgs {
		for _, result := range msg.ToolResults() {
			require.NotContains(t, results, result.ToolCallID)
			results[result.ToolCallID] = result
		}
	}
	require.Len(t, results, 3)
	require.Equal(t, "echoed", results["known"].Content)
	require.True(t, results["unknown"].IsError, "unknown nonempty names still get an ordinary tool error")
	require.Equal(t, "web_search", results["provider"].Name)
	require.False(t, results["provider"].IsError, "a paired provider result should not be replaced by a synthetic failure")
	require.Equal(t, "Done", msgs[len(msgs)-1].Content().Text)
}

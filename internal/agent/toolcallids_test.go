package agent

import (
	"testing"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/google"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func fantasyCalls(ids ...string) fantasy.Message {
	msg := fantasy.Message{Role: fantasy.MessageRoleAssistant}
	for _, id := range ids {
		msg.Content = append(msg.Content, fantasy.ToolCallPart{ToolCallID: id, ToolName: "bash"})
	}
	return msg
}

func fantasyResults(idsAndTexts ...string) fantasy.Message {
	msg := fantasy.Message{Role: fantasy.MessageRoleTool}
	for i := 0; i < len(idsAndTexts); i += 2 {
		msg.Content = append(msg.Content, fantasy.ToolResultPart{
			ToolCallID: idsAndTexts[i],
			Output:     fantasy.ToolResultOutputContentText{Text: idsAndTexts[i+1]},
		})
	}
	return msg
}

// toolIDs lists the call IDs, and result IDs mapped to their text, of msgs.
func toolIDs(msgs []fantasy.Message) (calls []string, results map[string]string) {
	results = make(map[string]string)
	for _, m := range msgs {
		for _, part := range m.Content {
			if tc, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part); ok {
				calls = append(calls, tc.ToolCallID)
			}
			if tr, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part); ok {
				text, _ := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](tr.Output)
				results[tr.ToolCallID] = text.Text
			}
		}
	}
	return calls, results
}

func TestUniqueMessageToolCallIDs_RepeatWithinOneResponse(t *testing.T) {
	t.Parallel()

	// The history of step two when a provider returns two calls with the
	// same ID in one response and fantasy runs both.
	in := []fantasy.Message{
		fantasyCalls("call_1", "call_1"),
		fantasyResults("call_1", "first", "call_1", "second"),
	}
	out := uniqueMessageToolCallIDs(in)

	calls, results := toolIDs(out)
	require.Len(t, calls, 2)
	require.NotEqual(t, calls[0], calls[1])
	require.Equal(t, "call_1", calls[0])
	require.Equal(t, map[string]string{calls[0]: "first", calls[1]: "second"}, results)

	inCalls, _ := toolIDs(in)
	require.Equal(t, []string{"call_1", "call_1"}, inCalls, "input must not be mutated")
}

func TestUniqueToolCallIDs_ReuseAcrossTurns(t *testing.T) {
	t.Parallel()

	assistant := func(id string) message.Message {
		return message.Message{Role: message.Assistant, Parts: []message.ContentPart{
			message.ToolCall{ID: id, Name: "bash"},
		}}
	}
	tool := func(id, content string) message.Message {
		return message.Message{Role: message.Tool, Parts: []message.ContentPart{
			message.ToolResult{ToolCallID: id, Content: content},
		}}
	}
	out := uniqueToolCallIDs([]message.Message{
		assistant("call_1"), tool("call_1", "one"),
		assistant("call_1"), tool("call_1", "two"),
		assistant("call_1"), tool("call_1", "three"),
	})

	var calls []string
	results := make(map[string]string)
	for _, m := range out {
		for _, tc := range m.ToolCalls() {
			calls = append(calls, tc.ID)
		}
		for _, tr := range m.ToolResults() {
			results[tr.ToolCallID] = tr.Content
		}
	}
	require.Len(t, calls, 3)
	require.Len(t, map[string]struct{}{calls[0]: {}, calls[1]: {}, calls[2]: {}}, 3)
	require.Equal(t, map[string]string{calls[0]: "one", calls[1]: "two", calls[2]: "three"}, results)
}

func TestUniqueMessageToolCallIDs_LateResultPairsWithMostRecentCall(t *testing.T) {
	t.Parallel()

	// The result of the first call arrives after a later assistant message
	// that reuses its ID; it goes to the most recent call with that ID.
	out := uniqueMessageToolCallIDs([]fantasy.Message{
		fantasyCalls("call_1"),
		fantasyResults("call_1", "first"),
		fantasyCalls("call_1"),
		fantasyCalls("call_2"),
		fantasyResults("call_2", "other", "call_1", "late"),
	})

	calls, results := toolIDs(out)
	require.Equal(t, []string{"call_1", calls[1], "call_2"}, calls)
	require.NotEqual(t, "call_1", calls[1])
	require.Equal(t, map[string]string{
		"call_1": "first", calls[1]: "late", "call_2": "other",
	}, results)
}

func TestUniqueMessageToolCallIDs_StableAsTranscriptGrows(t *testing.T) {
	t.Parallel()

	prefix := []fantasy.Message{
		fantasyCalls("call_1"), fantasyResults("call_1", "a"),
		fantasyCalls("call_1"), fantasyResults("call_1", "b"),
	}
	// A later real ID collides with the ID generated for the second call.
	longer := append(append([]fantasy.Message{}, prefix...),
		fantasyCalls("call_1_1"), fantasyResults("call_1_1", "c"))

	shortCalls, _ := toolIDs(uniqueMessageToolCallIDs(prefix))
	longCalls, longResults := toolIDs(uniqueMessageToolCallIDs(longer))

	require.Equal(t, shortCalls, longCalls[:2], "earlier IDs must not change")
	require.Len(t, map[string]struct{}{longCalls[0]: {}, longCalls[1]: {}, longCalls[2]: {}}, 3)
	require.NotEqual(t, "call_1_1", longCalls[2], "the later colliding ID is the one renamed")
	require.Equal(t, "c", longResults[longCalls[2]])
}

// Gemini via OpenRouter pairs its thought signature with a call by ID, so the
// reasoning of a renamed call must name the new ID.
func TestUniqueMessageToolCallIDs_RenamesReasoningToolID(t *testing.T) {
	t.Parallel()

	reasoning := func(toolID string) fantasy.ReasoningPart {
		return fantasy.ReasoningPart{ProviderOptions: fantasy.ProviderOptions{
			google.Name: &google.ReasoningMetadata{Signature: "sig", ToolID: toolID},
		}}
	}
	second := fantasyCalls("call_1")
	second.Content = append([]fantasy.MessagePart{reasoning("call_1")}, second.Content...)
	in := []fantasy.Message{
		fantasyCalls("call_1"),
		fantasyResults("call_1", "first"),
		second,
		fantasyResults("call_1", "second"),
	}
	out := uniqueMessageToolCallIDs(in)

	calls, _ := toolIDs(out)
	r, ok := fantasy.AsMessagePart[fantasy.ReasoningPart](out[2].Content[0])
	require.True(t, ok)
	meta := r.ProviderOptions[google.Name].(*google.ReasoningMetadata)
	require.Equal(t, calls[1], meta.ToolID)
	require.Equal(t, "sig", meta.Signature)

	original := in[2].Content[0].(fantasy.ReasoningPart).ProviderOptions[google.Name].(*google.ReasoningMetadata)
	require.Equal(t, "call_1", original.ToolID, "input must not be mutated")
}

func TestUniqueToolCallIDs_RenamesReasoningToolID(t *testing.T) {
	t.Parallel()

	msgs := []message.Message{
		{Role: message.Assistant, Parts: []message.ContentPart{message.ToolCall{ID: "call_1", Name: "bash"}}},
		{Role: message.Tool, Parts: []message.ContentPart{message.ToolResult{ToolCallID: "call_1"}}},
		{Role: message.Assistant, Parts: []message.ContentPart{
			message.ReasoningContent{ThoughtSignature: "sig", ToolID: "call_1"},
			message.ToolCall{ID: "call_1", Name: "bash"},
		}},
	}
	out := uniqueToolCallIDs(msgs)

	call := out[2].Parts[1].(message.ToolCall)
	require.NotEqual(t, "call_1", call.ID)
	require.Equal(t, call.ID, out[2].Parts[0].(message.ReasoningContent).ToolID)
	require.Equal(t, "call_1", msgs[2].Parts[0].(message.ReasoningContent).ToolID, "input must not be mutated")
}

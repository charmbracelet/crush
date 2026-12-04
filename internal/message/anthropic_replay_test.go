package message

import (
	"testing"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/stretchr/testify/require"
)

func TestAnthropicBlocksStayOutOfGenericReplayAndAreClearedOnRetry(t *testing.T) {
	t.Parallel()
	msg := Message{Role: Assistant}
	msg.AppendAnthropicReasoning("", &anthropic.ReasoningOptionMetadata{RedactedData: "opaque-fixture"})
	msg.AppendContent("answer")

	payload, err := marshalParts(msg.Parts)
	require.NoError(t, err)
	require.Contains(t, string(payload), "opaque-fixture")
	msg.Parts, err = unmarshalParts(payload)
	require.NoError(t, err)
	require.Equal(t, []fantasy.MessagePart{fantasy.TextPart{Text: "answer"}}, msg.ToAIMessage()[0].Content)
	require.Len(t, msg.ToAIMessageWithAnthropicReasoning(true)[0].Content, 2)

	snapshot := msg.Clone()
	msg.AppendAnthropicReasoning("", &anthropic.ReasoningOptionMetadata{RedactedData: "second-fixture"})
	require.Len(t, snapshot.ReasoningContent().AnthropicBlocks, 1)
	msg.ResetStreamedContent()
	require.Empty(t, msg.Parts)
}

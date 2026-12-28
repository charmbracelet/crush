package agent

import (
	"context"
	"net/http"
	"testing"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

const signatureErrorMessage = "messages.1.content.0: Invalid `signature` in `thinking` block. " +
	"The block is bound to a different conversation."

func signatureError() error {
	return &fantasy.ProviderError{StatusCode: http.StatusBadRequest, Message: signatureErrorMessage}
}

func assistantParts(parts ...fantasy.MessagePart) fantasy.Message {
	return fantasy.Message{Role: fantasy.MessageRoleAssistant, Content: parts}
}

func userText(text string) fantasy.Message {
	return fantasy.Message{Role: fantasy.MessageRoleUser, Content: []fantasy.MessagePart{fantasy.TextPart{Text: text}}}
}

// replayPrompt is a finished turn with reasoning, then the user's next
// prompt and a tool loop in progress that carries reasoning of its own.
func replayPrompt() fantasy.Prompt {
	return fantasy.Prompt{
		userText("one"),
		assistantParts(fantasy.ReasoningPart{Text: "a"}, fantasy.TextPart{Text: "answer"}),
		assistantParts(fantasy.ReasoningPart{Text: "b"}),
		userText("two"),
		assistantParts(fantasy.ReasoningPart{Text: "c"}, fantasy.ToolCallPart{ToolCallID: "call"}),
	}
}

// staleReasoningModel rejects a prompt with reasoning before its latest user
// message, the way the provider rejects blocks bound to another conversation.
type staleReasoningModel struct {
	fakeLanguageModel
	prompts []fantasy.Prompt
	// inStream reports the rejection as a stream part rather than as the
	// error Stream returns.
	inStream bool
	// refuses, if set, picks the prompts to reject instead.
	refuses func(fantasy.Prompt) bool
}

func (m *staleReasoningModel) rejects(prompt fantasy.Prompt) bool {
	if m.refuses != nil {
		return m.refuses(prompt)
	}
	return hasPriorReasoning(prompt)
}

func (m *staleReasoningModel) Stream(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.prompts = append(m.prompts, call.Prompt)
	if m.rejects(call.Prompt) {
		if !m.inStream {
			return nil, signatureError()
		}
		return func(yield func(fantasy.StreamPart) bool) {
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeWarnings})
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: signatureError()})
		}, nil
	}
	return func(yield func(fantasy.StreamPart) bool) {
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
	}, nil
}

func (m *staleReasoningModel) Generate(_ context.Context, call fantasy.Call) (*fantasy.Response, error) {
	m.prompts = append(m.prompts, call.Prompt)
	if m.rejects(call.Prompt) {
		return nil, signatureError()
	}
	return &fantasy.Response{}, nil
}

func hasPriorReasoning(prompt fantasy.Prompt) bool {
	lastUser := 0
	for i, msg := range prompt {
		if msg.Role == fantasy.MessageRoleUser {
			lastUser = i
		}
	}
	return hasReasoning(prompt[:lastUser])
}

func hasReasoning(prompt fantasy.Prompt) bool {
	for _, msg := range prompt {
		for _, part := range msg.Content {
			if part.GetType() == fantasy.ContentTypeReasoning {
				return true
			}
		}
	}
	return false
}

func lastPartType(t *testing.T, model fantasy.LanguageModel, call fantasy.Call) fantasy.StreamPart {
	t.Helper()
	stream, err := model.Stream(t.Context(), call)
	require.NoError(t, err)
	var last fantasy.StreamPart
	for part := range stream {
		last = part
	}
	return last
}

func TestThinkingReplayModel_RetriesWithoutPriorReasoning(t *testing.T) {
	t.Parallel()
	for name, inStream := range map[string]bool{"returned error": false, "stream error": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inner := &staleReasoningModel{inStream: inStream}
			original := replayPrompt()

			last := lastPartType(t, newThinkingReplayModel(inner), fantasy.Call{Prompt: original})
			require.Equal(t, fantasy.StreamPartTypeFinish, last.Type)
			require.Len(t, inner.prompts, 2)
			require.Equal(t, replayPrompt(), original, "the caller's prompt is not modified")

			retried := inner.prompts[1]
			require.Len(t, retried, 4, "a turn left with nothing but reasoning is dropped")
			require.Equal(t, assistantParts(fantasy.TextPart{Text: "answer"}), retried[1])
			require.Equal(t, original[4], retried[3], "the tool loop in progress keeps its reasoning")
		})
	}
}

// The reasoning of the tool loop in progress can be refused too, and nothing
// but going without it gets the turn any further.
func TestThinkingReplayModel_DropsAllReasoningLast(t *testing.T) {
	t.Parallel()
	for name, inStream := range map[string]bool{"returned error": false, "stream error": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inner := &staleReasoningModel{inStream: inStream, refuses: hasReasoning}
			last := lastPartType(t, newThinkingReplayModel(inner), fantasy.Call{Prompt: replayPrompt()})
			require.Equal(t, fantasy.StreamPartTypeFinish, last.Type)
			require.Len(t, inner.prompts, 3)
			require.False(t, hasPriorReasoning(inner.prompts[1]))
			require.Equal(t, fantasy.Prompt{
				userText("one"),
				assistantParts(fantasy.TextPart{Text: "answer"}),
				userText("two"),
				assistantParts(fantasy.ToolCallPart{ToolCallID: "call"}),
			}, inner.prompts[2])

			inner.prompts = nil
			_, err := newThinkingReplayModel(inner).Generate(t.Context(), fantasy.Call{Prompt: replayPrompt()})
			require.NoError(t, err)
			require.Len(t, inner.prompts, 3)
		})
	}
}

func TestStripPriorReasoning_ToolLoopBoundary(t *testing.T) {
	t.Parallel()
	loop := assistantParts(fantasy.ReasoningPart{Text: "c"}, fantasy.ToolCallPart{ToolCallID: "call"})
	tool := fantasy.Message{Role: fantasy.MessageRoleTool}

	t.Run("a user message after tool results is not a turn boundary", func(t *testing.T) {
		t.Parallel()
		prompt := fantasy.Prompt{userText("one"), loop, tool, userText("folded")}
		_, ok := stripPriorReasoning(fantasy.Call{Prompt: prompt})
		require.False(t, ok)

		prompt = append(replayPrompt(), tool, userText("folded"))
		got, ok := stripPriorReasoning(fantasy.Call{Prompt: prompt})
		require.True(t, ok)
		require.Equal(t, loop, got.Prompt[3], "the tool loop keeps its reasoning")
		require.Equal(t, assistantParts(fantasy.TextPart{Text: "answer"}), got.Prompt[1])
	})

	t.Run("a final assistant message with tool calls keeps its reasoning", func(t *testing.T) {
		t.Parallel()
		prompt := fantasy.Prompt{
			userText("one"),
			assistantParts(fantasy.ReasoningPart{Text: "a"}, fantasy.TextPart{Text: "answer"}),
			userText("two"),
			loop,
			userText("three"),
		}
		got, ok := stripPriorReasoning(fantasy.Call{Prompt: prompt})
		require.True(t, ok)
		require.Equal(t, loop, got.Prompt[3])
		require.Equal(t, assistantParts(fantasy.TextPart{Text: "answer"}), got.Prompt[1])
	})
}

func TestThinkingReplayModel_RemembersSession(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		sessionID string
		sticky    bool
	}{
		"with a session":    {sessionID: "thinking-replay-sticky", sticky: true},
		"without a session": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			t.Cleanup(func() { thinkingReplaySessions.Del(tc.sessionID) })
			ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, tc.sessionID)
			inner := &staleReasoningModel{}
			model := newThinkingReplayModel(inner)

			for range 2 {
				_, err := model.Generate(ctx, fantasy.Call{Prompt: replayPrompt()})
				require.NoError(t, err)
			}
			stream, err := model.Stream(ctx, fantasy.Call{Prompt: replayPrompt()})
			require.NoError(t, err)
			for range stream {
			}

			if !tc.sticky {
				require.Len(t, inner.prompts, 6, "every request fails once before the retry")
				return
			}
			require.Len(t, inner.prompts, 4, "only the first request fails")
			require.False(t, hasPriorReasoning(inner.prompts[2]))
			require.False(t, hasPriorReasoning(inner.prompts[3]))
		})
	}
}

func TestThinkingReplayModel_LeavesOtherFailuresAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err    error
		prompt fantasy.Prompt
	}{
		"unrelated bad request": {
			err:    &fantasy.ProviderError{StatusCode: http.StatusBadRequest, Message: "max_tokens too large"},
			prompt: replayPrompt(),
		},
		"other status": {
			err:    &fantasy.ProviderError{StatusCode: http.StatusInternalServerError, Message: signatureErrorMessage},
			prompt: replayPrompt(),
		},
		"no reasoning": {
			err:    signatureError(),
			prompt: fantasy.Prompt{userText("one"), assistantParts(fantasy.ToolCallPart{ToolCallID: "call"})},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			calls := 0
			inner := &fakeLanguageModel{}
			inner.stream = func(yield func(fantasy.StreamPart) bool) {
				calls++
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: tc.err})
			}
			last := lastPartType(t, newThinkingReplayModel(inner), fantasy.Call{Prompt: tc.prompt})
			require.Equal(t, fantasy.StreamPartTypeError, last.Type)
			require.Equal(t, tc.err, last.Error)
			require.Equal(t, 1, calls)
		})
	}
}

func TestThinkingReplayModel_DoesNotRetryOnceStreaming(t *testing.T) {
	t.Parallel()
	calls := 0
	inner := &fakeLanguageModel{}
	inner.stream = func(yield func(fantasy.StreamPart) bool) {
		calls++
		_ = yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t"}) &&
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: signatureError()})
	}
	last := lastPartType(t, newThinkingReplayModel(inner), fantasy.Call{Prompt: replayPrompt()})
	require.Equal(t, fantasy.StreamPartTypeError, last.Type)
	require.Equal(t, 1, calls)
}

func TestThinkingReplayModel_NilModel(t *testing.T) {
	t.Parallel()
	require.Nil(t, newThinkingReplayModel(nil))
}

func TestStoreReasoningMetadata_AnthropicBlocks(t *testing.T) {
	t.Parallel()
	msg := &message.Message{Role: message.Assistant}
	for _, meta := range []*anthropic.ReasoningOptionMetadata{
		{Signature: "sig"},
		{RedactedData: "opaque"},
	} {
		msg.AppendReasoningContent("")
		storeReasoningMetadata(msg, fantasy.ReasoningContent{
			ProviderMetadata: fantasy.ProviderMetadata{anthropic.Name: meta},
		})
		msg.FinishThinking()
	}

	require.Len(t, msg.Parts, 2)
	require.Equal(t, "sig", msg.Parts[0].(message.ReasoningContent).Signature)
	require.Equal(t, "opaque", msg.Parts[1].(message.ReasoningContent).RedactedData)
}

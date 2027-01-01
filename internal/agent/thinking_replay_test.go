package agent

import (
	"context"
	"net/http"
	"testing"

	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/fantasytest"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

const signatureErrorMessage = "messages.1.content.0: Invalid `signature` in `thinking` block. " +
	"The block is bound to a different conversation."

func signatureError() error {
	return &fantasy.Error{Status: http.StatusBadRequest, Message: signatureErrorMessage}
}

func assistantParts(parts ...fantasy.Part) fantasy.Message {
	return fantasy.Message{Role: fantasy.RoleAssistant, Parts: parts}
}

func userText(text string) fantasy.Message {
	return fantasy.Message{Role: fantasy.RoleUser, Parts: []fantasy.Part{fantasy.TextPart(text)}}
}

// replayMessages is a finished turn with reasoning, then the user's next
// prompt and a tool loop in progress that carries reasoning of its own.
func replayMessages() []fantasy.Message {
	return []fantasy.Message{
		userText("one"),
		assistantParts(
			fantasy.Part{Kind: fantasy.PartReasoning, Reasoning: &fantasy.Reasoning{Text: "a"}},
			fantasy.TextPart("answer"),
		),
		assistantParts(fantasy.Part{Kind: fantasy.PartReasoning, Reasoning: &fantasy.Reasoning{Text: "b"}}),
		userText("two"),
		assistantParts(
			fantasy.Part{Kind: fantasy.PartReasoning, Reasoning: &fantasy.Reasoning{Text: "c"}},
			fantasy.ToolCallPart(fantasy.ToolCall{ID: "call", Name: "bash", Input: []byte("{}")}),
		),
	}
}

func reasoningPart(text string) fantasy.Part {
	return fantasy.Part{Kind: fantasy.PartReasoning, Reasoning: &fantasy.Reasoning{Text: text}}
}

func toolLoop() fantasy.Message {
	return assistantParts(
		reasoningPart("c"),
		fantasy.ToolCallPart(fantasy.ToolCall{ID: "call", Name: "bash", Input: []byte("{}")}),
	)
}

// newStaleReasoningModel rejects a prompt with reasoning before its latest
// user message, the way the provider rejects blocks bound to another
// conversation.
func newStaleReasoningModel(inStream bool) *fantasytest.Fake {
	return &fantasytest.Fake{Reply: func(_ context.Context, _ int, req *fantasy.Request) fantasytest.Turn {
		if hasPriorReasoning(req.Messages) {
			if !inStream {
				return fantasytest.Turn{Err: signatureError()}
			}
			return fantasytest.Turn{
				Events: []fantasy.Event{{Kind: fantasy.EventKeepalive}},
				Err:    signatureError(),
			}
		}
		return textTurn("done")
	}}
}

func hasPriorReasoning(prompt []fantasy.Message) bool {
	lastUser := 0
	for i, msg := range prompt {
		if msg.Role == fantasy.RoleUser {
			lastUser = i
		}
	}
	for _, msg := range prompt[:lastUser] {
		for _, part := range msg.Parts {
			if part.Kind == fantasy.PartReasoning {
				return true
			}
		}
	}
	return false
}

func lastEventCtx(t *testing.T, ctx context.Context, model fantasy.Model, req *fantasy.Request) fantasy.Event {
	t.Helper()
	var last fantasy.Event
	for ev, err := range model.Stream(ctx, req) {
		if err != nil {
			return fantasy.Event{}
		}
		last = ev
	}
	return last
}

func lastEvent(t *testing.T, model fantasy.Model, req *fantasy.Request) fantasy.Event {
	t.Helper()
	return lastEventCtx(t, t.Context(), model, req)
}

func TestThinkingReplayModel_RetriesWithoutPriorReasoning(t *testing.T) {
	t.Parallel()
	for name, inStream := range map[string]bool{"returned error": false, "stream error": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inner := newStaleReasoningModel(inStream)
			original := replayMessages()

			last := lastEvent(t, newThinkingReplayModel(inner), &fantasy.Request{Messages: original})
			require.Equal(t, fantasy.EventFinish, last.Kind)
			require.Len(t, inner.Requests(), 2)
			require.Equal(t, replayMessages(), original, "the caller's prompt is not modified")

			retried := inner.Requests()[1].Messages
			require.Len(t, retried, 4, "a turn left with nothing but reasoning is dropped")
			require.Equal(t, assistantParts(fantasy.TextPart("answer")), retried[1])
			require.Equal(t, original[4], retried[3], "the tool loop in progress keeps its reasoning")
		})
	}
}

func TestStripPriorReasoning_ToolLoopBoundary(t *testing.T) {
	t.Parallel()
	loop := toolLoop()
	tool := fantasy.Message{Role: fantasy.RoleTool}

	t.Run("a user message after tool results is not a turn boundary", func(t *testing.T) {
		t.Parallel()
		prompt := []fantasy.Message{userText("one"), loop, tool, userText("folded")}
		_, ok := stripPriorReasoning(&fantasy.Request{Messages: prompt})
		require.False(t, ok)

		prompt = append(replayMessages(), tool, userText("folded"))
		got, ok := stripPriorReasoning(&fantasy.Request{Messages: prompt})
		require.True(t, ok)
		require.Equal(t, loop, got.Messages[3], "the tool loop keeps its reasoning")
		require.Equal(t, assistantParts(fantasy.TextPart("answer")), got.Messages[1])
	})

	t.Run("a final assistant message with tool calls keeps its reasoning", func(t *testing.T) {
		t.Parallel()
		prompt := []fantasy.Message{
			userText("one"),
			assistantParts(reasoningPart("a"), fantasy.TextPart("answer")),
			userText("two"),
			loop,
			userText("three"),
		}
		got, ok := stripPriorReasoning(&fantasy.Request{Messages: prompt})
		require.True(t, ok)
		require.Equal(t, loop, got.Messages[3])
		require.Equal(t, assistantParts(fantasy.TextPart("answer")), got.Messages[1])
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
			inner := newStaleReasoningModel(false)
			model := newThinkingReplayModel(inner)

			// Three requests in a row: each fails once, then retries without
			// the stale reasoning.
			for range 3 {
				lastEventCtx(t, ctx, model, &fantasy.Request{Messages: replayMessages()})
			}

			if !tc.sticky {
				require.Len(t, inner.Requests(), 6, "every request fails once before the retry")
				return
			}
			require.Len(t, inner.Requests(), 4, "only the first request fails")
			require.False(t, hasPriorReasoning(inner.Requests()[2].Messages))
			require.False(t, hasPriorReasoning(inner.Requests()[3].Messages))
		})
	}
}

func TestThinkingReplayModel_LeavesOtherFailuresAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err    error
		prompt []fantasy.Message
	}{
		"unrelated bad request": {
			err:    &fantasy.Error{Status: http.StatusBadRequest, Message: "max_tokens too large"},
			prompt: replayMessages(),
		},
		"other status": {
			err:    &fantasy.Error{Status: http.StatusInternalServerError, Message: signatureErrorMessage},
			prompt: replayMessages(),
		},
		"no earlier reasoning": {
			err:    signatureError(),
			prompt: []fantasy.Message{userText("one"), toolLoop()},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inner := &fantasytest.Fake{Turns: []fantasytest.Turn{{Err: tc.err}}}
			last := lastEvent(t, newThinkingReplayModel(inner), &fantasy.Request{Messages: tc.prompt})
			require.Equal(t, fantasy.EventKind(0), last.Kind, "the failure is returned as an error")
			require.Len(t, inner.Requests(), 1)
		})
	}
}

func TestThinkingReplayModel_DoesNotRetryOnceStreaming(t *testing.T) {
	t.Parallel()
	inner := &fantasytest.Fake{Turns: []fantasytest.Turn{{
		Events: []fantasy.Event{{Kind: fantasy.EventTextDelta, Delta: "t"}},
		Err:    signatureError(),
	}}}
	last := lastEvent(t, newThinkingReplayModel(inner), &fantasy.Request{Messages: replayMessages()})
	require.Equal(t, fantasy.EventKind(0), last.Kind, "the failure is returned as an error")
	require.Len(t, inner.Requests(), 1)
}

func TestThinkingReplayModel_NilModel(t *testing.T) {
	t.Parallel()
	require.Nil(t, newThinkingReplayModel(nil))
}

func TestStoreReasoningMetadata_AnthropicBlocks(t *testing.T) {
	t.Parallel()
	msg := &message.Message{Role: message.Assistant}
	for _, reasoning := range []fantasy.Reasoning{
		{Signature: []byte("sig"), Producer: "messages:claude"},
		{Encrypted: []byte("opaque"), Producer: "messages:claude"},
	} {
		msg.AppendReasoningContent("")
		storeReasoningMetadata(msg, reasoning)
		msg.FinishThinking()
	}

	require.Len(t, msg.Parts, 2)
	require.Equal(t, "sig", msg.Parts[0].(message.ReasoningContent).Signature)
	require.Equal(t, "opaque", msg.Parts[1].(message.ReasoningContent).RedactedData)
}

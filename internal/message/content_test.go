package message

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"charm.land/fantasy/providers/google"
	"charm.land/fantasy/providers/openai"
	"github.com/stretchr/testify/require"
)

func makeTestAttachments(n int, contentSize int) []Attachment {
	attachments := make([]Attachment, n)
	content := []byte(strings.Repeat("x", contentSize))
	for i := range n {
		attachments[i] = Attachment{
			FilePath: fmt.Sprintf("/path/to/file%d.txt", i),
			MimeType: "text/plain",
			Content:  content,
		}
	}
	return attachments
}

func TestToAIMessage_CorruptedMediaData(t *testing.T) {
	t.Parallel()

	msg := &Message{
		Role: Tool,
		Parts: []ContentPart{
			ToolResult{
				ToolCallID: "call_123",
				Name:       "screenshot",
				Content:    "Loaded image/png content",
				Data:       "abc\x80def",
				MIMEType:   "image/png",
			},
		},
	}

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Len(t, messages[0].Content, 1)

	part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
	require.True(t, ok)

	require.Equal(t, "call_123", part.ToolCallID)

	textContent, ok := part.Output.(fantasy.ToolResultOutputContentText)
	require.True(t, ok, "corrupted media should be downgraded to text")
	require.Equal(t, mediaLoadFailedPlaceholder, textContent.Text)
}

func TestToAIMessage_ValidMediaData(t *testing.T) {
	t.Parallel()

	validBase64 := base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4E, 0x47})

	msg := &Message{
		Role: Tool,
		Parts: []ContentPart{
			ToolResult{
				ToolCallID: "call_456",
				Name:       "screenshot",
				Content:    "Loaded image/png content",
				Data:       validBase64,
				MIMEType:   "image/png",
			},
		},
	}

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Len(t, messages[0].Content, 1)

	part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
	require.True(t, ok)

	require.Equal(t, "call_456", part.ToolCallID)

	mediaContent, ok := part.Output.(fantasy.ToolResultOutputContentMedia)
	require.True(t, ok, "valid media should remain as media")
	require.Equal(t, validBase64, mediaContent.Data)
	require.Equal(t, "image/png", mediaContent.MediaType)
}

func TestToAIMessage_ASCIIButInvalidBase64(t *testing.T) {
	t.Parallel()

	msg := &Message{
		Role: Tool,
		Parts: []ContentPart{
			ToolResult{
				ToolCallID: "call_789",
				Name:       "screenshot",
				Content:    "Loaded image/png content",
				Data:       "not-valid-base64!!!",
				MIMEType:   "image/png",
			},
		},
	}

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Len(t, messages[0].Content, 1)

	part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
	require.True(t, ok)

	require.Equal(t, "call_789", part.ToolCallID)

	textContent, ok := part.Output.(fantasy.ToolResultOutputContentText)
	require.True(t, ok, "ASCII but invalid base64 should be downgraded to text")
	require.Equal(t, mediaLoadFailedPlaceholder, textContent.Text)
}

func TestToAIMessage_EmptyToolResultText(t *testing.T) {
	t.Parallel()

	t.Run("empty text gets placeholder", func(t *testing.T) {
		t.Parallel()
		msg := &Message{
			Role: Tool,
			Parts: []ContentPart{
				ToolResult{
					ToolCallID: "call_empty",
					Name:       "lsp_diagnostics",
					Content:    "",
				},
			},
		}

		messages := msg.ToAIMessage()
		require.Len(t, messages, 1)
		require.Len(t, messages[0].Content, 1)

		part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
		require.True(t, ok)
		require.Equal(t, "call_empty", part.ToolCallID)

		textContent, ok := part.Output.(fantasy.ToolResultOutputContentText)
		require.True(t, ok)
		require.Equal(t, EmptyToolResultPlaceholder, textContent.Text)
	})

	t.Run("whitespace-only text gets placeholder", func(t *testing.T) {
		t.Parallel()
		msg := &Message{
			Role: Tool,
			Parts: []ContentPart{
				ToolResult{
					ToolCallID: "call_ws",
					Name:       "lsp_diagnostics",
					Content:    " \t\n\u2003",
				},
			},
		}

		messages := msg.ToAIMessage()
		require.Len(t, messages, 1)
		require.Len(t, messages[0].Content, 1)

		part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
		require.True(t, ok)

		textContent, ok := part.Output.(fantasy.ToolResultOutputContentText)
		require.True(t, ok)
		require.Equal(t, EmptyToolResultPlaceholder, textContent.Text)
	})

	t.Run("empty error text gets placeholder", func(t *testing.T) {
		t.Parallel()
		msg := &Message{
			Role: Tool,
			Parts: []ContentPart{
				ToolResult{
					ToolCallID: "call_err_empty",
					Name:       "bash",
					Content:    "",
					IsError:    true,
				},
			},
		}

		messages := msg.ToAIMessage()
		require.Len(t, messages, 1)
		require.Len(t, messages[0].Content, 1)

		part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
		require.True(t, ok)

		errContent, ok := part.Output.(fantasy.ToolResultOutputContentError)
		require.True(t, ok)
		require.EqualError(t, errContent.Error, EmptyToolResultPlaceholder)
	})

	t.Run("whitespace-only error text gets placeholder", func(t *testing.T) {
		t.Parallel()
		msg := &Message{
			Role: Tool,
			Parts: []ContentPart{
				ToolResult{
					ToolCallID: "call_err_ws",
					Name:       "bash",
					Content:    " \t\n",
					IsError:    true,
				},
			},
		}

		messages := msg.ToAIMessage()
		require.Len(t, messages, 1)
		require.Len(t, messages[0].Content, 1)

		part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
		require.True(t, ok)

		errContent, ok := part.Output.(fantasy.ToolResultOutputContentError)
		require.True(t, ok)
		require.EqualError(t, errContent.Error, EmptyToolResultPlaceholder)
	})

	t.Run("non-empty error text unchanged", func(t *testing.T) {
		t.Parallel()
		msg := &Message{
			Role: Tool,
			Parts: []ContentPart{
				ToolResult{
					ToolCallID: "call_err_text",
					Name:       "bash",
					Content:    "command failed",
					IsError:    true,
				},
			},
		}

		messages := msg.ToAIMessage()
		require.Len(t, messages, 1)
		require.Len(t, messages[0].Content, 1)

		part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
		require.True(t, ok)

		errContent, ok := part.Output.(fantasy.ToolResultOutputContentError)
		require.True(t, ok)
		require.EqualError(t, errContent.Error, "command failed")
	})

	t.Run("empty text with valid media keeps media only", func(t *testing.T) {
		t.Parallel()
		validBase64 := base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4E, 0x47})
		msg := &Message{
			Role: Tool,
			Parts: []ContentPart{
				ToolResult{
					ToolCallID: "call_media_empty_text",
					Name:       "screenshot",
					Content:    "",
					Data:       validBase64,
					MIMEType:   "image/png",
				},
			},
		}

		messages := msg.ToAIMessage()
		require.Len(t, messages, 1)
		require.Len(t, messages[0].Content, 1)

		part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
		require.True(t, ok)

		mediaContent, ok := part.Output.(fantasy.ToolResultOutputContentMedia)
		require.True(t, ok)
		require.Equal(t, validBase64, mediaContent.Data)
		require.Equal(t, "image/png", mediaContent.MediaType)
		require.Empty(t, mediaContent.Text)
	})

	t.Run("non-empty text unchanged", func(t *testing.T) {
		t.Parallel()
		msg := &Message{
			Role: Tool,
			Parts: []ContentPart{
				ToolResult{
					ToolCallID: "call_text",
					Name:       "bash",
					Content:    "  hello world  ",
				},
			},
		}

		messages := msg.ToAIMessage()
		require.Len(t, messages, 1)
		require.Len(t, messages[0].Content, 1)

		part, ok := messages[0].Content[0].(fantasy.ToolResultPart)
		require.True(t, ok)

		textContent, ok := part.Output.(fantasy.ToolResultOutputContentText)
		require.True(t, ok)
		require.Equal(t, "  hello world  ", textContent.Text)
	})
}

func BenchmarkPromptWithTextAttachments(b *testing.B) {
	cases := []struct {
		name        string
		numFiles    int
		contentSize int
	}{
		{"1file_100bytes", 1, 100},
		{"5files_1KB", 5, 1024},
		{"10files_10KB", 10, 10 * 1024},
		{"20files_50KB", 20, 50 * 1024},
	}

	for _, tc := range cases {
		attachments := makeTestAttachments(tc.numFiles, tc.contentSize)
		prompt := "Process these files"

		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				_ = PromptWithTextAttachments(prompt, attachments)
			}
		})
	}
}

func TestResetStreamedContent(t *testing.T) {
	t.Parallel()

	msg := &Message{}
	msg.AddImageURL("https://example.com/img.png", "high")
	msg.AppendContent("partial answer")
	msg.AppendReasoningContent("thinking...")
	msg.AddToolCall(ToolCall{ID: "1", Name: "bash"})
	msg.AddToolResult(ToolResult{ToolCallID: "1", Content: "output"})
	msg.AddFinish(FinishReasonError, "boom", "stream died")

	msg.ResetStreamedContent()

	// Streamed parts are gone.
	require.Empty(t, msg.Content().Text, "text should be cleared")
	require.Empty(t, msg.ReasoningContent().Thinking, "reasoning should be cleared")
	require.Empty(t, msg.ToolCalls(), "tool calls should be cleared")
	require.Nil(t, msg.FinishPart(), "finish should be cleared")

	// Non-streamed parts survive.
	require.Len(t, msg.ImageURLContent(), 1, "image should survive")
	require.Len(t, msg.ToolResults(), 1, "tool results should survive")
}

func TestResetStreamedContentEmpty(t *testing.T) {
	t.Parallel()

	// Reset on an empty message is a no-op and must not panic.
	msg := &Message{}
	msg.ResetStreamedContent()
	require.Empty(t, msg.Parts)
}

func TestParseSubAgentReportPromptRoundTrips(t *testing.T) {
	t.Parallel()

	want := SubAgentReport{Label: `odd "label"`, Output: "line one\n</subagent-report>\nline three"}
	got, ok := ParseSubAgentReportPrompt(want.PromptText())
	require.True(t, ok)
	require.Equal(t, want, got)

	_, ok = ParseSubAgentReportPrompt("just a prompt")
	require.False(t, ok)
}

func TestParseJobReportPromptRoundTrips(t *testing.T) {
	t.Parallel()

	want := SubAgentReport{Job: "07A", Label: `go test "./..."`, Output: "Exit code 1\n</job-report>\nFAIL"}
	require.True(t, strings.HasPrefix(want.PromptText(), `<job-report id="07A"`))
	got, ok := ParseSubAgentReportPrompt(want.PromptText())
	require.True(t, ok)
	require.Equal(t, want, got)
}

func TestSubAgentReportMidTurn(t *testing.T) {
	t.Parallel()

	report := SubAgentReport{Label: "betty-review", Output: "two findings"}
	folded := report
	folded.MidTurn = true

	require.True(t, strings.HasPrefix(folded.PromptText(), report.PromptText()+"\n\n<system_reminder>"))
	require.Contains(t, folded.PromptText(), `subagent "betty-review" arrived while you were working`)
	require.NotContains(t, report.PromptText(), "system_reminder")
	require.True(t, report.SameReport(folded))
	require.False(t, report.SameReport(SubAgentReport{Label: "betty-review", Output: "other"}))
}

func TestToAIMessage_SignedReasoningReplayed(t *testing.T) {
	t.Parallel()

	msg := &Message{
		Role: Assistant,
		Parts: []ContentPart{
			ReasoningContent{Signature: "sig"},
			TextContent{Text: "hello"},
		},
	}

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Len(t, messages[0].Content, 2)

	reasoning, ok := messages[0].Content[0].(fantasy.ReasoningPart)
	require.True(t, ok)
	require.Empty(t, reasoning.Text)
	require.NotNil(t, reasoning.ProviderOptions)

	// Anthropic rejects blank text blocks; signed reasoning must survive.
	msg.Parts[1] = TextContent{Text: " \t\n\u2003"}
	replayed := msg.ToAIMessage()
	require.Len(t, replayed, 1)
	require.Equal(t, messages[0].Content[:1], replayed[0].Content)
}

func TestToAIMessage_RedactedReasoningReplayed(t *testing.T) {
	t.Parallel()

	msg := &Message{Role: Assistant}
	msg.AppendReasoningContent("")
	msg.AppendRedactedReasoning("opaque")
	msg.FinishThinking()

	encoded, err := marshalParts(msg.Parts)
	require.NoError(t, err)
	parts, err := unmarshalParts(encoded)
	require.NoError(t, err)
	msg.Parts = parts

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Len(t, messages[0].Content, 1)
	part, ok := messages[0].Content[0].(fantasy.ReasoningPart)
	require.True(t, ok)
	require.Equal(t, &anthropic.ReasoningOptionMetadata{RedactedData: "opaque"}, part.ProviderOptions[anthropic.Name])
}

func TestToAIMessage_RedactedBlocksStayApart(t *testing.T) {
	t.Parallel()

	reasoningOptions := func(t *testing.T, msg *Message) []fantasy.ReasoningPart {
		t.Helper()
		encoded, err := marshalParts(msg.Parts)
		require.NoError(t, err)
		parts, err := unmarshalParts(encoded)
		require.NoError(t, err)
		msg.Parts = parts

		var out []fantasy.ReasoningPart
		for _, part := range msg.ToAIMessage()[0].Content {
			if reasoning, ok := part.(fantasy.ReasoningPart); ok {
				out = append(out, reasoning)
			}
		}
		return out
	}

	t.Run("two redacted blocks", func(t *testing.T) {
		t.Parallel()
		msg := &Message{Role: Assistant}
		msg.AppendReasoningContent("")
		msg.AppendRedactedReasoning("first")
		msg.FinishThinking()
		msg.AppendReasoningContent("")
		msg.AppendRedactedReasoning("second")
		msg.FinishThinking()

		parts := reasoningOptions(t, msg)
		require.Len(t, parts, 2)
		require.Equal(t, &anthropic.ReasoningOptionMetadata{RedactedData: "first"}, parts[0].ProviderOptions[anthropic.Name])
		require.Equal(t, &anthropic.ReasoningOptionMetadata{RedactedData: "second"}, parts[1].ProviderOptions[anthropic.Name])
	})

	t.Run("thinking then redacted", func(t *testing.T) {
		t.Parallel()
		msg := &Message{Role: Assistant}
		msg.AppendReasoningContent("hmm")
		msg.AppendReasoningSignature("sig")
		msg.FinishThinking()
		msg.AppendReasoningContent("")
		msg.AppendRedactedReasoning("opaque")
		msg.FinishThinking()

		parts := reasoningOptions(t, msg)
		require.Len(t, parts, 2)
		require.Equal(t, "hmm", parts[0].Text)
		require.Equal(t, &anthropic.ReasoningOptionMetadata{Signature: "sig"}, parts[0].ProviderOptions[anthropic.Name])
		require.Equal(t, &anthropic.ReasoningOptionMetadata{RedactedData: "opaque"}, parts[1].ProviderOptions[anthropic.Name])
	})

	t.Run("redacted then thinking", func(t *testing.T) {
		t.Parallel()
		msg := &Message{Role: Assistant}
		msg.AppendReasoningContent("")
		msg.AppendRedactedReasoning("opaque")
		msg.FinishThinking()
		msg.AppendReasoningContent("hmm")
		msg.AppendReasoningSignature("sig")
		msg.FinishThinking()

		parts := reasoningOptions(t, msg)
		require.Len(t, parts, 2)
		require.Equal(t, &anthropic.ReasoningOptionMetadata{RedactedData: "opaque"}, parts[0].ProviderOptions[anthropic.Name])
		require.Equal(t, "hmm", parts[1].Text)
		require.Equal(t, "hmm", msg.ReasoningContent().Thinking, "redacted blocks do not hide visible thinking")
	})
}

func TestReasoningMutatorsPreserveReplayData(t *testing.T) {
	t.Parallel()

	data := &openai.ResponsesReasoningMetadata{ItemID: "item"}
	msg := &Message{Role: Assistant}
	msg.AppendReasoningContent("think")
	msg.AppendReasoningSignature("sig")
	msg.SetReasoningResponsesData(data)
	msg.AppendThoughtSignature("thought", "tool-1")
	msg.AppendReasoningContent("ing")
	msg.FinishThinking()

	reasoning := msg.ReasoningContent()
	require.Equal(t, "thinking", reasoning.Thinking)
	require.Equal(t, "sig", reasoning.Signature)
	require.Equal(t, "thought", reasoning.ThoughtSignature)
	require.Equal(t, "tool-1", reasoning.ToolID)
	require.Same(t, data, reasoning.ResponsesData)
	require.NotZero(t, reasoning.FinishedAt)

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	part, ok := messages[0].Content[0].(fantasy.ReasoningPart)
	require.True(t, ok)
	require.Equal(t, &google.ReasoningMetadata{Signature: "thought", ToolID: "tool-1"}, part.ProviderOptions[google.Name])
}

func TestToAIMessage_UserContextReplayed(t *testing.T) {
	t.Parallel()

	msg := &Message{
		Role: User,
		Parts: []ContentPart{
			TextContent{Text: "  continue  ", Context: "<host_context>x</host_context>\n\n"},
		},
	}

	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	part, ok := messages[0].Content[0].(fantasy.TextPart)
	require.True(t, ok)
	require.Equal(t, "<host_context>x</host_context>\n\n  continue  ", part.Text)

	// Omit blank replay text only after composing the stored context.
	content := TextContent{Text: " \t\n\u2003", Context: "<host_context>x</host_context>\n\n"}
	msg.Parts[0] = content
	messages = msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Equal(t, []fantasy.MessagePart{fantasy.TextPart{Text: content.Context + content.Text}}, messages[0].Content)
	require.Equal(t, content, msg.Content())

	msg.Parts[0] = TextContent{Text: content.Text}
	messages = msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Empty(t, messages[0].Content)
}

func TestAppendContentKeepsContext(t *testing.T) {
	t.Parallel()

	msg := &Message{Parts: []ContentPart{TextContent{Text: "a", Hidden: true, Context: "ctx"}}}
	msg.AppendContent("b")
	require.Equal(t, TextContent{Text: "ab", Hidden: true, Context: "ctx"}, msg.Content())
}

func TestStartToolCallSurvivesInputUpdates(t *testing.T) {
	t.Parallel()

	var msg Message
	msg.AddToolCall(ToolCall{ID: "1", Name: "bash"})
	require.Zero(t, msg.ToolCalls()[0].StartedAtMs, "a call that only streamed in has not started")

	require.True(t, msg.StartToolCall("1", 42))
	msg.AddToolCall(ToolCall{ID: "1", Name: "bash", Input: "{}", Finished: true})
	msg.FinishToolCall("1")
	require.Equal(t, int64(42), msg.ToolCalls()[0].StartedAtMs)

	require.False(t, msg.StartToolCall("missing", 1))
}

func TestReasoningStatesAreDistinct(t *testing.T) {
	t.Parallel()

	msg := Message{Role: Assistant, Parts: []ContentPart{ReasoningContent{Thinking: "hmm", StartedAt: 1}}}
	require.True(t, msg.IsStreamingReasoning())
	require.True(t, msg.HasReasoningAwaitingAnswer())

	msg.FinishThinking()
	require.False(t, msg.IsStreamingReasoning(), "the reasoning block closed")
	require.True(t, msg.HasReasoningAwaitingAnswer(), "but no answer has arrived yet")
}

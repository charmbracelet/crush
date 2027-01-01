package message

import (
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"strings"
	"testing"

	"charm.land/fantasy/v2"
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
	require.Len(t, messages[0].Parts, 1)

	part := messages[0].Parts[0]
	require.Equal(t, fantasy.PartToolResult, part.Kind)
	require.NotNil(t, part.ToolResult)
	require.Equal(t, "call_123", part.ToolResult.CallID)
	require.Len(t, part.ToolResult.Parts, 1)

	textPart := part.ToolResult.Parts[0]
	require.Equal(t, fantasy.PartText, textPart.Kind)
	require.Equal(t, mediaLoadFailedPlaceholder, textPart.Text, "corrupted media should be downgraded to text")
}

func TestToAIMessage_ValidMediaData(t *testing.T) {
	t.Parallel()

	raw := []byte{0x89, 0x50, 0x4E, 0x47}
	validBase64 := base64.StdEncoding.EncodeToString(raw)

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
	require.Len(t, messages[0].Parts, 1)

	part := messages[0].Parts[0]
	require.Equal(t, fantasy.PartToolResult, part.Kind)
	require.NotNil(t, part.ToolResult)
	require.Equal(t, "call_456", part.ToolResult.CallID)
	require.Len(t, part.ToolResult.Parts, 1)

	filePart := part.ToolResult.Parts[0]
	require.Equal(t, fantasy.PartFile, filePart.Kind, "valid media should remain as media")
	require.NotNil(t, filePart.File)
	require.Equal(t, "image/png", filePart.File.MediaType)
	require.Equal(t, raw, filePart.File.Data)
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
	require.Len(t, messages[0].Parts, 1)

	part := messages[0].Parts[0]
	require.Equal(t, fantasy.PartToolResult, part.Kind)
	require.NotNil(t, part.ToolResult)
	require.Equal(t, "call_789", part.ToolResult.CallID)
	require.Len(t, part.ToolResult.Parts, 1)

	textPart := part.ToolResult.Parts[0]
	require.Equal(t, fantasy.PartText, textPart.Kind, "ASCII but invalid base64 should be downgraded to text")
	require.Equal(t, mediaLoadFailedPlaceholder, textPart.Text)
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
	require.Len(t, messages[0].Parts, 2)

	reasoningPart := messages[0].Parts[0]
	require.Equal(t, fantasy.PartReasoning, reasoningPart.Kind)
	require.NotNil(t, reasoningPart.Reasoning)
	require.Empty(t, reasoningPart.Reasoning.Text)
	require.Equal(t, []byte("sig"), reasoningPart.Reasoning.Signature)
	require.True(t, reasoningPart.Reasoning.From("messages", ""))

	// Anthropic rejects blank text blocks; signed reasoning must survive.
	msg.Parts[1] = TextContent{Text: " \t\n\u2003"}
	replayed := msg.ToAIMessage()
	require.Len(t, replayed, 1)
	require.Equal(t, messages[0].Parts[:1], replayed[0].Parts)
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
	require.Len(t, messages[0].Parts, 1)
	part := messages[0].Parts[0]
	require.Equal(t, fantasy.PartReasoning, part.Kind)
	require.NotNil(t, part.Reasoning)
	require.Equal(t, []byte("opaque"), part.Reasoning.Encrypted)
	require.True(t, part.Reasoning.From("messages", ""))
}

func TestToAIMessage_RedactedBlocksStayApart(t *testing.T) {
	t.Parallel()

	reasoningOptions := func(t *testing.T, msg *Message) []fantasy.Part {
		t.Helper()
		encoded, err := marshalParts(msg.Parts)
		require.NoError(t, err)
		parts, err := unmarshalParts(encoded)
		require.NoError(t, err)
		msg.Parts = parts

		var out []fantasy.Part
		for _, part := range msg.ToAIMessage()[0].Parts {
			if part.Kind == fantasy.PartReasoning {
				out = append(out, part)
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
		require.Equal(t, []byte("first"), parts[0].Reasoning.Encrypted)
		require.Equal(t, []byte("second"), parts[1].Reasoning.Encrypted)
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
		require.Equal(t, "hmm", parts[0].Reasoning.Text)
		require.Equal(t, []byte("sig"), parts[0].Reasoning.Signature)
		require.Equal(t, []byte("opaque"), parts[1].Reasoning.Encrypted)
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
		require.Equal(t, []byte("opaque"), parts[0].Reasoning.Encrypted)
		require.Equal(t, "hmm", parts[1].Reasoning.Text)
		require.Equal(t, []byte("sig"), parts[1].Reasoning.Signature)
		require.Equal(t, "hmm", msg.ReasoningContent().Thinking, "redacted blocks do not hide visible thinking")
	})
}

func TestReasoningMutatorsPreserveReplayData(t *testing.T) {
	t.Parallel()

	data := &ResponsesReasoningData{ItemID: "item"}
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

	// The stored Responses data wins the producer inference: the part
	// replays as a Responses reasoning item.
	messages := msg.ToAIMessage()
	require.Len(t, messages, 1)
	part := messages[0].Parts[0]
	require.Equal(t, fantasy.PartReasoning, part.Kind)
	require.NotNil(t, part.Reasoning)
	require.Equal(t, "item", part.Reasoning.ID)
	require.Equal(t, fantasy.ProducerOf("responses", ""), part.Reasoning.Producer)
	require.True(t, part.Reasoning.From("responses", ""))
}

func TestToAIMessage_ThoughtSignatureDecoded(t *testing.T) {
	t.Parallel()

	raw := []byte{0x01, 0x02, 0xfe, 0xff}
	msg := &Message{
		Role: Assistant,
		Parts: []ContentPart{
			ReasoningContent{ThoughtSignature: base64.StdEncoding.EncodeToString(raw), ToolID: "call_1"},
			ToolCall{ID: "call_1", Name: "bash", Input: "{}"},
		},
	}

	parts := msg.ToAIMessage()[0].Parts
	require.Len(t, parts, 2)
	require.Equal(t, fantasy.PartReasoning, parts[0].Kind)
	require.Equal(t, raw, parts[0].Reasoning.Signature)
	require.Equal(t, fantasy.ProducerOf("generatecontent", ""), parts[0].Reasoning.Producer)
	require.True(t, parts[0].Reasoning.From("generatecontent", ""))

	// A damaged signature is dropped rather than sent as bytes the API
	// would reject.
	msg.Parts[0] = ReasoningContent{ThoughtSignature: "not-base64!!!"}
	parts = msg.ToAIMessage()[0].Parts
	require.Nil(t, parts[0].Reasoning.Signature)
}

func TestToAIMessage_ResponsesReasoningReplayed(t *testing.T) {
	t.Parallel()

	encrypted := "gAAAAABopaque"
	msg := &Message{
		Role:  Assistant,
		Model: "gpt-5",
		Parts: []ContentPart{
			ReasoningContent{
				ResponsesData: &ResponsesReasoningData{
					ItemID:           "rs_1",
					EncryptedContent: &encrypted,
					Summary:          []string{"first paragraph", "second paragraph"},
				},
			},
		},
	}

	parts := msg.ToAIMessage()[0].Parts
	require.Len(t, parts, 1)
	require.Equal(t, fantasy.PartReasoning, parts[0].Kind)
	r := parts[0].Reasoning
	require.Equal(t, "rs_1", r.ID)
	require.Equal(t, []byte(encrypted), r.Encrypted)
	require.Equal(t, "first paragraph\n\nsecond paragraph", r.Text)
	require.Equal(t, fantasy.ProducerOf("responses", "gpt-5"), r.Producer)
	require.True(t, r.From("responses", "gpt-5"))
	require.False(t, r.From("responses", "other-model"))
}

func TestToAIMessage_PersistedProducerWins(t *testing.T) {
	t.Parallel()

	msg := &Message{
		Role: Assistant,
		Parts: []ContentPart{
			ReasoningContent{Signature: "sig", Producer: "messages:claude-sonnet-4-5#account"},
		},
	}

	parts := msg.ToAIMessage()[0].Parts
	require.Len(t, parts, 1)
	require.Equal(t, "messages:claude-sonnet-4-5#account", parts[0].Reasoning.Producer)
	require.Equal(t, []byte("sig"), parts[0].Reasoning.Signature)
	require.True(t, parts[0].Reasoning.From("messages", "claude-sonnet-4-5"))
}

func TestSetReasoningProducer(t *testing.T) {
	t.Parallel()

	msg := &Message{Role: Assistant}
	msg.AppendReasoningContent("hmm")
	msg.AppendRedactedReasoning("opaque")
	msg.SetReasoningProducer("messages:claude")
	for _, part := range msg.Parts {
		require.Equal(t, "messages:claude", part.(ReasoningContent).Producer)
	}
}

func TestToAIMessage_ToolCallInputs(t *testing.T) {
	t.Parallel()

	msg := &Message{
		Role: Assistant,
		Parts: []ContentPart{
			ToolCall{ID: "valid", Name: "bash", Input: `{"cmd":"ls"}`},
			ToolCall{ID: "empty", Name: "bash", Input: ""},
			ToolCall{ID: "broken", Name: "bash", Input: `{"cmd":`},
		},
	}

	parts := msg.ToAIMessage()[0].Parts
	require.Len(t, parts, 3)

	valid := parts[0].ToolCall
	require.Equal(t, "valid", valid.ID)
	require.Equal(t, jsontext.Value(`{"cmd":"ls"}`), valid.Input)
	require.False(t, valid.Invalid)

	empty := parts[1].ToolCall
	require.Equal(t, jsontext.Value(`{}`), empty.Input)
	require.False(t, empty.Invalid)

	broken := parts[2].ToolCall
	require.True(t, broken.Invalid)
	require.Equal(t, jsontext.Value(`"{\"cmd\":"`), broken.Input)
}

func TestToAIMessage_ProviderExecutedCallsSkipped(t *testing.T) {
	t.Parallel()

	msg := &Message{
		Role: Assistant,
		Parts: []ContentPart{
			ToolCall{ID: "ws_1", Name: "web_search", ProviderExecuted: true},
			ToolCall{ID: "local", Name: "bash", Input: "{}"},
		},
	}

	parts := msg.ToAIMessage()[0].Parts
	require.Len(t, parts, 1)
	require.Equal(t, "local", parts[0].ToolCall.ID)
}

func TestResponsesReasoningDataLegacyEnvelope(t *testing.T) {
	t.Parallel()

	// v1 persisted the SDK type through its provider-options wrapper:
	// {"type":"openai.responses.reasoning_metadata","data":{...}}.
	legacy := `[{"type":"reasoning","data":{"thinking":"hmm","responses_data":{"type":"openai.responses.reasoning_metadata","data":{"item_id":"rs_1","encrypted_content":"secret","summary":["a"]}}}}]`
	parts, err := unmarshalParts([]byte(legacy))
	require.NoError(t, err)
	require.Len(t, parts, 1)
	rc, ok := parts[0].(ReasoningContent)
	require.True(t, ok)
	require.NotNil(t, rc.ResponsesData)
	require.Equal(t, "rs_1", rc.ResponsesData.ItemID)
	require.NotNil(t, rc.ResponsesData.EncryptedContent)
	require.Equal(t, "secret", *rc.ResponsesData.EncryptedContent)
	require.Equal(t, []string{"a"}, rc.ResponsesData.Summary)

	// The plain shape this package writes decodes too, and round-trips.
	plain := ReasoningContent{ResponsesData: &ResponsesReasoningData{ItemID: "rs_2"}}
	encoded, err := marshalParts([]ContentPart{plain})
	require.NoError(t, err)
	decoded, err := unmarshalParts(encoded)
	require.NoError(t, err)
	require.Equal(t, []ContentPart{plain}, decoded)

	// A null responses_data stays nil.
	var nullRC ReasoningContent
	require.NoError(t, json.Unmarshal([]byte(`{"responses_data":null}`), &nullRC))
	require.Nil(t, nullRC.ResponsesData)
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
	part := messages[0].Parts[0]
	require.Equal(t, fantasy.PartText, part.Kind)
	require.Equal(t, "<host_context>x</host_context>\n\n  continue  ", part.Text)

	// Omit blank replay text only after composing the stored context.
	content := TextContent{Text: " \t\n\u2003", Context: "<host_context>x</host_context>\n\n"}
	msg.Parts[0] = content
	messages = msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Equal(t, []fantasy.Part{fantasy.TextPart(content.Context + content.Text)}, messages[0].Parts)
	require.Equal(t, content, msg.Content())

	msg.Parts[0] = TextContent{Text: content.Text}
	messages = msg.ToAIMessage()
	require.Len(t, messages, 1)
	require.Empty(t, messages[0].Parts)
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

// An OpenAI reasoning item without a summary streams no text, so nothing has
// started a part for its encrypted content yet.
func TestSetReasoningResponsesDataWithoutText(t *testing.T) {
	t.Parallel()

	encrypted := "gAAAAABopaque"
	msg := &Message{Role: Assistant, Model: "gpt-5"}
	msg.AppendContent("answer")
	msg.SetReasoningResponsesData(&ResponsesReasoningData{ItemID: "rs_1", EncryptedContent: &encrypted})

	parts := msg.ToAIMessage()[0].Parts
	require.Len(t, parts, 2)
	require.Equal(t, "rs_1", parts[0].Reasoning.ID)
	require.Equal(t, []byte(encrypted), parts[0].Reasoning.Encrypted)
	require.Equal(t, "answer", parts[1].Text)
}

func TestFinishThinkingReachesTextAfterRedactedBlock(t *testing.T) {
	t.Parallel()

	msg := &Message{Role: Assistant, Parts: []ContentPart{
		ReasoningContent{RedactedData: "opaque", FinishedAt: 1},
		ReasoningContent{Thinking: "hmm", StartedAt: 1},
	}}
	msg.FinishThinking()
	require.Equal(t, int64(1), msg.Parts[0].(ReasoningContent).FinishedAt)
	require.NotZero(t, msg.ReasoningContent().FinishedAt)
}

package agent

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	oteltest "go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/tracing"
)

// replyMessage is an assistant message that thought, said something and asked
// for a tool call.
func replyMessage(n int) fantasy.Message {
	return fantasy.Message{Role: fantasy.MessageRoleAssistant, Content: []fantasy.MessagePart{
		fantasy.ReasoningPart{Text: fmt.Sprintf("thought %d", n)},
		fantasy.TextPart{Text: fmt.Sprintf("reply %d", n)},
		fantasy.ToolCallPart{ToolCallID: fmt.Sprintf("call-%d", n), ToolName: "view", Input: `{"path":"a.go"}`},
	}}
}

// resultMessage is the tool message that answers replyMessage(n).
func resultMessage(n int, text string) fantasy.Message {
	return fantasy.Message{Role: fantasy.MessageRoleTool, Content: []fantasy.MessagePart{
		fantasy.ToolResultPart{
			ToolCallID: fmt.Sprintf("call-%d", n),
			Output:     fantasy.ToolResultOutputContentText{Text: text},
		},
	}}
}

// stepSpans are the ended model step spans, in the order they ended.
func stepSpans(rec *oteltest.SpanRecorder) []sdktrace.ReadOnlySpan {
	var steps []sdktrace.ReadOnlySpan
	for _, span := range rec.Ended() {
		if span.Name() == "crush.llm_request" {
			steps = append(steps, span)
		}
	}
	return steps
}

// promptAttrs are the attributes of a step that carry its prompt.
func promptAttrs(span sdktrace.ReadOnlySpan) map[string]string {
	attrs := map[string]string{}
	for _, kv := range span.Attributes() {
		if k := string(kv.Key); k == "input.value" || strings.HasPrefix(k, "llm.input_messages.") {
			attrs[k] = kv.Value.String()
		}
	}
	return attrs
}

// A request carries the whole conversation. Its span records only what is new
// since the step before it, and the system prompt once per run.
func TestTracingModelRecordsOnlyNewMessages(t *testing.T) {
	tracer, rec := testTracing(t)
	model := newTracingModel(&recordedModel{}, "claude-test")
	prompt := fantasy.Prompt{fantasy.NewSystemMessage("be brief"), fantasy.NewUserMessage("first question")}

	ctx, run := tracer.StartRun(t.Context(), "session-1", "", "first question")
	streamAll(t, ctx, model, fantasy.Call{Prompt: prompt})
	prompt = append(prompt, replyMessage(1), resultMessage(1, "package a"))
	streamAll(t, ctx, model, fantasy.Call{Prompt: prompt})
	run.End(ctx, "", nil, false)

	// The next turn of the session is a run of its own.
	prompt = append(prompt, replyMessage(2), fantasy.NewUserMessage("second question"))
	ctx, run = tracer.StartRun(t.Context(), "session-1", "", "second question")
	streamAll(t, ctx, model, fantasy.Call{Prompt: prompt})
	run.End(ctx, "", nil, false)

	steps := stepSpans(rec)
	require.Len(t, steps, 3)
	require.Equal(t, map[string]string{
		"llm.input_messages.0.message.role":    "system",
		"llm.input_messages.0.message.content": "be brief",
		"llm.input_messages.1.message.role":    "user",
		"llm.input_messages.1.message.content": "first question",
	}, promptAttrs(steps[0]), "the first step has the system prompt and the question")
	require.Equal(t, map[string]string{
		"llm.input_messages.0.message.role":                                      "assistant",
		"llm.input_messages.0.message.content":                                   "thought 1reply 1",
		"llm.input_messages.0.message.tool_calls.0.tool_call.function.name":      "view",
		"llm.input_messages.0.message.tool_calls.0.tool_call.function.arguments": `{"path":"a.go"}`,
		"llm.input_messages.0.message.tool_calls.0.tool_call.id":                 "call-1",
		"llm.input_messages.1.message.role":                                      "tool",
		"llm.input_messages.1.message.content":                                   "package a",
	}, promptAttrs(steps[1]), "a later step has the reply and the results since")

	next := promptAttrs(steps[2])
	require.Equal(t, "be brief", next["llm.input_messages.0.message.content"], "a new run records the system prompt again")
	require.Equal(t, "thought 2reply 2", next["llm.input_messages.1.message.content"])
	require.Equal(t, "second question", next["llm.input_messages.2.message.content"])
	require.NotContains(t, next, "llm.input_messages.3.message.role")

	for i, total := range []string{"2", "4", "6"} {
		require.Equal(t, total, spanAttr(t, steps[i], "crush.prompt.message_count"))
	}
}

// The trace of a long run grows with the conversation, not with its square.
func TestTracingModelPromptGrowsLinearly(t *testing.T) {
	tracer, rec := testTracing(t)
	model := newTracingModel(&recordedModel{}, "claude-test")
	const steps, resultBytes = 60, 4096
	prompt := fantasy.Prompt{fantasy.NewSystemMessage(strings.Repeat("s", 20_000)), fantasy.NewUserMessage("go")}
	conversation := 20_000

	ctx, run := tracer.StartRun(t.Context(), "session-1", "", "go")
	for i := range steps {
		streamAll(t, ctx, model, fantasy.Call{Prompt: prompt})
		prompt = append(prompt, replyMessage(i), resultMessage(i, strings.Repeat("r", resultBytes)))
		conversation += resultBytes
	}
	run.End(ctx, "", nil, false)

	recorded := 0
	for _, span := range stepSpans(rec) {
		for _, v := range promptAttrs(span) {
			recorded += len(v)
		}
	}
	require.Less(t, recorded, conversation*3/2, "%d steps recorded %d bytes of a %d byte conversation", steps, recorded, conversation)
}

// With content capture off no message text leaves, only how many there were.
func TestTracingModelPromptWithoutContent(t *testing.T) {
	rec, off := &oteltest.SpanRecorder{}, false
	tracer := tracing.New(t.Context(), tracing.Options{Processor: rec, CaptureContent: &off})
	prompt := fantasy.Prompt{fantasy.NewUserMessage("private question"), replyMessage(1), resultMessage(1, "private file")}

	ctx, run := tracer.StartRun(t.Context(), "session-1", "", "go")
	streamAll(t, ctx, newTracingModel(&recordedModel{}, "claude-test"), fantasy.Call{Prompt: prompt})
	run.End(ctx, "", nil, false)

	steps := stepSpans(rec)
	require.Len(t, steps, 1)
	require.Empty(t, promptAttrs(steps[0]))
	require.Equal(t, "3", spanAttr(t, steps[0], "crush.prompt.message_count"))
}

// Messages and tool call arguments go through the session's redaction, as the
// rest of a span's text does.
func TestTracingModelPromptIsRedacted(t *testing.T) {
	tracer, rec := testTracing(t)
	secret := "ghp_" + strings.Repeat("aB3dE6", 6)
	call := replyMessage(1)
	call.Content = append(call.Content, fantasy.ToolCallPart{
		ToolCallID: "call-2", ToolName: "bash", Input: `{"command":"GH_TOKEN=` + secret + ` gh pr list"}`,
	})
	prompt := fantasy.Prompt{call, fantasy.NewUserMessage("my token is " + secret)}

	ctx, run := tracer.StartRun(redact.WithEnabled(t.Context(), true), "session-1", "", "go")
	streamAll(t, ctx, newTracingModel(&recordedModel{}, "claude-test"), fantasy.Call{Prompt: prompt})
	run.End(ctx, "", nil, false)

	attrs := promptAttrs(stepSpans(rec)[0])
	require.Contains(t, attrs["llm.input_messages.1.message.content"], "my token is ")
	for k, v := range attrs {
		require.NotContains(t, v, secret, k)
	}
}

// One huge message is cut, on a character boundary, with a note of its size.
func TestTracingModelCapsAMessage(t *testing.T) {
	tracer, rec := testTracing(t)
	const limit = 60 * 1024
	huge := "x" + strings.Repeat("é", limit)

	ctx, run := tracer.StartRun(t.Context(), "session-1", "", "go")
	streamAll(t, ctx, newTracingModel(&recordedModel{}, "claude-test"), fantasy.Call{
		Prompt: fantasy.Prompt{fantasy.NewUserMessage(huge)},
	})
	run.End(ctx, "", nil, false)

	got := spanAttr(t, stepSpans(rec)[0], "llm.input_messages.0.message.content")
	require.True(t, utf8.ValidString(got), "no character is cut in half")
	require.True(t, strings.HasPrefix(huge, got[:limit-1]))
	require.True(t, strings.HasSuffix(got, fmt.Sprintf("[truncated: %d of %d bytes]", limit-1, len(huge))), got[len(got)-60:])
}

// A secret that straddles the cut is hidden, not left half visible: text is
// redacted before it is cut.
func TestTracingModelRedactsBeforeItCuts(t *testing.T) {
	tracer, rec := testTracing(t)
	secret := "ghp_" + strings.Repeat("aB3dE6", 6)
	text := strings.Repeat("x", 60*1024-11) + " " + secret + " " + strings.Repeat("y", 4096)

	ctx, run := tracer.StartRun(redact.WithEnabled(t.Context(), true), "session-1", "", "go")
	streamAll(t, ctx, newTracingModel(&recordedModel{}, "claude-test"), fantasy.Call{
		Prompt: fantasy.Prompt{fantasy.NewUserMessage(text)},
	})
	run.End(ctx, "", nil, false)

	require.NotContains(t, spanAttr(t, stepSpans(rec)[0], "llm.input_messages.0.message.content"), secret[:8])
}

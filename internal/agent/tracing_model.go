package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/tracing"
)

// tracingModel gives each request to the model a span, with the text it
// replied, the tokens it used and the error that ended it. The request also
// carries the span's trace context, so a gateway in front of the model can
// tie what it spent to the step. It does nothing while tracing is off.
//
// Only Stream is traced. A Generate call, such as the one the cache warmer
// makes, is not wrapped: it is a warm-up rather than a step of the run.
type tracingModel struct {
	fantasy.LanguageModel
	// id is the model the provider was asked for, as the user names it.
	id string
}

func newTracingModel(m fantasy.LanguageModel, id string) fantasy.LanguageModel {
	if m == nil {
		return nil
	}
	return tracingModel{LanguageModel: m, id: id}
}

// Stream implements [fantasy.LanguageModel].
func (m tracingModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	// Not in a run, as when a session is titled: nothing to be a step of.
	tracer := tracing.FromRun(ctx)
	if !tracer.Enabled() {
		return m.LanguageModel.Stream(ctx, call)
	}
	ctx, step := tracer.StartStep(ctx, m.id, tracedPrompt(call.Prompt))
	call.Headers = tracing.Inject(ctx, call.Headers)
	inner, err := m.LanguageModel.Stream(ctx, call)
	if err != nil {
		step.End(ctx, "", err)
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		var text strings.Builder
		var usage fantasy.Usage
		var streamErr error
		var responseID string
		var finishMeta fantasy.ProviderMetadata
		inner(func(part fantasy.StreamPart) bool {
			switch part.Type {
			case fantasy.StreamPartTypeTextDelta:
				text.WriteString(part.Delta)
			case fantasy.StreamPartTypeFinish:
				usage = part.Usage
				finishMeta = part.ProviderMetadata
			case fantasy.StreamPartTypeError:
				streamErr = part.Error
			}
			// The OpenAI provider carries the completion id on source parts.
			if part.Type == fantasy.StreamPartTypeSource && part.ID != "" {
				responseID = part.ID
			}
			return yield(part)
		})
		// The metadata the finish part carries wins: the stream usage
		// function records the completion id there on every chat completions
		// response.
		if id := responseIDFromMetadata(finishMeta); id != "" {
			responseID = id
		}
		step.SetResponseID(responseID)
		step.SetUsage(tracing.Usage{
			InputTokens:         usage.InputTokens,
			OutputTokens:        usage.OutputTokens,
			TotalTokens:         usage.TotalTokens,
			ReasoningTokens:     usage.ReasoningTokens,
			CacheCreationTokens: usage.CacheCreationTokens,
			CacheReadTokens:     usage.CacheReadTokens,
		})
		step.End(ctx, text.String(), streamErr)
	}, nil
}

// tracedPrompt is the part of a request's prompt its step's span records: the
// messages from the model's last reply on, and the system messages before
// them. The rest was new to an earlier step, whose span already has it.
func tracedPrompt(prompt fantasy.Prompt) tracing.Prompt {
	start := 0
	for i, msg := range slices.Backward(prompt) {
		if msg.Role == fantasy.MessageRoleAssistant {
			start = i
			break
		}
	}
	out := tracing.Prompt{Total: len(prompt)}
	for _, msg := range prompt[:start] {
		if msg.Role == fantasy.MessageRoleSystem {
			out.System = append(out.System, tracedMessage(msg))
		}
	}
	for _, msg := range prompt[start:] {
		out.New = append(out.New, tracedMessage(msg))
	}
	return out
}

// tracedMessage is a message with its content parts joined and its tool calls
// listed.
func tracedMessage(msg fantasy.Message) tracing.Message {
	out := tracing.Message{Role: string(msg.Role), Content: messageText(msg.Content)}
	for _, part := range msg.Content {
		if tc, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part); ok {
			out.ToolCalls = append(out.ToolCalls, tracing.ToolCall{
				ID:        tc.ToolCallID,
				Name:      tc.ToolName,
				Arguments: tc.Input,
			})
		}
	}
	return out
}

// messageText joins the text of a message's content parts: text and reasoning
// parts contribute their text, a file part its name, and a tool result its
// output.
func messageText(parts []fantasy.MessagePart) string {
	var out strings.Builder
	for _, part := range parts {
		if text, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok {
			out.WriteString(text.Text)
			continue
		}
		if reasoning, ok := fantasy.AsMessagePart[fantasy.ReasoningPart](part); ok {
			if out.Len() > 0 {
				out.WriteString("\n\n")
			}
			out.WriteString(reasoning.Text)
			continue
		}
		if file, ok := fantasy.AsMessagePart[fantasy.FilePart](part); ok {
			if out.Len() > 0 {
				out.WriteString("\n\n")
			}
			fmt.Fprintf(&out, "[file: %s]", file.Filename)
			continue
		}
		if result, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part); ok {
			if out.Len() > 0 {
				out.WriteString("\n\n")
			}
			out.WriteString(toolResultText(result))
		}
	}
	return out.String()
}

// toolResultText renders a tool result's output as text.
func toolResultText(result fantasy.ToolResultPart) string {
	if text, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](result.Output); ok {
		return text.Text
	}
	if media, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](result.Output); ok {
		if media.Text != "" {
			return media.Text
		}
		return fmt.Sprintf("[media: %s]", media.MediaType)
	}
	if errOut, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](result.Output); ok {
		return fmt.Sprintf("[tool error: %v]", errOut.Error)
	}
	return ""
}

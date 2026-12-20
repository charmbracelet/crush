package agent

import (
	"fmt"

	"charm.land/fantasy/v2"
)

func usageIsZero(usage fantasy.Usage) bool {
	return usage.IsZero()
}

func fallbackStepUsage(messages []fantasy.Message, step StepResult) (fantasy.Usage, bool) {
	if !usageIsZero(step.Response.Usage) {
		return step.Response.Usage, false
	}

	inputTokens := estimateMessageTokens(messages)
	outputTokens := estimateStepCompletionTokens(step)
	if inputTokens == 0 && outputTokens == 0 {
		return fantasy.Usage{}, false
	}

	return fantasy.Usage{
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
	}, true
}

// cloneFantasyMessages deep-copies messages, parts included, through
// Request.Clone so callers can edit them without touching the original.
func cloneFantasyMessages(messages []fantasy.Message) []fantasy.Message {
	if messages == nil {
		return nil
	}
	return (&fantasy.Request{Messages: messages}).Clone().Messages
}

func estimateMessageTokens(messages []fantasy.Message) int64 {
	var tokens int64
	for _, msg := range messages {
		tokens += approxTokenCount(msg.Role.String())
		for _, part := range msg.Parts {
			tokens += estimatePartTokens(part)
		}
	}
	return tokens
}

func estimateStepCompletionTokens(step StepResult) int64 {
	var tokens int64
	for _, part := range step.Response.Message.Parts {
		tokens += estimatePartTokens(part)
	}
	return tokens
}

func estimatePartTokens(part fantasy.Part) int64 {
	switch part.Kind {
	case fantasy.PartText:
		return approxTokenCount(part.Text)
	case fantasy.PartReasoning:
		if part.Reasoning != nil {
			return approxTokenCount(part.Reasoning.Text)
		}
	case fantasy.PartFile:
		if part.File != nil {
			return estimateMediaTokens(part.File.MediaType, part.File.Name, len(part.File.Data))
		}
	case fantasy.PartToolCall:
		if part.ToolCall != nil {
			return approxTokenCount(part.ToolCall.Name) + approxTokenCount(string(part.ToolCall.Input))
		}
	case fantasy.PartToolResult:
		if part.ToolResult != nil {
			tokens := approxTokenCount(part.ToolResult.CallID) + approxTokenCount(part.ToolResult.Name)
			for _, rp := range part.ToolResult.Parts {
				tokens += estimatePartTokens(rp)
			}
			return tokens
		}
	case fantasy.PartProvider:
		if part.Provider != nil {
			return approxTokenCount(part.Provider.Type) + approxTokenCount(string(part.Provider.Data))
		}
	}
	return 0
}

func estimateMediaTokens(mediaType, text string, dataBytes int) int64 {
	if dataBytes == 0 {
		return approxTokenCount(mediaType) + approxTokenCount(text)
	}
	return approxTokenCount(fmt.Sprintf("%s %s %d bytes", mediaType, text, dataBytes))
}

func approxTokenCount(s string) int64 {
	if s == "" {
		return 0
	}
	return int64((len(s) + 3) / 4)
}

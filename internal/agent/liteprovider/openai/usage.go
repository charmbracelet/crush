//go:build liteprovider

package openai

import (
	"fmt"

	"charm.land/fantasy"
)

// FoldDisjointReasoning keeps output tokens all-inclusive. OpenAI reports
// reasoning as a subset of completion tokens, but some OpenAI-shaped gateways
// report it disjointly. Reasoning exceeding output can only happen in the
// disjoint shape, so folding it in is always safe, and total follows output.
func FoldDisjointReasoning(output, reasoning, total int64) (int64, int64) {
	if reasoning > output {
		return output + reasoning, total + reasoning
	}
	return output, total
}

// DefaultMapFinishReasonFunc is the default mapping from a chat-completions
// finish reason to a fantasy finish reason.
func DefaultMapFinishReasonFunc(finishReason string) fantasy.FinishReason {
	switch finishReason {
	case "stop":
		return fantasy.FinishReasonStop
	case "length":
		return fantasy.FinishReasonLength
	case "content_filter":
		return fantasy.FinishReasonContentFilter
	case "function_call", "tool_calls":
		return fantasy.FinishReasonToolCalls
	case "insufficient_system_resource":
		// DeepSeek-family upstreams report this when the request could not be
		// served; treat partial output like a truncation, never a completed
		// turn.
		return fantasy.FinishReasonError
	default:
		return fantasy.FinishReasonUnknown
	}
}

// AbnormalFinishWarning returns a warning for a finish reason that means the
// turn cannot be trusted as complete.
func AbnormalFinishWarning(rawFinishReason string, mappedFinishReason fantasy.FinishReason) *fantasy.CallWarning {
	if rawFinishReason == "" {
		return nil
	}
	var message string
	switch mappedFinishReason {
	case fantasy.FinishReasonLength:
		message = fmt.Sprintf("the turn ended abnormally (finish_reason %q): the model hit the token limit; the response may be truncated", rawFinishReason)
	case fantasy.FinishReasonContentFilter:
		message = fmt.Sprintf("the turn ended abnormally (finish_reason %q): a content filter stopped the model; the response may be incomplete", rawFinishReason)
	case fantasy.FinishReasonError:
		message = fmt.Sprintf("the turn ended abnormally (finish_reason %q): the provider reported an error; the response may be truncated", rawFinishReason)
	case fantasy.FinishReasonUnknown:
		message = fmt.Sprintf("the turn ended with an unrecognized finish reason %q; the response may be truncated", rawFinishReason)
	default:
		return nil
	}
	return &fantasy.CallWarning{
		Type:            fantasy.CallWarningTypeOther,
		Message:         message,
		RawFinishReason: rawFinishReason,
	}
}

// chatUsageToFantasy maps a chat usage object to fantasy usage and provider
// metadata.
func chatUsageToFantasy(usage *chatUsage, logprobs []TokenLogprob) (fantasy.Usage, *ProviderMetadata) {
	metadata := &ProviderMetadata{Logprobs: logprobs}
	if usage == nil {
		return fantasy.Usage{}, metadata
	}
	inputTokens := max(usage.PromptTokens-usage.PromptTokensDetails.CachedTokens, 0)
	outputTokens, totalTokens := FoldDisjointReasoning(
		usage.CompletionTokens,
		usage.CompletionTokensDetails.ReasoningTokens,
		usage.TotalTokens,
	)
	if usage.CompletionTokensDetails.AcceptedPredictionTokens > 0 {
		metadata.AcceptedPredictionTokens = usage.CompletionTokensDetails.AcceptedPredictionTokens
	}
	if usage.CompletionTokensDetails.RejectedPredictionTokens > 0 {
		metadata.RejectedPredictionTokens = usage.CompletionTokensDetails.RejectedPredictionTokens
	}
	metadata.ExtraFields = usage.ExtraFields
	return fantasy.Usage{
		InputTokens:     inputTokens,
		OutputTokens:    outputTokens,
		TotalTokens:     totalTokens,
		ReasoningTokens: usage.CompletionTokensDetails.ReasoningTokens,
		CacheReadTokens: usage.PromptTokensDetails.CachedTokens,
	}, metadata
}

// responsesUsage maps a responses usage object to fantasy usage.
func responsesUsage(resp responsesResponse) fantasy.Usage {
	inputTokens := max(resp.Usage.InputTokens-resp.Usage.InputTokensDetails.CachedTokens, 0)
	outputTokens, totalTokens := FoldDisjointReasoning(
		resp.Usage.OutputTokens,
		resp.Usage.OutputTokensDetails.ReasoningTokens,
		resp.Usage.InputTokens+resp.Usage.OutputTokens,
	)
	usage := fantasy.Usage{
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
		TotalTokens:  totalTokens,
	}
	if resp.Usage.OutputTokensDetails.ReasoningTokens != 0 {
		usage.ReasoningTokens = resp.Usage.OutputTokensDetails.ReasoningTokens
	}
	if resp.Usage.InputTokensDetails.CachedTokens != 0 {
		usage.CacheReadTokens = resp.Usage.InputTokensDetails.CachedTokens
	}
	return usage
}

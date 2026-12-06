//go:build liteprovider

package anthropic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"charm.land/fantasy"
)

type apiUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
}

func (u apiUsage) toFantasy() fantasy.Usage {
	return fantasy.Usage{
		InputTokens:         u.InputTokens,
		OutputTokens:        u.OutputTokens,
		TotalTokens:         u.InputTokens + u.OutputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens,
		CacheCreationTokens: u.CacheCreationInputTokens,
		CacheReadTokens:     u.CacheReadInputTokens,
	}
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Signature string          `json:"signature"`
	Data      string          `json:"data"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
}

type messagesResponse struct {
	ID         string         `json:"id"`
	Content    []contentBlock `json:"content"`
	StopReason string         `json:"stop_reason"`
	Usage      apiUsage       `json:"usage"`
}

func mapFinishReason(finishReason string) fantasy.FinishReason {
	switch finishReason {
	case "end_turn", "pause_turn", "stop_sequence":
		return fantasy.FinishReasonStop
	case "max_tokens", "model_context_window_exceeded":
		return fantasy.FinishReasonLength
	case "tool_use":
		return fantasy.FinishReasonToolCalls
	case "refusal", "content_filtered", "guardrail_intervened":
		return fantasy.FinishReasonContentFilter
	default:
		return fantasy.FinishReasonUnknown
	}
}

// Generate implements fantasy.LanguageModel.
func (a languageModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	params, warnings, err := a.prepareParams(call)
	if err != nil {
		return nil, err
	}

	resp, err := a.send(ctx, call, params, false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}
	var decoded messagesResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, fmt.Errorf("decode response body: %w", err)
	}

	var content []fantasy.Content
	for _, block := range decoded.Content {
		switch block.Type {
		case "text":
			content = append(content, fantasy.TextContent{Text: block.Text})
		case "thinking":
			content = append(content, fantasy.ReasoningContent{
				Text: block.Thinking,
				ProviderMetadata: fantasy.ProviderMetadata{
					Name: &ReasoningOptionMetadata{Signature: block.Signature},
				},
			})
		case "redacted_thinking":
			content = append(content, fantasy.ReasoningContent{
				ProviderMetadata: fantasy.ProviderMetadata{
					Name: &ReasoningOptionMetadata{RedactedData: block.Data},
				},
			})
		case "tool_use":
			input := string(block.Input)
			if input == "" {
				input = "{}"
			}
			content = append(content, fantasy.ToolCallContent{
				ToolCallID:       block.ID,
				ToolName:         block.Name,
				Input:            input,
				ProviderExecuted: false,
			})
		case "server_tool_use":
			input := string(block.Input)
			if input == "" {
				input = "{}"
			}
			content = append(content, fantasy.ToolCallContent{
				ToolCallID:       block.ID,
				ToolName:         block.Name,
				Input:            input,
				ProviderExecuted: true,
			})
		}
	}

	return &fantasy.Response{
		Content:          content,
		Usage:            decoded.Usage.toFantasy(),
		FinishReason:     mapFinishReason(decoded.StopReason),
		ProviderMetadata: fantasy.ProviderMetadata{},
		Warnings:         warnings,
	}, nil
}

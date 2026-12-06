//go:build liteprovider

package openaicompat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/openai"
)

const (
	reasoningStartedCtx = "reasoning_started"
	reasoningEndedCtx   = "reasoning_ended"
)

// PromptMessage is a single chat completion message. Extra fields are merged
// into the marshaled JSON object.
type PromptMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content,omitempty"`
	Name       string         `json:"name,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall     `json:"tool_calls,omitempty"`
	Extra      map[string]any `json:"-"`
}

// MarshalJSON merges Extra into the message object.
func (m PromptMessage) MarshalJSON() ([]byte, error) {
	type plain PromptMessage
	base, err := json.Marshal(plain(m))
	if err != nil {
		return nil, err
	}
	if len(m.Extra) == 0 {
		return base, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(base, &object); err != nil {
		return nil, err
	}
	for key, value := range m.Extra {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		object[key] = raw
	}
	return json.Marshal(object)
}

// ToolCall is a chat completion tool call.
type ToolCall struct {
	Index    *int64       `json:"index,omitempty"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function ToolFunction `json:"function"`
}

// ToolFunction is the function payload of a tool call.
type ToolFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

// Message is a chat completion response message.
type Message struct {
	Role             string     `json:"role"`
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content"`
	Reasoning        string     `json:"reasoning"`
	ToolCalls        []ToolCall `json:"tool_calls"`
}

// Delta is a streaming chat completion delta.
type Delta struct {
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content"`
	Reasoning        string     `json:"reasoning"`
	ToolCalls        []ToolCall `json:"tool_calls"`
}

// Choice is a single chat completion choice.
type Choice struct {
	Index        int             `json:"index"`
	Message      Message         `json:"message"`
	Delta        Delta           `json:"delta"`
	FinishReason string          `json:"finish_reason"`
	Raw          json.RawMessage `json:"-"`
}

// Chunk is a streaming chat completion chunk.
type Chunk struct {
	ID       string                     `json:"id"`
	Choices  []Choice                   `json:"choices"`
	Usage    *Usage                     `json:"usage,omitempty"`
	Provider string                     `json:"-"`
	Raw      map[string]json.RawMessage `json:"-"`
}

// Usage is the token usage of a chat completion.
type Usage struct {
	PromptTokens            int64                      `json:"prompt_tokens"`
	CompletionTokens        int64                      `json:"completion_tokens"`
	TotalTokens             int64                      `json:"total_tokens"`
	PromptTokensDetails     PromptTokensDetails        `json:"prompt_tokens_details"`
	CompletionTokensDetails CompletionTokensDetails    `json:"completion_tokens_details"`
	ExtraFields             map[string]json.RawMessage `json:"-"`
}

// PromptTokensDetails holds prompt token breakdowns.
type PromptTokensDetails struct {
	CachedTokens int64 `json:"cached_tokens"`
}

// CompletionTokensDetails holds completion token breakdowns.
type CompletionTokensDetails struct {
	ReasoningTokens          int64 `json:"reasoning_tokens"`
	AcceptedPredictionTokens int64 `json:"accepted_prediction_tokens"`
	RejectedPredictionTokens int64 `json:"rejected_prediction_tokens"`
}

// UnmarshalJSON captures non-standard usage fields.
func (u *Usage) UnmarshalJSON(data []byte) error {
	type plain Usage
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err == nil {
		for _, key := range []string{
			"prompt_tokens",
			"completion_tokens",
			"total_tokens",
			"prompt_tokens_details",
			"completion_tokens_details",
		} {
			delete(all, key)
		}
		if len(all) > 0 {
			p.ExtraFields = all
		}
	}
	*u = Usage(p)
	return nil
}

// PrepareCallFunc prepares the call request body.
type PrepareCallFunc func(model fantasy.LanguageModel, params map[string]any, call fantasy.Call) ([]fantasy.CallWarning, error)

// StreamExtraFunc handles extra streaming functionality.
type StreamExtraFunc func(chunk Chunk, yield func(fantasy.StreamPart) bool, ctx map[string]any) (map[string]any, bool)

// ExtraContentFunc adds extra content to a non-streaming response.
type ExtraContentFunc func(choice Choice) []fantasy.Content

// ToPromptFunc converts a fantasy prompt to chat completion messages.
type ToPromptFunc func(prompt fantasy.Prompt, provider, model string) ([]PromptMessage, []fantasy.CallWarning)

// UsageFunc converts a non-streaming usage object into fantasy usage and
// provider metadata.
type UsageFunc func(chunk Chunk) (fantasy.Usage, fantasy.ProviderOptionsData)

// StreamUsageFunc converts a streaming usage chunk into fantasy usage and
// provider metadata.
type StreamUsageFunc func(chunk Chunk, ctx map[string]any, metadata fantasy.ProviderMetadata) (fantasy.Usage, fantasy.ProviderMetadata)

// CacheControlFunc returns a cache-control type for provider options, or the
// empty string when none applies.
type CacheControlFunc func(providerOptions fantasy.ProviderOptions) string

// DefaultPrepareCallFunc applies the standard OpenAI-compatible provider
// options to the request body.
func DefaultPrepareCallFunc(model fantasy.LanguageModel, params map[string]any, call fantasy.Call) ([]fantasy.CallWarning, error) {
	providerOptions := &ProviderOptions{}
	if v, ok := call.ProviderOptions[model.Provider()]; ok {
		providerOptions, ok = v.(*ProviderOptions)
		if !ok {
			return nil, &fantasy.Error{Title: "invalid argument", Message: "openai-compat provider options should be *openaicompat.ProviderOptions"}
		}
	}

	if providerOptions.ReasoningEffort != nil {
		switch *providerOptions.ReasoningEffort {
		case openai.ReasoningEffortNone,
			openai.ReasoningEffortMinimal,
			openai.ReasoningEffortLow,
			openai.ReasoningEffortMedium,
			openai.ReasoningEffortHigh,
			openai.ReasoningEffortXHigh,
			openai.ReasoningEffortMax:
			params["reasoning_effort"] = string(*providerOptions.ReasoningEffort)
		default:
			return nil, fmt.Errorf("reasoning model `%s` not supported", *providerOptions.ReasoningEffort)
		}
	}
	if providerOptions.User != nil {
		params["user"] = *providerOptions.User
	}
	if len(providerOptions.ExtraBody) > 0 {
		mergeMap(params, providerOptions.ExtraBody)
	}
	return nil, nil
}

// MessageJSON returns the raw message object of a non-streaming choice.
func (c Choice) MessageJSON() json.RawMessage {
	return nestedRaw(c.Raw, "message")
}

// DeltaJSON returns the raw delta object of a streaming choice.
func (c Choice) DeltaJSON() json.RawMessage {
	return nestedRaw(c.Raw, "delta")
}

func nestedRaw(raw json.RawMessage, key string) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return raw
	}
	if value, ok := object[key]; ok {
		return value
	}
	return raw
}

func reasoningPayload(choice Choice) (ReasoningData, bool, error) {
	payload := choice.DeltaJSON()
	if len(payload) == 0 || bytes.Equal(payload, choice.Raw) {
		payload = choice.MessageJSON()
	}
	var data ReasoningData
	if err := json.Unmarshal(payload, &data); err != nil {
		return data, false, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return data, false, err
	}
	return data, hasReasoningField(fields), nil
}

// DefaultExtraContentFunc extracts reasoning_content from a response message.
func DefaultExtraContentFunc(choice Choice) []fantasy.Content {
	var content []fantasy.Content
	data, hasField, err := reasoningPayload(choice)
	if err != nil {
		return content
	}
	if hasField {
		content = append(content, fantasy.ReasoningContent{
			Text: data.GetReasoningContent(),
		})
	}
	return content
}

// DefaultStreamExtraFunc emits reasoning start/delta/end parts.
func DefaultStreamExtraFunc(chunk Chunk, yield func(fantasy.StreamPart) bool, ctx map[string]any) (map[string]any, bool) {
	if len(chunk.Choices) == 0 {
		return ctx, true
	}

	for _, choice := range chunk.Choices {
		inx := choice.Index
		startedKey := fmt.Sprintf("%s:%d", reasoningStartedCtx, inx)
		endedKey := fmt.Sprintf("%s:%d", reasoningEndedCtx, inx)
		reasoningStarted := ctxBool(ctx, startedKey)
		reasoningEnded := ctxBool(ctx, endedKey)

		var fields map[string]json.RawMessage
		payload := choice.DeltaJSON()
		if len(payload) == 0 || bytes.Equal(payload, choice.Raw) {
			payload = choice.MessageJSON()
		}
		_ = json.Unmarshal(payload, &fields)
		var reasoningData ReasoningData
		_ = json.Unmarshal(payload, &reasoningData)

		rc := reasoningData.GetReasoningContent()
		hasField := hasReasoningField(fields)
		boundary := choice.Delta.Content != "" || len(choice.Delta.ToolCalls) > 0 || choice.FinishReason != ""

		if rc != "" || (hasField && !boundary && !reasoningEnded) {
			if !reasoningStarted {
				reasoningStarted = true
				ctx[startedKey] = true
				if !yield(fantasy.StreamPart{
					Type: fantasy.StreamPartTypeReasoningStart,
					ID:   fmt.Sprintf("%d", inx),
				}) {
					return ctx, false
				}
			}
			if rc != "" {
				if !yield(fantasy.StreamPart{
					Type:  fantasy.StreamPartTypeReasoningDelta,
					ID:    fmt.Sprintf("%d", inx),
					Delta: rc,
				}) {
					return ctx, false
				}
			}
		}
		if reasoningStarted && boundary {
			ctx[startedKey] = false
			ctx[endedKey] = true
			if !yield(fantasy.StreamPart{
				Type: fantasy.StreamPartTypeReasoningEnd,
				ID:   fmt.Sprintf("%d", inx),
			}) {
				return ctx, false
			}
		}
	}
	return ctx, true
}

// DefaultToPromptFunc converts a fantasy prompt to chat completion messages.
func DefaultToPromptFunc(prompt fantasy.Prompt, _, _ string) ([]PromptMessage, []fantasy.CallWarning) {
	return BuildMessages(prompt, nil)
}

// BuildMessages converts a fantasy prompt to chat completion messages,
// applying cache_control through the optional cache function.
func BuildMessages(prompt fantasy.Prompt, cacheControl CacheControlFunc) ([]PromptMessage, []fantasy.CallWarning) {
	var messages []PromptMessage
	var warnings []fantasy.CallWarning

	for _, msg := range prompt {
		switch msg.Role {
		case fantasy.MessageRoleSystem:
			var parts []string
			extra := map[string]any{}
			for _, c := range msg.Content {
				if c.GetType() != fantasy.ContentTypeText {
					warnings = append(warnings, fantasy.CallWarning{
						Type:    fantasy.CallWarningTypeOther,
						Message: "system prompt can only have text content",
					})
					continue
				}
				textPart, ok := fantasy.AsContentType[fantasy.TextPart](c)
				if !ok {
					warnings = append(warnings, fantasy.CallWarning{
						Type:    fantasy.CallWarningTypeOther,
						Message: "system prompt text part does not have the right type",
					})
					continue
				}
				if strings.TrimSpace(textPart.Text) == "" {
					continue
				}
				parts = append(parts, textPart.Text)
				if cacheControl != nil {
					if cacheType := cacheControl(textPart.ProviderOptions); cacheType != "" {
						extra["cache_control"] = map[string]string{"type": cacheType}
					}
				}
			}
			if len(parts) == 0 {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "system prompt has no text parts",
				})
				continue
			}
			message := PromptMessage{Role: "system", Content: strings.Join(parts, "\n"), Extra: extra}
			if cacheControl != nil && len(extra) == 0 {
				if cacheType := cacheControl(msg.ProviderOptions); cacheType != "" {
					message.Extra = map[string]any{"cache_control": map[string]string{"type": cacheType}}
				}
			}
			messages = append(messages, message)

		case fantasy.MessageRoleUser:
			message, messageWarnings := userMessage(msg, cacheControl)
			warnings = append(warnings, messageWarnings...)
			if message != nil {
				messages = append(messages, *message)
			}

		case fantasy.MessageRoleAssistant:
			message, messageWarnings := assistantMessage(msg, cacheControl)
			warnings = append(warnings, messageWarnings...)
			if message != nil {
				messages = append(messages, *message)
			}

		case fantasy.MessageRoleTool:
			messages = append(messages, toolMessages(msg, cacheControl, warnings)...)
		}
	}
	return messages, warnings
}

func userMessage(msg fantasy.Message, cacheControl CacheControlFunc) (*PromptMessage, []fantasy.CallWarning) {
	var warnings []fantasy.CallWarning
	simple := len(msg.Content) == 1 && msg.Content[0].GetType() == fantasy.ContentTypeText && !hasContentExtraFields(msg.Content[0].Options(), msg.ProviderOptions)
	if simple {
		textPart, ok := fantasy.AsContentType[fantasy.TextPart](msg.Content[0])
		if !ok {
			return nil, []fantasy.CallWarning{{
				Type:    fantasy.CallWarningTypeOther,
				Message: "user message text part does not have the right type",
			}}
		}
		extra := map[string]any{}
		if cacheControl != nil {
			if cacheType := cacheControl(msg.ProviderOptions); cacheType != "" {
				extra["cache_control"] = map[string]string{"type": cacheType}
			}
		}
		return &PromptMessage{Role: "user", Content: textPart.Text, Extra: extra}, warnings
	}

	var content []map[string]any
	for i, c := range msg.Content {
		last := i == len(msg.Content)-1
		cacheType := ""
		if cacheControl != nil {
			cacheType = cacheControl(c.Options())
			if cacheType == "" && last {
				cacheType = cacheControl(msg.ProviderOptions)
			}
		}
		switch c.GetType() {
		case fantasy.ContentTypeText:
			textPart, ok := fantasy.AsContentType[fantasy.TextPart](c)
			if !ok {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "user message text part does not have the right type",
				})
				continue
			}
			part := map[string]any{"type": "text", "text": textPart.Text}
			if fields := getContentExtraFields(textPart.ProviderOptions); len(fields) > 0 {
				for k, v := range fields {
					part[k] = v
				}
			}
			if cacheType != "" {
				part["cache_control"] = map[string]string{"type": cacheType}
			}
			content = append(content, part)
		case fantasy.ContentTypeFile:
			filePart, ok := fantasy.AsContentType[fantasy.FilePart](c)
			if !ok {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "user message file part does not have the right type",
				})
				continue
			}
			part, partWarning := fileContentPart(filePart)
			if partWarning != nil {
				warnings = append(warnings, *partWarning)
				continue
			}
			if cacheType != "" {
				part["cache_control"] = map[string]string{"type": cacheType}
			}
			content = append(content, part)
		}
	}
	if len(content) == 0 {
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeOther,
			Message: "dropping empty user message (contains neither user-facing content nor tool results)",
		})
		return nil, warnings
	}
	return &PromptMessage{Role: "user", Content: content}, warnings
}

func fileContentPart(filePart fantasy.FilePart) (map[string]any, *fantasy.CallWarning) {
	encoded := base64Encode(filePart.Data)
	switch {
	case strings.HasPrefix(filePart.MediaType, "text/"):
		return map[string]any{
			"type": "file",
			"file": map[string]any{"file_data": encoded},
		}, nil
	case strings.HasPrefix(filePart.MediaType, "image/"):
		imageURL := map[string]any{"url": "data:" + filePart.MediaType + ";base64," + encoded}
		if providerOptions, ok := filePart.ProviderOptions[openai.Name]; ok {
			if detail, ok := providerOptions.(*openai.ProviderFileOptions); ok && detail.ImageDetail != "" {
				imageURL["detail"] = detail.ImageDetail
			}
		}
		return map[string]any{"type": "image_url", "image_url": imageURL}, nil
	case filePart.MediaType == "audio/wav":
		return map[string]any{
			"type":        "input_audio",
			"input_audio": map[string]any{"data": encoded, "format": "wav"},
		}, nil
	case filePart.MediaType == "audio/mpeg" || filePart.MediaType == "audio/mp3":
		return map[string]any{
			"type":        "input_audio",
			"input_audio": map[string]any{"data": encoded, "format": "mp3"},
		}, nil
	case filePart.MediaType == "application/pdf":
		dataStr := string(filePart.Data)
		if strings.HasPrefix(dataStr, "file-") {
			return map[string]any{
				"type": "file",
				"file": map[string]any{"file_id": dataStr},
			}, nil
		}
		filename := filePart.Filename
		if filename == "" {
			filename = "part.pdf"
		}
		return map[string]any{
			"type": "file",
			"file": map[string]any{
				"filename":  filename,
				"file_data": "data:application/pdf;base64," + encoded,
			},
		}, nil
	default:
		return nil, &fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeOther,
			Message: fmt.Sprintf("file part media type %s not supported", filePart.MediaType),
		}
	}
}

func assistantMessage(msg fantasy.Message, cacheControl CacheControlFunc) (*PromptMessage, []fantasy.CallWarning) {
	var warnings []fantasy.CallWarning
	message := PromptMessage{Role: "assistant"}

	var reasoningTexts []string
	reasoningPresent := false
	var texts []string
	var contentParts []map[string]any
	contentExtra := false

	for i, c := range msg.Content {
		last := i == len(msg.Content)-1
		cacheType := ""
		if cacheControl != nil {
			cacheType = cacheControl(c.Options())
			if cacheType == "" && last {
				cacheType = cacheControl(msg.ProviderOptions)
			}
		}
		switch c.GetType() {
		case fantasy.ContentTypeText:
			textPart, ok := fantasy.AsContentType[fantasy.TextPart](c)
			if !ok {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "assistant message text part does not have the right type",
				})
				continue
			}
			part := map[string]any{"type": "text", "text": textPart.Text}
			if fields := getContentExtraFields(textPart.ProviderOptions); len(fields) > 0 {
				contentExtra = true
				for k, v := range fields {
					part[k] = v
				}
			}
			if cacheType != "" {
				contentExtra = true
				part["cache_control"] = map[string]string{"type": cacheType}
			}
			texts = append(texts, textPart.Text)
			contentParts = append(contentParts, part)
		case fantasy.ContentTypeReasoning:
			reasoningPart, ok := fantasy.AsContentType[fantasy.ReasoningPart](c)
			if !ok {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "assistant message reasoning part does not have the right type",
				})
				continue
			}
			reasoningTexts = append(reasoningTexts, reasoningPart.Text)
			reasoningPresent = true
		case fantasy.ContentTypeToolCall:
			toolCallPart, ok := fantasy.AsContentType[fantasy.ToolCallPart](c)
			if !ok {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "assistant message tool part does not have the right type",
				})
				continue
			}
			toolCall := ToolCall{
				ID:   toolCallPart.ToolCallID,
				Type: "function",
				Function: ToolFunction{
					Name:      toolCallPart.ToolName,
					Arguments: toolCallPart.Input,
				},
			}
			message.ToolCalls = append(message.ToolCalls, toolCall)
		}
	}

	switch {
	case len(contentParts) == 0:
	case contentExtra:
		message.Content = contentParts
	default:
		message.Content = strings.Join(texts, "\n")
	}
	if reasoningPresent {
		message.Extra = map[string]any{"reasoning_content": strings.Join(reasoningTexts, "\n")}
	}
	if len(message.ToolCalls) == 0 && message.Content == nil && !reasoningPresent {
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeOther,
			Message: "dropping empty assistant message (contains neither user-facing content nor tool calls)",
		})
		return nil, warnings
	}
	return &message, warnings
}

func toolMessages(msg fantasy.Message, cacheControl CacheControlFunc, warnings []fantasy.CallWarning) []PromptMessage {
	var messages []PromptMessage
	for i, c := range msg.Content {
		resultPart, ok := fantasy.AsContentType[fantasy.ToolResultPart](c)
		if !ok {
			continue
		}
		text := ""
		switch output := resultPart.Output.(type) {
		case fantasy.ToolResultOutputContentText:
			text = output.Text
		case fantasy.ToolResultOutputContentError:
			text = output.Error.Error()
		case fantasy.ToolResultOutputContentMedia:
			text = output.Text
		}
		message := PromptMessage{
			Role:       "tool",
			ToolCallID: resultPart.ToolCallID,
			Content:    text,
		}
		if cacheControl != nil {
			cacheType := cacheControl(c.Options())
			if cacheType == "" && i == len(msg.Content)-1 {
				cacheType = cacheControl(msg.ProviderOptions)
			}
			if cacheType != "" {
				message.Extra = map[string]any{"cache_control": map[string]string{"type": cacheType}}
			}
		}
		messages = append(messages, message)
	}
	return messages
}

func hasReasoningField(fields map[string]json.RawMessage) bool {
	for _, key := range []string{"reasoning_content", "reasoning"} {
		if v, ok := fields[key]; ok && !bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return true
		}
	}
	return false
}

func ctxBool(ctx map[string]any, key string) bool {
	v, ok := ctx[key]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	if !ok {
		return false
	}
	return b
}

func mergeMap(dst, src map[string]any) {
	for k, v := range src {
		dst[k] = v
	}
}

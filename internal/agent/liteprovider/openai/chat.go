//go:build liteprovider

package openai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sort"

	"charm.land/fantasy"
	"charm.land/fantasy/object"
	"charm.land/fantasy/schema"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/sse"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/transport"
)

type languageModel struct {
	provider   string
	modelID    string
	client     *transport.Client
	endpoint   string
	objectMode fantasy.ObjectMode
	headerFunc LanguageModelHeaderFunc
	extraBody  map[string]any
}

func newLanguageModel(
	modelID string,
	provider string,
	client *transport.Client,
	endpoint string,
	objectMode fantasy.ObjectMode,
	headerFunc LanguageModelHeaderFunc,
	extraBody map[string]any,
) languageModel {
	return languageModel{
		provider:   provider,
		modelID:    modelID,
		client:     client,
		endpoint:   endpoint,
		objectMode: objectMode,
		headerFunc: headerFunc,
		extraBody:  extraBody,
	}
}

// Model implements fantasy.LanguageModel.
func (o languageModel) Model() string {
	return o.modelID
}

// Provider implements fantasy.LanguageModel.
func (o languageModel) Provider() string {
	return o.provider
}

func (o languageModel) prepareParams(call fantasy.Call) (*chatRequest, []fantasy.CallWarning, error) {
	params := &chatRequest{}
	messages, warnings := toChatMessages(call.Prompt)
	params.Messages = messages

	if call.TopK != nil {
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeUnsupportedSetting,
			Setting: "top_k",
		})
	}
	if call.MaxOutputTokens != nil {
		params.MaxTokens = call.MaxOutputTokens
	}
	if call.Temperature != nil {
		params.Temperature = call.Temperature
	}
	if call.TopP != nil {
		params.TopP = call.TopP
	}
	if call.FrequencyPenalty != nil {
		params.FrequencyPenalty = call.FrequencyPenalty
	}
	if call.PresencePenalty != nil {
		params.PresencePenalty = call.PresencePenalty
	}

	if isReasoningModel(o.modelID) {
		if call.Temperature != nil {
			params.Temperature = nil
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "temperature",
				Details: "temperature is not supported for reasoning models",
			})
		}
		if call.TopP != nil {
			params.TopP = nil
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "TopP",
				Details: "TopP is not supported for reasoning models",
			})
		}
		if call.FrequencyPenalty != nil {
			params.FrequencyPenalty = nil
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "FrequencyPenalty",
				Details: "FrequencyPenalty is not supported for reasoning models",
			})
		}
		if call.PresencePenalty != nil {
			params.PresencePenalty = nil
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "PresencePenalty",
				Details: "PresencePenalty is not supported for reasoning models",
			})
		}
		if call.MaxOutputTokens != nil {
			if params.MaxCompletionTokens == nil {
				params.MaxCompletionTokens = call.MaxOutputTokens
			}
			params.MaxTokens = nil
		}
	}

	optionsWarnings, err := o.applyProviderOptions(params, call)
	if err != nil {
		return nil, nil, err
	}
	warnings = append(warnings, optionsWarnings...)

	params.Model = o.modelID

	if len(call.Tools) > 0 {
		tools, toolChoice, toolWarnings := toChatTools(call.Tools, call.ToolChoice)
		params.Tools = tools
		params.ToolChoice = toolChoice
		warnings = append(warnings, toolWarnings...)
	}
	return params, warnings, nil
}

func (o languageModel) applyProviderOptions(params *chatRequest, call fantasy.Call) ([]fantasy.CallWarning, error) {
	if call.ProviderOptions == nil {
		return nil, nil
	}
	var warnings []fantasy.CallWarning
	providerOptions := &ProviderOptions{}
	if v, ok := call.ProviderOptions[Name]; ok {
		typed, ok := v.(*ProviderOptions)
		if !ok {
			return nil, &fantasy.Error{Title: "invalid argument", Message: "openai provider options should be *openai.ProviderOptions"}
		}
		providerOptions = typed
	}

	if providerOptions.LogitBias != nil {
		params.LogitBias = providerOptions.LogitBias
	}
	if providerOptions.LogProbs != nil && providerOptions.TopLogProbs != nil {
		providerOptions.LogProbs = nil
	}
	params.Logprobs = providerOptions.LogProbs
	params.TopLogprobs = providerOptions.TopLogProbs
	params.User = providerOptions.User
	params.ParallelToolCalls = providerOptions.ParallelToolCalls
	if providerOptions.MaxCompletionTokens != nil {
		params.MaxCompletionTokens = providerOptions.MaxCompletionTokens
	}
	if providerOptions.TextVerbosity != nil {
		params.Verbosity = *providerOptions.TextVerbosity
	}
	if providerOptions.Prediction != nil {
		if content, ok := providerOptions.Prediction["content"]; ok {
			if contentStr, ok := content.(string); ok {
				params.Prediction = map[string]any{"content": contentStr}
			}
		}
	}
	params.Store = providerOptions.Store
	if providerOptions.Metadata != nil {
		metadata := make(map[string]string, len(providerOptions.Metadata))
		for k, v := range providerOptions.Metadata {
			if str, ok := v.(string); ok {
				metadata[k] = str
			}
		}
		params.Metadata = metadata
	}
	params.PromptCacheKey = providerOptions.PromptCacheKey
	params.SafetyIdentifier = providerOptions.SafetyIdentifier
	if providerOptions.ServiceTier != nil {
		params.ServiceTier = *providerOptions.ServiceTier
	}

	if providerOptions.ReasoningEffort != nil {
		switch *providerOptions.ReasoningEffort {
		case ReasoningEffortNone,
			ReasoningEffortMinimal,
			ReasoningEffortLow,
			ReasoningEffortMedium,
			ReasoningEffortHigh,
			ReasoningEffortXHigh,
			ReasoningEffortMax:
			params.ReasoningEffort = string(*providerOptions.ReasoningEffort)
		default:
			return nil, fmt.Errorf("reasoning model `%s` not supported", *providerOptions.ReasoningEffort)
		}
	}

	if isReasoningModel(o.modelID) {
		if providerOptions.LogitBias != nil {
			params.LogitBias = nil
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "LogitBias",
				Message: "LogitBias is not supported for reasoning models",
			})
		}
		if providerOptions.LogProbs != nil {
			params.Logprobs = nil
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "Logprobs",
				Message: "Logprobs is not supported for reasoning models",
			})
		}
		if providerOptions.TopLogProbs != nil {
			params.TopLogprobs = nil
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "TopLogprobs",
				Message: "TopLogprobs is not supported for reasoning models",
			})
		}
	}
	return warnings, nil
}

func (o languageModel) requestHeaders(call fantasy.Call) http.Header {
	headers := make(http.Header)
	if call.UserAgent != "" {
		headers.Set("User-Agent", call.UserAgent)
	}
	for k, v := range call.Headers {
		headers.Set(k, v)
	}
	return headers
}

func objectCallHeaders(call fantasy.ObjectCall) http.Header {
	headers := make(http.Header)
	if call.UserAgent != "" {
		headers.Set("User-Agent", call.UserAgent)
	}
	for k, v := range call.Headers {
		headers.Set(k, v)
	}
	return headers
}

func (o languageModel) do(ctx context.Context, body any, headers http.Header, extraBody map[string]any) (*http.Response, error) {
	return o.client.Do(ctx, &transport.Request{
		Method:    http.MethodPost,
		URL:       o.endpoint,
		Headers:   headers,
		Body:      body,
		ExtraBody: extraBody,
	})
}

func (o languageModel) applyHeaders(header http.Header, metadata *ProviderMetadata) *ProviderMetadata {
	if o.headerFunc == nil || header == nil {
		return metadata
	}
	if metadata == nil {
		metadata = &ProviderMetadata{}
	}
	o.headerFunc(header, metadata)
	return metadata
}

// Generate implements fantasy.LanguageModel.
func (o languageModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	params, warnings, err := o.prepareParams(call)
	if err != nil {
		return nil, err
	}

	resp, err := o.do(ctx, params, o.requestHeaders(call), o.extraBody)
	if err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	if resp.StatusCode >= 400 {
		return nil, transport.ErrorFromResponse(resp)
	}
	defer resp.Body.Close()

	var response chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	if len(response.Choices) == 0 {
		return nil, &fantasy.Error{Title: "no response", Message: "no response generated"}
	}

	choice := response.Choices[0]
	content := make([]fantasy.Content, 0, 2+len(choice.Message.ToolCalls)+len(choice.Message.Annotations))
	if choice.Message.ReasoningContent != "" {
		content = append(content, fantasy.ReasoningContent{Text: choice.Message.ReasoningContent})
	}
	if choice.Message.Content != "" {
		content = append(content, fantasy.TextContent{Text: choice.Message.Content})
	}

	finishReason := DefaultMapFinishReasonFunc(choice.FinishReason)
	hasToolCalls := len(choice.Message.ToolCalls) > 0
	suppressed := hasToolCalls &&
		(finishReason == fantasy.FinishReasonLength ||
			finishReason == fantasy.FinishReasonContentFilter ||
			finishReason == fantasy.FinishReasonError)
	if hasToolCalls && !suppressed {
		finishReason = fantasy.FinishReasonToolCalls
	}
	if suppressed {
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeOther,
			Message: "tool calls were returned but the turn ended abnormally (token limit, content filter, or provider error); arguments may be truncated",
		})
	} else {
		for _, tc := range choice.Message.ToolCalls {
			content = append(content, fantasy.ToolCallContent{
				ToolCallID: tc.ID,
				ToolName:   tc.Function.Name,
				Input:      tc.Function.Arguments,
			})
		}
	}
	for _, annotation := range choice.Message.Annotations {
		if annotation.Type == "url_citation" {
			content = append(content, fantasy.SourceContent{
				SourceType: fantasy.SourceTypeURL,
				ID:         sourceID(annotation.URLCitation.URL, annotation.URLCitation.Title),
				URL:        annotation.URLCitation.URL,
				Title:      annotation.URLCitation.Title,
			})
		}
	}

	var logprobs []TokenLogprob
	if choice.Logprobs != nil {
		logprobs = choice.Logprobs.Content
	}
	usage, metadata := chatUsageToFantasy(response.Usage, logprobs)
	metadata = o.applyHeaders(resp.Header, metadata)

	return &fantasy.Response{
		Content:      content,
		Usage:        usage,
		FinishReason: finishReason,
		ProviderMetadata: fantasy.ProviderMetadata{
			Name: metadata,
		},
		Warnings: warnings,
	}, nil
}

type streamTool struct {
	choice      int64
	index       int64
	id          string
	name        string
	arguments   string
	hasFinished bool
}

type streamToolKey struct {
	choice int64
	index  int64
}

// Stream implements fantasy.LanguageModel.
func (o languageModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	params, warnings, err := o.prepareParams(call)
	if err != nil {
		return nil, err
	}
	params.Stream = true
	params.StreamOptions = &chatStreamOptions{IncludeUsage: true}

	resp, err := o.do(ctx, params, o.requestHeaders(call), o.extraBody)
	if err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	if resp.StatusCode >= 400 {
		return nil, transport.ErrorFromResponse(resp)
	}

	return func(yield func(fantasy.StreamPart) bool) {
		defer resp.Body.Close()

		if len(warnings) > 0 {
			if !yield(fantasy.StreamPart{
				Type:     fantasy.StreamPartTypeWarnings,
				Warnings: warnings,
			}) {
				return
			}
		}

		var (
			isActiveText      bool
			isActiveReasoning bool
			finishReason      string
			usage             fantasy.Usage
			logprobs          []TokenLogprob
			toolCalls         = make(map[streamToolKey]*streamTool)
		)

		decoder := sse.NewDecoder(resp.Body)
		for {
			event, err := decoder.Next()
			if err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				yield(fantasy.StreamPart{
					Type:  fantasy.StreamPartTypeError,
					Error: fantasy.WrapTransportError(err),
				})
				return
			}

			data := bytes.TrimSpace(event.Data)
			if len(data) == 0 {
				continue
			}
			if string(data) == "[DONE]" {
				break
			}

			var chunk chatChunk
			if err := json.Unmarshal(data, &chunk); err != nil {
				continue
			}
			if chunk.Error != nil {
				yield(fantasy.StreamPart{
					Type:  fantasy.StreamPartTypeError,
					Error: chatStreamError(chunk.Error),
				})
				return
			}
			if event.Type == "error" {
				var raw chatErrorBody
				if err := json.Unmarshal(data, &raw); err == nil {
					yield(fantasy.StreamPart{
						Type:  fantasy.StreamPartTypeError,
						Error: chatStreamError(&raw),
					})
					return
				}
			}

			// Match the SDK: the usage func runs on every chunk, so a chunk
			// without usage resets it to zero and the last chunk wins.
			usage = fantasy.Usage{}
			if chunk.Usage != nil && chunk.Usage.TotalTokens != 0 {
				usage, _ = chatUsageToFantasy(chunk.Usage, nil)
			}

			for _, choice := range chunk.Choices {
				if choice.Logprobs != nil {
					logprobs = append(logprobs, choice.Logprobs.Content...)
				}
				if choice.FinishReason != "" {
					finishReason = choice.FinishReason
				}

				if choice.Delta.ReasoningContent != "" {
					if isActiveText {
						isActiveText = false
						if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "0"}) {
							return
						}
					}
					if !isActiveReasoning {
						isActiveReasoning = true
						if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningStart, ID: "0"}) {
							return
						}
					}
					if !yield(fantasy.StreamPart{
						Type:  fantasy.StreamPartTypeReasoningDelta,
						ID:    "0",
						Delta: choice.Delta.ReasoningContent,
					}) {
						return
					}
				}

				if choice.Delta.Content != "" {
					if isActiveReasoning {
						isActiveReasoning = false
						if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "0"}) {
							return
						}
					}
					if !isActiveText {
						isActiveText = true
						if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "0"}) {
							return
						}
					}
					if !yield(fantasy.StreamPart{
						Type:  fantasy.StreamPartTypeTextDelta,
						ID:    "0",
						Delta: choice.Delta.Content,
					}) {
						return
					}
				}

				if len(choice.Delta.ToolCalls) > 0 {
					if isActiveReasoning {
						isActiveReasoning = false
						if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "0"}) {
							return
						}
					}
					if isActiveText {
						isActiveText = false
						if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "0"}) {
							return
						}
					}

					for _, delta := range choice.Delta.ToolCalls {
						index := int64(0)
						if delta.Index != nil {
							index = *delta.Index
						}
						key := streamToolKey{choice: choice.Index, index: index}
						if existing, ok := toolCalls[key]; ok {
							if delta.Function.Arguments != "" {
								existing.arguments += delta.Function.Arguments
								if !yield(fantasy.StreamPart{
									Type:  fantasy.StreamPartTypeToolInputDelta,
									ID:    existing.id,
									Delta: delta.Function.Arguments,
								}) {
									return
								}
							}
							continue
						}
						if delta.Function.Name == "" && delta.Function.Arguments == "" {
							continue
						}
						typ := cmp.Or(delta.Type, "function")
						id := cmp.Or(delta.ID, fmt.Sprintf("tool-call-%d", index))
						if typ != "function" {
							yield(fantasy.StreamPart{
								Type:  fantasy.StreamPartTypeError,
								Error: &fantasy.Error{Title: "invalid provider response", Message: "expected 'function' type."},
							})
							return
						}
						if !yield(fantasy.StreamPart{
							Type:         fantasy.StreamPartTypeToolInputStart,
							ID:           id,
							ToolCallName: delta.Function.Name,
						}) {
							return
						}
						toolCalls[key] = &streamTool{
							choice:    choice.Index,
							index:     index,
							id:        id,
							name:      delta.Function.Name,
							arguments: delta.Function.Arguments,
						}
						if delta.Function.Arguments != "" {
							if !yield(fantasy.StreamPart{
								Type:  fantasy.StreamPartTypeToolInputDelta,
								ID:    id,
								Delta: delta.Function.Arguments,
							}) {
								return
							}
						}
					}
				}

				for _, annotation := range choice.Delta.Annotations {
					if annotation.Type == "url_citation" {
						if !yield(fantasy.StreamPart{
							Type:       fantasy.StreamPartTypeSource,
							ID:         sourceID(annotation.URLCitation.URL, annotation.URLCitation.Title),
							SourceType: fantasy.SourceTypeURL,
							URL:        annotation.URLCitation.URL,
							Title:      annotation.URLCitation.Title,
						}) {
							return
						}
					}
				}
			}
		}

		if isActiveReasoning {
			isActiveReasoning = false
			if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "0"}) {
				return
			}
		}
		if isActiveText {
			isActiveText = false
			if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "0"}) {
				return
			}
		}

		mappedFinishReason := DefaultMapFinishReasonFunc(finishReason)

		var missingFinish, missingFinishWithBadArgs bool
		if finishReason == "" && len(toolCalls) > 0 {
			missingFinish = true
			for _, tc := range toolCalls {
				if tc.arguments == "" || !json.Valid([]byte(tc.arguments)) {
					missingFinishWithBadArgs = true
					break
				}
			}
		}
		if finishReason == "" && !missingFinishWithBadArgs && len(toolCalls) > 0 {
			mappedFinishReason = fantasy.FinishReasonToolCalls
		}
		suppressedWithToolCalls := (mappedFinishReason == fantasy.FinishReasonLength ||
			mappedFinishReason == fantasy.FinishReasonError ||
			mappedFinishReason == fantasy.FinishReasonContentFilter ||
			missingFinishWithBadArgs) && len(toolCalls) > 0

		if missingFinishWithBadArgs {
			err := ctx.Err()
			if err == nil {
				err = fantasy.NewIncompleteStreamError()
			}
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
			return
		}

		keys := make([]streamToolKey, 0, len(toolCalls))
		for key := range toolCalls {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].choice != keys[j].choice {
				return keys[i].choice < keys[j].choice
			}
			return keys[i].index < keys[j].index
		})
		for _, key := range keys {
			tc := toolCalls[key]
			if !tc.hasFinished {
				if tc.arguments == "" {
					tc.arguments = "{}"
				}
				if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolInputEnd, ID: tc.id}) {
					return
				}
			}
			if !suppressedWithToolCalls {
				if !yield(fantasy.StreamPart{
					Type:          fantasy.StreamPartTypeToolCall,
					ID:            tc.id,
					ToolCallName:  tc.name,
					ToolCallInput: tc.arguments,
				}) {
					return
				}
			}
			tc.hasFinished = true
		}

		if finishReason == "" && mappedFinishReason != fantasy.FinishReasonToolCalls {
			err := ctx.Err()
			if err == nil {
				err = fantasy.NewIncompleteStreamError()
			}
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
			return
		}
		if missingFinish && !missingFinishWithBadArgs {
			if !yield(fantasy.StreamPart{
				Type: fantasy.StreamPartTypeWarnings,
				Warnings: []fantasy.CallWarning{{
					Type:    fantasy.CallWarningTypeOther,
					Message: "stream ended without finish_reason; assuming tool-call turn",
				}},
			}) {
				return
			}
		}
		if suppressedWithToolCalls {
			if !yield(fantasy.StreamPart{
				Type: fantasy.StreamPartTypeWarnings,
				Warnings: []fantasy.CallWarning{{
					Type:            fantasy.CallWarningTypeOther,
					Message:         "tool calls were returned but the turn ended abnormally (token limit, content filter, or provider error); arguments may be truncated",
					RawFinishReason: finishReason,
				}},
			}) {
				return
			}
		} else if warning := AbnormalFinishWarning(finishReason, mappedFinishReason); warning != nil {
			if !yield(fantasy.StreamPart{
				Type:     fantasy.StreamPartTypeWarnings,
				Warnings: []fantasy.CallWarning{*warning},
			}) {
				return
			}
		}

		metadata := &ProviderMetadata{Logprobs: logprobs}
		metadata = o.applyHeaders(resp.Header, metadata)
		yield(fantasy.StreamPart{
			Type:             fantasy.StreamPartTypeFinish,
			Usage:            usage,
			FinishReason:     mappedFinishReason,
			ProviderMetadata: fantasy.ProviderMetadata{Name: metadata},
		})
	}, nil
}

func chatStreamError(body *chatErrorBody) error {
	errType := cmp.Or(body.Type, chatErrorCode(body.Code))
	message := body.Message
	if message == "" {
		message = "stream error"
	}
	return &fantasy.ProviderError{
		Title:          "stream error",
		Message:        message,
		ErrorType:      errType,
		TransientError: fantasy.TransientStreamErrorTypes[errType],
	}
}

// chatErrorCode normalizes a JSON error code, which may be a string or a
// number, into a string.
func chatErrorCode(code any) string {
	switch value := code.(type) {
	case nil:
		return ""
	case string:
		return value
	default:
		return fmt.Sprint(value)
	}
}

// GenerateObject implements fantasy.LanguageModel.
func (o languageModel) GenerateObject(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	switch o.objectMode {
	case fantasy.ObjectModeText:
		return object.GenerateWithText(ctx, o, call)
	case fantasy.ObjectModeTool:
		return object.GenerateWithTool(ctx, o, call)
	default:
		return o.generateObjectWithJSONMode(ctx, call)
	}
}

// StreamObject implements fantasy.LanguageModel.
func (o languageModel) StreamObject(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	switch o.objectMode {
	case fantasy.ObjectModeTool:
		return object.StreamWithTool(ctx, o, call)
	case fantasy.ObjectModeText:
		return object.StreamWithText(ctx, o, call)
	default:
		return o.streamObjectWithJSONMode(ctx, call)
	}
}

func (o languageModel) generateObjectWithJSONMode(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	jsonSchemaMap := schema.ToMap(call.Schema)
	addAdditionalPropertiesFalse(jsonSchemaMap)

	schemaName := call.SchemaName
	if schemaName == "" {
		schemaName = "response"
	}

	fantasyCall := fantasy.Call{
		Prompt:           call.Prompt,
		MaxOutputTokens:  call.MaxOutputTokens,
		Temperature:      call.Temperature,
		TopP:             call.TopP,
		PresencePenalty:  call.PresencePenalty,
		FrequencyPenalty: call.FrequencyPenalty,
		ProviderOptions:  call.ProviderOptions,
	}
	params, warnings, err := o.prepareParams(fantasyCall)
	if err != nil {
		return nil, err
	}
	params.ResponseFormat = jsonSchemaResponseFormat(schemaName, call.SchemaDescription, jsonSchemaMap)

	resp, err := o.do(ctx, params, objectCallHeaders(call), o.extraBody)
	if err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	if resp.StatusCode >= 400 {
		return nil, transport.ErrorFromResponse(resp)
	}
	defer resp.Body.Close()

	var response chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	if len(response.Choices) == 0 {
		usage, _ := chatUsageToFantasy(response.Usage, nil)
		return nil, &fantasy.NoObjectGeneratedError{
			RawText:      "",
			ParseError:   fmt.Errorf("no choices in response"),
			Usage:        usage,
			FinishReason: fantasy.FinishReasonUnknown,
		}
	}

	choice := response.Choices[0]
	jsonText := choice.Message.Content
	var obj any
	if call.RepairText != nil {
		obj, err = schema.ParseAndValidateWithRepair(ctx, jsonText, call.Schema, call.RepairText)
	} else {
		obj, err = schema.ParseAndValidate(jsonText, call.Schema)
	}

	usage, _ := chatUsageToFantasy(response.Usage, nil)
	finishReason := DefaultMapFinishReasonFunc(choice.FinishReason)
	if err != nil {
		if nogErr, ok := err.(*fantasy.NoObjectGeneratedError); ok {
			nogErr.Usage = usage
			nogErr.FinishReason = finishReason
		}
		return nil, err
	}

	return &fantasy.ObjectResponse{
		Object:       obj,
		RawText:      jsonText,
		Usage:        usage,
		FinishReason: finishReason,
		Warnings:     warnings,
	}, nil
}

func (o languageModel) streamObjectWithJSONMode(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	jsonSchemaMap := schema.ToMap(call.Schema)
	addAdditionalPropertiesFalse(jsonSchemaMap)

	schemaName := call.SchemaName
	if schemaName == "" {
		schemaName = "response"
	}

	fantasyCall := fantasy.Call{
		Prompt:           call.Prompt,
		MaxOutputTokens:  call.MaxOutputTokens,
		Temperature:      call.Temperature,
		TopP:             call.TopP,
		PresencePenalty:  call.PresencePenalty,
		FrequencyPenalty: call.FrequencyPenalty,
		ProviderOptions:  call.ProviderOptions,
	}
	params, warnings, err := o.prepareParams(fantasyCall)
	if err != nil {
		return nil, err
	}
	params.ResponseFormat = jsonSchemaResponseFormat(schemaName, call.SchemaDescription, jsonSchemaMap)
	params.Stream = true
	params.StreamOptions = &chatStreamOptions{IncludeUsage: true}

	resp, err := o.do(ctx, params, objectCallHeaders(call), o.extraBody)
	if err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	if resp.StatusCode >= 400 {
		return nil, transport.ErrorFromResponse(resp)
	}

	return func(yield func(fantasy.ObjectStreamPart) bool) {
		defer resp.Body.Close()

		if len(warnings) > 0 {
			if !yield(fantasy.ObjectStreamPart{
				Type:     fantasy.ObjectStreamPartTypeObject,
				Warnings: warnings,
			}) {
				return
			}
		}

		var (
			accumulated      string
			lastParsedObject any
			usage            fantasy.Usage
			finishReason     fantasy.FinishReason
			sawFinishReason  bool
			logprobs         []TokenLogprob
		)

		decoder := sse.NewDecoder(resp.Body)
		for {
			event, err := decoder.Next()
			if err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				yield(fantasy.ObjectStreamPart{
					Type:  fantasy.ObjectStreamPartTypeError,
					Error: fantasy.WrapTransportError(err),
				})
				return
			}
			data := bytes.TrimSpace(event.Data)
			if len(data) == 0 || string(data) == "[DONE]" {
				continue
			}
			var chunk chatChunk
			if err := json.Unmarshal(data, &chunk); err != nil {
				continue
			}
			// Match the SDK: the usage func runs on every chunk, so a chunk
			// without usage resets it to zero and the last chunk wins.
			usage = fantasy.Usage{}
			if chunk.Usage != nil && chunk.Usage.TotalTokens != 0 {
				usage, _ = chatUsageToFantasy(chunk.Usage, nil)
			}
			if len(chunk.Choices) == 0 {
				continue
			}
			choice := chunk.Choices[0]
			if choice.Logprobs != nil {
				logprobs = append(logprobs, choice.Logprobs.Content...)
			}
			if choice.FinishReason != "" {
				finishReason = DefaultMapFinishReasonFunc(choice.FinishReason)
				sawFinishReason = true
			}
			if choice.Delta.Content == "" {
				continue
			}
			accumulated += choice.Delta.Content
			obj, state, parseErr := schema.ParsePartialJSON(accumulated)
			if state == schema.ParseStateSuccessful || state == schema.ParseStateRepaired {
				if err := schema.ValidateAgainstSchema(obj, call.Schema); err == nil {
					if !reflect.DeepEqual(obj, lastParsedObject) {
						if !yield(fantasy.ObjectStreamPart{
							Type:   fantasy.ObjectStreamPartTypeObject,
							Object: obj,
						}) {
							return
						}
						lastParsedObject = obj
					}
				}
			}
			if state == schema.ParseStateFailed && call.RepairText != nil {
				repairedText, repairErr := call.RepairText(ctx, accumulated, parseErr)
				if repairErr == nil {
					obj2, state2, _ := schema.ParsePartialJSON(repairedText)
					if (state2 == schema.ParseStateSuccessful || state2 == schema.ParseStateRepaired) &&
						schema.ValidateAgainstSchema(obj2, call.Schema) == nil {
						if !reflect.DeepEqual(obj2, lastParsedObject) {
							if !yield(fantasy.ObjectStreamPart{
								Type:   fantasy.ObjectStreamPartTypeObject,
								Object: obj2,
							}) {
								return
							}
							lastParsedObject = obj2
						}
					}
				}
			}
		}

		if !sawFinishReason {
			err := ctx.Err()
			if err == nil {
				err = fantasy.NewIncompleteStreamError()
			}
			yield(fantasy.ObjectStreamPart{
				Type:  fantasy.ObjectStreamPartTypeError,
				Error: err,
			})
			return
		}
		if lastParsedObject != nil {
			metadata := &ProviderMetadata{Logprobs: logprobs}
			metadata = o.applyHeaders(resp.Header, metadata)
			yield(fantasy.ObjectStreamPart{
				Type:             fantasy.ObjectStreamPartTypeFinish,
				Usage:            usage,
				FinishReason:     finishReason,
				ProviderMetadata: fantasy.ProviderMetadata{Name: metadata},
			})
		} else {
			yield(fantasy.ObjectStreamPart{
				Type: fantasy.ObjectStreamPartTypeError,
				Error: &fantasy.NoObjectGeneratedError{
					RawText:      accumulated,
					ParseError:   fmt.Errorf("no valid object generated in stream"),
					Usage:        usage,
					FinishReason: finishReason,
				},
			})
		}
	}, nil
}

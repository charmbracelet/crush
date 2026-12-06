//go:build liteprovider

package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"strings"

	"charm.land/fantasy"
	"charm.land/fantasy/object"
	"charm.land/fantasy/schema"

	"github.com/charmbracelet/crush/internal/agent/liteprovider/sse"
	"github.com/charmbracelet/crush/internal/agent/liteprovider/transport"
)

const topLogprobsMax = 20

type responsesLanguageModel struct {
	provider   string
	modelID    string
	client     *transport.Client
	endpoint   string
	objectMode fantasy.ObjectMode
	headerFunc LanguageModelHeaderFunc
	extraBody  map[string]any
}

func newResponsesLanguageModel(
	modelID string,
	provider string,
	client *transport.Client,
	endpoint string,
	objectMode fantasy.ObjectMode,
	headerFunc LanguageModelHeaderFunc,
	extraBody map[string]any,
) responsesLanguageModel {
	return responsesLanguageModel{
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
func (o responsesLanguageModel) Model() string {
	return o.modelID
}

// Provider implements fantasy.LanguageModel.
func (o responsesLanguageModel) Provider() string {
	return o.provider
}

func (o responsesLanguageModel) applyHeaders(header http.Header, metadata *fantasy.ProviderMetadata) {
	if o.headerFunc == nil || header == nil {
		return
	}
	sink := &ProviderMetadata{}
	o.headerFunc(header, sink)
	if len(sink.ExtraFields) == 0 {
		return
	}
	if *metadata == nil {
		*metadata = fantasy.ProviderMetadata{}
	}
	responsesMetadata, ok := (*metadata)[Name].(*ResponsesProviderMetadata)
	if !ok {
		responsesMetadata = &ResponsesProviderMetadata{}
		(*metadata)[Name] = responsesMetadata
	}
	if responsesMetadata.ExtraFields == nil {
		responsesMetadata.ExtraFields = make(map[string]json.RawMessage)
	}
	maps.Copy(responsesMetadata.ExtraFields, sink.ExtraFields)
}

func (o responsesLanguageModel) requestHeaders(call fantasy.Call) http.Header {
	headers := make(http.Header)
	if call.UserAgent != "" {
		headers.Set("User-Agent", call.UserAgent)
	}
	for k, v := range call.Headers {
		headers.Set(k, v)
	}
	return headers
}

func (o responsesLanguageModel) do(ctx context.Context, body any, headers http.Header) (*http.Response, error) {
	return o.client.Do(ctx, &transport.Request{
		Method:    http.MethodPost,
		URL:       o.endpoint,
		Headers:   headers,
		Body:      body,
		ExtraBody: o.extraBody,
	})
}

func (o responsesLanguageModel) prepareParams(call fantasy.Call) (*responsesRequest, []fantasy.CallWarning, error) {
	var warnings []fantasy.CallWarning
	params := &responsesRequest{}
	modelConfig := getResponsesModelConfig(o.modelID)

	if call.TopK != nil {
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeUnsupportedSetting,
			Setting: "topK",
		})
	}
	if call.PresencePenalty != nil {
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeUnsupportedSetting,
			Setting: "presencePenalty",
		})
	}
	if call.FrequencyPenalty != nil {
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeUnsupportedSetting,
			Setting: "frequencyPenalty",
		})
	}

	var options *ResponsesProviderOptions
	if opts, ok := call.ProviderOptions[Name]; ok {
		if typed, ok := opts.(*ResponsesProviderOptions); ok {
			options = typed
		}
	}

	if options != nil && options.Store != nil {
		store := *options.Store
		params.Store = &store
	} else {
		store := false
		params.Store = &store
	}

	if options != nil && options.PreviousResponseID != nil && *options.PreviousResponseID != "" {
		if err := validatePreviousResponseIDPrompt(call.Prompt); err != nil {
			return nil, warnings, err
		}
		if options.Store == nil || !*options.Store {
			return nil, warnings, errors.New(previousResponseIDStoreError)
		}
		params.PreviousResponseID = options.PreviousResponseID
	}

	storeEnabled := options != nil && options.Store != nil && *options.Store
	input, inputWarnings := toResponsesPrompt(call.Prompt, modelConfig.systemMessageMode, storeEnabled)
	warnings = append(warnings, inputWarnings...)
	params.Input = input

	var include []IncludeType
	topLogprobs := 0
	if options != nil && options.Logprobs != nil {
		switch v := options.Logprobs.(type) {
		case bool:
			if v {
				topLogprobs = topLogprobsMax
			}
		case float64:
			topLogprobs = int(v)
		case int:
			topLogprobs = v
		}
	}
	if topLogprobs > 0 {
		include = append(include, IncludeMessageOutputTextLogprobs)
	}

	params.Model = o.modelID
	if call.Temperature != nil {
		params.Temperature = call.Temperature
	}
	if call.TopP != nil {
		params.TopP = call.TopP
	}
	if call.MaxOutputTokens != nil {
		params.MaxOutputTokens = call.MaxOutputTokens
	}

	if options != nil {
		if options.MaxToolCalls != nil {
			params.MaxToolCalls = options.MaxToolCalls
		}
		if options.Metadata != nil {
			metadata := make(map[string]string, len(options.Metadata))
			for k, v := range options.Metadata {
				if str, ok := v.(string); ok {
					metadata[k] = str
				}
			}
			params.Metadata = metadata
		}
		params.ParallelToolCalls = options.ParallelToolCalls
		params.User = options.User
		params.Instructions = options.Instructions
		if options.ServiceTier != nil {
			params.ServiceTier = string(*options.ServiceTier)
		}
		params.PromptCacheKey = options.PromptCacheKey
		params.SafetyIdentifier = options.SafetyIdentifier
		if topLogprobs > 0 {
			value := int64(topLogprobs)
			params.TopLogprobs = &value
		}
		include = append(include, options.Include...)

		if modelConfig.isReasoningModel && (options.ReasoningEffort != nil || options.ReasoningSummary != nil) {
			reasoning := &responsesReasoning{}
			if options.ReasoningEffort != nil {
				reasoning.Effort = string(*options.ReasoningEffort)
			}
			if options.ReasoningSummary != nil {
				reasoning.Summary = *options.ReasoningSummary
			}
			params.Reasoning = reasoning
		}
	}

	if len(include) > 0 {
		params.Include = make([]string, len(include))
		for i, inc := range include {
			params.Include[i] = string(inc)
		}
	}

	if modelConfig.isReasoningModel {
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
				Setting: "topP",
				Details: "topP is not supported for reasoning models",
			})
		}
	} else if options != nil {
		if options.ReasoningEffort != nil {
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "reasoningEffort",
				Details: "reasoningEffort is not supported for non-reasoning models",
			})
		}
		if options.ReasoningSummary != nil {
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "reasoningSummary",
				Details: "reasoningSummary is not supported for non-reasoning models",
			})
		}
	}

	tools, toolChoice, toolWarnings := toResponsesTools(call.Tools, call.ToolChoice, options)
	warnings = append(warnings, toolWarnings...)
	if len(tools) > 0 {
		params.Tools = tools
		params.ToolChoice = toolChoice
	}

	return params, warnings, nil
}

func validatePreviousResponseIDPrompt(prompt fantasy.Prompt) error {
	for _, msg := range prompt {
		switch msg.Role {
		case fantasy.MessageRoleSystem, fantasy.MessageRoleUser:
			continue
		default:
			return errors.New(previousResponseIDHistoryError)
		}
	}
	return nil
}

// Generate implements fantasy.LanguageModel.
func (o responsesLanguageModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	params, warnings, err := o.prepareParams(call)
	if err != nil {
		return nil, err
	}

	resp, err := o.do(ctx, params, o.requestHeaders(call))
	if err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	if resp.StatusCode >= 400 {
		return nil, transport.ErrorFromResponse(resp)
	}
	defer resp.Body.Close()

	var response responsesResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	if response.Error.Message != "" {
		return nil, &fantasy.Error{
			Title:   "provider error",
			Message: fmt.Sprintf("%s (code: %s)", response.Error.Message, response.Error.Code),
		}
	}

	var content []fantasy.Content
	hasFunctionCall := false
	var pendingFunctionCalls []fantasy.ToolCallContent

	for _, item := range response.Output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				if part.Type != "output_text" {
					continue
				}
				content = append(content, fantasy.TextContent{Text: part.Text})
				for _, annotation := range part.Annotations {
					switch annotation.Type {
					case "url_citation":
						content = append(content, fantasy.SourceContent{
							SourceType: fantasy.SourceTypeURL,
							ID:         sourceID(annotation.URL, annotation.Title),
							URL:        annotation.URL,
							Title:      annotation.Title,
						})
					case "file_citation":
						title := "Document"
						if annotation.Filename != "" {
							title = annotation.Filename
						}
						filename := annotation.Filename
						if filename == "" {
							filename = annotation.FileID
						}
						content = append(content, fantasy.SourceContent{
							SourceType: fantasy.SourceTypeDocument,
							ID:         sourceID(annotation.FileID, filename),
							MediaType:  "text/plain",
							Title:      title,
							Filename:   filename,
						})
					}
				}
			}
		case "function_call":
			hasFunctionCall = true
			pendingFunctionCalls = append(pendingFunctionCalls, fantasy.ToolCallContent{
				ToolCallID: item.CallID,
				ToolName:   item.Name,
				Input:      item.Arguments,
			})
		case "web_search_call":
			meta := webSearchCallToMetadata(item.ID, item.Action)
			content = append(content, fantasy.ToolCallContent{
				ProviderExecuted: true,
				ToolCallID:       item.ID,
				ToolName:         "web_search",
			})
			content = append(content, fantasy.ToolResultContent{
				ProviderExecuted: true,
				ToolCallID:       item.ID,
				ToolName:         "web_search",
				ProviderMetadata: fantasy.ProviderMetadata{Name: meta},
			})
		case "reasoning":
			metadata := &ResponsesReasoningMetadata{ItemID: item.ID}
			if item.EncryptedContent != "" {
				encrypted := item.EncryptedContent
				metadata.EncryptedContent = &encrypted
			}
			if len(item.Summary) == 0 && metadata.EncryptedContent == nil {
				continue
			}
			summaries := item.Summary
			if len(summaries) == 0 {
				summaries = []responsesSummary{{Type: "summary_text", Text: ""}}
			}
			for _, s := range summaries {
				metadata.Summary = append(metadata.Summary, s.Text)
			}
			content = append(content, fantasy.ReasoningContent{
				Text:             strings.Join(metadata.Summary, "\n"),
				ProviderMetadata: fantasy.ProviderMetadata{Name: metadata},
			})
		}
	}

	usage := responsesUsage(response)
	finishReason := mapResponsesFinishReason(response.IncompleteDetails.Reason, hasFunctionCall)
	if hasFunctionCall && abnormalFinishReason(finishReason) {
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeOther,
			Message: "tool calls were returned but the turn ended abnormally (token limit or content filter); arguments may be truncated",
		})
	} else {
		content = append(content, toContentSlice(pendingFunctionCalls)...)
	}

	metadata := responsesProviderMetadata(response.ID)
	o.applyHeaders(resp.Header, &metadata)

	return &fantasy.Response{
		Content:          content,
		Usage:            usage,
		FinishReason:     finishReason,
		ProviderMetadata: metadata,
		Warnings:         warnings,
	}, nil
}

func toContentSlice(calls []fantasy.ToolCallContent) []fantasy.Content {
	out := make([]fantasy.Content, len(calls))
	for i, call := range calls {
		out[i] = call
	}
	return out
}

type ongoingToolCall struct {
	toolName   string
	toolCallID string
}

type reasoningState struct {
	metadata *ResponsesReasoningMetadata
}

// Stream implements fantasy.LanguageModel.
func (o responsesLanguageModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	params, warnings, err := o.prepareParams(call)
	if err != nil {
		return nil, err
	}
	params.Stream = true

	resp, err := o.do(ctx, params, o.requestHeaders(call))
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
			finishReason     = fantasy.FinishReasonUnknown
			usage            fantasy.Usage
			responseID       string
			sawTerminalEvent bool
			hasFunctionCall  bool
			ongoingToolCalls = make(map[int64]*ongoingToolCall)
			activeReasoning  = make(map[string]*reasoningState)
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

			var ev responsesEvent
			if err := json.Unmarshal(data, &ev); err != nil {
				continue
			}
			eventType := ev.Type
			if eventType == "" {
				eventType = event.Type
			}

			switch eventType {
			case "response.created":
				if ev.Response != nil {
					responseID = ev.Response.ID
				}

			case "response.output_item.added":
				if ev.Item == nil {
					continue
				}
				switch ev.Item.Type {
				case "function_call":
					ongoingToolCalls[ev.OutputIndex] = &ongoingToolCall{
						toolName:   ev.Item.Name,
						toolCallID: ev.Item.CallID,
					}
					if !yield(fantasy.StreamPart{
						Type:         fantasy.StreamPartTypeToolInputStart,
						ID:           ev.Item.CallID,
						ToolCallName: ev.Item.Name,
					}) {
						return
					}
				case "web_search_call":
					if !yield(fantasy.StreamPart{
						Type:             fantasy.StreamPartTypeToolInputStart,
						ID:               ev.Item.ID,
						ToolCallName:     "web_search",
						ProviderExecuted: true,
					}) {
						return
					}
				case "message":
					if !yield(fantasy.StreamPart{
						Type: fantasy.StreamPartTypeTextStart,
						ID:   ev.Item.ID,
					}) {
						return
					}
				case "reasoning":
					metadata := &ResponsesReasoningMetadata{
						ItemID:  ev.Item.ID,
						Summary: []string{},
					}
					if ev.Item.EncryptedContent != "" {
						encrypted := ev.Item.EncryptedContent
						metadata.EncryptedContent = &encrypted
					}
					activeReasoning[ev.Item.ID] = &reasoningState{metadata: metadata}
					if !yield(fantasy.StreamPart{
						Type:             fantasy.StreamPartTypeReasoningStart,
						ID:               ev.Item.ID,
						ProviderMetadata: fantasy.ProviderMetadata{Name: metadata},
					}) {
						return
					}
				}

			case "response.output_item.done":
				if ev.Item == nil {
					continue
				}
				switch ev.Item.Type {
				case "function_call":
					tc := ongoingToolCalls[ev.OutputIndex]
					if tc != nil {
						delete(ongoingToolCalls, ev.OutputIndex)
						hasFunctionCall = true
						if !yield(fantasy.StreamPart{
							Type: fantasy.StreamPartTypeToolInputEnd,
							ID:   ev.Item.CallID,
						}) {
							return
						}
						if !yield(fantasy.StreamPart{
							Type:          fantasy.StreamPartTypeToolCall,
							ID:            ev.Item.CallID,
							ToolCallName:  ev.Item.Name,
							ToolCallInput: ev.Item.Arguments,
						}) {
							return
						}
					}
				case "web_search_call":
					if !yield(fantasy.StreamPart{
						Type: fantasy.StreamPartTypeToolInputEnd,
						ID:   ev.Item.ID,
					}) {
						return
					}
					if !yield(fantasy.StreamPart{
						Type:             fantasy.StreamPartTypeToolCall,
						ID:               ev.Item.ID,
						ToolCallName:     "web_search",
						ProviderExecuted: true,
					}) {
						return
					}
					if !yield(fantasy.StreamPart{
						Type:             fantasy.StreamPartTypeToolResult,
						ID:               ev.Item.ID,
						ToolCallName:     "web_search",
						ProviderExecuted: true,
						ProviderMetadata: fantasy.ProviderMetadata{Name: webSearchCallToMetadata(ev.Item.ID, ev.Item.Action)},
					}) {
						return
					}
				case "message":
					if !yield(fantasy.StreamPart{
						Type: fantasy.StreamPartTypeTextEnd,
						ID:   ev.Item.ID,
					}) {
						return
					}
				case "reasoning":
					state := activeReasoning[ev.Item.ID]
					if state != nil {
						if !yield(fantasy.StreamPart{
							Type:             fantasy.StreamPartTypeReasoningEnd,
							ID:               ev.Item.ID,
							ProviderMetadata: fantasy.ProviderMetadata{Name: state.metadata},
						}) {
							return
						}
						delete(activeReasoning, ev.Item.ID)
					}
				}

			case "response.function_call_arguments.delta":
				tc := ongoingToolCalls[ev.OutputIndex]
				if tc != nil {
					if !yield(fantasy.StreamPart{
						Type:  fantasy.StreamPartTypeToolInputDelta,
						ID:    tc.toolCallID,
						Delta: ev.Delta,
					}) {
						return
					}
				}

			case "response.output_text.delta":
				if !yield(fantasy.StreamPart{
					Type:  fantasy.StreamPartTypeTextDelta,
					ID:    ev.ItemID,
					Delta: ev.Delta,
				}) {
					return
				}

			case "response.output_text.annotation.added":
				if ev.Annotation == nil {
					continue
				}
				switch ev.Annotation.Type {
				case "url_citation":
					if !yield(fantasy.StreamPart{
						Type:       fantasy.StreamPartTypeSource,
						ID:         sourceID(ev.Annotation.URL, ev.Annotation.Title),
						SourceType: fantasy.SourceTypeURL,
						URL:        ev.Annotation.URL,
						Title:      ev.Annotation.Title,
					}) {
						return
					}
				case "file_citation":
					title := "Document"
					if ev.Annotation.Filename != "" {
						title = ev.Annotation.Filename
					}
					if !yield(fantasy.StreamPart{
						Type:       fantasy.StreamPartTypeSource,
						ID:         sourceID(ev.Annotation.FileID, ev.Annotation.Filename),
						SourceType: fantasy.SourceTypeDocument,
						Title:      title,
					}) {
						return
					}
				}

			case "response.reasoning_summary_part.added":
				state := activeReasoning[ev.ItemID]
				if state != nil {
					state.metadata.Summary = append(state.metadata.Summary, "")
					activeReasoning[ev.ItemID] = state
					if !yield(fantasy.StreamPart{
						Type:             fantasy.StreamPartTypeReasoningDelta,
						ID:               ev.ItemID,
						Delta:            "\n",
						ProviderMetadata: fantasy.ProviderMetadata{Name: state.metadata},
					}) {
						return
					}
				}

			case "response.reasoning_summary_text.delta":
				state := activeReasoning[ev.ItemID]
				if state != nil {
					index := int(ev.SummaryIndex)
					if index >= 0 && index < len(state.metadata.Summary) {
						state.metadata.Summary[index] += ev.Delta
					}
					activeReasoning[ev.ItemID] = state
					if !yield(fantasy.StreamPart{
						Type:             fantasy.StreamPartTypeReasoningDelta,
						ID:               ev.ItemID,
						Delta:            ev.Delta,
						ProviderMetadata: fantasy.ProviderMetadata{Name: state.metadata},
					}) {
						return
					}
				}

			case "response.completed":
				sawTerminalEvent = true
				if ev.Response != nil {
					responseID = ev.Response.ID
					finishReason = mapResponsesFinishReason(ev.Response.IncompleteDetails.Reason, hasFunctionCall)
					usage = responsesUsage(*ev.Response)
				}

			case "response.incomplete":
				sawTerminalEvent = true
				if ev.Response != nil {
					responseID = ev.Response.ID
					finishReason = mapResponsesFinishReason(ev.Response.IncompleteDetails.Reason, hasFunctionCall)
					usage = responsesUsage(*ev.Response)
				}

			case "response.failed":
				message, code := "", ""
				if ev.Response != nil {
					message = ev.Response.Error.Message
					code = ev.Response.Error.Code
				}
				yield(fantasy.StreamPart{
					Type:  fantasy.StreamPartTypeError,
					Error: responsesStreamFailureError("response failed", message, code),
				})
				return

			case "error":
				yield(fantasy.StreamPart{
					Type:  fantasy.StreamPartTypeError,
					Error: responsesStreamFailureError("response error", ev.Message, ev.Code),
				})
				return
			}
		}

		if !sawTerminalEvent {
			err := ctx.Err()
			if err == nil {
				err = fantasy.NewIncompleteStreamError()
			}
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
			return
		}

		if hasFunctionCall && abnormalFinishReason(finishReason) {
			if !yield(fantasy.StreamPart{
				Type: fantasy.StreamPartTypeWarnings,
				Warnings: []fantasy.CallWarning{{
					Type:    fantasy.CallWarningTypeOther,
					Message: "tool calls were returned but the turn ended abnormally (token limit or content filter); arguments may be truncated",
				}},
			}) {
				return
			}
		}

		metadata := responsesProviderMetadata(responseID)
		o.applyHeaders(resp.Header, &metadata)
		yield(fantasy.StreamPart{
			Type:             fantasy.StreamPartTypeFinish,
			Usage:            usage,
			FinishReason:     finishReason,
			ProviderMetadata: metadata,
		})
	}, nil
}

func responsesStreamFailureError(title, message, code string) error {
	if code != "" {
		message = fmt.Sprintf("%s (code: %s)", message, code)
	}
	return &fantasy.Error{Title: title, Message: message}
}

// GenerateObject implements fantasy.LanguageModel.
func (o responsesLanguageModel) GenerateObject(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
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
func (o responsesLanguageModel) StreamObject(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	switch o.objectMode {
	case fantasy.ObjectModeTool:
		return object.StreamWithTool(ctx, o, call)
	case fantasy.ObjectModeText:
		return object.StreamWithText(ctx, o, call)
	default:
		return o.streamObjectWithJSONMode(ctx, call)
	}
}

func (o responsesLanguageModel) objectParams(call fantasy.ObjectCall) (*responsesRequest, []fantasy.CallWarning, error) {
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
		return nil, nil, err
	}
	strict := true
	format := &responsesTextFormat{
		Type:   "json_schema",
		Name:   schemaName,
		Schema: jsonSchemaMap,
		Strict: &strict,
	}
	if call.SchemaDescription != "" {
		format.Description = call.SchemaDescription
	}
	params.Text = &responsesTextConfig{Format: format}
	return params, warnings, nil
}

func (o responsesLanguageModel) generateObjectWithJSONMode(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	params, warnings, err := o.objectParams(call)
	if err != nil {
		return nil, err
	}

	resp, err := o.do(ctx, params, objectCallHeaders(call))
	if err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	if resp.StatusCode >= 400 {
		return nil, transport.ErrorFromResponse(resp)
	}
	defer resp.Body.Close()

	var response responsesResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, fantasy.WrapTransportError(err)
	}
	if response.Error.Message != "" {
		return nil, &fantasy.Error{
			Title:   "provider error",
			Message: fmt.Sprintf("%s (code: %s)", response.Error.Message, response.Error.Code),
		}
	}

	var jsonText string
	for _, item := range response.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" {
				jsonText = part.Text
				break
			}
		}
	}
	usage := responsesUsage(response)
	finishReason := mapResponsesFinishReason(response.IncompleteDetails.Reason, false)
	if jsonText == "" {
		return nil, &fantasy.NoObjectGeneratedError{
			RawText:      "",
			ParseError:   fmt.Errorf("no text content in response"),
			Usage:        usage,
			FinishReason: finishReason,
		}
	}

	var obj any
	if call.RepairText != nil {
		obj, err = schema.ParseAndValidateWithRepair(ctx, jsonText, call.Schema, call.RepairText)
	} else {
		obj, err = schema.ParseAndValidate(jsonText, call.Schema)
	}
	if err != nil {
		if nogErr, ok := err.(*fantasy.NoObjectGeneratedError); ok {
			nogErr.Usage = usage
			nogErr.FinishReason = finishReason
		}
		return nil, err
	}

	metadata := responsesProviderMetadata(response.ID)
	o.applyHeaders(resp.Header, &metadata)

	return &fantasy.ObjectResponse{
		Object:           obj,
		RawText:          jsonText,
		Usage:            usage,
		FinishReason:     finishReason,
		Warnings:         warnings,
		ProviderMetadata: metadata,
	}, nil
}

func (o responsesLanguageModel) streamObjectWithJSONMode(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	params, warnings, err := o.objectParams(call)
	if err != nil {
		return nil, err
	}
	params.Stream = true

	resp, err := o.do(ctx, params, objectCallHeaders(call))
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
			responseID       string
			sawTerminalEvent bool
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
			if len(data) == 0 {
				continue
			}
			var ev responsesEvent
			if err := json.Unmarshal(data, &ev); err != nil {
				continue
			}
			eventType := ev.Type
			if eventType == "" {
				eventType = event.Type
			}

			switch eventType {
			case "response.created":
				if ev.Response != nil {
					responseID = ev.Response.ID
				}
			case "response.output_text.delta":
				accumulated += ev.Delta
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
			case "response.completed":
				sawTerminalEvent = true
				if ev.Response != nil {
					responseID = ev.Response.ID
					finishReason = mapResponsesFinishReason(ev.Response.IncompleteDetails.Reason, false)
					usage = responsesUsage(*ev.Response)
				}
			case "response.incomplete":
				sawTerminalEvent = true
				if ev.Response != nil {
					responseID = ev.Response.ID
					finishReason = mapResponsesFinishReason(ev.Response.IncompleteDetails.Reason, false)
					usage = responsesUsage(*ev.Response)
				}
			case "response.failed":
				message, code := "", ""
				if ev.Response != nil {
					message = ev.Response.Error.Message
					code = ev.Response.Error.Code
				}
				yield(fantasy.ObjectStreamPart{
					Type:  fantasy.ObjectStreamPartTypeError,
					Error: responsesStreamFailureError("response failed", message, code),
				})
				return
			case "error":
				yield(fantasy.ObjectStreamPart{
					Type:  fantasy.ObjectStreamPartTypeError,
					Error: responsesStreamFailureError("response error", ev.Message, ev.Code),
				})
				return
			}
		}

		if !sawTerminalEvent {
			err := ctx.Err()
			if err == nil {
				err = fantasy.NewIncompleteStreamError()
			}
			yield(fantasy.ObjectStreamPart{Type: fantasy.ObjectStreamPartTypeError, Error: err})
			return
		}

		if lastParsedObject != nil {
			metadata := responsesProviderMetadata(responseID)
			o.applyHeaders(resp.Header, &metadata)
			yield(fantasy.ObjectStreamPart{
				Type:             fantasy.ObjectStreamPartTypeFinish,
				Usage:            usage,
				FinishReason:     finishReason,
				ProviderMetadata: metadata,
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

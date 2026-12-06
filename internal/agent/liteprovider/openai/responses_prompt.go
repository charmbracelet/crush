//go:build liteprovider

package openai

import (
	"encoding/base64"
	"fmt"
	"strings"

	"charm.land/fantasy"
)

type responsesModelConfig struct {
	isReasoningModel  bool
	systemMessageMode string
}

const (
	previousResponseIDHistoryError = "cannot combine previous_response_id with replayed conversation history; use either previous_response_id (server-side chaining) or explicit message replay, not both"
	previousResponseIDStoreError   = "previous_response_id requires store to be true; the current response will not be stored and cannot be used for further chaining"
)

func getResponsesModelConfig(modelID string) responsesModelConfig {
	if !isResponsesReasoningModel(modelID) {
		return responsesModelConfig{systemMessageMode: "system"}
	}
	if strings.Contains(modelID, "o1-mini") || strings.Contains(modelID, "o1-preview") {
		return responsesModelConfig{isReasoningModel: true, systemMessageMode: "remove"}
	}
	return responsesModelConfig{isReasoningModel: true, systemMessageMode: "developer"}
}

func toResponsesPrompt(prompt fantasy.Prompt, systemMessageMode string, store bool) ([]map[string]any, []fantasy.CallWarning) {
	var input []map[string]any
	var warnings []fantasy.CallWarning

	for _, msg := range prompt {
		switch msg.Role {
		case fantasy.MessageRoleSystem:
			var systemText string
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
				if strings.TrimSpace(textPart.Text) != "" {
					systemText += textPart.Text
				}
			}
			if systemText == "" {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "system prompt has no text parts",
				})
				continue
			}
			switch systemMessageMode {
			case "system":
				input = append(input, responsesMessage(systemText, "system"))
			case "developer":
				input = append(input, responsesMessage(systemText, "developer"))
			case "remove":
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "system messages are removed for this model",
				})
			}

		case fantasy.MessageRoleUser:
			var contentParts []map[string]any
			for i, c := range msg.Content {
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
					contentParts = append(contentParts, map[string]any{
						"type": "input_text",
						"text": textPart.Text,
					})
				case fantasy.ContentTypeFile:
					filePart, ok := fantasy.AsContentType[fantasy.FilePart](c)
					if !ok {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: "user message file part does not have the right type",
						})
						continue
					}
					if strings.HasPrefix(filePart.MediaType, "image/") {
						base64Encoded := base64.StdEncoding.EncodeToString(filePart.Data)
						contentParts = append(contentParts, map[string]any{
							"type":      "input_image",
							"image_url": fmt.Sprintf("data:%s;base64,%s", filePart.MediaType, base64Encoded),
						})
					} else if filePart.MediaType == "application/pdf" {
						base64Encoded := base64.StdEncoding.EncodeToString(filePart.Data)
						filename := filePart.Filename
						if filename == "" {
							filename = fmt.Sprintf("part-%d.pdf", i)
						}
						contentParts = append(contentParts, map[string]any{
							"type":      "input_file",
							"filename":  filename,
							"file_data": fmt.Sprintf("data:application/pdf;base64,%s", base64Encoded),
						})
					} else {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: fmt.Sprintf("file part media type %s not supported", filePart.MediaType),
						})
					}
				}
			}
			if len(contentParts) == 0 {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "dropping empty user message (contains neither user-facing content nor tool results)",
				})
				continue
			}
			input = append(input, map[string]any{
				"type":    "message",
				"role":    "user",
				"content": contentParts,
			})

		case fantasy.MessageRoleAssistant:
			startIdx := len(input)
			for _, c := range msg.Content {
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
					input = append(input, responsesMessage(textPart.Text, "assistant"))
				case fantasy.ContentTypeToolCall:
					toolCallPart, ok := fantasy.AsContentType[fantasy.ToolCallPart](c)
					if !ok {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: "assistant message tool call part does not have the right type",
						})
						continue
					}
					if toolCallPart.ProviderExecuted {
						if store {
							input = append(input, map[string]any{
								"type": "item_reference",
								"id":   toolCallPart.ToolCallID,
							})
						}
						continue
					}
					input = append(input, map[string]any{
						"type":      "function_call",
						"call_id":   toolCallPart.ToolCallID,
						"name":      toolCallPart.ToolName,
						"arguments": toolCallPart.Input,
					})
				case fantasy.ContentTypeSource, fantasy.ContentTypeReasoning:
					// Source citations and reasoning items are not replayed.
					continue
				}
			}
			if !hasVisibleResponsesAssistantContent(input, startIdx) {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "dropping empty assistant message (contains neither user-facing content nor tool calls)",
				})
				input = input[:startIdx]
			}

		case fantasy.MessageRoleTool:
			for _, c := range msg.Content {
				if c.GetType() != fantasy.ContentTypeToolResult {
					warnings = append(warnings, fantasy.CallWarning{
						Type:    fantasy.CallWarningTypeOther,
						Message: "tool message can only have tool result content",
					})
					continue
				}
				toolResultPart, ok := fantasy.AsContentType[fantasy.ToolResultPart](c)
				if !ok {
					warnings = append(warnings, fantasy.CallWarning{
						Type:    fantasy.CallWarningTypeOther,
						Message: "tool message result part does not have the right type",
					})
					continue
				}
				if toolResultPart.ProviderExecuted {
					continue
				}

				var outputStr string
				var followupParts []map[string]any
				switch toolResultPart.Output.GetType() {
				case fantasy.ToolResultContentTypeText:
					output, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](toolResultPart.Output)
					if !ok {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: "tool result output does not have the right type",
						})
						continue
					}
					outputStr = output.Text
				case fantasy.ToolResultContentTypeError:
					output, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](toolResultPart.Output)
					if !ok {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: "tool result output does not have the right type",
						})
						continue
					}
					outputStr = output.Error.Error()
				case fantasy.ToolResultContentTypeMedia:
					output, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](toolResultPart.Output)
					if !ok {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: "tool result output does not have the right type",
						})
						continue
					}
					outputStr = output.Text
					if outputStr == "" {
						outputStr = fmt.Sprintf("The tool returned %s content; see the following user message.", output.MediaType)
					}
					if strings.HasPrefix(output.MediaType, "image/") {
						followupParts = append(followupParts, map[string]any{
							"type":      "input_image",
							"image_url": fmt.Sprintf("data:%s;base64,%s", output.MediaType, output.Data),
						})
					} else {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: fmt.Sprintf("tool result media type %s not supported, sending text placeholder only", output.MediaType),
						})
					}
				default:
					warnings = append(warnings, fantasy.CallWarning{
						Type:    fantasy.CallWarningTypeOther,
						Message: fmt.Sprintf("tool result output type %q not supported", toolResultPart.Output.GetType()),
					})
					continue
				}

				input = append(input, map[string]any{
					"type":    "function_call_output",
					"call_id": toolResultPart.ToolCallID,
					"output":  outputStr,
				})
				if len(followupParts) > 0 {
					input = append(input, map[string]any{
						"type":    "message",
						"role":    "user",
						"content": followupParts,
					})
				}
			}
		}
	}
	return input, warnings
}

func responsesMessage(text, role string) map[string]any {
	return map[string]any{
		"type":    "message",
		"role":    role,
		"content": text,
	}
}

func hasVisibleResponsesAssistantContent(items []map[string]any, startIdx int) bool {
	for i := startIdx; i < len(items); i++ {
		switch items[i]["type"] {
		case "message", "function_call", "item_reference":
			return true
		}
	}
	return false
}

func toResponsesTools(tools []fantasy.Tool, toolChoice *fantasy.ToolChoice, options *ResponsesProviderOptions) ([]map[string]any, any, []fantasy.CallWarning) {
	warnings := make([]fantasy.CallWarning, 0)
	var responsesTools []map[string]any

	if len(tools) == 0 {
		return nil, nil, nil
	}

	strictJSONSchema := false
	if options != nil && options.StrictJSONSchema != nil {
		strictJSONSchema = *options.StrictJSONSchema
	}

	for _, tool := range tools {
		if tool.GetType() == fantasy.ToolTypeFunction {
			ft, ok := tool.(fantasy.FunctionTool)
			if !ok {
				continue
			}
			responsesTools = append(responsesTools, map[string]any{
				"type":        "function",
				"name":        ft.Name,
				"description": ft.Description,
				"parameters":  ft.InputSchema,
				"strict":      strictJSONSchema,
			})
			continue
		}
		if tool.GetType() == fantasy.ToolTypeProviderDefined {
			pt, ok := tool.(fantasy.ProviderDefinedTool)
			if !ok {
				continue
			}
			if pt.ID == "web_search" {
				responsesTools = append(responsesTools, toWebSearchToolParam(pt))
				continue
			}
		}
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeUnsupportedTool,
			Tool:    tool,
			Message: "tool is not supported",
		})
	}

	if toolChoice == nil {
		return responsesTools, nil, warnings
	}

	switch *toolChoice {
	case fantasy.ToolChoiceAuto:
		return responsesTools, "auto", warnings
	case fantasy.ToolChoiceNone:
		return responsesTools, "none", warnings
	case fantasy.ToolChoiceRequired:
		return responsesTools, "required", warnings
	default:
		return responsesTools, map[string]any{
			"type": "function",
			"name": string(*toolChoice),
		}, warnings
	}
}

func toWebSearchToolParam(pt fantasy.ProviderDefinedTool) map[string]any {
	tool := map[string]any{"type": "web_search"}
	args := pt.Args
	if args == nil {
		return tool
	}
	switch size := args["search_context_size"].(type) {
	case SearchContextSize:
		if size != "" {
			tool["search_context_size"] = string(size)
		}
	case string:
		if size != "" {
			tool["search_context_size"] = size
		}
	}
	if domains, ok := args["allowed_domains"].([]string); ok && len(domains) > 0 {
		tool["filters"] = map[string]any{"allowed_domains": domains}
	}
	if loc, ok := args["user_location"].(*WebSearchUserLocation); ok && loc != nil {
		userLocation := map[string]any{}
		if loc.City != "" {
			userLocation["city"] = loc.City
		}
		if loc.Region != "" {
			userLocation["region"] = loc.Region
		}
		if loc.Country != "" {
			userLocation["country"] = loc.Country
		}
		if loc.Timezone != "" {
			userLocation["timezone"] = loc.Timezone
		}
		if len(userLocation) > 0 {
			tool["user_location"] = userLocation
		}
	}
	return tool
}

func mapResponsesFinishReason(reason string, hasFunctionCall bool) fantasy.FinishReason {
	switch reason {
	case "":
		if hasFunctionCall {
			return fantasy.FinishReasonToolCalls
		}
		return fantasy.FinishReasonStop
	case "max_tokens", "max_output_tokens":
		return fantasy.FinishReasonLength
	case "content_filter":
		return fantasy.FinishReasonContentFilter
	default:
		if hasFunctionCall {
			return fantasy.FinishReasonToolCalls
		}
		return fantasy.FinishReasonOther
	}
}

// abnormalFinishReason reports whether a Responses turn ended abnormally.
func abnormalFinishReason(reason fantasy.FinishReason) bool {
	switch reason {
	case fantasy.FinishReasonLength, fantasy.FinishReasonContentFilter:
		return true
	default:
		return false
	}
}

func responsesProviderMetadata(responseID string) fantasy.ProviderMetadata {
	if responseID == "" {
		return fantasy.ProviderMetadata{}
	}
	return fantasy.ProviderMetadata{
		Name: &ResponsesProviderMetadata{ResponseID: responseID},
	}
}

func webSearchCallToMetadata(itemID string, action *responsesAction) *WebSearchCallMetadata {
	meta := &WebSearchCallMetadata{ItemID: itemID}
	if action != nil && action.Type != "" {
		a := &WebSearchAction{
			Type:  action.Type,
			Query: action.Query,
		}
		for _, src := range action.Sources {
			a.Sources = append(a.Sources, WebSearchSource{
				Type: src.Type,
				URL:  src.URL,
			})
		}
		meta.Action = a
	}
	return meta
}

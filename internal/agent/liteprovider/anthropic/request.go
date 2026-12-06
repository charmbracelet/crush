//go:build liteprovider

package anthropic

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"charm.land/fantasy"
)

const maxExactIntFloat64 = float64(1<<53 - 1)

type messagesRequest struct {
	Model        string           `json:"model"`
	MaxTokens    int64            `json:"max_tokens"`
	System       []map[string]any `json:"system,omitempty"`
	Messages     []map[string]any `json:"messages"`
	Tools        []any            `json:"tools,omitempty"`
	ToolChoice   any              `json:"tool_choice,omitempty"`
	Temperature  *float64         `json:"temperature,omitempty"`
	TopP         *float64         `json:"top_p,omitempty"`
	TopK         *int64           `json:"top_k,omitempty"`
	Thinking     any              `json:"thinking,omitempty"`
	OutputConfig any              `json:"output_config,omitempty"`
	Stream       bool             `json:"stream,omitempty"`
}

func cacheControlJSON() map[string]any {
	return map[string]any{"type": "ephemeral"}
}

func textBlock(text string, cacheControl bool) map[string]any {
	block := map[string]any{"type": "text", "text": text}
	if cacheControl {
		block["cache_control"] = cacheControlJSON()
	}
	return block
}

// prepareParams builds the Messages API request body. It mirrors the SDK's
// prepareParams/toPrompt/toTools mapping.
func (a languageModel) prepareParams(call fantasy.Call) (*messagesRequest, []fantasy.CallWarning, error) {
	var warnings []fantasy.CallWarning

	providerOptions := &ProviderOptions{}
	if v, ok := call.ProviderOptions[Name]; ok {
		typed, ok := v.(*ProviderOptions)
		if !ok {
			return nil, nil, &fantasy.Error{Title: "invalid argument", Message: "anthropic provider options should be *anthropic.ProviderOptions"}
		}
		providerOptions = typed
	}

	sendReasoning := true
	if providerOptions.SendReasoning != nil {
		sendReasoning = *providerOptions.SendReasoning
	}

	systemBlocks, messages, promptWarnings := toPrompt(call.Prompt, sendReasoning)
	warnings = append(warnings, promptWarnings...)

	if call.FrequencyPenalty != nil {
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeUnsupportedSetting,
			Setting: "FrequencyPenalty",
		})
	}
	if call.PresencePenalty != nil {
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeUnsupportedSetting,
			Setting: "PresencePenalty",
		})
	}

	params := &messagesRequest{
		Model:     a.modelID,
		MaxTokens: 4096,
		System:    systemBlocks,
		Messages:  messages,
	}
	if call.MaxOutputTokens != nil {
		params.MaxTokens = *call.MaxOutputTokens
	}
	if call.Temperature != nil {
		params.Temperature = call.Temperature
	}
	if call.TopK != nil {
		params.TopK = call.TopK
	}
	if call.TopP != nil {
		params.TopP = call.TopP
	}

	switch {
	case providerOptions.Effort != nil:
		params.OutputConfig = map[string]any{"effort": string(*providerOptions.Effort)}
		params.Thinking = thinkingParam(providerOptions, a.modelID, true)
	case providerOptions.Thinking != nil:
		if providerOptions.Thinking.BudgetTokens == 0 {
			return nil, nil, &fantasy.Error{Title: "no budget", Message: "thinking requires budget"}
		}
		params.Thinking = thinkingParam(providerOptions, a.modelID, requiresAdaptiveThinking(a.modelID))
		if call.Temperature != nil {
			params.Temperature = nil
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "temperature",
				Details: "temperature is not supported when thinking is enabled",
			})
		}
		if call.TopP != nil {
			params.TopP = nil
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "TopP",
				Details: "TopP is not supported when thinking is enabled",
			})
		}
		if call.TopK != nil {
			params.TopK = nil
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedSetting,
				Setting: "TopK",
				Details: "TopK is not supported when thinking is enabled",
			})
		}
	case defaultsToAdaptiveThinking(a.modelID):
		params.Thinking = thinkingParam(providerOptions, a.modelID, true)
	}

	if len(call.Tools) > 0 {
		disableParallelToolUse := false
		if providerOptions.DisableParallelToolUse != nil {
			disableParallelToolUse = *providerOptions.DisableParallelToolUse
		}
		rawTools, toolChoice, toolWarnings := a.toTools(call.Tools, call.ToolChoice, disableParallelToolUse)
		params.Tools = rawTools
		params.ToolChoice = toolChoice
		warnings = append(warnings, toolWarnings...)
	}

	return params, warnings, nil
}

func thinkingParam(providerOptions *ProviderOptions, modelID string, adaptive bool) map[string]any {
	block := map[string]any{}
	if adaptive {
		block["type"] = "adaptive"
	} else {
		block["type"] = "enabled"
		block["budget_tokens"] = providerOptions.Thinking.BudgetTokens
	}
	if display, ok := resolveThinkingDisplay(providerOptions, modelID); ok {
		block["display"] = string(display)
	}
	return block
}

func resolveThinkingDisplay(providerOptions *ProviderOptions, modelID string) (ThinkingDisplay, bool) {
	if providerOptions != nil && providerOptions.ThinkingDisplay != nil && *providerOptions.ThinkingDisplay != "" {
		return *providerOptions.ThinkingDisplay, true
	}
	if defaultsToOmittedThinkingDisplay(modelID) {
		return ThinkingDisplaySummarized, true
	}
	return "", false
}

func defaultsToAdaptiveThinking(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(model, "claude-mythos-preview")
}

// requiresAdaptiveThinking reports whether the model rejects a manual
// budget_tokens configuration and must be sent adaptive thinking instead.
func requiresAdaptiveThinking(model string) bool {
	return defaultsToAdaptiveThinking(model) || defaultsToOmittedOpusThinkingDisplay(model)
}

var omittedThinkingDisplayFamilies = []string{
	"claude-opus-5",
	"claude-sonnet-5",
	"claude-fable-5",
	"claude-mythos-5",
}

func defaultsToOmittedThinkingDisplay(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	if defaultsToAdaptiveThinking(model) || defaultsToOmittedOpusThinkingDisplay(model) {
		return true
	}
	for _, family := range omittedThinkingDisplayFamilies {
		if strings.Contains(model, family) {
			return true
		}
	}
	return false
}

func defaultsToOmittedOpusThinkingDisplay(model string) bool {
	_, suffix, ok := strings.Cut(model, "claude-opus-4-")
	if !ok {
		return false
	}

	versionEnd := 0
	for versionEnd < len(suffix) && suffix[versionEnd] >= '0' && suffix[versionEnd] <= '9' {
		versionEnd++
	}
	if versionEnd == 0 || versionEnd > 2 {
		return false
	}
	minor, err := strconv.Atoi(suffix[:versionEnd])
	return err == nil && minor >= 7
}

type messageBlock struct {
	Role     fantasy.MessageRole
	Messages []fantasy.Message
}

func groupIntoBlocks(prompt fantasy.Prompt) []*messageBlock {
	var blocks []*messageBlock
	var currentBlock *messageBlock

	for _, msg := range prompt {
		switch msg.Role {
		case fantasy.MessageRoleSystem:
			if currentBlock == nil || currentBlock.Role != fantasy.MessageRoleSystem {
				currentBlock = &messageBlock{
					Role:     fantasy.MessageRoleSystem,
					Messages: []fantasy.Message{},
				}
				blocks = append(blocks, currentBlock)
			}
			currentBlock.Messages = append(currentBlock.Messages, msg)
		case fantasy.MessageRoleUser:
			if currentBlock == nil || currentBlock.Role != fantasy.MessageRoleUser {
				currentBlock = &messageBlock{
					Role:     fantasy.MessageRoleUser,
					Messages: []fantasy.Message{},
				}
				blocks = append(blocks, currentBlock)
			}
			currentBlock.Messages = append(currentBlock.Messages, msg)
		case fantasy.MessageRoleAssistant:
			if currentBlock == nil || currentBlock.Role != fantasy.MessageRoleAssistant {
				currentBlock = &messageBlock{
					Role:     fantasy.MessageRoleAssistant,
					Messages: []fantasy.Message{},
				}
				blocks = append(blocks, currentBlock)
			}
			currentBlock.Messages = append(currentBlock.Messages, msg)
		case fantasy.MessageRoleTool:
			if currentBlock == nil || currentBlock.Role != fantasy.MessageRoleUser {
				currentBlock = &messageBlock{
					Role:     fantasy.MessageRoleUser,
					Messages: []fantasy.Message{},
				}
				blocks = append(blocks, currentBlock)
			}
			currentBlock.Messages = append(currentBlock.Messages, msg)
		}
	}
	return blocks
}

func toPrompt(prompt fantasy.Prompt, sendReasoningData bool) ([]map[string]any, []map[string]any, []fantasy.CallWarning) {
	var systemBlocks []map[string]any
	var messages []map[string]any
	var warnings []fantasy.CallWarning

	blocks := groupIntoBlocks(prompt)
	finishedSystemBlock := false
	for _, block := range blocks {
		switch block.Role {
		case fantasy.MessageRoleSystem:
			if finishedSystemBlock {
				continue
			}
			finishedSystemBlock = true
			for _, msg := range block.Messages {
				for i, part := range msg.Content {
					cacheControl := partCacheControl(msg, i)
					text, ok := fantasy.AsMessagePart[fantasy.TextPart](part)
					if !ok {
						continue
					}
					systemBlocks = append(systemBlocks, textBlock(text.Text, cacheControl))
				}
			}

		case fantasy.MessageRoleUser:
			content := []any{}
			for _, msg := range block.Messages {
				if msg.Role == fantasy.MessageRoleUser {
					for i, part := range msg.Content {
						cacheControl := partCacheControl(msg, i)
						switch part.GetType() {
						case fantasy.ContentTypeText:
							text, ok := fantasy.AsMessagePart[fantasy.TextPart](part)
							if !ok {
								continue
							}
							content = append(content, textBlock(text.Text, cacheControl))
						case fantasy.ContentTypeFile:
							file, ok := fantasy.AsMessagePart[fantasy.FilePart](part)
							if !ok {
								continue
							}
							if fileBlock, warning := fileContentBlock(file, cacheControl); fileBlock != nil {
								content = append(content, fileBlock)
							} else if warning != nil {
								warnings = append(warnings, *warning)
							}
						}
					}
				} else if msg.Role == fantasy.MessageRoleTool {
					for i, part := range msg.Content {
						cacheControl := partCacheControl(msg, i)
						result, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part)
						if !ok {
							continue
						}
						toolResult, warning := toolResultBlock(result, cacheControl)
						if warning != nil {
							warnings = append(warnings, *warning)
						}
						if toolResult != nil {
							content = append(content, toolResult)
						}
					}
				}
			}
			if !hasVisibleUserContent(content) {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "dropping empty user message (contains neither user-facing content nor tool results)",
				})
				continue
			}
			messages = append(messages, map[string]any{"role": "user", "content": content})

		case fantasy.MessageRoleAssistant:
			content := []any{}
			for _, msg := range block.Messages {
				for i, part := range msg.Content {
					cacheControl := partCacheControl(msg, i)
					switch part.GetType() {
					case fantasy.ContentTypeText:
						text, ok := fantasy.AsMessagePart[fantasy.TextPart](part)
						if !ok {
							continue
						}
						content = append(content, textBlock(text.Text, cacheControl))
					case fantasy.ContentTypeReasoning:
						reasoning, ok := fantasy.AsMessagePart[fantasy.ReasoningPart](part)
						if !ok {
							continue
						}
						if !sendReasoningData {
							warnings = append(warnings, fantasy.CallWarning{
								Type:    fantasy.CallWarningTypeOther,
								Message: "sending reasoning content is disabled for this model",
							})
							continue
						}
						metadata := GetReasoningMetadata(part.Options())
						if metadata == nil {
							warnings = append(warnings, fantasy.CallWarning{
								Type:    fantasy.CallWarningTypeOther,
								Message: "unsupported reasoning metadata",
							})
							continue
						}
						switch {
						case metadata.Signature != "":
							content = append(content, map[string]any{
								"type":      "thinking",
								"thinking":  reasoning.Text,
								"signature": metadata.Signature,
							})
						case metadata.RedactedData != "":
							content = append(content, map[string]any{
								"type": "redacted_thinking",
								"data": metadata.RedactedData,
							})
						default:
							warnings = append(warnings, fantasy.CallWarning{
								Type:    fantasy.CallWarningTypeOther,
								Message: "unsupported reasoning metadata",
							})
						}
					case fantasy.ContentTypeToolCall:
						toolCall, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part)
						if !ok {
							continue
						}
						if toolCall.ProviderExecuted {
							input, warning := decodeToolCallInputAny(toolCall)
							if warning != nil {
								warnings = append(warnings, *warning)
							}
							content = append(content, map[string]any{
								"type":  "server_tool_use",
								"id":    toolCall.ToolCallID,
								"name":  toolCall.ToolName,
								"input": input,
							})
							continue
						}
						input, warning := decodeToolCallInputMap(toolCall)
						if warning != nil {
							warnings = append(warnings, *warning)
						}
						block := map[string]any{
							"type":  "tool_use",
							"id":    toolCall.ToolCallID,
							"name":  toolCall.ToolName,
							"input": input,
						}
						if cacheControl {
							block["cache_control"] = cacheControlJSON()
						}
						content = append(content, block)
					}
				}
			}
			if !hasVisibleAssistantContent(content) {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "dropping empty assistant message (contains neither user-facing content nor tool calls)",
				})
				continue
			}
			messages = append(messages, map[string]any{"role": "assistant", "content": content})
		}
	}
	return systemBlocks, messages, warnings
}

func partCacheControl(msg fantasy.Message, i int) bool {
	cacheControl := GetCacheControl(msg.Content[i].Options())
	if cacheControl == nil && i == len(msg.Content)-1 {
		cacheControl = GetCacheControl(msg.ProviderOptions)
	}
	return cacheControl != nil
}

func hasVisibleUserContent(content []any) bool {
	for _, raw := range content {
		block, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch block["type"] {
		case "text", "image", "document", "tool_result":
			return true
		}
	}
	return false
}

func hasVisibleAssistantContent(content []any) bool {
	for _, raw := range content {
		block, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch block["type"] {
		case "text", "tool_use", "server_tool_use":
			return true
		}
	}
	return false
}

func fileContentBlock(file fantasy.FilePart, cacheControl bool) (map[string]any, *fantasy.CallWarning) {
	switch {
	case strings.HasPrefix(file.MediaType, "image/"):
		block := map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": file.MediaType,
				"data":       base64.StdEncoding.EncodeToString(file.Data),
			},
		}
		if cacheControl {
			block["cache_control"] = cacheControlJSON()
		}
		return block, nil
	case file.MediaType == "application/pdf":
		block := map[string]any{
			"type": "document",
			"source": map[string]any{
				"type":       "base64",
				"media_type": file.MediaType,
				"data":       base64.StdEncoding.EncodeToString(file.Data),
			},
			"title": sanitizeAnthropicDocumentTitle(file.Filename),
		}
		if cacheControl {
			block["cache_control"] = cacheControlJSON()
		}
		return block, nil
	case strings.HasPrefix(file.MediaType, "text/"):
		block := map[string]any{
			"type": "document",
			"source": map[string]any{
				"type":       "text",
				"media_type": file.MediaType,
				"data":       string(file.Data),
			},
			"title": sanitizeAnthropicDocumentTitle(file.Filename),
		}
		if cacheControl {
			block["cache_control"] = cacheControlJSON()
		}
		return block, nil
	default:
		return nil, &fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeOther,
			Message: fmt.Sprintf("file part media type %s not supported", file.MediaType),
		}
	}
}

func toolResultBlock(result fantasy.ToolResultPart, cacheControl bool) (map[string]any, *fantasy.CallWarning) {
	block := map[string]any{
		"type":        "tool_result",
		"tool_use_id": result.ToolCallID,
	}
	switch result.Output.GetType() {
	case fantasy.ToolResultContentTypeText:
		content, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](result.Output)
		if !ok {
			return nil, nil
		}
		block["content"] = []any{textBlock(content.Text, false)}
	case fantasy.ToolResultContentTypeMedia:
		content, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](result.Output)
		if !ok {
			return nil, nil
		}
		blocks := []any{
			map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": content.MediaType,
					"data":       content.Data,
				},
			},
		}
		if content.Text != "" {
			blocks = append(blocks, textBlock(content.Text, false))
		}
		block["content"] = blocks
	case fantasy.ToolResultContentTypeError:
		content, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](result.Output)
		if !ok {
			return nil, nil
		}
		block["content"] = []any{textBlock(content.Error.Error(), false)}
		block["is_error"] = true
	default:
		return nil, nil
	}
	if cacheControl {
		block["cache_control"] = cacheControlJSON()
	}
	return block, nil
}

func decodeToolCallInputMap(toolCall fantasy.ToolCallPart) (map[string]any, *fantasy.CallWarning) {
	if strings.TrimSpace(toolCall.Input) == "" {
		return map[string]any{}, nil
	}
	var inputMap map[string]any
	if err := json.Unmarshal([]byte(toolCall.Input), &inputMap); err != nil {
		return map[string]any{}, &fantasy.CallWarning{
			Type: fantasy.CallWarningTypeOther,
			Message: fmt.Sprintf(
				"tool call %q has malformed input JSON; emitting empty arguments to preserve tool_use <-> tool_result pairing: %s",
				toolCall.ToolCallID, err,
			),
		}
	}
	if inputMap == nil {
		return map[string]any{}, nil
	}
	return inputMap, nil
}

func decodeToolCallInputAny(toolCall fantasy.ToolCallPart) (any, *fantasy.CallWarning) {
	if strings.TrimSpace(toolCall.Input) == "" {
		return nil, nil
	}
	var inputAny any
	if err := json.Unmarshal([]byte(toolCall.Input), &inputAny); err != nil {
		return nil, &fantasy.CallWarning{
			Type: fantasy.CallWarningTypeOther,
			Message: fmt.Sprintf(
				"server tool call %q has malformed input JSON; emitting empty arguments to preserve tool_use <-> tool_result pairing: %s",
				toolCall.ToolCallID, err,
			),
		}
	}
	return inputAny, nil
}

func (a languageModel) toTools(tools []fantasy.Tool, toolChoice *fantasy.ToolChoice, disableParallelToolCalls bool) ([]any, any, []fantasy.CallWarning) {
	var rawTools []any
	var warnings []fantasy.CallWarning

	for _, tool := range tools {
		switch tool.GetType() {
		case fantasy.ToolTypeFunction:
			ft, ok := tool.(fantasy.FunctionTool)
			if !ok {
				continue
			}
			required := []string{}
			var properties any
			if props, ok := ft.InputSchema["properties"]; ok {
				properties = props
			}
			if req, ok := ft.InputSchema["required"]; ok {
				if reqArr, ok := req.([]string); ok {
					required = reqArr
				}
			}
			schema := map[string]any{"type": "object"}
			if properties != nil {
				schema["properties"] = properties
			}
			if len(required) > 0 {
				schema["required"] = required
			}
			anthropicTool := map[string]any{
				"name":         ft.Name,
				"description":  ft.Description,
				"input_schema": schema,
			}
			if GetCacheControl(ft.ProviderOptions) != nil {
				anthropicTool["cache_control"] = cacheControlJSON()
			}
			rawTools = append(rawTools, anthropicTool)
		case fantasy.ToolTypeProviderDefined:
			pt, ok := asProviderDefinedTool(tool)
			if !ok {
				continue
			}
			if pt.ID == "web_search" {
				rawTools = append(rawTools, webSearchTool(pt))
				continue
			}
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedTool,
				Tool:    tool,
				Message: "tool is not supported",
			})
		default:
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedTool,
				Tool:    tool,
				Message: "tool is not supported",
			})
		}
	}

	var anthropicToolChoice any
	if toolChoice == nil {
		if disableParallelToolCalls {
			anthropicToolChoice = map[string]any{
				"type":                      "auto",
				"disable_parallel_tool_use": true,
			}
		}
		return rawTools, anthropicToolChoice, warnings
	}

	switch *toolChoice {
	case fantasy.ToolChoiceAuto:
		anthropicToolChoice = map[string]any{
			"type":                      "auto",
			"disable_parallel_tool_use": disableParallelToolCalls,
		}
	case fantasy.ToolChoiceRequired:
		anthropicToolChoice = map[string]any{
			"type":                      "any",
			"disable_parallel_tool_use": disableParallelToolCalls,
		}
	case fantasy.ToolChoiceNone:
		anthropicToolChoice = map[string]any{"type": "none"}
	default:
		anthropicToolChoice = map[string]any{
			"type":                      "tool",
			"name":                      string(*toolChoice),
			"disable_parallel_tool_use": disableParallelToolCalls,
		}
	}
	return rawTools, anthropicToolChoice, warnings
}

func asProviderDefinedTool(tool fantasy.Tool) (fantasy.ProviderDefinedTool, bool) {
	if pdt, ok := tool.(fantasy.ProviderDefinedTool); ok {
		return pdt, true
	}
	if ept, ok := tool.(fantasy.ExecutableProviderTool); ok {
		return ept.Definition(), true
	}
	return fantasy.ProviderDefinedTool{}, false
}

func webSearchTool(pt fantasy.ProviderDefinedTool) map[string]any {
	tool := map[string]any{
		"type": "web_search_20250305",
		"name": "web_search",
	}
	if pt.Args == nil {
		return tool
	}
	if domains := anyToStringSlice(pt.Args["allowed_domains"]); len(domains) > 0 {
		tool["allowed_domains"] = domains
	}
	if domains := anyToStringSlice(pt.Args["blocked_domains"]); len(domains) > 0 {
		tool["blocked_domains"] = domains
	}
	if maxUses, ok := anyToInt64(pt.Args["max_uses"]); ok && maxUses > 0 {
		tool["max_uses"] = maxUses
	}
	if loc := anyToUserLocation(pt.Args["user_location"]); loc != nil {
		tool["user_location"] = loc
	}
	return tool
}

func anyToStringSlice(v any) []string {
	switch typed := v.(type) {
	case []string:
		if len(typed) == 0 {
			return nil
		}
		out := make([]string, len(typed))
		copy(out, typed)
		return out
	case []any:
		if len(typed) == 0 {
			return nil
		}
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			s, ok := item.(string)
			if !ok || s == "" {
				continue
			}
			out = append(out, s)
		}
		if len(out) == 0 {
			return nil
		}
		return out
	default:
		return nil
	}
}

func anyToInt64(v any) (int64, bool) {
	switch typed := v.(type) {
	case int:
		return int64(typed), true
	case int8:
		return int64(typed), true
	case int16:
		return int64(typed), true
	case int32:
		return int64(typed), true
	case int64:
		return typed, true
	case uint:
		u64 := uint64(typed)
		if u64 > math.MaxInt64 {
			return 0, false
		}
		return int64(u64), true
	case uint8:
		return int64(typed), true
	case uint16:
		return int64(typed), true
	case uint32:
		return int64(typed), true
	case uint64:
		if typed > math.MaxInt64 {
			return 0, false
		}
		return int64(typed), true
	case float32:
		f := float64(typed)
		if math.Trunc(f) != f || math.IsNaN(f) || math.IsInf(f, 0) || f < -maxExactIntFloat64 || f > maxExactIntFloat64 {
			return 0, false
		}
		return int64(f), true
	case float64:
		if math.Trunc(typed) != typed || math.IsNaN(typed) || math.IsInf(typed, 0) || typed < -maxExactIntFloat64 || typed > maxExactIntFloat64 {
			return 0, false
		}
		return int64(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

type userLocation struct {
	City     string `json:"city,omitempty"`
	Region   string `json:"region,omitempty"`
	Country  string `json:"country,omitempty"`
	Timezone string `json:"timezone,omitempty"`
}

func anyToUserLocation(v any) *userLocation {
	switch typed := v.(type) {
	case *userLocation:
		return typed
	case userLocation:
		loc := typed
		return &loc
	case map[string]any:
		loc := &userLocation{}
		if city, ok := typed["city"].(string); ok {
			loc.City = city
		}
		if region, ok := typed["region"].(string); ok {
			loc.Region = region
		}
		if country, ok := typed["country"].(string); ok {
			loc.Country = country
		}
		if timezone, ok := typed["timezone"].(string); ok {
			loc.Timezone = timezone
		}
		if loc.City == "" && loc.Region == "" && loc.Country == "" && loc.Timezone == "" {
			return nil
		}
		return loc
	default:
		return nil
	}
}

var anthropicDocumentTitleDisallowed = regexp.MustCompile(`[^a-zA-Z0-9\s\-()\[\]]`)
var anthropicDocumentTitleWhitespace = regexp.MustCompile(`\s+`)

func sanitizeAnthropicDocumentTitle(filename string) string {
	replaced := anthropicDocumentTitleDisallowed.ReplaceAllString(filename, " ")
	collapsed := strings.TrimSpace(anthropicDocumentTitleWhitespace.ReplaceAllString(replaced, " "))
	if collapsed == "" {
		return "Document"
	}
	return collapsed
}

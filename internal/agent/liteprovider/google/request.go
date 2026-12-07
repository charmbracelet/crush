//go:build liteprovider && !nogoogle

package google

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"charm.land/fantasy"
)

type generateContentRequest struct {
	Contents          []wireContent         `json:"contents"`
	SystemInstruction *wireContent          `json:"systemInstruction,omitempty"`
	SafetySettings    []wireSafetySetting   `json:"safetySettings,omitempty"`
	Tools             []wireTool            `json:"tools,omitempty"`
	ToolConfig        *wireToolConfig       `json:"toolConfig,omitempty"`
	CachedContent     string                `json:"cachedContent,omitempty"`
	GenerationConfig  *wireGenerationConfig `json:"generationConfig,omitempty"`
}

type wireContent struct {
	Role  string     `json:"role,omitempty"`
	Parts []wirePart `json:"parts"`
}

type wirePart struct {
	Text             string                `json:"text,omitempty"`
	Thought          bool                  `json:"thought,omitempty"`
	ThoughtSignature string                `json:"thoughtSignature,omitempty"`
	FunctionCall     *wireFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *wireFunctionResponse `json:"functionResponse,omitempty"`
	InlineData       *wireBlob             `json:"inlineData,omitempty"`
}

type wireFunctionCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name,omitempty"`
	Args map[string]any `json:"args,omitempty"`
}

type wireFunctionResponse struct {
	ID       string         `json:"id,omitempty"`
	Name     string         `json:"name,omitempty"`
	Response map[string]any `json:"response"`
}

type wireBlob struct {
	MIMEType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
}

type wireSafetySetting struct {
	Category  string `json:"category"`
	Threshold string `json:"threshold"`
}

type wireThinkingConfig struct {
	IncludeThoughts bool   `json:"includeThoughts,omitempty"`
	ThinkingBudget  *int32 `json:"thinkingBudget,omitempty"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
}

type wireGenerationConfig struct {
	Temperature        *float32            `json:"temperature,omitempty"`
	TopP               *float32            `json:"topP,omitempty"`
	TopK               *float32            `json:"topK,omitempty"`
	MaxOutputTokens    int32               `json:"maxOutputTokens,omitempty"`
	PresencePenalty    *float32            `json:"presencePenalty,omitempty"`
	FrequencyPenalty   *float32            `json:"frequencyPenalty,omitempty"`
	ResponseMIMEType   string              `json:"responseMimeType,omitempty"`
	ResponseJSONSchema any                 `json:"responseJsonSchema,omitempty"`
	ThinkingConfig     *wireThinkingConfig `json:"thinkingConfig,omitempty"`
}

type wireTool struct {
	FunctionDeclarations []*wireFunctionDeclaration `json:"functionDeclarations,omitempty"`
}

type wireFunctionDeclaration struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Parameters  *wireSchema `json:"parameters,omitempty"`
}

type wireSchema struct {
	Type        string                 `json:"type,omitempty"`
	Description string                 `json:"description,omitempty"`
	Properties  map[string]*wireSchema `json:"properties,omitempty"`
	Items       *wireSchema            `json:"items,omitempty"`
	Required    []string               `json:"required,omitempty"`
}

type wireToolConfig struct {
	FunctionCallingConfig *wireFunctionCallingConfig `json:"functionCallingConfig,omitempty"`
}

type wireFunctionCallingConfig struct {
	Mode                 string   `json:"mode,omitempty"`
	AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
}

func (g *languageModel) prepareParams(call fantasy.Call) (*generateContentRequest, []fantasy.CallWarning, error) {
	providerOptions := &ProviderOptions{}
	if v, ok := call.ProviderOptions[Name]; ok {
		providerOptions, ok = v.(*ProviderOptions)
		if !ok {
			return nil, nil, &fantasy.Error{
				Title:   "invalid argument",
				Message: "google provider options should be *google.ProviderOptions",
			}
		}
	}

	isVertexAI := g.options.backend == backendVertex
	systemInstructions, contents, warnings := toGooglePrompt(call.Prompt, isVertexAI)

	if providerOptions.ThinkingConfig != nil {
		if providerOptions.ThinkingConfig.IncludeThoughts != nil &&
			*providerOptions.ThinkingConfig.IncludeThoughts &&
			strings.HasPrefix(g.provider, "google.vertex.") {
			warnings = append(warnings, fantasy.CallWarning{
				Type: fantasy.CallWarningTypeOther,
				Message: "The 'includeThoughts' option is only supported with the Google Vertex provider " +
					"and might not be supported or could behave unexpectedly with the current Google provider " +
					fmt.Sprintf("(%s)", g.provider),
			})
		}

		if providerOptions.ThinkingConfig.ThinkingBudget != nil &&
			*providerOptions.ThinkingConfig.ThinkingBudget < 128 {
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeOther,
				Message: "The 'thinking_budget' option can not be under 128 and will be set to 128 by default",
			})
			providerOptions.ThinkingConfig.ThinkingBudget = new(int64(128))
		}

		if providerOptions.ThinkingConfig.ThinkingLevel != nil &&
			providerOptions.ThinkingConfig.ThinkingBudget != nil {
			return nil, nil, &fantasy.Error{
				Title:   "invalid argument",
				Message: "thinking_level and thinking_budget are mutually exclusive",
			}
		}
	}

	isGemmaModel := strings.HasPrefix(strings.ToLower(g.modelID), "gemma-")

	if isGemmaModel && systemInstructions != nil && len(systemInstructions.Parts) > 0 {
		if len(contents) > 0 && contents[0].Role == "user" {
			systemParts := make([]string, 0, len(systemInstructions.Parts))
			for _, sp := range systemInstructions.Parts {
				systemParts = append(systemParts, sp.Text)
			}
			systemMsg := strings.Join(systemParts, "\n")
			contents[0].Parts = append([]wirePart{{Text: systemMsg + "\n\n"}}, contents[0].Parts...)
			systemInstructions = nil
		}
	}

	config := &wireGenerationConfig{}
	if call.MaxOutputTokens != nil {
		config.MaxOutputTokens = int32(*call.MaxOutputTokens) //nolint: gosec
	}
	if call.Temperature != nil {
		tmp := float32(*call.Temperature)
		config.Temperature = &tmp
	}
	if call.TopK != nil {
		tmp := float32(*call.TopK)
		config.TopK = &tmp
	}
	if call.TopP != nil {
		tmp := float32(*call.TopP)
		config.TopP = &tmp
	}
	if call.FrequencyPenalty != nil {
		tmp := float32(*call.FrequencyPenalty)
		config.FrequencyPenalty = &tmp
	}
	if call.PresencePenalty != nil {
		tmp := float32(*call.PresencePenalty)
		config.PresencePenalty = &tmp
	}

	if providerOptions.ThinkingConfig != nil {
		config.ThinkingConfig = &wireThinkingConfig{}
		if providerOptions.ThinkingConfig.IncludeThoughts != nil {
			config.ThinkingConfig.IncludeThoughts = *providerOptions.ThinkingConfig.IncludeThoughts
		}
		if providerOptions.ThinkingConfig.ThinkingBudget != nil {
			tmp := int32(*providerOptions.ThinkingConfig.ThinkingBudget) //nolint: gosec
			config.ThinkingConfig.ThinkingBudget = &tmp
		}
		if providerOptions.ThinkingConfig.ThinkingLevel != nil {
			config.ThinkingConfig.ThinkingLevel = *providerOptions.ThinkingConfig.ThinkingLevel
		}
	}

	req := &generateContentRequest{
		Contents:          contents,
		SystemInstruction: systemInstructions,
		GenerationConfig:  config,
	}

	for _, safetySetting := range providerOptions.SafetySettings {
		req.SafetySettings = append(req.SafetySettings, wireSafetySetting{
			Category:  safetySetting.Category,
			Threshold: safetySetting.Threshold,
		})
	}
	if providerOptions.CachedContent != "" {
		req.CachedContent = providerOptions.CachedContent
	}

	if len(call.Tools) > 0 {
		tools, toolChoice, toolWarnings := toGoogleTools(call.Tools, call.ToolChoice)
		req.Tools = []wireTool{{FunctionDeclarations: tools}}
		req.ToolConfig = toolChoice
		warnings = append(warnings, toolWarnings...)
	}

	return req, warnings, nil
}

func toGooglePrompt(prompt fantasy.Prompt, isVertexAI bool) (*wireContent, []wireContent, []fantasy.CallWarning) {
	var systemInstructions *wireContent
	var contents []wireContent
	var warnings []fantasy.CallWarning

	finishedSystemBlock := false
	for _, msg := range prompt {
		switch msg.Role {
		case fantasy.MessageRoleSystem:
			if finishedSystemBlock {
				// Skip multiple system messages separated by user or
				// assistant messages.
				continue
			}
			finishedSystemBlock = true

			var systemMessages []string
			for _, part := range msg.Content {
				text, ok := fantasy.AsMessagePart[fantasy.TextPart](part)
				if !ok || text.Text == "" {
					continue
				}
				systemMessages = append(systemMessages, text.Text)
			}
			if len(systemMessages) > 0 {
				systemInstructions = &wireContent{
					Parts: []wirePart{{Text: strings.Join(systemMessages, "\n")}},
				}
			}

		case fantasy.MessageRoleUser:
			var parts []wirePart
			for _, part := range msg.Content {
				switch part.GetType() {
				case fantasy.ContentTypeText:
					text, ok := fantasy.AsMessagePart[fantasy.TextPart](part)
					if !ok || text.Text == "" {
						continue
					}
					parts = append(parts, wirePart{Text: text.Text})
				case fantasy.ContentTypeFile:
					file, ok := fantasy.AsMessagePart[fantasy.FilePart](part)
					if !ok {
						continue
					}
					parts = append(parts, wirePart{
						InlineData: &wireBlob{
							Data:     base64.StdEncoding.EncodeToString(file.Data),
							MIMEType: file.MediaType,
						},
					})
				}
			}
			if len(parts) > 0 {
				contents = append(contents, wireContent{Role: "user", Parts: parts})
			}

		case fantasy.MessageRoleAssistant:
			var parts []wirePart
			var currentReasoningMetadata *ReasoningMetadata
			for _, part := range msg.Content {
				switch part.GetType() {
				case fantasy.ContentTypeReasoning:
					reasoning, ok := fantasy.AsMessagePart[fantasy.ReasoningPart](part)
					if !ok {
						continue
					}
					metadata, ok := reasoning.ProviderOptions[Name]
					if !ok {
						continue
					}
					reasoningMetadata, ok := metadata.(*ReasoningMetadata)
					if !ok {
						continue
					}
					currentReasoningMetadata = reasoningMetadata

				case fantasy.ContentTypeText:
					text, ok := fantasy.AsMessagePart[fantasy.TextPart](part)
					if !ok || text.Text == "" {
						continue
					}
					wirePart := wirePart{Text: text.Text}
					if currentReasoningMetadata != nil {
						wirePart.ThoughtSignature = encodeThoughtSignature(currentReasoningMetadata.Signature)
						currentReasoningMetadata = nil
					}
					parts = append(parts, wirePart)

				case fantasy.ContentTypeToolCall:
					toolCall, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part)
					if !ok {
						continue
					}

					var args map[string]any
					if err := json.Unmarshal([]byte(toolCall.Input), &args); err != nil {
						continue
					}
					functionCall := &wireFunctionCall{
						ID:   toolCall.ToolCallID,
						Name: toolCall.ToolName,
						Args: args,
					}
					// Vertex breaks with a 400 if this field is present.
					if isVertexAI {
						functionCall.ID = ""
					}
					wirePart := wirePart{FunctionCall: functionCall}
					if currentReasoningMetadata != nil {
						wirePart.ThoughtSignature = encodeThoughtSignature(currentReasoningMetadata.Signature)
						currentReasoningMetadata = nil
					}
					parts = append(parts, wirePart)
				}
			}
			if len(parts) > 0 {
				contents = append(contents, wireContent{Role: "model", Parts: parts})
			}

		case fantasy.MessageRoleTool:
			var parts, mediaParts []wirePart
			for _, part := range msg.Content {
				switch part.GetType() {
				case fantasy.ContentTypeToolResult:
					result, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part)
					if !ok {
						continue
					}
					var toolCall fantasy.ToolCallPart
					for _, m := range prompt {
						if m.Role != fantasy.MessageRoleAssistant {
							continue
						}
						for _, c := range m.Content {
							tc, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](c)
							if !ok {
								continue
							}
							if tc.ToolCallID == result.ToolCallID {
								toolCall = tc
								break
							}
						}
					}

					switch result.Output.GetType() {
					case fantasy.ToolResultContentTypeText:
						content, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](result.Output)
						if !ok {
							continue
						}
						functionResponse := &wireFunctionResponse{
							ID:       result.ToolCallID,
							Response: map[string]any{"result": content.Text},
							Name:     toolCall.ToolName,
						}
						if isVertexAI {
							functionResponse.ID = ""
						}
						parts = append(parts, wirePart{FunctionResponse: functionResponse})

					case fantasy.ToolResultContentTypeError:
						content, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](result.Output)
						if !ok {
							continue
						}
						functionResponse := &wireFunctionResponse{
							ID:       result.ToolCallID,
							Response: map[string]any{"result": content.Error.Error()},
							Name:     toolCall.ToolName,
						}
						if isVertexAI {
							functionResponse.ID = ""
						}
						parts = append(parts, wirePart{FunctionResponse: functionResponse})

					case fantasy.ToolResultContentTypeMedia:
						content, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](result.Output)
						if !ok {
							continue
						}
						text := content.Text
						blob, err := toolResultBlob(content)
						if err != nil {
							warnings = append(warnings, fantasy.CallWarning{
								Type:    fantasy.CallWarningTypeOther,
								Message: err.Error(),
							})
							if text == "" {
								text = fmt.Sprintf("The tool returned %s content that could not be attached.", content.MediaType)
							}
						} else {
							if text == "" {
								text = fmt.Sprintf("The tool returned %s content, attached after the tool results.", content.MediaType)
							}
							mediaParts = append(mediaParts, wirePart{InlineData: blob})
						}
						functionResponse := &wireFunctionResponse{
							ID:       result.ToolCallID,
							Response: map[string]any{"result": text},
							Name:     toolCall.ToolName,
						}
						if isVertexAI {
							functionResponse.ID = ""
						}
						parts = append(parts, wirePart{FunctionResponse: functionResponse})
					}
				}
			}
			// Media goes after every function response as sibling parts.
			parts = append(parts, mediaParts...)
			if len(parts) > 0 {
				contents = append(contents, wireContent{Role: "user", Parts: parts})
			}

		default:
			panic("unsupported message role: " + msg.Role)
		}
	}
	return systemInstructions, contents, warnings
}

func toolResultBlob(media fantasy.ToolResultOutputContentMedia) (*wireBlob, error) {
	kind, _, _ := strings.Cut(media.MediaType, "/")
	switch {
	case kind == "image", kind == "audio", kind == "video", media.MediaType == "application/pdf":
	default:
		return nil, fmt.Errorf("tool result media type %q not supported, sending text only", media.MediaType)
	}
	if _, err := base64.StdEncoding.DecodeString(media.Data); err != nil {
		return nil, fmt.Errorf("tool result media is not valid base64: %w", err)
	}
	return &wireBlob{Data: media.Data, MIMEType: media.MediaType}, nil
}

func toGoogleTools(tools []fantasy.Tool, toolChoice *fantasy.ToolChoice) ([]*wireFunctionDeclaration, *wireToolConfig, []fantasy.CallWarning) {
	var googleTools []*wireFunctionDeclaration
	var googleToolChoice *wireToolConfig
	var warnings []fantasy.CallWarning

	for _, tool := range tools {
		if tool.GetType() == fantasy.ToolTypeFunction {
			ft, ok := tool.(fantasy.FunctionTool)
			if !ok {
				continue
			}

			var required []string
			var properties map[string]any
			if props, ok := ft.InputSchema["properties"]; ok {
				properties, _ = props.(map[string]any)
			}
			if req, ok := ft.InputSchema["required"]; ok {
				if reqArr, ok := req.([]string); ok {
					required = reqArr
				}
			}
			googleTools = append(googleTools, &wireFunctionDeclaration{
				Name:        ft.Name,
				Description: ft.Description,
				Parameters: &wireSchema{
					Type:       "OBJECT",
					Properties: convertSchemaProperties(properties),
					Required:   required,
				},
			})
			continue
		}
		warnings = append(warnings, fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeUnsupportedTool,
			Tool:    tool,
			Message: "tool is not supported",
		})
	}

	if toolChoice == nil {
		return googleTools, googleToolChoice, warnings
	}
	switch *toolChoice {
	case fantasy.ToolChoiceAuto:
		googleToolChoice = &wireToolConfig{
			FunctionCallingConfig: &wireFunctionCallingConfig{Mode: "AUTO"},
		}
	case fantasy.ToolChoiceRequired:
		googleToolChoice = &wireToolConfig{
			FunctionCallingConfig: &wireFunctionCallingConfig{Mode: "ANY"},
		}
	case fantasy.ToolChoiceNone:
		googleToolChoice = &wireToolConfig{
			FunctionCallingConfig: &wireFunctionCallingConfig{Mode: "NONE"},
		}
	default:
		googleToolChoice = &wireToolConfig{
			FunctionCallingConfig: &wireFunctionCallingConfig{
				Mode:                 "ANY",
				AllowedFunctionNames: []string{string(*toolChoice)},
			},
		}
	}
	return googleTools, googleToolChoice, warnings
}

func convertSchemaProperties(parameters map[string]any) map[string]*wireSchema {
	properties := make(map[string]*wireSchema, len(parameters))
	for name, param := range parameters {
		properties[name] = convertToSchema(param)
	}
	return properties
}

func convertToSchema(param any) *wireSchema {
	schema := &wireSchema{Type: "STRING"}

	paramMap, ok := param.(map[string]any)
	if !ok {
		return schema
	}

	if desc, ok := paramMap["description"].(string); ok {
		schema.Description = desc
	}

	typeVal, hasType := paramMap["type"]
	if !hasType {
		return schema
	}
	typeStr, ok := typeVal.(string)
	if !ok {
		return schema
	}

	schema.Type = mapJSONTypeToGoogle(typeStr)

	switch typeStr {
	case "array":
		schema.Items = processArrayItems(paramMap)
	case "object":
		if props, ok := paramMap["properties"].(map[string]any); ok {
			schema.Properties = convertSchemaProperties(props)
		}
	}

	return schema
}

func processArrayItems(paramMap map[string]any) *wireSchema {
	items, ok := paramMap["items"].(map[string]any)
	if !ok {
		return nil
	}
	return convertToSchema(items)
}

func mapJSONTypeToGoogle(jsonType string) string {
	switch jsonType {
	case "string":
		return "STRING"
	case "number":
		return "NUMBER"
	case "integer":
		return "INTEGER"
	case "boolean":
		return "BOOLEAN"
	case "array":
		return "ARRAY"
	case "object":
		return "OBJECT"
	default:
		return "STRING"
	}
}

func encodeThoughtSignature(signature string) string {
	if signature == "" {
		return ""
	}
	return base64.StdEncoding.EncodeToString([]byte(signature))
}

func decodeThoughtSignature(encoded string) string {
	if encoded == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	return string(raw)
}

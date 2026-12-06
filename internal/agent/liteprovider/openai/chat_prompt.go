//go:build liteprovider

package openai

import (
	"encoding/base64"
	"fmt"
	"strings"

	"charm.land/fantasy"
)

// toChatMessages converts a fantasy prompt into Chat Completions messages.
func toChatMessages(prompt fantasy.Prompt) ([]chatMessage, []fantasy.CallWarning) {
	var messages []chatMessage
	var warnings []fantasy.CallWarning
	var media toolRunBuffer

	for _, msg := range prompt {
		messages = media.role(msg.Role, messages)
		switch msg.Role {
		case fantasy.MessageRoleSystem:
			var parts []string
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
					parts = append(parts, textPart.Text)
				}
			}
			if len(parts) == 0 {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "system prompt has no text parts",
				})
				continue
			}
			messages = append(messages, chatMessage{
				Role:    "system",
				Content: strings.Join(parts, "\n"),
			})

		case fantasy.MessageRoleUser:
			if len(msg.Content) == 1 && msg.Content[0].GetType() == fantasy.ContentTypeText {
				textPart, ok := fantasy.AsContentType[fantasy.TextPart](msg.Content[0])
				if !ok {
					warnings = append(warnings, fantasy.CallWarning{
						Type:    fantasy.CallWarningTypeOther,
						Message: "user message text part does not have the right type",
					})
					continue
				}
				messages = append(messages, chatMessage{Role: "user", Content: textPart.Text})
				continue
			}

			var content []chatContentPart
			for _, c := range msg.Content {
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
					content = append(content, chatContentPart{Type: "text", Text: textPart.Text})
				case fantasy.ContentTypeFile:
					filePart, ok := fantasy.AsContentType[fantasy.FilePart](c)
					if !ok {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: "user message file part does not have the right type",
						})
						continue
					}
					part, warning := chatFileContentPart(filePart)
					if warning != nil {
						warnings = append(warnings, *warning)
						continue
					}
					content = append(content, part)
				}
			}
			if len(content) == 0 {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "dropping empty user message (contains neither user-facing content nor tool results)",
				})
				continue
			}
			messages = append(messages, chatMessage{Role: "user", Content: content})

		case fantasy.MessageRoleAssistant:
			assistant := chatMessage{Role: "assistant"}
			var text string
			hasText := false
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
					text = textPart.Text
					hasText = true
				case fantasy.ContentTypeToolCall:
					toolCallPart, ok := fantasy.AsContentType[fantasy.ToolCallPart](c)
					if !ok {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: "assistant message tool call part does not have the right type",
						})
						continue
					}
					assistant.ToolCalls = append(assistant.ToolCalls, chatToolCall{
						ID:   toolCallPart.ToolCallID,
						Type: "function",
						Function: chatToolCallFunction{
							Name:      toolCallPart.ToolName,
							Arguments: toolCallPart.Input,
						},
					})
				}
			}
			if hasText {
				assistant.Content = text
			}
			if !hasText && len(assistant.ToolCalls) == 0 {
				warnings = append(warnings, fantasy.CallWarning{
					Type:    fantasy.CallWarningTypeOther,
					Message: "dropping empty assistant message (contains neither user-facing content nor tool calls)",
				})
				continue
			}
			messages = append(messages, assistant)

		case fantasy.MessageRoleTool:
			for _, c := range msg.Content {
				if c.GetType() != fantasy.ContentTypeToolResult {
					warnings = append(warnings, fantasy.CallWarning{
						Type:    fantasy.CallWarningTypeOther,
						Message: "tool message can only have tool result content",
					})
					continue
				}
				part, ok := fantasy.AsContentType[fantasy.ToolResultPart](c)
				if !ok {
					warnings = append(warnings, fantasy.CallWarning{
						Type:    fantasy.CallWarningTypeOther,
						Message: "tool message result part does not have the right type",
					})
					continue
				}
				switch part.Output.GetType() {
				case fantasy.ToolResultContentTypeText:
					output, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](part.Output)
					if !ok {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: "tool result output does not have the right type",
						})
						continue
					}
					messages = append(messages, chatMessage{
						Role:       "tool",
						ToolCallID: part.ToolCallID,
						Content:    output.Text,
					})
				case fantasy.ToolResultContentTypeError:
					output, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](part.Output)
					if !ok {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: "tool result output does not have the right type",
						})
						continue
					}
					messages = append(messages, chatMessage{
						Role:       "tool",
						ToolCallID: part.ToolCallID,
						Content:    output.Error.Error(),
					})
				case fantasy.ToolResultContentTypeMedia:
					output, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](part.Output)
					if !ok {
						warnings = append(warnings, fantasy.CallWarning{
							Type:    fantasy.CallWarningTypeOther,
							Message: "tool result output does not have the right type",
						})
						continue
					}
					placeholder := output.Text
					if placeholder == "" {
						placeholder = fmt.Sprintf("The tool returned %s content; see the following user message.", output.MediaType)
					}
					messages = append(messages, chatMessage{
						Role:       "tool",
						ToolCallID: part.ToolCallID,
						Content:    placeholder,
					})
					if mediaPart, warning := chatToolMediaPart(output); warning == nil {
						media.deferMessage(chatMessage{Role: "user", Content: []chatContentPart{mediaPart}})
					} else {
						warnings = append(warnings, *warning)
					}
				default:
					warnings = append(warnings, fantasy.CallWarning{
						Type:    fantasy.CallWarningTypeOther,
						Message: fmt.Sprintf("tool result output type %q not supported", part.Output.GetType()),
					})
				}
			}
		}
	}
	return media.close(messages), warnings
}

func chatFileContentPart(filePart fantasy.FilePart) (chatContentPart, *fantasy.CallWarning) {
	switch {
	case strings.HasPrefix(filePart.MediaType, "text/"):
		return chatContentPart{
			Type: "file",
			File: &chatFile{
				FileData: base64.StdEncoding.EncodeToString(filePart.Data),
			},
		}, nil
	case strings.HasPrefix(filePart.MediaType, "image/"):
		data := "data:" + filePart.MediaType + ";base64," + base64.StdEncoding.EncodeToString(filePart.Data)
		imageURL := &chatImageURL{URL: data}
		if providerOptions, ok := filePart.ProviderOptions[Name]; ok {
			if detail, ok := providerOptions.(*ProviderFileOptions); ok {
				imageURL.Detail = detail.ImageDetail
			}
		}
		return chatContentPart{Type: "image_url", ImageURL: imageURL}, nil
	case filePart.MediaType == "audio/wav":
		return chatContentPart{
			Type: "input_audio",
			InputAudio: &chatInputAudio{
				Data:   base64.StdEncoding.EncodeToString(filePart.Data),
				Format: "wav",
			},
		}, nil
	case filePart.MediaType == "audio/mpeg" || filePart.MediaType == "audio/mp3":
		return chatContentPart{
			Type: "input_audio",
			InputAudio: &chatInputAudio{
				Data:   base64.StdEncoding.EncodeToString(filePart.Data),
				Format: "mp3",
			},
		}, nil
	case filePart.MediaType == "application/pdf":
		dataStr := string(filePart.Data)
		if strings.HasPrefix(dataStr, "file-") {
			return chatContentPart{
				Type: "file",
				File: &chatFile{FileID: dataStr},
			}, nil
		}
		filename := filePart.Filename
		if filename == "" {
			filename = "part.pdf"
		}
		return chatContentPart{
			Type: "file",
			File: &chatFile{
				Filename: filename,
				FileData: "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(filePart.Data),
			},
		}, nil
	default:
		return chatContentPart{}, &fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeOther,
			Message: fmt.Sprintf("file part media type %s not supported", filePart.MediaType),
		}
	}
}

func chatToolMediaPart(output fantasy.ToolResultOutputContentMedia) (chatContentPart, *fantasy.CallWarning) {
	switch {
	case strings.HasPrefix(output.MediaType, "image/"):
		return chatContentPart{
			Type: "image_url",
			ImageURL: &chatImageURL{
				URL: "data:" + output.MediaType + ";base64," + output.Data,
			},
		}, nil
	case output.MediaType == "audio/wav", output.MediaType == "audio/mpeg", output.MediaType == "audio/mp3":
		format := "wav"
		if output.MediaType != "audio/wav" {
			format = "mp3"
		}
		return chatContentPart{
			Type:       "input_audio",
			InputAudio: &chatInputAudio{Data: output.Data, Format: format},
		}, nil
	default:
		return chatContentPart{}, &fantasy.CallWarning{
			Type:    fantasy.CallWarningTypeOther,
			Message: fmt.Sprintf("tool result media type %s not supported, sending text placeholder only", output.MediaType),
		}
	}
}

// toolRunBuffer holds media messages carrying tool-result media until the
// current run of tool messages ends, since a user message cannot sit inside a
// run of tool messages.
type toolRunBuffer struct {
	deferred []chatMessage
}

func (b *toolRunBuffer) role(role fantasy.MessageRole, messages []chatMessage) []chatMessage {
	if role == fantasy.MessageRoleTool {
		return messages
	}
	return b.flush(messages)
}

func (b *toolRunBuffer) deferMessage(msg chatMessage) {
	b.deferred = append(b.deferred, msg)
}

func (b *toolRunBuffer) close(messages []chatMessage) []chatMessage {
	return b.flush(messages)
}

func (b *toolRunBuffer) flush(messages []chatMessage) []chatMessage {
	if len(b.deferred) == 0 {
		return messages
	}
	messages = append(messages, b.deferred...)
	b.deferred = nil
	return messages
}

// toChatTools converts fantasy tools into Chat Completions tool definitions.
func toChatTools(tools []fantasy.Tool, toolChoice *fantasy.ToolChoice) ([]chatTool, any, []fantasy.CallWarning) {
	var chatTools []chatTool
	var warnings []fantasy.CallWarning
	for _, tool := range tools {
		if tool.GetType() != fantasy.ToolTypeFunction {
			warnings = append(warnings, fantasy.CallWarning{
				Type:    fantasy.CallWarningTypeUnsupportedTool,
				Tool:    tool,
				Message: "tool is not supported",
			})
			continue
		}
		ft, ok := tool.(fantasy.FunctionTool)
		if !ok {
			continue
		}
		strict := false
		chatTools = append(chatTools, chatTool{
			Type: "function",
			Function: chatFunctionDef{
				Name:        ft.Name,
				Description: ft.Description,
				Parameters:  ft.InputSchema,
				Strict:      &strict,
			},
		})
	}
	if toolChoice == nil {
		return chatTools, nil, warnings
	}
	switch *toolChoice {
	case fantasy.ToolChoiceAuto:
		return chatTools, "auto", warnings
	case fantasy.ToolChoiceNone:
		return chatTools, "none", warnings
	case fantasy.ToolChoiceRequired:
		return chatTools, "required", warnings
	default:
		return chatTools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name": string(*toolChoice),
			},
		}, warnings
	}
}

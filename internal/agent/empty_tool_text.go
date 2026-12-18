package agent

import (
	"errors"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/message"
)

// sanitizeEmptyToolText ensures no tool result reaches a provider with an
// empty or whitespace-only text block. Text-only and error tool results with
// blank content receive message.EmptyToolResultPlaceholder; media tool
// results with blank caption text have their caption cleared so the provider
// emits only the media block.
func sanitizeEmptyToolText(messages []fantasy.Message) []fantasy.Message {
	for i, msg := range messages {
		if msg.Role != fantasy.MessageRoleTool {
			continue
		}
		var content []fantasy.MessagePart
		for j, part := range msg.Content {
			result, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part)
			if !ok {
				continue
			}
			replacement, changed := sanitizeToolResultOutput(result.Output)
			if !changed {
				continue
			}
			if content == nil {
				content = append([]fantasy.MessagePart(nil), msg.Content...)
			}
			result.Output = replacement
			content[j] = result
		}
		if content != nil {
			messages[i].Content = content
		}
	}
	return messages
}

func sanitizeToolResultOutput(output fantasy.ToolResultOutputContent) (fantasy.ToolResultOutputContent, bool) {
	if output == nil {
		return nil, false
	}
	switch output.GetType() {
	case fantasy.ToolResultContentTypeText:
		text, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](output)
		if !ok || strings.TrimSpace(text.Text) != "" {
			return nil, false
		}
		return fantasy.ToolResultOutputContentText{
			Text: message.EmptyToolResultPlaceholder,
		}, true
	case fantasy.ToolResultContentTypeError:
		errOut, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](output)
		if !ok {
			return nil, false
		}
		if errOut.Error != nil && strings.TrimSpace(errOut.Error.Error()) != "" {
			return nil, false
		}
		return fantasy.ToolResultOutputContentError{
			Error: errors.New(message.EmptyToolResultPlaceholder),
		}, true
	case fantasy.ToolResultContentTypeMedia:
		media, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](output)
		if !ok || media.Text == "" || strings.TrimSpace(media.Text) != "" {
			return nil, false
		}
		media.Text = ""
		return media, true
	default:
		return nil, false
	}
}

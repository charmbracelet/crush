package agent

import (
	"errors"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools"
)

// emptyMediaNote replaces a tool's media when it carries no bytes, since
// providers reject an empty media block by failing the whole request.
const emptyMediaNote = "The tool returned empty media data, so there is nothing to show here."

// emptyMediaText is the text a tool result carries once its empty media is
// dropped, keeping whatever the tool said alongside it.
func emptyMediaText(text string) string {
	if text == "" {
		return emptyMediaNote
	}
	return text + "\n" + emptyMediaNote
}

// fillEmptyToolResults gives every tool result something to say. Some
// providers reject a blank text or empty media block by failing the whole
// request, and the result stays in the history, so the session would be
// stuck.
func fillEmptyToolResults(messages []fantasy.Message) []fantasy.Message {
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
			output, changed := fillEmptyOutput(result.Output)
			if !changed {
				continue
			}
			if content == nil {
				content = append([]fantasy.MessagePart(nil), msg.Content...)
			}
			result.Output = output
			content[j] = result
		}
		if content != nil {
			messages[i].Content = content
		}
	}
	return messages
}

// fillEmptyOutput returns what to send in place of output, and whether that
// differs from output.
func fillEmptyOutput(output fantasy.ToolResultOutputContent) (fantasy.ToolResultOutputContent, bool) {
	if text, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](output); ok {
		if isBlank(text.Text) {
			return fantasy.ToolResultOutputContentText{Text: tools.EmptyResultText}, true
		}
	} else if failure, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](output); ok {
		if isBlank(failure.Error.Error()) {
			return fantasy.ToolResultOutputContentError{Error: errors.New(tools.EmptyResultText)}, true
		}
	} else if media, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](output); ok {
		if media.Data == "" {
			return fantasy.ToolResultOutputContentText{Text: emptyMediaText(media.Text)}, true
		}
		// Media needs no caption, but a blank one is sent as a text block.
		if media.Text != "" && isBlank(media.Text) {
			media.Text = ""
			return media, true
		}
	}
	return output, false
}

func isBlank(text string) bool {
	return strings.TrimSpace(text) == ""
}

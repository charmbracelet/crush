package agent

import (
	"slices"

	"charm.land/fantasy/v2"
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

// dropEmptyToolMedia replaces every tool result whose media has no data with
// a text note, so no tool can put an empty media block on the wire.
func dropEmptyToolMedia(messages []fantasy.Message) []fantasy.Message {
	for i := range messages {
		if messages[i].Role != fantasy.RoleTool {
			continue
		}
		changed := false
		parts := slices.Clone(messages[i].Parts)
		for j := range parts {
			part := &parts[j]
			if part.Kind != fantasy.PartToolResult || part.ToolResult == nil {
				continue
			}
			tr := *part.ToolResult
			kept := make([]fantasy.Part, 0, len(tr.Parts))
			empty := false
			var texts []string
			for _, rp := range tr.Parts {
				if rp.Kind == fantasy.PartFile && rp.File != nil && len(rp.File.Data) == 0 {
					empty = true
					continue
				}
				if rp.Kind == fantasy.PartText {
					texts = append(texts, rp.Text)
					continue
				}
				kept = append(kept, rp)
			}
			if empty {
				// One text part carries whatever the tool said plus the
				// note, replacing the original text parts.
				kept = append(kept, fantasy.TextPart(emptyMediaText(joinText(texts))))
				tr.Parts = kept
				parts[j] = fantasy.ToolResultPart(tr)
				changed = true
			}
		}
		if changed {
			messages[i].Parts = parts
		}
	}
	return messages
}

// joinText joins text parts with newlines.
func joinText(texts []string) string {
	out := ""
	for i, t := range texts {
		if i > 0 {
			out += "\n"
		}
		out += t
	}
	return out
}

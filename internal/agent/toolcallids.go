package agent

import (
	"fmt"
	"log/slog"
	"maps"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/google"
	"github.com/charmbracelet/crush/internal/message"
)

// toolCallIDs gives every repeated tool call ID a fresh one, along with the
// result that answers it. Providers require unique call IDs, and a repeated
// one would be answered twice in the history. Generated IDs only depend on
// the calls before them, so they stay stable as a transcript grows.
type toolCallIDs struct {
	seen map[string]struct{}
	// latest maps an original ID to the ID of its most recent call.
	latest map[string]string
	// unanswered holds the calls of the latest assistant message that still
	// await a result, by original ID, so repeats inside one message pair
	// with their results in order.
	unanswered map[string][]string
	// inMessage maps an original ID to the first call issued with it in the
	// latest assistant message.
	inMessage map[string]string
}

func newToolCallIDs() *toolCallIDs {
	return &toolCallIDs{
		seen:       make(map[string]struct{}),
		latest:     make(map[string]string),
		unanswered: make(map[string][]string),
		inMessage:  make(map[string]string),
	}
}

// startAssistant marks the start of a new assistant message.
func (t *toolCallIDs) startAssistant() {
	clear(t.unanswered)
	clear(t.inMessage)
}

// reasoning returns the ID that reasoning naming a call of the latest
// assistant message should use. Gemini via OpenRouter pairs its thought
// signature with the call by this ID.
func (t *toolCallIDs) reasoning(id string) string {
	if renamed, ok := t.inMessage[id]; ok {
		return renamed
	}
	return id
}

// call returns the ID to use for a call issued with the given ID.
func (t *toolCallIDs) call(id string) string {
	renamed := id
	if _, dup := t.seen[id]; dup {
		for n := 1; ; n++ {
			renamed = fmt.Sprintf("%s_%d", id, n)
			if _, taken := t.seen[renamed]; !taken {
				break
			}
		}
		slog.Warn("Renaming duplicate tool call ID", "tool_call_id", id, "new_tool_call_id", renamed)
	}
	t.seen[renamed] = struct{}{}
	t.latest[id] = renamed
	t.unanswered[id] = append(t.unanswered[id], renamed)
	if _, ok := t.inMessage[id]; !ok {
		t.inMessage[id] = renamed
	}
	return renamed
}

// result returns the ID of the call that a result with the given ID
// answers: the next unanswered call of the latest assistant message, else
// the most recent call with that ID, which a late result may belong to.
func (t *toolCallIDs) result(id string) string {
	if ids := t.unanswered[id]; len(ids) > 0 {
		t.unanswered[id] = ids[1:]
		return ids[0]
	}
	if renamed, ok := t.latest[id]; ok {
		return renamed
	}
	return id
}

// uniqueToolCallIDs renames repeated tool call IDs in a stored transcript.
// Messages are copied, not mutated.
func uniqueToolCallIDs(msgs []message.Message) []message.Message {
	ids := newToolCallIDs()
	out := make([]message.Message, len(msgs))
	for i, m := range msgs {
		out[i] = m
		if m.Role == message.Assistant {
			ids.startAssistant()
		}
		parts := make([]message.ContentPart, len(m.Parts))
		for j, part := range m.Parts {
			switch p := part.(type) {
			case message.ToolCall:
				p.ID = ids.call(p.ID)
				part = p
			case message.ToolResult:
				p.ToolCallID = ids.result(p.ToolCallID)
				part = p
			}
			parts[j] = part
		}
		for j, part := range parts {
			if r, ok := part.(message.ReasoningContent); ok && r.ToolID != "" {
				r.ToolID = ids.reasoning(r.ToolID)
				parts[j] = r
			}
		}
		out[i].Parts = parts
	}
	return out
}

// uniqueMessageToolCallIDs renames repeated tool call IDs in a prompt,
// including repeats within one assistant message. Messages are copied, not
// mutated.
func uniqueMessageToolCallIDs(msgs []fantasy.Message) []fantasy.Message {
	ids := newToolCallIDs()
	out := make([]fantasy.Message, len(msgs))
	for i, m := range msgs {
		out[i] = m
		if m.Role == fantasy.MessageRoleAssistant {
			ids.startAssistant()
		}
		content := make([]fantasy.MessagePart, len(m.Content))
		for j, part := range m.Content {
			if tc, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part); ok {
				tc.ToolCallID = ids.call(tc.ToolCallID)
				part = tc
			} else if tr, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part); ok {
				tr.ToolCallID = ids.result(tr.ToolCallID)
				part = tr
			}
			content[j] = part
		}
		for j, part := range content {
			if r, ok := fantasy.AsMessagePart[fantasy.ReasoningPart](part); ok {
				if meta, ok := r.ProviderOptions[google.Name].(*google.ReasoningMetadata); ok && meta != nil && meta.ToolID != "" {
					if renamed := ids.reasoning(meta.ToolID); renamed != meta.ToolID {
						renamedMeta := *meta
						renamedMeta.ToolID = renamed
						r.ProviderOptions = maps.Clone(r.ProviderOptions)
						r.ProviderOptions[google.Name] = &renamedMeta
						content[j] = r
					}
				}
			}
		}
		out[i].Content = content
	}
	return out
}

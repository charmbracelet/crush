package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/redact"
)

const (
	// omittedResult answers a tool call whose result a plugin took out of a
	// request, as no call may go without one.
	omittedResult = "[The result of this call was left out.]"

	// omittedStart goes ahead of a reply of the model that ended up first
	// because a plugin took out what was before it. Some providers want the
	// user to begin.
	omittedStart = "[The start of the conversation was left out.]"
)

// askAboutRequest lets the plugins change what a request sends: the system
// prompt, the messages and which tools the model is offered. The next request
// starts from what Crush would send again. It returns an error only if ctx
// ended meanwhile.
func (a *sessionAgent) askAboutRequest(ctx context.Context, call SessionAgentCall, step int, request *fantasy.PrepareStepResult) error {
	if !a.plugins.HandlesEvent(lua.EventRequest) {
		return nil
	}
	offered := []string{}
	if !request.DisableAllTools {
		offered = toolNames(request.Tools)
	}
	outline := outlineRequest(request.Messages)
	ev := a.plugins.EmitChecked(ctx, lua.EventRequest, "", lua.Event{
		"session":  call.SessionID,
		"provider": call.Model.ModelCfg.Provider,
		"model":    call.Model.ModelCfg.Model,
		"step":     call.continuation.stepsTaken + step + 1,
		"system":   outline.system,
		"messages": outline.entries,
		"tools":    offered,
	}, func(ev lua.Event) error {
		messages, err := outline.rebuild(ctx, ev)
		if err == nil {
			request.Messages = messages
		}
		return err
	})
	if err := ctx.Err(); err != nil {
		return err
	}
	if keep := ev.Texts("tools"); !slices.Equal(keep, offered) {
		request.Tools = slices.DeleteFunc(slices.Clone(request.Tools), func(tool fantasy.AgentTool) bool {
			return !slices.Contains(keep, tool.Info().Name)
		})
		request.Tools = markLastToolForCache(request.Tools, a.getCacheControlOptions())
	}
	return nil
}

// requestOutline is what plugins get to see of a request's messages. There
// is more to a message than that, such as signed reasoning, images and cache
// markers, so each entry has an ID that leads back to what it was made of.
type requestOutline struct {
	messages []fantasy.Message
	system   string
	entries  []map[string]any
	origins  map[string]entryOrigin
}

// entryOrigin is what an entry was made of: a message, or one of the results
// in the message of a tool.
type entryOrigin struct {
	entry   map[string]any
	message fantasy.Message
	result  fantasy.ToolResultPart
}

func outlineRequest(messages []fantasy.Message) *requestOutline {
	o := &requestOutline{messages: messages, origins: make(map[string]entryOrigin)}
	add := func(id string, origin entryOrigin) {
		origin.entry["id"] = id
		o.entries = append(o.entries, origin.entry)
		o.origins[id] = origin
	}
	toolOf := make(map[string]string) // by call ID
	for i, msg := range messages {
		id := fmt.Sprint(i + 1)
		switch msg.Role {
		case fantasy.MessageRoleSystem:
			o.system = joinedText(msg)
		case fantasy.MessageRoleTool:
			for j, part := range msg.Content {
				result, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part)
				if !ok {
					continue
				}
				add(fmt.Sprintf("%s.%d", id, j+1), entryOrigin{message: msg, result: result, entry: map[string]any{
					"role":        string(msg.Role),
					"text":        "",
					"tool_calls":  []any{},
					"tool_result": outlineResult(result, toolOf[result.ToolCallID]).Fields(),
				}})
			}
		default:
			calls := []any{}
			for _, part := range msg.Content {
				if call, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part); ok {
					toolOf[call.ToolCallID] = call.ToolName
					calls = append(calls, outlineCall(call).Fields())
				}
			}
			add(id, entryOrigin{message: msg, entry: map[string]any{
				"role":       string(msg.Role),
				"text":       joinedText(msg),
				"tool_calls": calls,
			}})
		}
	}
	return o
}

func joinedText(msg fantasy.Message) string {
	var texts []string
	for _, part := range msg.Content {
		if text, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok {
			texts = append(texts, text.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func outlineCall(call fantasy.ToolCallPart) lua.MessageCall {
	return lua.MessageCall{ID: call.ToolCallID, Name: call.ToolName, Input: lua.ToolInput(call.Input)}
}

func outlineResult(result fantasy.ToolResultPart, tool string) lua.MessageResult {
	outline := lua.MessageResult{ID: result.ToolCallID, Name: tool}
	if text, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](result.Output); ok {
		outline.Text = text.Text
	} else if failure, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](result.Output); ok {
		outline.Text, outline.Error = failure.Error.Error(), true
	} else if media, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](result.Output); ok {
		outline.Text = cmp.Or(media.Text, "["+media.MediaType+"]")
	}
	return outline
}

// rebuild returns the messages to send now that a handler is done with the
// outline. Messages it left alone are the ones Crush would have sent. Secrets
// in what it added are hidden, as in the output of tools. It returns an error
// for a conversation that makes no sense to a provider.
func (o *requestOutline) rebuild(ctx context.Context, ev lua.Event) ([]fantasy.Message, error) {
	system := ev.Text("system")
	entries, changed := ev["messages"].([]any)
	if !changed {
		if system == o.system {
			return o.messages, nil
		}
		for _, entry := range o.entries {
			entries = append(entries, entry)
		}
	}

	var conversation []fantasy.Message
	var results toolReplies
	for i, entry := range entries {
		if err := o.restore(ctx, entry, &conversation, &results); err != nil {
			return nil, fmt.Errorf("item %d of messages: %w", i+1, err)
		}
	}
	if len(conversation) == 0 {
		return nil, errors.New("messages must not be empty")
	}

	messages := o.systemMessage(ctx, system)
	if conversation[0].Role == fantasy.MessageRoleAssistant {
		messages = append(messages, fantasy.NewUserMessage(omittedStart))
	}
	for _, msg := range conversation {
		messages = append(messages, msg)
		if reply, ok := results.answer(msg); ok {
			messages = append(messages, reply)
		}
	}
	if messages[len(messages)-1].Role == fantasy.MessageRoleAssistant {
		return nil, errors.New("messages must end with one of the user or of a tool, for the model to reply to")
	}
	// Providers take only so many cache markers, so a message that a plugin
	// sends more than once has its own only once.
	marked := make(map[uintptr]bool)
	for i, msg := range messages {
		marker := reflect.ValueOf(msg.ProviderOptions).Pointer()
		if marker != 0 && marked[marker] {
			messages[i].ProviderOptions = nil
		}
		marked[marker] = true
	}
	return uniqueMessageToolCallIDs(messages), nil
}

// systemMessage returns the start of the conversation, which has the system
// prompt if there is one.
func (o *requestOutline) systemMessage(ctx context.Context, text string) []fantasy.Message {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	system := fantasy.NewSystemMessage(redact.Added(ctx, o.system, text))
	for _, msg := range o.messages {
		if msg.Role == fantasy.MessageRoleSystem {
			system.ProviderOptions = msg.ProviderOptions
			if text == o.system {
				system = msg
			}
		}
	}
	return []fantasy.Message{system}
}

// restore adds what an entry stands for to the conversation or, if it is a
// tool's, to the results.
func (o *requestOutline) restore(ctx context.Context, entry any, conversation *[]fantasy.Message, results *toolReplies) error {
	fields, ok := entry.(map[string]any)
	if !ok {
		return errors.New("must be a table")
	}
	id, _ := fields["id"].(string)
	origin, known := o.origins[id]
	known = known && fields["role"] == origin.entry["role"]
	if !known {
		origin = entryOrigin{}
	}
	untouched := known && lua.Same(origin.entry, fields)

	switch role, _ := fields["role"].(string); fantasy.MessageRole(role) {
	case fantasy.MessageRoleTool:
		reply := toolReply{result: origin.result, options: origin.message.ProviderOptions}
		if !untouched {
			if err := reply.edit(ctx, fields["tool_result"]); err != nil {
				return err
			}
		}
		*results = append(*results, reply)
	case fantasy.MessageRoleUser, fantasy.MessageRoleAssistant:
		msg := origin.message
		if !untouched {
			calls, err := callsOf(fields["tool_calls"])
			if err != nil {
				return err
			}
			text, isText := fields["text"].(string)
			if !isText && fields["text"] != nil {
				return errors.New("text must be a string")
			}
			was, _ := origin.entry["text"].(string)
			msg.Role = fantasy.MessageRole(role)
			msg.Content = editContent(ctx, msg.Content, redact.Added(ctx, was, text), known && text == was, calls)
			if !slices.ContainsFunc(msg.Content, isNotReasoning) {
				return nil // nothing is left of it
			}
		}
		*conversation = append(*conversation, msg)
	default:
		return fmt.Errorf("there is no role %q; the roles are user, assistant and tool", role)
	}
	return nil
}

func isNotReasoning(part fantasy.MessagePart) bool {
	return part.GetType() != fantasy.ContentTypeReasoning
}

// editContent returns the content of a message with other text, unless that
// is the same, and other tool calls. The rest stays, and stays in its place,
// which signed reasoning depends on.
func editContent(ctx context.Context, content []fantasy.MessagePart, text string, sameText bool, calls []lua.MessageCall) []fantasy.MessagePart {
	if strings.TrimSpace(text) == "" {
		text = "" // Some providers refuse a text that is blank.
	}
	var edited []fantasy.MessagePart
	for _, part := range content {
		if _, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok && !sameText {
			if text == "" {
				continue
			}
			part, text = fantasy.TextPart{Text: text, ProviderOptions: part.Options()}, ""
		} else if call, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part); ok {
			i := slices.IndexFunc(calls, func(c lua.MessageCall) bool { return c.ID == call.ToolCallID })
			if i < 0 {
				continue
			}
			if !lua.Same(outlineCall(call).Fields(), calls[i].Fields()) {
				call.ToolName, call.Input = calls[i].Name, redact.JSON(ctx, string(calls[i].Input))
				part = call
			}
			calls = slices.Delete(calls, i, i+1)
		}
		edited = append(edited, part)
	}
	if text != "" && !sameText {
		// There was no text whose place it could take.
		at := slices.IndexFunc(edited, isNotReasoning)
		if at < 0 {
			at = len(edited)
		}
		edited = slices.Insert(edited, at, fantasy.MessagePart(fantasy.TextPart{Text: text}))
	}
	for _, call := range calls {
		edited = append(edited, fantasy.ToolCallPart{ToolCallID: call.ID, ToolName: call.Name, Input: redact.JSON(ctx, string(call.Input))})
	}
	return edited
}

// callsOf reads the tool_calls of an entry.
func callsOf(value any) ([]lua.MessageCall, error) {
	items, ok := lua.List(value)
	if !ok && value != nil {
		return nil, errors.New("tool_calls must be a list")
	}
	var calls []lua.MessageCall
	for i, item := range items {
		fields, _ := item.(map[string]any)
		id, _ := fields["id"].(string)
		name, _ := fields["name"].(string)
		if id == "" || name == "" {
			return nil, fmt.Errorf("item %d of tool_calls needs an id and a name", i+1)
		}
		input, ok := fields["input"].(json.RawMessage)
		if !ok {
			input, _ = json.Marshal(fields["input"])
		}
		if !strings.HasPrefix(string(input), "{") {
			input = json.RawMessage("{}")
		}
		calls = append(calls, lua.MessageCall{ID: id, Name: name, Input: input})
	}
	return calls, nil
}

// toolReply is the result of a tool call, with the options of the message it
// is from.
type toolReply struct {
	result  fantasy.ToolResultPart
	options fantasy.ProviderOptions
}

// edit changes the reply to what the tool_result of an entry says. While the
// text is the same the output stays, which may be a picture that the handler
// does not see.
func (r *toolReply) edit(ctx context.Context, value any) error {
	fields, _ := value.(map[string]any)
	id, _ := fields["id"].(string)
	text, isText := fields["text"].(string)
	if id == "" || !isText {
		return errors.New("tool_result needs the id of the call and a text")
	}
	r.result.ToolCallID = id
	was, failed := outlineResult(r.result, ""), fields["error"] == true
	if r.result.Output != nil && text == was.Text && failed == was.Error {
		return nil
	}
	text = redact.Added(ctx, was.Text, text)
	r.result.Output = fantasy.ToolResultOutputContentText{Text: text}
	if failed {
		r.result.Output = fantasy.ToolResultOutputContentError{Error: errors.New(text)}
	}
	return nil
}

// toolReplies are the results in a conversation, in its order.
type toolReplies []toolReply

// answer takes the results of the calls in msg out of the list and returns
// the message with them, which has to come right after msg, and false if
// there are no calls. Results of calls that are gone never come out.
func (r *toolReplies) answer(msg fantasy.Message) (fantasy.Message, bool) {
	var open []string
	for _, part := range msg.Content {
		if call, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part); ok && !call.ProviderExecuted {
			open = append(open, call.ToolCallID)
		}
	}
	if len(open) == 0 {
		return fantasy.Message{}, false
	}
	answer := fantasy.Message{Role: fantasy.MessageRoleTool}
	var rest toolReplies
	for _, reply := range *r {
		i := slices.Index(open, reply.result.ToolCallID)
		if i < 0 {
			rest = append(rest, reply)
			continue
		}
		open = slices.Delete(open, i, i+1)
		answer.Content = append(answer.Content, reply.result)
		if answer.ProviderOptions == nil {
			answer.ProviderOptions = reply.options
		}
	}
	*r = rest
	for _, id := range open {
		answer.Content = append(answer.Content, fantasy.ToolResultPart{
			ToolCallID: id,
			Output:     fantasy.ToolResultOutputContentText{Text: omittedResult},
		})
	}
	return answer, true
}

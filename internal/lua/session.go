package lua

import (
	"cmp"
	"encoding/json"

	glua "github.com/yuin/gopher-lua"
)

// Events of sessions. See also [EventSessionChange].
const (
	// EventSessionStart fires when Crush creates a session or goes on with
	// one from an earlier run. The fields are session and source, startup or
	// resume.
	EventSessionStart = "session_start"
	// EventPreSessionChange fires before the user goes to another session. The
	// fields are those of [EventSessionChange], and session is "" for a new
	// one.
	EventPreSessionChange = "pre_session_change"
	// EventSessionEnd fires when Crush exits, with session, "" if none was
	// open, and reason.
	EventSessionEnd = "session_end"
)

// Requests to the [Host] about sessions, by ID. Those without a result answer
// nil.
type (
	// GetSession asks for a session. The result is a [*Session], nil if ID is
	// "".
	GetSession struct{ ID string }

	// ListSessions asks for the user's sessions, newest first. The result is
	// a []Session.
	ListSessions struct{}

	// ListMessages asks for the messages of a session, oldest first. The
	// result is a []Message.
	ListMessages struct{ Session string }

	// NewSession creates a session and shows it to the user, if there is a
	// UI. The result is a [*Session].
	NewSession struct{ Title string }

	// OpenSession shows a session to the user. The [UI] gets it too.
	OpenSession struct{ ID string }

	// RenameSession changes the title of a session.
	RenameSession struct{ ID, Title string }

	// DeleteSession stops what the agent does in a session and deletes it.
	DeleteSession struct{ ID string }

	// ForkSession copies the messages of a session into a new one, up to but
	// without the message Before, or all of them if that is "". The result is
	// the new [*Session].
	ForkSession struct{ ID, Before string }
)

// Session describes a session to plugins.
type Session struct {
	ID       string
	Title    string
	Created  int64 // in Unix seconds, as is Updated
	Updated  int64
	Messages int64
	Cost     float64
	// Input and Output are the tokens of the last request and its reply.
	Input  int64
	Output int64
	// Context is the share of the model's context window that they fill, or
	// nil if the window is not known.
	Context *float64
}

func (s *Session) fields() map[string]any {
	fields := map[string]any{
		"id":       s.ID,
		"title":    s.Title,
		"created":  s.Created,
		"updated":  s.Updated,
		"messages": s.Messages,
		"cost":     s.Cost,
		"tokens":   map[string]any{"input": s.Input, "output": s.Output},
	}
	if s.Context != nil {
		fields["context"] = *s.Context
	}
	return fields
}

// Message is a message of a session as plugins see it.
type Message struct {
	ID       string
	Role     string // user, assistant, tool or, for a card, plugin
	Text     string
	Thinking string
	Created  int64  // in Unix seconds
	Provider string // of the model that wrote the message, as is Model
	Model    string
	// Summary marks the messages that compacting the session left in place
	// of those before.
	Summary     bool
	ToolCalls   []MessageCall
	ToolResults []MessageResult
	Card        *MessageCard
}

// MessageCall is a call of a tool in a message.
type MessageCall struct {
	ID    string
	Name  string
	Input json.RawMessage
}

// ToolInput returns the input of a tool call as a plugin gets it. One that is
// not an object, which no tool accepts either, is an empty one.
func ToolInput(input string) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(input), &fields) != nil || fields == nil {
		return json.RawMessage("{}")
	}
	return json.RawMessage(input)
}

// MessageResult is what a call of a tool came to.
type MessageResult struct {
	ID    string // of the call
	Name  string
	Text  string
	Error bool
	// Data is what the tool of a plugin returned besides the text, if it did.
	// A plugin can find there what it did in an earlier run of Crush.
	Data json.RawMessage
}

// MessageCard is what a plugin added to the chat with crush.chat.add.
type MessageCard struct {
	Plugin string
	Kind   string
	Data   json.RawMessage
}

func (m *Message) fields() map[string]any {
	calls := make([]any, len(m.ToolCalls))
	for i, call := range m.ToolCalls {
		calls[i] = call.Fields()
	}
	results := make([]any, len(m.ToolResults))
	for i, result := range m.ToolResults {
		results[i] = result.Fields()
	}
	fields := map[string]any{
		"id":           m.ID,
		"role":         m.Role,
		"text":         m.Text,
		"thinking":     m.Thinking,
		"created":      m.Created,
		"provider":     emptyIsNil(m.Provider),
		"model":        emptyIsNil(m.Model),
		"tool_calls":   calls,
		"tool_results": results,
	}
	if m.Summary {
		fields["summary"] = true
	}
	if m.Card != nil {
		fields["card"] = map[string]any{"plugin": m.Card.Plugin, "kind": m.Card.Kind, "data": m.Card.Data}
	}
	return fields
}

// Fields are the names a call has in Lua, here and in [EventRequest].
func (c MessageCall) Fields() map[string]any {
	return map[string]any{"id": c.ID, "name": c.Name, "input": c.Input}
}

// Fields are the names a result has in Lua, here and in [EventRequest].
func (r MessageResult) Fields() map[string]any {
	fields := map[string]any{"id": r.ID, "name": emptyIsNil(r.Name), "text": r.Text, "error": r.Error}
	if len(r.Data) > 0 {
		fields["data"] = r.Data
	}
	return fields
}

// sessionModule adds crush.session. What can't be done returns nil and why.
func sessionModule(p *Plugin, L *glua.LState, crush *glua.LTable) {
	L.SetFuncs(namespace(L, crush, "session"), map[string]glua.LGFunction{
		"current":  func(L *glua.LState) int { return p.query(L, GetSession{p.m.Session()}) },
		"list":     func(L *glua.LState) int { return p.query(L, ListSessions{}) },
		"messages": func(L *glua.LState) int { return p.query(L, ListMessages{p.sessionArg(L, 1)}) },
		"new":      func(L *glua.LState) int { return p.query(L, NewSession{validText(L.OptString(1, ""))}) },
		"open":     func(L *glua.LState) int { return p.order(L, OpenSession{L.CheckString(1)}) },
		// rename(title, id) is for the current session unless there is an id.
		"rename": func(L *glua.LState) int {
			return p.order(L, RenameSession{ID: p.sessionArg(L, 2), Title: validText(L.CheckString(1))})
		},
		"delete": func(L *glua.LState) int { return p.order(L, DeleteSession{L.CheckString(1)}) },
		"fork":   p.forkSession,
	})
}

// forkSession implements crush.session.fork(id, options). options has
// before, the ID of the first message to leave out.
func (p *Plugin) forkSession(L *glua.LState) int {
	s := spec{table: L.OptTable(2, L.NewTable())}
	request := ForkSession{ID: cmp.Or(L.OptString(1, ""), p.m.Session()), Before: s.str("before", "")}
	if err := s.done(); err != nil {
		L.ArgError(2, err.Error())
	}
	return p.query(L, request)
}

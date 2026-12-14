package sdk

import "encoding/json"

// Event is something that happened in a workspace: one of [MessageEvent],
// [SessionEvent], [PermissionEvent], [QuestionEvent], [RunCompleteEvent],
// [AgentErrorEvent], [ToolProgressEvent] or [UnknownEvent].
type Event interface {
	isEvent()
}

// EventKind says what happened to the resource an event carries.
type EventKind string

const (
	Created EventKind = "created"
	Updated EventKind = "updated"
	Deleted EventKind = "deleted"
)

// MessageEvent reports a message created, updated or deleted. While the
// agent streams a reply, each update carries the whole message so far.
type MessageEvent struct {
	Kind    EventKind
	Message Message
}

// SessionEvent reports a session created, updated or deleted.
type SessionEvent struct {
	Kind    EventKind
	Session Session
}

// PermissionEvent is the agent asking to run a tool.
type PermissionEvent struct {
	Request PermissionRequest
}

// QuestionEvent is the agent asking the user questions.
type QuestionEvent struct {
	Request QuestionRequest
}

// RunCompleteEvent marks the end of a run, the agent's whole turn in
// reply to a prompt. It arrives exactly once per run.
type RunCompleteEvent struct {
	SessionID string `json:"session_id"`
	// RunID is the ID [Workspace.Send] returned for the prompt.
	RunID string `json:"run_id"`
	// MessageID and Text are the agent's final message.
	MessageID string `json:"message_id"`
	Text      string `json:"text"`
	// Error is set when the run failed.
	Error string `json:"error"`
	// Cancelled is set when the run was cancelled.
	Cancelled bool `json:"cancelled"`
}

// AgentErrorEvent reports an error from the agent, such as a provider
// failing.
type AgentErrorEvent struct {
	SessionID string
	RunID     string
	Message   string
}

// ToolProgressEvent carries live output of a running tool call, such as a
// shell command.
type ToolProgressEvent struct {
	SessionID  string `json:"session_id"`
	ToolCallID string `json:"tool_call_id"`
	Output     string `json:"output"`
}

// UnknownEvent is an event this SDK version does not model. Type is the
// server's event type and Payload its raw JSON.
type UnknownEvent struct {
	Type    string
	Payload json.RawMessage
}

func (MessageEvent) isEvent()      {}
func (SessionEvent) isEvent()      {}
func (PermissionEvent) isEvent()   {}
func (QuestionEvent) isEvent()     {}
func (RunCompleteEvent) isEvent()  {}
func (AgentErrorEvent) isEvent()   {}
func (ToolProgressEvent) isEvent() {}
func (UnknownEvent) isEvent()      {}

// decodeEvent decodes one event from the stream. The server sends
// {"type": <event type>, "payload": {"type": <kind>, "payload": <data>}}.
func decodeEvent(data []byte) (Event, error) {
	var outer struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(data, &outer); err != nil {
		return nil, err
	}
	var inner struct {
		Kind    EventKind       `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(outer.Payload, &inner); err != nil {
		return nil, err
	}
	switch outer.Type {
	case "message":
		m, err := decodeJSON[Message](inner.Payload)
		return MessageEvent{Kind: inner.Kind, Message: m}, err
	case "session":
		sess, err := decodeJSON[Session](inner.Payload)
		return SessionEvent{Kind: inner.Kind, Session: sess}, err
	case "permission_request":
		req, err := decodeJSON[PermissionRequest](inner.Payload)
		return PermissionEvent{Request: req}, err
	case "question_batch_request":
		req, err := decodeJSON[QuestionRequest](inner.Payload)
		return QuestionEvent{Request: req}, err
	case "run_complete":
		return decodeJSON[RunCompleteEvent](inner.Payload)
	case "tool_progress":
		return decodeJSON[ToolProgressEvent](inner.Payload)
	case "agent_event":
		a, err := decodeJSON[struct {
			Type      string `json:"type"`
			Error     string `json:"error"`
			SessionID string `json:"session_id"`
			RunID     string `json:"run_id"`
		}](inner.Payload)
		if err != nil {
			return nil, err
		}
		if a.Type == "error" {
			return AgentErrorEvent{SessionID: a.SessionID, RunID: a.RunID, Message: a.Error}, nil
		}
	}
	return UnknownEvent{Type: outer.Type, Payload: outer.Payload}, nil
}

func decodeJSON[T any](data []byte) (T, error) {
	var v T
	err := json.Unmarshal(data, &v)
	return v, err
}

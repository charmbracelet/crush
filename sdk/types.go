package sdk

import (
	"encoding/json"
	"strings"
)

// PermissionMode is how a workspace treats the agent's requests to run
// tools.
type PermissionMode string

const (
	// PermissionModeNormal asks before every action not known to be safe.
	PermissionModeNormal PermissionMode = "normal"
	// PermissionModeYolo never asks: it allows ordinary actions and blocks
	// dangerous commands.
	PermissionModeYolo PermissionMode = "yolo"
	// PermissionModeSysadmin never asks and blocks nothing.
	PermissionModeSysadmin PermissionMode = "sysadmin"
)

// Session is one conversation with the agent.
type Session struct {
	ID string `json:"id"`
	// ParentSessionID is set on sessions the agent starts for subtasks.
	ParentSessionID  string  `json:"parent_session_id"`
	Title            string  `json:"title"`
	MessageCount     int64   `json:"message_count"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	Cost             float64 `json:"cost"`       // In US dollars.
	CreatedAt        int64   `json:"created_at"` // Unix seconds.
	UpdatedAt        int64   `json:"updated_at"` // Unix seconds.
	// IsBusy reports a run in progress. It is only filled in by
	// [Workspace.Session] and [Workspace.Sessions], not in events.
	IsBusy bool `json:"is_busy"`
}

// Role is who a message is from.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
	RoleSystem    Role = "system"
)

// Message is one message in a session. Assistant messages grow while the
// agent works: [MessageEvent] delivers each update in full.
type Message struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Role      Role   `json:"role"`
	Parts     []Part `json:"-"`
	Model     string `json:"model"`
	Provider  string `json:"provider"`
	CreatedAt int64  `json:"created_at"` // Unix seconds.
	UpdatedAt int64  `json:"updated_at"` // Unix seconds.
}

// Text returns the message's visible text.
func (m Message) Text() string {
	var b strings.Builder
	for _, p := range m.Parts {
		if t, ok := p.(TextPart); ok && !t.Hidden {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// Finished reports whether the message is complete, returning how it
// ended if so.
func (m Message) Finished() (FinishPart, bool) {
	for _, p := range m.Parts {
		if f, ok := p.(FinishPart); ok {
			return f, true
		}
	}
	return FinishPart{}, false
}

// UnmarshalJSON implements [json.Unmarshaler]. Parts arrive as
// {"type": ..., "data": ...} pairs.
func (m *Message) UnmarshalJSON(data []byte) error {
	type plain Message
	var aux struct {
		plain
		Parts []struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*m = Message(aux.plain)
	m.Parts = make([]Part, 0, len(aux.Parts))
	for _, p := range aux.Parts {
		part, err := decodePart(p.Type, p.Data)
		if err != nil {
			// One part in a shape this SDK does not expect must not cost
			// the rest of the message.
			part = UnknownPart{Type: p.Type, Data: p.Data}
		}
		m.Parts = append(m.Parts, part)
	}
	return nil
}

// Part is a piece of a [Message]: one of [TextPart], [ReasoningPart],
// [ToolCallPart], [ToolResultPart], [FinishPart] or [UnknownPart].
type Part interface {
	isPart()
}

// TextPart is text written by the user or the agent.
type TextPart struct {
	Text string `json:"text"`
	// Hidden marks text meant for the agent, not for display.
	Hidden bool `json:"hidden"`
}

// ReasoningPart is the model's thinking, for models that share it.
type ReasoningPart struct {
	Thinking string `json:"thinking"`
}

// ToolCallPart is the agent calling a tool.
type ToolCallPart struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input string `json:"input"` // JSON arguments, possibly still streaming.
	// Finished reports whether the call's input is complete.
	Finished bool `json:"finished"`
}

// ToolResultPart is what a tool call returned.
type ToolResultPart struct {
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name"`
	Content    string `json:"content"`
	// Metadata is tool-specific JSON, such as the diff of an edit.
	Metadata string `json:"metadata"`
	IsError  bool   `json:"is_error"`
}

// FinishReason is why a message ended.
type FinishReason string

const (
	FinishReasonEndTurn   FinishReason = "end_turn"
	FinishReasonToolUse   FinishReason = "tool_use"
	FinishReasonMaxTokens FinishReason = "max_tokens"
	FinishReasonCanceled  FinishReason = "canceled"
	FinishReasonError     FinishReason = "error"
)

// FinishPart marks the end of a message.
type FinishPart struct {
	Reason  FinishReason `json:"reason"`
	Message string       `json:"message"` // Set on errors.
	Details string       `json:"details"` // Set on errors.
}

// UnknownPart is a part this SDK version does not model, such as an
// image or a part added by a newer server, or one it could not decode.
type UnknownPart struct {
	Type string
	Data json.RawMessage
}

func (TextPart) isPart()       {}
func (ReasoningPart) isPart()  {}
func (ToolCallPart) isPart()   {}
func (ToolResultPart) isPart() {}
func (FinishPart) isPart()     {}
func (UnknownPart) isPart()    {}

func decodePart(typ string, data json.RawMessage) (Part, error) {
	switch typ {
	case "text":
		return decodeAs[TextPart](data)
	case "reasoning":
		return decodeAs[ReasoningPart](data)
	case "tool_call":
		return decodeAs[ToolCallPart](data)
	case "tool_result":
		return decodeAs[ToolResultPart](data)
	case "finish":
		return decodeAs[FinishPart](data)
	}
	return UnknownPart{Type: typ, Data: data}, nil
}

func decodeAs[T Part](data []byte) (Part, error) {
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// Attachment is a file sent along with a prompt, such as an image.
type Attachment struct {
	FilePath string `json:"file_path"` // Optional: where the file lives.
	FileName string `json:"file_name"`
	MimeType string `json:"mime_type"`
	Content  []byte `json:"content"`
}

// PermissionRequest is the agent asking to run a tool. Answer it with
// [Workspace.AnswerPermission].
type PermissionRequest struct {
	ID          string `json:"id"`
	SessionID   string `json:"session_id"`
	ToolCallID  string `json:"tool_call_id"`
	ToolName    string `json:"tool_name"`
	Description string `json:"description"`
	Action      string `json:"action"`
	Path        string `json:"path"`
	// Params are the tool's arguments; their shape depends on the tool.
	Params json.RawMessage `json:"params"`
	// Danger explains why the action is dangerous, if it is.
	Danger string `json:"danger,omitempty"`

	raw json.RawMessage // The request as the server sent it.
}

// UnmarshalJSON implements [json.Unmarshaler]. It keeps the request as it
// arrived, so that [Workspace.AnswerPermission] sends it back unchanged.
func (p *PermissionRequest) UnmarshalJSON(data []byte) error {
	type plain PermissionRequest
	if err := json.Unmarshal(data, (*plain)(p)); err != nil {
		return err
	}
	p.raw = append(json.RawMessage(nil), data...)
	return nil
}

// PermissionDecision answers a [PermissionRequest].
type PermissionDecision string

const (
	// Allow allows this one request.
	Allow PermissionDecision = "allow"
	// AllowForSession allows this request and later ones from the session
	// for the same tool, action and path.
	AllowForSession PermissionDecision = "allow_session"
	// Deny refuses the request.
	Deny PermissionDecision = "deny"
)

// QuestionRequest is the agent asking the user one or more questions.
// Answer it with [Workspace.AnswerQuestion] or dismiss it with
// [Workspace.CancelQuestion]; the run waits until then.
type QuestionRequest struct {
	ID         string     `json:"id"`
	SessionID  string     `json:"session_id"`
	ToolCallID string     `json:"tool_call_id"`
	Questions  []Question `json:"questions"`
	// ConfirmTitle and ConfirmDescription, when set, title the step that
	// confirms the answers before they are sent.
	ConfirmTitle       string `json:"confirm_title,omitempty"`
	ConfirmDescription string `json:"confirm_description,omitempty"`
}

// Question is one question in a [QuestionRequest].
type Question struct {
	ID string `json:"id"`
	// Type is "yes_no", "single_choice", "multi_choice" or "free_text".
	Type        string   `json:"type"`
	Label       string   `json:"label,omitempty"`
	Text        string   `json:"question"`
	Description string   `json:"description,omitempty"`
	Choices     []Choice `json:"choices,omitempty"`
}

// Choice is an option of a choice [Question].
type Choice struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// QuestionAnswer answers one [Question]. Set the field its type calls for.
type QuestionAnswer struct {
	QuestionID  string   `json:"request_id"`
	SelectedIDs []string `json:"selected_ids,omitempty"` // Choice questions.
	Text        string   `json:"fill_in_text,omitempty"` // Free text questions.
	Yes         *bool    `json:"yes,omitempty"`          // Yes/no questions.
	// Notes are the user's remarks on the answer, keyed by choice ID or
	// any key the application picks.
	Notes map[string]string `json:"notes,omitempty"`
}

// HostContext is what the application embedding Crush, such as an editor,
// has in view. The agent gets it with each prompt, so "this file" means
// what the user sees.
type HostContext struct {
	OpenFiles  []string `json:"open_files,omitempty"`
	ActiveFile string   `json:"active_file,omitempty"`
	Line       int      `json:"line,omitempty"` // 1-based cursor line in ActiveFile.
}

// HostTheme is a theme the application embedding Crush supplies, written
// in Crush's theme vocabulary. Colors are "#rgb", "#rrggbb", an ANSI index
// (0-255) or a CharmTone name; unknown keys are ignored.
type HostTheme struct {
	Name   string `json:"name,omitempty"`   // Informational only.
	Source string `json:"source,omitempty"` // The host application.
	// Base is the Crush theme for every color left out. Empty means
	// charmtone-panther.
	Base string `json:"base,omitempty"`
	// Palette maps theme-file keys, such as "primary", to colors.
	Palette map[string]string `json:"palette,omitempty"`
	// Syntax maps code highlighting tokens, such as "keyword", to colors.
	Syntax map[string]string `json:"syntax,omitempty"`
	// Transparent overrides Crush's own setting when not nil.
	Transparent *bool `json:"transparent,omitempty"`
}

// AgentInfo describes a workspace's agent.
type AgentInfo struct {
	// Ready reports whether the agent can take prompts. It is false until
	// a provider is configured and the agent has started, which
	// [Workspace.Send] does on first use.
	Ready bool
	// Busy reports whether any session is running.
	Busy bool
	// Model and Provider name the default model, as the provider knows it.
	Model    string
	Provider string
	// MainAgent is the active agent, "coder" or "plan".
	MainAgent string
}

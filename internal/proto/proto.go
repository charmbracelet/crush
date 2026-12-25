package proto

import (
	"encoding/json"
	"errors"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lsp"
)

// WorkspacePermissionMode represents the permission enforcement level for a
// workspace.
type WorkspacePermissionMode string

const (
	// WorkspacePermissionModeNormal prompts for all non-safe commands.
	WorkspacePermissionModeNormal WorkspacePermissionMode = "normal"
	// WorkspacePermissionModeAuto has a safety classifier decide each
	// request the cheaper rules leave open, asking a human only when the
	// classifier is unsure.
	WorkspacePermissionModeAuto WorkspacePermissionMode = "auto"
	// WorkspacePermissionModeYolo never prompts: it approves ordinary
	// requests and blocks dangerous commands without asking.
	WorkspacePermissionModeYolo WorkspacePermissionMode = "yolo"
	// WorkspacePermissionModeSysadmin never prompts and blocks nothing.
	WorkspacePermissionModeSysadmin WorkspacePermissionMode = "sysadmin"
)

// Workspace represents a running app.App workspace with its associated
// resources and state.
type Workspace struct {
	ID             string                  `json:"id"`
	Path           string                  `json:"path"`
	PermissionMode WorkspacePermissionMode `json:"permission_mode,omitempty"`
	Debug          bool                    `json:"debug,omitempty"`
	DataDir        string                  `json:"data_dir,omitempty"`
	Version        string                  `json:"version,omitempty"`
	ClientID       string                  `json:"client_id,omitempty"`
	Config         *config.Config          `json:"config,omitempty"`
	// ProtocolVersion is the server's [ProtocolVersion]; older servers omit it.
	ProtocolVersion int `json:"protocol_version,omitempty"`
	// ShouldOnboard reports whether the client should show the
	// interactive onboarding flow. It stays true for a fresh install even
	// when environment credentials already make a provider usable.
	ShouldOnboard bool `json:"should_onboard,omitempty"`
	// Env carries the client's environment on workspace creation requests
	// only. Server responses omit it so secrets in the environment are not
	// exposed to other clients.
	Env []string `json:"env,omitempty"`
	// Channels lists the MCP servers opted in as channels for this workspace
	// (from the --channels flag).
	Channels []string `json:"channels,omitempty"`
	// Prompts replaces built-in prompts for this workspace (from the
	// --prompt flag), keyed by prompt name. Paths are absolute.
	Prompts config.PromptPaths `json:"prompts,omitempty"`
	// IdlePlugins is set on creation requests by a client that only looks
	// something up or changes the configuration: the workspace's Lua plugins
	// do not start until another client opens it too.
	IdlePlugins bool `json:"idle_plugins,omitempty"`
	// Skills carries the snapshot of skill discovery state at workspace
	// creation time. Subsequent updates flow through the SSE event
	// stream.
	Skills []SkillState `json:"skills,omitempty"`
}

// Project is a folder Crush was used in on the server's machine.
type Project struct {
	Path         string    `json:"path"`
	DataDir      string    `json:"data_dir"`
	LastAccessed time.Time `json:"last_accessed"`
}

// MaxListedFiles is the most paths a request for the project's files gets,
// whatever limit it sets.
const MaxListedFiles = 10_000

// Error represents an error response.
type Error struct {
	Message string `json:"message"`
}

// ConfigChanged is published whenever the workspace's configuration is
// mutated by a backend operation. Clients react by re-fetching the
// workspace snapshot so cached config stays in sync across subscribers.
type ConfigChanged struct {
	WorkspaceID string `json:"workspace_id"`
	// Plugins reports that Lua plugins made the change, so a UI has yet to
	// show it, unlike one that its own user made.
	Plugins bool `json:"plugins,omitempty"`
}

// PluginNotice is a short message for the user, from a Lua plugin or about
// the plugins, which run on the server.
type PluginNotice struct {
	Plugin string `json:"plugin,omitempty"`
	Text   string `json:"text"`
	Level  string `json:"level"` // info, success, warn or error
	// DurationMs is how long to show it, 0 for as long as other messages.
	DurationMs int64 `json:"duration_ms,omitempty"`
	// Desktop asks for a desktop notification too.
	Desktop bool `json:"desktop,omitempty"`
}

// UpdateAvailable is published when a newer Crush release is detected
// on the server side. It mirrors app.UpdateAvailableMsg across the SSE
// boundary so client/server mode TUI clients see the same notification
// as local-mode clients.
type UpdateAvailable struct {
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	IsDevelopment  bool   `json:"is_development"`
}

// ClientSession is the payload of a client_session event: the session a
// client of a workspace is viewing has changed. An empty SessionID means
// the client no longer views one, such as the landing screen or after it
// went away.
type ClientSession struct {
	ClientID  string `json:"client_id"`
	SessionID string `json:"session_id"`
}

// ResyncReason says why a resumed event stream could not replay the
// events a client missed.
type ResyncReason string

const (
	// ResyncReasonInvalidID means the resume id is not an event id.
	ResyncReasonInvalidID ResyncReason = "invalid_id"
	// ResyncReasonEpochMismatch means the resume id was issued by
	// another workspace instance, such as before the server restarted.
	ResyncReasonEpochMismatch ResyncReason = "epoch_mismatch"
	// ResyncReasonUnknownID means the resume id is ahead of every event
	// of this workspace instance.
	ResyncReasonUnknownID ResyncReason = "unknown_id"
	// ResyncReasonExpired means events after the resume id have fallen
	// out of the server's buffer.
	ResyncReasonExpired ResyncReason = "expired"
	// ResyncReasonGap means the server lost events after the resume id.
	ResyncReasonGap ResyncReason = "gap"
)

// Resync is the payload of a resync event, the first event of a resumed
// stream whose missed events cannot be replayed. The client must re-read
// the state it shows; live events follow. LastEventID is the id of the
// latest workspace event when the stream attached, or empty if there was
// none: the client is positioned there, and its next live event follows
// it.
type Resync struct {
	Reason      ResyncReason `json:"reason"`
	LastEventID string       `json:"last_event_id,omitempty"`
}

// CurrentSession is the request body for the per-client
// current-session endpoint. An empty SessionID clears the entry.
type CurrentSession struct {
	SessionID string `json:"session_id"`
}

// HostContext is what the application hosting Crush, such as an editor, has
// in view: the files it has open, and the file and line the user is on. The
// agent gets it with each prompt, so that "here" or "this file" means what
// the user sees. The zero HostContext is none.
type HostContext struct {
	OpenFiles  []string `json:"open_files,omitempty"`
	ActiveFile string   `json:"active_file,omitempty"`
	Line       int      `json:"line,omitempty"` // 1-based line of the cursor in ActiveFile
}

// RunComplete is the authoritative end-of-run signal for a session,
// emitted exactly once per top-level agent turn after all message
// updates for the turn have flushed. Clients that need a reliable
// completion contract (notably `crush run` in client/server mode)
// should listen for this event filtered by RunID (preferred) — or
// by SessionID when no RunID was supplied — and use Text and
// MessageID to reconcile any output they have already streamed from
// earlier message events. Error is non-empty when the run terminated
// with an error; Cancelled is true when terminated due to context
// cancellation.
//
// RunID echoes the value the caller set on AgentMessage.RunID. It is
// the only safe correlator when the caller's prompt was queued
// behind a busy session: another turn's RunComplete for the same
// SessionID may arrive first, and filtering by SessionID alone
// would terminate the caller before its own turn ran.
//
// Denied is set when a plugin held the prompt back, so no turn ran. Error is
// then the plugin's reason, if it gave one.
type RunComplete struct {
	SessionID string        `json:"session_id"`
	RunID     string        `json:"run_id,omitempty"`
	MessageID string        `json:"message_id"`
	Text      string        `json:"text,omitempty"`
	Error     string        `json:"error,omitempty"`
	Cancelled bool          `json:"cancelled,omitempty"`
	Denied    *DeniedPrompt `json:"denied,omitempty"`
}

// DeniedPrompt is a prompt that never ran, for the client that sent it to give
// back to its user.
type DeniedPrompt struct {
	ClientID string `json:"client_id,omitempty"`
	Prompt   string `json:"prompt"`
}

// SkillInfo describes a visible skill exposed to a frontend.
type SkillInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	Label         string `json:"label"`
	Source        string `json:"source"`
	UserInvocable bool   `json:"user_invocable"`
}

// ReadSkillRequest is the request body for reading a skill's content.
type ReadSkillRequest struct {
	SkillID string `json:"skill_id"`
}

// ReadSkillResponse is the response for reading a skill's content.
type ReadSkillResponse struct {
	Content []byte          `json:"content"`
	Result  SkillReadResult `json:"result"`
}

// SkillReadResult holds metadata about a skill returned alongside its
// content.
type SkillReadResult struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Builtin     bool   `json:"builtin"`
}

// AgentInfo represents information about the agent.
type AgentInfo struct {
	IsBusy   bool                 `json:"is_busy"`
	IsReady  bool                 `json:"is_ready"`
	Model    catwalk.Model        `json:"model"`
	ModelCfg config.SelectedModel `json:"model_cfg"`
	// MainAgent names the active agent ("coder" or "plan"), which every
	// client of the workspace shares. Empty when the agent is not ready.
	MainAgent string `json:"main_agent,omitempty"`
}

// IsZero checks if the AgentInfo is zero-valued.
func (a AgentInfo) IsZero() bool {
	return !a.IsBusy && !a.IsReady && a.Model.ID == ""
}

// AgentMessage represents a message sent to the agent.
//
// RunID, when non-empty, is echoed back on the [RunComplete] event
// emitted for the resulting turn. Callers that need to correlate a
// specific SendMessage with its terminal event (notably
// `crush run`, which may attach to a busy session whose currently
// running turn finishes first) should set it to a fresh unique
// value before the request. Server-side propagation flows through
// agent.WithRunID on the request context into the
// SessionAgentCall; it is preserved across the busy-session queue.
// When empty the resulting RunComplete carries an empty RunID and
// callers must fall back to SessionID-only filtering, which
// remains correct only when no other turns are in flight for the
// same session.
//
// Channel origin is deliberately absent from this wire type: a client
// must never be able to mark its own turn as channel-originated (that
// would route the turn's reply back through the channel's messaging
// tool with no permission prompt). The channel binding for a run is
// set server-side, in the backend's channel injection path, and
// travels with the run internally rather than on the request.
type AgentMessage struct {
	HiddenUserMessage bool   `json:"hidden_user_message,omitempty"`
	SessionID         string `json:"session_id"`
	RunID             string `json:"run_id,omitempty"`
	// ClientID names the client that sent the prompt, so what it started
	// can be told from other clients' work in the session.
	ClientID    string       `json:"client_id,omitempty"`
	Prompt      string       `json:"prompt"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// QueuedPromptCancel names one prompt to take out of a session's queue: the
// Nth, counting from zero, of the queued prompts that read Prompt.
type QueuedPromptCancel struct {
	Prompt string `json:"prompt"`
	Nth    int    `json:"nth"`
}

// SessionNote is something the host application tells a session's agent,
// to be read with the session's next prompt. It starts no run and is not a
// chat message.
type SessionNote struct {
	Text string `json:"text"`
}

// ShellCommandRequest represents a request to run a shell command directly.
type ShellCommandRequest struct {
	SessionID string `json:"session_id"`
	// RunID is echoed on the run's [ShellProgress] events, so the client
	// that asked for it can tell them apart.
	RunID     string `json:"run_id,omitempty"`
	Command   string `json:"command"`
	TermWidth int    `json:"term_width,omitempty"`
	// IsFirstMessage marks the command that started the session, so the
	// session is titled after it.
	IsFirstMessage bool `json:"is_first_message,omitempty"`
}

// ShellCommandResponse represents the result of a direct shell command.
type ShellCommandResponse struct {
	Output   string `json:"output"`
	ExitCode int    `json:"exit_code"`
}

// AgentSession represents a session with its busy status and the model its
// turns run on, which may differ from the workspace default.
type AgentSession struct {
	Session
	IsBusy   bool                 `json:"is_busy"`
	Model    catwalk.Model        `json:"model"`
	ModelCfg config.SelectedModel `json:"model_cfg"`
}

// IsZero checks if the AgentSession is zero-valued.
func (a AgentSession) IsZero() bool {
	return a.ID == "" && !a.IsBusy
}

// PermissionAction represents an action taken on a permission request.
type PermissionAction string

const (
	PermissionAllow           PermissionAction = "allow"
	PermissionAllowForSession PermissionAction = "allow_session"
	PermissionDeny            PermissionAction = "deny"
)

// MarshalText implements the [encoding.TextMarshaler] interface.
func (p PermissionAction) MarshalText() ([]byte, error) {
	return []byte(p), nil
}

// UnmarshalText implements the [encoding.TextUnmarshaler] interface.
func (p *PermissionAction) UnmarshalText(text []byte) error {
	*p = PermissionAction(text)
	return nil
}

// PermissionGrant represents a permission grant request.
type PermissionGrant struct {
	Permission PermissionRequest `json:"permission"`
	Action     PermissionAction  `json:"action"`
}

// PermissionGrantResponse is the server's response to a permission
// grant call. Resolved is true when this call resolved the pending
// request, and false when the request had already been resolved by a
// previous caller (e.g., another client in a multi-subscriber UI). A
// false value is not an error.
type PermissionGrantResponse struct {
	Resolved bool `json:"resolved"`
}

// QuestionRequest is the wire format for a batch question
// sent from server to client over SSE.
type QuestionRequest struct {
	ID                 string         `json:"id"`
	SessionID          string         `json:"session_id"`
	ToolCallID         string         `json:"tool_call_id"`
	Questions          []QuestionItem `json:"questions"`
	ConfirmTitle       string         `json:"confirm_title,omitempty"`
	ConfirmDescription string         `json:"confirm_description,omitempty"`
}

// QuestionItem is a single question within a batch.
type QuestionItem struct {
	ID          string           `json:"id"`
	Type        string           `json:"type"`
	Label       string           `json:"label,omitempty"`
	Question    string           `json:"question"`
	Description string           `json:"description,omitempty"`
	Choices     []QuestionChoice `json:"choices,omitempty"`
}

// QuestionChoice is a selectable option.
type QuestionChoice struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// QuestionAnswer is the wire format for answering a batch
// question, sent from client to server via REST.
type QuestionAnswer struct {
	BatchRequestID string             `json:"batch_request_id"`
	Responses      []QuestionResponse `json:"responses"`
}

// QuestionResponse is a single answer within a batch response.
type QuestionResponse struct {
	QuestionID  string            `json:"request_id"`
	SelectedIDs []string          `json:"selected_ids,omitempty"`
	FillInText  string            `json:"fill_in_text,omitempty"`
	Yes         *bool             `json:"yes,omitempty"`
	Notes       map[string]string `json:"notes,omitempty"`
}

// QuestionCancel is the wire format for cancelling a batch question,
// sent from client to server via REST.
type QuestionCancel struct {
	BatchRequestID string `json:"batch_request_id"`
}

// QuestionAnswerResponse is the server's response to a
// question batch answer call.
type QuestionAnswerResponse struct {
	Resolved bool `json:"resolved"`
}

// QuestionNotification is published when a question batch is
// resolved so non-answering clients can dismiss their forms.
type QuestionNotification struct {
	BatchID   string `json:"batch_id"`
	SessionID string `json:"session_id"`
}

// PinentryKey is the wire format for the key a pinentry prompt
// concerns, as far as GPG reported it.
type PinentryKey struct {
	CardNumber  string `json:"card_number,omitempty"`
	KeyID       string `json:"key_id,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Holder      string `json:"holder,omitempty"`
}

// PinentryPromptRequest is the SSE wire format for an integrated
// pinentry credential prompt (a GPG passphrase or security key PIN), or, of
// kind "touch", for a security key that waits to be touched. That one takes no
// answer: a PinentryNotification says when it is over.
// The resolved secret is never carried on this type.
type PinentryPromptRequest struct {
	ID         string      `json:"id"`
	Prompt     string      `json:"prompt"`
	Key        PinentryKey `json:"key,omitempty"`
	Kind       string      `json:"kind"`
	RetryCount int         `json:"retry_count,omitempty"`
	Error      string      `json:"error,omitempty"`
}

// PinentryAnswer is the wire format for answering a pinentry prompt,
// sent from client to server via REST.
type PinentryAnswer struct {
	RequestID string `json:"request_id"`
	Secret    string `json:"secret"`
}

// PinentryCancel is the wire format for dismissing a pinentry prompt.
type PinentryCancel struct {
	RequestID string `json:"request_id"`
}

// PinentryResponse is the server's response to pinentry answer and
// cancel calls.
type PinentryResponse struct {
	Resolved bool `json:"resolved"`
}

// PinentryNotification is published when a pinentry prompt is resolved
// so non-answering clients can dismiss their dialogs.
type PinentryNotification struct {
	RequestID string `json:"request_id"`
}

// SSHPromptRequest is the SSE wire format for an integrated SSH askpass
// prompt: an authentication password or key passphrase, or a
// confirmation question (security key touch, host key acceptance). The
// resolved secret is never carried on this type.
type SSHPromptRequest struct {
	ID      string `json:"id"`
	Prompt  string `json:"prompt"`
	KeyInfo string `json:"key_info,omitempty"`
	Kind    string `json:"kind"`
	Title   string `json:"title,omitempty"`
	Message string `json:"message,omitempty"`
}

// SSHAnswer is the wire format for answering an SSH prompt, sent from
// client to server via REST.
type SSHAnswer struct {
	RequestID string `json:"request_id"`
	Secret    string `json:"secret"`
}

// SSHCancel is the wire format for dismissing an SSH prompt.
type SSHCancel struct {
	RequestID string `json:"request_id"`
}

// SSHResponse is the server's response to SSH answer and cancel calls.
type SSHResponse struct {
	Resolved bool `json:"resolved"`
}

// SSHNotification is published when an SSH prompt is resolved so
// non-answering clients can dismiss their dialogs.
type SSHNotification struct {
	RequestID string `json:"request_id"`
}

// TerminalCall is the SSE wire format for an interactive terminal action
// the agent asks a client to run: terminals open on the machine of the
// user's TUI, not the server's. Only the client named by ClientID
// receives it. A call with Op "cancel" withdraws the call with its ID.
type TerminalCall struct {
	ID         string          `json:"id"`
	ClientID   string          `json:"client_id"`
	SessionID  string          `json:"session_id"`
	ToolCallID string          `json:"tool_call_id"`
	Op         string          `json:"op"`
	Params     json.RawMessage `json:"params,omitempty"`
}

// TerminalResult is the wire format for a client's answer to a
// TerminalCall, sent from client to server via REST.
type TerminalResult struct {
	CallID   string `json:"call_id"`
	Content  string `json:"content"`
	Metadata string `json:"metadata,omitempty"`
	IsError  bool   `json:"is_error,omitempty"`
}

// TerminalResponse is the server's response to a TerminalResult.
type TerminalResponse struct {
	Resolved bool `json:"resolved"`
}

// ShellCommandRecord is the wire format for storing a shell command the
// user ran on the client's machine, such as an interactive terminal
// session, as a message in the session.
type ShellCommandRecord struct {
	Command  string `json:"command"`
	Output   string `json:"output"`
	ExitCode int    `json:"exit_code"`
}

// PermissionSetModeRequest represents a request to set the permission mode.
type PermissionSetModeRequest struct {
	Mode WorkspacePermissionMode `json:"mode"`
}

// PermissionModeEvent is the SSE payload published whenever the server-side
// permission mode changes.
type PermissionModeEvent struct {
	Mode WorkspacePermissionMode `json:"mode"`
}

// LSPEventType represents the type of LSP event.
type LSPEventType string

const (
	LSPEventStateChanged       LSPEventType = "state_changed"
	LSPEventDiagnosticsChanged LSPEventType = "diagnostics_changed"
)

// MarshalText implements the [encoding.TextMarshaler] interface.
func (e LSPEventType) MarshalText() ([]byte, error) {
	return []byte(e), nil
}

// UnmarshalText implements the [encoding.TextUnmarshaler] interface.
func (e *LSPEventType) UnmarshalText(data []byte) error {
	*e = LSPEventType(data)
	return nil
}

// ToolProgress is the wire form of live output for a running tool call.
type ToolProgress struct {
	SessionID  string `json:"session_id"`
	ToolCallID string `json:"tool_call_id"`
	ShellID    string `json:"shell_id,omitempty"`
	Output     string `json:"output"`
}

// ShellProgress is the SSE payload published while a shell command a user ran
// in a session is running and prints something. Output is the end of what it
// printed so far, not only what is new. The message with the command's result
// replaces it. As there, secrets are hidden.
type ShellProgress struct {
	SessionID string `json:"session_id"`
	// RunID echoes [ShellCommandRequest.RunID].
	RunID   string `json:"run_id,omitempty"`
	Command string `json:"command"`
	Output  string `json:"output"`
}

// PromptQueue is the SSE payload published whenever the prompts waiting for
// a session's agent change. Prompts holds those a user sees, in the order
// they will run. Count can be higher, as it includes the ones Crush queues
// for itself.
type PromptQueue struct {
	SessionID string   `json:"session_id"`
	Count     int      `json:"count"`
	Prompts   []string `json:"prompts"`
}

// LSPEvent represents an event in the LSP system.
type LSPEvent struct {
	Type  LSPEventType    `json:"type"`
	Name  string          `json:"name"`
	State lsp.ServerState `json:"state"`
	Error error           `json:"error,omitempty"`
}

// MarshalJSON implements the [json.Marshaler] interface.
func (e LSPEvent) MarshalJSON() ([]byte, error) {
	type Alias LSPEvent
	return json.Marshal(&struct {
		Error string `json:"error,omitempty"`
		Alias
	}{
		Error: func() string {
			if e.Error != nil {
				return e.Error.Error()
			}
			return ""
		}(),
		Alias: Alias(e),
	})
}

// UnmarshalJSON implements the [json.Unmarshaler] interface.
func (e *LSPEvent) UnmarshalJSON(data []byte) error {
	type Alias LSPEvent
	aux := &struct {
		Error string `json:"error,omitempty"`
		Alias
	}{
		Alias: Alias(*e),
	}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	*e = LSPEvent(aux.Alias)
	if aux.Error != "" {
		e.Error = errors.New(aux.Error)
	}
	return nil
}

// LSPClientInfo holds information about an LSP client's state. Diagnostic
// counts are fetched separately, by severity; see LSPDiagnosticCounts.
type LSPClientInfo struct {
	Name        string          `json:"name"`
	State       lsp.ServerState `json:"state"`
	Error       error           `json:"error,omitempty"`
	ConnectedAt time.Time       `json:"connected_at"`
}

// LSPDiagnosticCounts holds the number of diagnostics an LSP client
// reports, by severity.
type LSPDiagnosticCounts struct {
	Error       int `json:"error"`
	Warning     int `json:"warning"`
	Information int `json:"information"`
	Hint        int `json:"hint"`
}

// MarshalJSON implements the [json.Marshaler] interface.
func (i LSPClientInfo) MarshalJSON() ([]byte, error) {
	type Alias LSPClientInfo
	return json.Marshal(&struct {
		Error string `json:"error,omitempty"`
		Alias
	}{
		Error: func() string {
			if i.Error != nil {
				return i.Error.Error()
			}
			return ""
		}(),
		Alias: Alias(i),
	})
}

// UnmarshalJSON implements the [json.Unmarshaler] interface.
func (i *LSPClientInfo) UnmarshalJSON(data []byte) error {
	type Alias LSPClientInfo
	aux := &struct {
		Error string `json:"error,omitempty"`
		Alias
	}{
		Alias: Alias(*i),
	}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	*i = LSPClientInfo(aux.Alias)
	if aux.Error != "" {
		i.Error = errors.New(aux.Error)
	}
	return nil
}

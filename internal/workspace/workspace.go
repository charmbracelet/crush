// Package workspace defines the Workspace interface used by all
// frontends (TUI, CLI) to interact with a running workspace. Two
// implementations exist: one wrapping a local app.App instance and one
// wrapping the HTTP client SDK.
package workspace

import (
	"context"
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/usage"
)

// Reasons the coder agent may be unavailable, returned by
// Workspace.AgentReadyErr so callers can tell a genuinely
// uninitialized agent apart from a lost server connection.
var (
	// ErrAgentNotInitialized means the workspace exists but its coder
	// agent has not been configured/initialized (e.g. no model set).
	ErrAgentNotInitialized = errors.New("coder agent is not initialized")
	// ErrServerUnreachable means the client could not reach the server
	// to determine the agent's status (server down, or the workspace was
	// torn down out from under the client).
	ErrServerUnreachable = errors.New("lost connection to the crush server")
	// ErrWorkspaceGone means the server is reachable but no longer knows
	// this client's workspace: it was torn down, or the server was
	// replaced underneath the client. The subscription loop re-registers
	// the workspace in the background when it sees this.
	ErrWorkspaceGone = errors.New("the server reset this workspace; reconnecting")
	// ErrStreamClosed means an established event stream ended.
	// Resubscribing usually succeeds immediately, but events published in
	// the meantime are lost for good, so the client treats it as a
	// degraded link that requires a resync.
	ErrStreamClosed = errors.New("the event stream closed; reconnecting")
)

// ConnectionState describes the health of the client-server link as
// reported by the [ClientWorkspace] subscription loop.
type ConnectionState int

const (
	// ConnectionDegraded means the event stream is down (or the workspace
	// was lost server-side) and the client is retrying or re-registering
	// in the background.
	ConnectionDegraded ConnectionState = iota
	// ConnectionRecovered means the event stream was re-established,
	// possibly against a re-created workspace.
	ConnectionRecovered
)

// ConnectionEvent is delivered to the TUI as a tea.Msg on degraded and
// recovered transitions of the client-server link. Local (in-process)
// workspaces never emit it.
type ConnectionEvent struct {
	State ConnectionState
	// Err is the most recent failure, set when State is
	// ConnectionDegraded.
	Err error
	// Stuck marks a degraded connection that has resisted repeated
	// recovery attempts. The loop keeps retrying regardless; the UI
	// should escalate from a transient notice to a persistent error.
	Stuck bool
}

// HostThemeEvent is delivered to the TUI as a tea.Msg when the host
// application running Crush in a pane (an editor, for example) sets or
// clears its theme on the server. Clients also receive the current theme
// when their event stream attaches, and the current theme or its absence
// after a reconnect, so the same theme can arrive more than once. Local
// (in-process) workspaces never emit it.
type HostThemeEvent struct {
	// Theme is the host's theme, or nil when the host cleared it.
	Theme *proto.HostTheme
}

// LSPClientInfo holds information about an LSP client's state. This is
// the frontend-facing type; implementations translate from the
// underlying app or proto representation. Diagnostic counts come from
// LSPGetDiagnosticCounts, by severity.
type LSPClientInfo struct {
	Name        string
	State       lsp.ServerState
	Error       error
	ConnectedAt time.Time
}

// LSPEventType represents the type of LSP event.
type LSPEventType string

const (
	LSPEventStateChanged       LSPEventType = "state_changed"
	LSPEventDiagnosticsChanged LSPEventType = "diagnostics_changed"
)

// LSPEvent represents an LSP event forwarded to the TUI.
type LSPEvent struct {
	Type  LSPEventType
	Name  string
	State lsp.ServerState
	Error error
}

// AgentStatus is the agent's readiness, busy state and model taken from a
// single snapshot. Busy and Model are only set when ReadyErr is nil.
type AgentStatus struct {
	ReadyErr error
	Busy     bool
	Model    AgentModel
}

// AgentModel holds the active agent and its model, as exposed to the UI.
type AgentModel struct {
	// Agent names the active agent (config.AgentCoder or config.AgentPlan),
	// which every client of a server workspace shares. Empty when unknown,
	// as with a server too old to report it.
	Agent      string
	CatwalkCfg catwalk.Model
	ModelCfg   config.SelectedModel
}

// SessionList is the sessions of a workspace and what they are doing.
type SessionList struct {
	Sessions []session.Session
	// Running and NeedUser hold session IDs. A session that waits for an
	// answer is in both.
	Running, NeedUser []string
}

// Workspace is the main abstraction consumed by the TUI and CLI. It
// groups every operation a frontend needs to perform against a running
// workspace, regardless of whether the workspace is in-process or
// remote.
type Workspace interface {
	// Sessions
	CreateSession(ctx context.Context, title string) (session.Session, error)
	GetSession(ctx context.Context, sessionID string) (session.Session, error)
	ListSessions(ctx context.Context) ([]session.Session, error)
	// ListSessionActivity is ListSessions with what the sessions are doing.
	ListSessionActivity(ctx context.Context) (SessionList, error)
	RenameSession(ctx context.Context, sessionID, title string) (session.Session, error)
	DeleteSession(ctx context.Context, sessionID string) error
	CreateAgentToolSessionID(messageID, toolCallID string) string
	ParseAgentToolSessionID(sessionID string) (messageID string, toolCallID string, ok bool)
	// SetCurrentSession reports the session this client is currently
	// viewing. Empty sessionID clears the entry (e.g. landing screen).
	// In single-client local mode this is a no-op. In client/server
	// mode it informs the server's per-client presence map so other
	// observers can compute attached-client counts per session.
	SetCurrentSession(ctx context.Context, sessionID string) error

	// Messages
	ListMessages(ctx context.Context, sessionID string) ([]message.Message, error)
	ListUserMessages(ctx context.Context, sessionID string) ([]message.Message, error)
	ListAllUserMessages(ctx context.Context) ([]message.Message, error)

	// RoutesChannelEvents reports whether the workspace's backing
	// process routes MCP channel events into sessions itself. When
	// true (client/server mode), frontends must not inject channel
	// messages on EventChannelMessage — the server injects each event
	// exactly once and the resulting turn arrives through the normal
	// session/message event stream. When false (in-process mode), the
	// frontend owns injection.
	RoutesChannelEvents() bool

	// Agent
	AgentRun(ctx context.Context, sessionID, prompt string, attachments ...message.Attachment) error
	AgentRunChannel(ctx context.Context, channel, sessionID, prompt string, attachments ...message.Attachment) error
	// AgentRunShellCommand runs a '!' command in the session. While it runs,
	// onProgress, unless nil, gets what it prints: each part as it comes, or,
	// with replace set, all of it so far or the end of that.
	AgentRunShellCommand(ctx context.Context, sessionID, command string, termWidth int, onProgress func(output string, replace bool), isFirstMessage bool) (proto.ShellCommandResponse, error)
	AgentCancel(sessionID string)
	AgentIsBusy() bool
	AgentIsSessionBusy(sessionID string) bool
	AgentModel() AgentModel
	AgentIsReady() bool
	// AgentReadyErr reports nil when the coder agent is ready to accept
	// work, or a descriptive error otherwise: ErrAgentNotInitialized
	// when the agent simply isn't set up, or ErrServerUnreachable
	// (wrapped) when the client could not reach the server to find out.
	// It lets the UI show an actionable message instead of collapsing
	// both cases into "agent offline".
	AgentReadyErr() error
	AgentQueuedPrompts(sessionID string) int
	AgentQueuedPromptsList(sessionID string) []message.QueuedPrompt
	// AgentRunningBackgroundJobs reports how many background shells the
	// agent has running for the session's tree.
	AgentRunningBackgroundJobs(sessionID string) int
	// AgentInterrupted lists cut-off work waiting for the next prompt.
	AgentInterrupted(ctx context.Context, sessionID string) ([]message.InterruptedWork, error)
	AgentClearQueue(sessionID string)
	AgentSetMain(agentID string) error
	AgentSummarize(ctx context.Context, sessionID, instructions string) error
	// AgentRestoreSummarize undoes the session's most recent compaction,
	// bringing back the messages its checkpoint replaced.
	AgentRestoreSummarize(ctx context.Context, sessionID string) error
	// AgentSummarizePreview writes a checkpoint the user can accept or discard.
	AgentSummarizePreview(ctx context.Context, sessionID, instructions string) (compaction.Preview, error)
	AgentConfirmSummarize(ctx context.Context, sessionID string, preview compaction.Preview) error
	AgentDiscardSummarize(ctx context.Context, sessionID, checkpointID string) error
	UpdateAgentModel(ctx context.Context) error
	SetSessionModel(ctx context.Context, sessionID string, model config.SelectedModel) error
	// AgentSessionStatus reports whether a session is busy and the model
	// it runs on, which may differ from AgentModel's default. The model is
	// zero when unknown.
	AgentSessionStatus(sessionID string) (busy bool, model AgentModel)
	InitCoderAgent(ctx context.Context) error
	InitCoderAgentNonInteractive(ctx context.Context) error
	GetDefaultSmallModel(providerID string) config.SelectedModel

	// Permissions
	//
	// PermissionGrant, PermissionGrantPersistent, and PermissionDeny
	// return true if the call resolved the pending request and false if
	// it had already been resolved by another subscriber (or is no
	// longer pending). A false return is not an error; the modal can
	// still close locally because the resolution will arrive via the
	// PermissionNotification event stream regardless of which client
	// won the race.
	PermissionGrant(perm permission.PermissionRequest) bool
	PermissionGrantPersistent(perm permission.PermissionRequest) bool
	PermissionDeny(perm permission.PermissionRequest) bool
	PermissionMode() permission.PermissionMode
	PermissionSetMode(mode permission.PermissionMode)

	// HostContext returns what the host application has in view, such
	// as its open files, or the zero context when there is no host.
	HostContext(ctx context.Context) (proto.HostContext, error)

	// Questions
	//
	// QuestionAnswer submits responses to the pending question batch
	// with the given ID.
	QuestionAnswer(batchID string, responses []question.Answer) bool

	// QuestionCancel cancels the pending question batch with the
	// given ID.
	QuestionCancel(batchID string) bool

	// PendingQuestions returns the IDs of the question batches that still
	// wait for an answer, in any session.
	PendingQuestions(ctx context.Context) ([]string, error)

	// Pinentry
	//
	// PinentryRespond resolves the pending GPG credential prompt with
	// the secret; PinentryCancel dismisses it. Both return false when
	// no matching prompt is pending.
	PinentryRespond(id, secret string) bool
	PinentryCancel(id string) bool
	// SSH prompts
	//
	// SSHRespond resolves the pending integrated SSH credential or
	// confirmation prompt with the secret ("yes" for confirmations);
	// SSHCancel dismisses it. Both return false when no matching prompt
	// is pending.
	SSHRespond(id, secret string) bool
	SSHCancel(id string) bool
	// Terminal
	//
	// PersistShellCommand stores a user-run shell command result as a user
	// message, like bang-mode commands. Remote workspaces send it to the
	// server, where the session database lives.
	PersistShellCommand(ctx context.Context, sessionID, command, output string, exitCode int) error

	// FileTracker
	FileTrackerRecordRead(ctx context.Context, sessionID, path string)
	FileTrackerLastReadTime(ctx context.Context, sessionID, path string) time.Time
	FileTrackerListReadFiles(ctx context.Context, sessionID string) ([]string, error)

	// History
	ListSessionHistory(ctx context.Context, sessionID string) ([]history.File, error)

	// LSP
	LSPStart(ctx context.Context, path string)
	LSPStopAll(ctx context.Context)
	LSPGetStates() map[string]LSPClientInfo
	LSPGetDiagnosticCounts(name string) lsp.DiagnosticCounts

	// Config (read-only data)
	Config() *config.Config
	ShouldOnboard() bool
	WorkingDir() string
	// HasLocalFiles reports whether the project is on this machine, so that
	// this process can read its files.
	HasLocalFiles() bool
	// ListFiles lists the project's files and folders for completions, as
	// [fsext.ListFiles] does.
	ListFiles(ctx context.Context) ([]string, error)
	GitBranch(ctx context.Context) (string, error)
	Resolver() config.VariableResolver

	// Config mutations (proxied to server in client mode)
	UpdatePreferredModel(scope config.Scope, modelType config.SelectedModelType, model config.SelectedModel) error
	SetCompactMode(scope config.Scope, enabled bool) error
	SetProviderAPIKey(scope config.Scope, providerID string, apiKey any) error
	SetConfigField(scope config.Scope, key string, value any) error
	SetConfigFields(scope config.Scope, fields map[string]any) error
	RemoveConfigField(scope config.Scope, key string) error
	ImportCopilot() bool
	RefreshOAuthToken(ctx context.Context, scope config.Scope, providerID string) error

	// Reads that need the real credential, which a client's config has redacted; in client mode the server does them.
	ProviderUsage(ctx context.Context, providerID string) ([]usage.Meter, error)
	HyperCredits(ctx context.Context) (credits *int, ok bool, err error)
	HyperBalance() *int
	KnownProviders() ([]catwalk.Provider, error)

	// Project lifecycle
	ProjectNeedsInitialization() (bool, error)
	MarkProjectInitialized() error
	InitializePrompt() (string, error)
	// ListCustomCommands lists the user's and the project's custom commands.
	ListCustomCommands(ctx context.Context) ([]commands.CustomCommand, error)
	ListSkills(ctx context.Context) ([]skills.CatalogEntry, error)
	ReadSkill(ctx context.Context, skillID string) ([]byte, skills.SkillReadResult, error)

	// MCP operations (server-side in client mode)
	MCPGetStates() map[string]mcptools.ClientInfo
	// MCPResources lists the MCP resources by server, for completions.
	MCPResources() map[string][]*mcptools.Resource
	MCPRefreshPrompts(ctx context.Context, name string) error
	MCPRefreshResources(ctx context.Context, name string) error
	RefreshMCPTools(ctx context.Context, name string) error
	ReadMCPResource(ctx context.Context, name, uri string) ([]MCPResourceContents, error)
	ListMCPPrompts(ctx context.Context) ([]commands.MCPPrompt, error)
	GetMCPPrompt(clientID, promptID string, args map[string]string) (string, error)
	EnableDockerMCP(ctx context.Context) error
	DisableDockerMCP() error
	MCPServersDisabled(ctx context.Context) ([]string, error)
	MCPSetServerDisabled(ctx context.Context, name string, disabled bool) error
	MCPSetServerConfigDisabled(ctx context.Context, name string, disabled bool) error
	MCPServersEnabled(ctx context.Context) ([]string, error)
	MCPStartServer(ctx context.Context, name string) error
	MCPAuthenticate(ctx context.Context, name string) error
	MCPPendingAuth() []mcptools.PendingAuthServer
	MCPAuthURL(name string) string

	// Skills toggles
	SkillsDisabled(ctx context.Context) ([]string, error)
	SkillSetDisabled(ctx context.Context, name string, disabled bool) error
	SkillsEnabled(ctx context.Context) ([]string, error)
	SkillSetConfigDisabled(ctx context.Context, name string, disabled bool) error

	// Events
	Subscribe(program *tea.Program)
	Shutdown()
}

// MCPResourceContents holds the contents of an MCP resource.
type MCPResourceContents struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mime_type,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     []byte `json:"blob,omitempty"`
}

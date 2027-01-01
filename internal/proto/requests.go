package proto

import (
	"encoding/json"
	"fmt"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/usage"
)

// ConfigSetRequest represents a request to set a config field.
type ConfigSetRequest struct {
	Scope config.Scope `json:"scope"`
	Key   string       `json:"key"`
	Value any          `json:"value"`
}

// ConfigRemoveRequest represents a request to remove a config field.
type ConfigRemoveRequest struct {
	Scope config.Scope `json:"scope"`
	Key   string       `json:"key"`
}

// ConfigModelRequest represents a request to update the preferred model.
type ConfigModelRequest struct {
	Scope     config.Scope             `json:"scope"`
	ModelType config.SelectedModelType `json:"model_type"`
	Model     config.SelectedModel     `json:"model"`
}

// ConfigCompactRequest represents a request to set compact mode.
type ConfigCompactRequest struct {
	Scope   config.Scope `json:"scope"`
	Enabled bool         `json:"enabled"`
}

// APIKeyKind discriminates the kind of credential carried in a
// ConfigProviderKeyRequest. JSON's `any` loses Go type information, so
// the wire format names the kind explicitly and the server decodes
// APIKey accordingly.
type APIKeyKind string

const (
	// APIKeyKindString is a plain string API key.
	APIKeyKindString APIKeyKind = "string"
	// APIKeyKindOAuth is an oauth.Token credential.
	APIKeyKindOAuth APIKeyKind = "oauth"
)

// ConfigProviderKeyRequest represents a request to set a provider API
// key. APIKey is the raw JSON for the credential; Kind selects the
// concrete Go type APIKey should be decoded into via DecodeAPIKey.
type ConfigProviderKeyRequest struct {
	Scope      config.Scope    `json:"scope"`
	ProviderID string          `json:"provider_id"`
	Kind       APIKeyKind      `json:"kind"`
	APIKey     json.RawMessage `json:"api_key"`
}

// DecodeAPIKey decodes APIKey into the Go type indicated by Kind. It
// returns a string for APIKeyKindString and a *oauth.Token for
// APIKeyKindOAuth. An unknown kind or malformed payload is reported
// as an error.
func (r ConfigProviderKeyRequest) DecodeAPIKey() (any, error) {
	switch r.Kind {
	case APIKeyKindString:
		var s string
		if err := json.Unmarshal(r.APIKey, &s); err != nil {
			return nil, fmt.Errorf("decode api key string: %w", err)
		}
		return s, nil
	case APIKeyKindOAuth:
		var tok oauth.Token
		if err := json.Unmarshal(r.APIKey, &tok); err != nil {
			return nil, fmt.Errorf("decode api key oauth token: %w", err)
		}
		return &tok, nil
	default:
		return nil, fmt.Errorf("unsupported api key kind %q", r.Kind)
	}
}

// ConfigRefreshOAuthRequest represents a request to refresh an OAuth token.
type ConfigRefreshOAuthRequest struct {
	Scope      config.Scope `json:"scope"`
	ProviderID string       `json:"provider_id"`
}

// ImportCopilotResponse represents the response from importing Copilot
// credentials. The imported token stays on the server.
type ImportCopilotResponse struct {
	Success bool `json:"success"`
}

// ProjectNeedsInitResponse represents whether a project needs initialization.
type ProjectNeedsInitResponse struct {
	NeedsInit bool `json:"needs_init"`
}

// ProjectInitPromptResponse represents the project initialization prompt.
type ProjectInitPromptResponse struct {
	Prompt string `json:"prompt"`
}

// GitBranchResponse carries the current Git branch of the workspace's
// working directory. Branch is empty when the directory is not a Git
// repository or HEAD is detached.
type GitBranchResponse struct {
	Branch string `json:"branch"`
}

// ProviderUsageResponse carries the quota a provider's plan reports, read
// by the server with its own credential.
type ProviderUsageResponse struct {
	Meters []usage.Meter `json:"meters"`
}

// HyperCreditsResponse carries the hypercredit balance; Available is false without a Hyper credential, and nil Credits means display is off.
type HyperCreditsResponse struct {
	Credits   *int `json:"credits,omitempty"`
	Available bool `json:"available"`
}

// SessionSummarizeRequest represents a request to compact a session.
// Instructions are optional emphasis supplied by the user, e.g. "focus on the
// failing tests"; an empty value keeps the default summarization.
type SessionSummarizeRequest struct {
	Instructions string `json:"instructions,omitempty"`
}

// SummarizePreview is a staged checkpoint the user has not yet accepted or
// discarded. The server returns it from a preview request, and the client
// sends it back unchanged to accept it.
type SummarizePreview struct {
	CheckpointID string `json:"checkpoint_id"`
	CutID        string `json:"cut_id,omitempty"`
	Text         string `json:"text"`
	Replaced     int    `json:"replaced"`
	Kept         int    `json:"kept"`
	PromptTokens int64  `json:"prompt_tokens"`
	DecayBudget  int64  `json:"decay_budget,omitempty"`
}

// AgentInitRequest represents a request to initialize the agent.
type AgentInitRequest struct {
	Interactive bool `json:"interactive"`
	// AskQuestions gives a new non-interactive agent the question tool,
	// for a client that can answer the agent's questions.
	AskQuestions bool `json:"ask_questions,omitempty"`
}

// AgentSetMainRequest requests switching the workspace's active agent
// (e.g. "coder" or "plan").
type AgentSetMainRequest struct {
	AgentID string `json:"agent_id"`
}

// AgentSetSessionModelRequest pins a session to a model selection. The pin
// applies to the session's next turn without changing the default model
// other or new sessions run on.
type AgentSetSessionModelRequest struct {
	Model config.SelectedModel `json:"model"`
}

// LSPStartRequest represents a request to start an LSP for a path.
type LSPStartRequest struct {
	Path string `json:"path"`
}

// FileTrackerReadRequest represents a request to record a file read.
type FileTrackerReadRequest struct {
	SessionID string `json:"session_id"`
	Path      string `json:"path"`
}

// MCPNameRequest represents a request targeting a named MCP server.
type MCPNameRequest struct {
	Name string `json:"name"`
}

// MCPDeclineAuthRequest says that the user will not sign in to an MCP server.
type MCPDeclineAuthRequest struct {
	Name string `json:"name"`
	// ID is the request the user declined (see [MCPPendingAuthServer]), or
	// empty for whichever is pending.
	ID string `json:"id,omitempty"`
	// Release only gives up the login the client started, for another client
	// to ask: calls go on waiting.
	Release bool `json:"release,omitempty"`
}

// MCPSetServerDisabledRequest toggles a repository-scoped MCP server
// override for the workspace's Toggle MCPs dialog.
type MCPSetServerDisabledRequest struct {
	Name     string `json:"name"`
	Disabled bool   `json:"disabled"`
}

// SkillSetDisabledRequest toggles a skill override: a repository-scoped
// disable, or the config's options.disabled_skills flag.
type SkillSetDisabledRequest struct {
	Name     string `json:"name"`
	Disabled bool   `json:"disabled"`
}

// MCPPendingAuthServer describes an MCP server awaiting OAuth
// authentication, returned to clients so they can prompt the user.
type MCPPendingAuthServer struct {
	// ID tells one request for more scopes from the next.
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	URL  string `json:"url"`
	// Scopes are what a server the user is signed in to wants on top, and
	// Callers the tools, prompts and resources that need them.
	Scopes  []string `json:"scopes,omitempty"`
	Callers []string `json:"callers,omitempty"`
	// Sessions are those whose calls wait for it, the latest first.
	Sessions []string `json:"session_ids,omitempty"`
}

// MCPAuthResponse describes the result of an MCP authentication request.
type MCPAuthResponse struct {
	// AuthURL is the OAuth authorization URL the user must visit, when
	// the flow is still in progress.
	AuthURL string `json:"auth_url,omitempty"`
}

// MCPFinishAuthRequest passes on the address that the OAuth login of an MCP
// server sent the user's browser to.
type MCPFinishAuthRequest struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// MCPReadResourceRequest represents a request to read an MCP resource.
type MCPReadResourceRequest struct {
	Name string `json:"name"`
	URI  string `json:"uri"`
}

// SessionMCPRequest sets the MCP servers a client added for one session,
// keyed by the names the client gave them.
type SessionMCPRequest struct {
	Servers map[string]config.MCPConfig `json:"servers"`
}

// SessionContextRequest sets what a client set for one session: absolute
// directories its tools read without asking, as they read the working
// directory, and instructions added to its system prompt, or replacing it.
type SessionContextRequest struct {
	Roots               []string `json:"roots,omitempty"`
	SystemPrompt        string   `json:"system_prompt,omitempty"`
	ReplaceSystemPrompt bool     `json:"replace_system_prompt,omitempty"`
}

// MCPGetPromptRequest represents a request to get an MCP prompt.
type MCPGetPromptRequest struct {
	ClientID string            `json:"client_id"`
	PromptID string            `json:"prompt_id"`
	Args     map[string]string `json:"args"`
}

// MCPGetPromptResponse represents the response from getting an MCP prompt.
type MCPGetPromptResponse struct {
	Prompt string `json:"prompt"`
}

// SessionHostRequest makes the calling client the host of a session's
// tools for what it does (see [HostCall]), or for nothing when Ops is
// empty. The op "sign_in" is no call: it says the client signs the user in to
// MCP servers.
type SessionHostRequest struct {
	ClientID string   `json:"client_id"`
	Ops      []string `json:"ops,omitempty"`
}

// HostCallCancel is the Op of a [HostCall] that cancels another.
const HostCallCancel = "cancel"

// HostCall asks the client hosting a session's tools to do one thing:
// "read" or "write" Path, "run" Command, or "cancel" the call with the
// same ID.
type HostCall struct {
	ID        string `json:"id"`
	ClientID  string `json:"client_id"`
	SessionID string `json:"session_id"`
	Op        string `json:"op"`
	Path      string `json:"path,omitempty"`
	Content   string `json:"content,omitempty"`
	// Command is what "run" runs. Stream asks for its output as it comes,
	// sent to POST host-calls/{id}/output.
	Command *tools.CommandRequest `json:"command,omitempty"`
	Stream  bool                  `json:"stream,omitempty"`
}

// HostResult answers a [HostCall].
type HostResult struct {
	Content string               `json:"content,omitempty"`
	Command *tools.CommandResult `json:"command,omitempty"`
	Error   string               `json:"error,omitempty"`
}

// PendingPrompts names the permission requests and question batches of a
// workspace still waiting for an answer.
type PendingPrompts struct {
	Permissions []string `json:"permissions"`
	Questions   []string `json:"questions"`
}

package config

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/oauth/copilot"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/invopop/jsonschema"
)

const (
	appName              = "crush"
	defaultDataDirectory = ".crush"
	defaultInitializeAs  = "AGENTS.md"
)

var defaultContextPaths = []string{
	".github/copilot-instructions.md",
	".cursorrules",
	".cursor/rules/",
	"CLAUDE.md",
	"CLAUDE.local.md",
	"GEMINI.md",
	"gemini.md",
	"crush.md",
	"crush.local.md",
	"Crush.md",
	"Crush.local.md",
	"CRUSH.md",
	"CRUSH.local.md",
	"AGENTS.md",
	"agents.md",
	"Agents.md",
}

type SelectedModelType string

// String returns the string representation of the [SelectedModelType].
func (s SelectedModelType) String() string {
	return string(s)
}

const (
	SelectedModelTypeLarge SelectedModelType = "large"
	SelectedModelTypeSmall SelectedModelType = "small"
	// SelectedModelTypeAutoMode selects the auto-mode classifier model. It
	// is stored under auto_mode.classifier rather than the models map, so
	// the picker can offer a slot for it without presenting the classifier
	// as an agent model.
	SelectedModelTypeAutoMode SelectedModelType = "auto_mode"
)

const (
	AgentCoder string = "coder"
	AgentPlan  string = "plan"
	AgentTask  string = "task"
)

// ProviderTypeTypeSafe marks a TypeSafe (System One) provider such as Jev.
// It cannot chat, so it is only usable as a router classifier.
const ProviderTypeTypeSafe catwalk.Type = "typesafe"

type SelectedModel struct {
	// The model id as used by the provider API.
	// Required.
	Model string `json:"model" jsonschema:"required,description=The model ID as used by the provider API,example=gpt-4o"`
	// The model provider, same as the key/id used in the providers config.
	// Required.
	Provider string `json:"provider" jsonschema:"required,description=The model provider ID that matches a key in the providers config,example=openai"`

	// Only used by models that use the openai provider and need this set.
	ReasoningEffort string `json:"reasoning_effort,omitempty" jsonschema:"description=Reasoning effort level for OpenAI models that support it,enum=low,enum=medium,enum=high"`

	// Used by anthropic models that can reason to indicate if the model should think.
	Think bool `json:"think,omitempty" jsonschema:"description=Enable thinking mode for Anthropic models that support reasoning"`

	// Overrides the default model configuration.
	MaxTokens        int64    `json:"max_tokens,omitempty" jsonschema:"description=Maximum number of tokens for model responses,maximum=200000,example=4096"`
	Temperature      *float64 `json:"temperature,omitempty" jsonschema:"description=Sampling temperature,minimum=0,maximum=1,example=0.7"`
	TopP             *float64 `json:"top_p,omitempty" jsonschema:"description=Top-p (nucleus) sampling parameter,minimum=0,maximum=1,example=0.9"`
	TopK             *int64   `json:"top_k,omitempty" jsonschema:"description=Top-k sampling parameter"`
	FrequencyPenalty *float64 `json:"frequency_penalty,omitempty" jsonschema:"description=Frequency penalty to reduce repetition"`
	PresencePenalty  *float64 `json:"presence_penalty,omitempty" jsonschema:"description=Presence penalty to increase topic diversity"`

	// Override provider specific options.
	ProviderOptions map[string]any `json:"provider_options,omitempty" jsonschema:"description=Additional provider-specific options for the model"`
}

type ProviderConfig struct {
	// The provider's id.
	ID string `json:"id,omitempty" jsonschema:"description=Unique identifier for the provider,example=openai"`
	// The provider's name, used for display purposes.
	Name string `json:"name,omitempty" jsonschema:"description=Human-readable name for the provider,example=OpenAI"`
	// The provider's API endpoint.
	BaseURL string `json:"base_url,omitempty" jsonschema:"description=Base URL for the provider's API,format=uri,example=https://api.openai.com/v1"`
	// The provider type, e.g. "openai", "anthropic", etc. if empty it defaults to openai.
	Type catwalk.Type `json:"type,omitempty" jsonschema:"description=Provider type that determines the API format,default=openai"`
	// The provider's API key.
	APIKey string `json:"api_key,omitempty" jsonschema:"description=API key for authentication with the provider,example=$OPENAI_API_KEY"`
	// The original API key template before resolution (for re-resolution on auth errors).
	APIKeyTemplate string `json:"-"`
	// OAuthToken for providers that use OAuth2 authentication.
	OAuthToken *oauth.Token `json:"oauth,omitempty" jsonschema:"description=OAuth2 token for authentication with the provider"`
	// Auth describes an OAuth flow for a provider that Crush does not
	// ship, so signing in needs no code: declare the issuer and client,
	// then run crush login. Absent means the provider authenticates with
	// APIKey alone, which is how every custom provider always has.
	Auth *oauth.AuthSpec `json:"auth,omitempty" jsonschema:"description=OAuth configuration that lets crush login authenticate this provider"`
	// Usage declares an endpoint that reports the quota left on a
	// subscription plan, so a plugin can surface remaining allowance with no
	// Crush code. See [oauth.UsageSpec].
	Usage *oauth.UsageSpec `json:"usage,omitempty" jsonschema:"description=Endpoint that reports the quota remaining on this provider's plan"`
	// Gateway rewrites the provider's traffic through jq programs a plugin
	// declares, which is how a provider whose wire format differs from what
	// its SDK speaks is added from configuration. See [oauth.GatewaySpec].
	Gateway *oauth.GatewaySpec `json:"gateway,omitempty" jsonschema:"description=jq programs rewriting requests and responses to the provider's wire format"`
	// Catalog reads the provider's own model listing at load time through a
	// jq program a plugin declares, which is how a provider whose catalog
	// names fields Crush has never seen still reports context windows and
	// capability lists. See [oauth.CatalogSpec].
	Catalog *oauth.CatalogSpec `json:"catalog,omitempty" jsonschema:"description=Endpoint and jq program that read the provider's model catalog"`
	// Marks the provider as disabled.
	Disable bool `json:"disable,omitempty" jsonschema:"description=Whether this provider is disabled,default=false"`

	// Custom system prompt prefix.
	SystemPromptPrefix string `json:"system_prompt_prefix,omitempty" jsonschema:"description=Custom prefix to add to system prompts for this provider"`

	// Extra headers to send with each request to the provider. Values
	// run through shell expansion at config-load time, so $VAR and
	// $(cmd) work the same way they do in MCP headers. A header whose
	// value resolves to the empty string (unset bare $VAR under
	// lenient nounset, $(echo), or literal "") is omitted from the
	// outgoing request rather than sent as "Header:".
	ExtraHeaders map[string]string `json:"extra_headers,omitempty" jsonschema:"description=Additional HTTP headers to send with requests"`
	// SessionAffinityHeader names an extra header that carries the
	// session hash on every LLM request, for gateways that pin a
	// session to one backend by their own header (LiteLLM reads
	// x-litellm-session-id, OpenCode x-opencode-session). It is sent in
	// addition to x-session-id and x-session-affinity. Empty falls back
	// to the catwalk provider's session_affinity_header.
	SessionAffinityHeader string `json:"session_affinity_header,omitempty" jsonschema:"description=Extra header that carries the session hash for gateway session affinity,example=x-litellm-session-id"`
	// ExtraBody is merged verbatim into OpenAI-compatible request
	// bodies. String values are NOT shell-expanded: this is a plain
	// JSON passthrough so that arbitrary provider-extension fields
	// (numbers, nested objects, booleans) round-trip without a
	// recursive walker guessing at intent. If you need an env-var-
	// driven value at request time, put it in extra_headers, or in
	// the provider's top-level api_key / base_url, all of which do
	// expand.
	ExtraBody map[string]any `json:"extra_body,omitempty" jsonschema:"description=Additional fields to include in request bodies\\, only works with openai-compatible providers"`

	ProviderOptions map[string]any `json:"provider_options,omitempty" jsonschema:"description=Additional provider-specific options for this provider"`

	// Used to pass extra parameters to the provider.
	ExtraParams map[string]string `json:"-"`

	// AWSAuthRefresh is a shell command run when Bedrock returns a
	// credential error. Output is discarded to avoid corrupting the TUI.
	AWSAuthRefresh string `json:"aws_auth_refresh,omitempty" jsonschema:"description=Shell command to run when AWS credentials expire (Bedrock only)."`

	// Skip cost accumulation for this provider when using subscription or flat rate billing.
	FlatRate bool `json:"flat_rate,omitempty" jsonschema:"description=Flat-rate mode for this provider"`

	// AutoDiscoverModels controls model discovery via /v1/models endpoint.
	// When Models is empty and this is nil or true, Crush auto-discovers
	// models. When true and Models is non-empty, discovered models are
	// merged in (user-specified models take precedence). When false,
	// only explicitly listed models are used.
	AutoDiscoverModels *bool `json:"discover_models,omitempty" jsonschema:"description=Auto-discover models from /v1/models endpoint. When true with existing models they are merged (yours win),default=true"`

	// The provider models
	Models []catwalk.Model `json:"models,omitempty" jsonschema:"description=List of models available from this provider"`

	// ChatGPTModels lists the models the ChatGPT (Codex) backend grants
	// when the provider is authenticated with a ChatGPT account. It is
	// the provider's whole catalog in that case: the API-key models in
	// Models are not served by the subscription.
	ChatGPTModels []catwalk.Model `json:"chatgpt_models,omitempty" jsonschema:"-"`

	// GrokModels lists the models the Grok plan grants when the provider
	// is authenticated with a Grok account. Like ChatGPTModels, it is
	// the provider's whole catalog in that case.
	GrokModels []catwalk.Model `json:"grok_models,omitempty" jsonschema:"-"`
}

// ToProvider converts the [ProviderConfig] to a [catwalk.Provider].
func (c *ProviderConfig) ToProvider() catwalk.Provider {
	return catwalk.Provider{
		Name:   c.Name,
		ID:     catwalk.InferenceProvider(c.ID),
		Models: c.Models,
	}
}

func (c *ProviderConfig) SetupGitHubCopilot() {
	if c.ExtraHeaders == nil {
		c.ExtraHeaders = make(map[string]string)
	}
	maps.Copy(c.ExtraHeaders, copilot.Headers())
}

// HasAPIKey reports whether the provider's api_key resolves to a usable
// credential. The stored value is often an unresolved template like
// $OPENAI_API_KEY, which is not a credential until the variable exists.
func (c *ProviderConfig) HasAPIKey(resolver VariableResolver) bool {
	if c.APIKey == "" {
		return false
	}
	v, err := resolver.ResolveValue(c.APIKey)
	return err == nil && v != ""
}

// UsesOAuth reports whether the provider signs in through an OAuth flow
// declared in its config rather than a static API key.
func (c *ProviderConfig) UsesOAuth() bool {
	return c != nil && c.Auth.IsOAuth()
}

// redacted returns a copy of c with its credentials replaced; Auth is kept because clients run the sign-in flow themselves.
func (c ProviderConfig) redacted() ProviderConfig {
	c.APIKey = oauth.RedactSecret(c.APIKey)
	c.OAuthToken = c.OAuthToken.Redacted()
	c.ExtraHeaders = redactMap(c.ExtraHeaders)
	if c.Catalog != nil {
		catalog := *c.Catalog
		catalog.Headers = redactMap(catalog.Headers)
		c.Catalog = &catalog
	}
	return c
}

type MCPType string

const (
	MCPStdio MCPType = "stdio"
	MCPSSE   MCPType = "sse"
	MCPHttp  MCPType = "http"
)

type MCPConfig struct {
	Command       string            `json:"command,omitempty" jsonschema:"description=Command to execute for stdio MCP servers,example=npx"`
	Env           map[string]string `json:"env,omitempty" jsonschema:"description=Environment variables to set for the MCP server"`
	Args          []string          `json:"args,omitempty" jsonschema:"description=Arguments to pass to the MCP server command"`
	Type          MCPType           `json:"type" jsonschema:"required,description=Type of MCP connection,enum=stdio,enum=sse,enum=http,default=stdio"`
	URL           string            `json:"url,omitempty" jsonschema:"description=URL for HTTP or SSE MCP servers,format=uri,example=http://localhost:3000/mcp"`
	Disabled      bool              `json:"disabled,omitempty" jsonschema:"description=Whether this MCP server is disabled,default=false"`
	DisabledTools []string          `json:"disabled_tools,omitempty" jsonschema:"description=List of tools from this MCP server to disable,example=get-library-doc"`
	EnabledTools  []string          `json:"enabled_tools,omitempty" jsonschema:"description=Allow list of tools from this MCP server,example=get-library-doc"`
	Timeout       int               `json:"timeout,omitempty" jsonschema:"description=Timeout in seconds for MCP server connections,default=10,example=30,example=60,example=120"`

	// Sessionless marks a server that does not maintain an MCP session (it
	// never issues a Mcp-Session-Id). When true, Crush omits the
	// tools/prompts/resources list-changed handlers: the go-sdk opens a
	// SEP-2575 "subscriptions/listen" stream whenever any of those handlers
	// is set, and sessionless streamable-HTTP servers (e.g. GitHub MCP)
	// answer that POST with 404 ("session not found"), which the SDK treats
	// as fatal. The cost is no live list-changed notifications from this
	// server.
	//
	// When nil, Crush auto-detects a set of known sessionless servers (see
	// IsSessionless); set it explicitly to override that detection.
	Sessionless *bool `json:"sessionless,omitempty" jsonschema:"description=Mark a sessionless MCP server (no Mcp-Session-Id) so Crush skips the subscriptions/listen stream it would otherwise reject. Leave unset to auto-detect known sessionless servers (e.g. GitHub MCP),default=false"`

	// Headers are HTTP headers for HTTP/SSE MCP servers. Values run
	// through shell expansion at MCP startup, so $VAR and $(cmd)
	// work. A header whose value resolves to the empty string (unset
	// bare $VAR under lenient nounset, $(echo), or literal "") is
	// omitted from the outgoing request rather than sent as
	// "Header:".
	Headers map[string]string `json:"headers,omitempty" jsonschema:"description=HTTP headers for HTTP/SSE MCP servers"`

	// OAuth enables the MCP OAuth 2.1 authorization flow for HTTP
	// transport servers. When true, the client uses dynamic client
	// registration and opens a browser for the user to authorize.
	// Tokens are persisted automatically. Only supported for type=http.
	OAuth bool `json:"oauth,omitempty" jsonschema:"description=Enable OAuth 2.1 authorization flow for this MCP server (HTTP transport only),default=false"`

	// OAuthClientID is an optional pre-registered OAuth client ID. Set
	// it for servers that do not support dynamic client registration
	// (e.g. GitHub, Slack) and instead issue client credentials when you
	// register an OAuth app. Values run through shell expansion, so
	// $VAR and $(cmd) work.
	OAuthClientID string `json:"oauth_client_id,omitempty" jsonschema:"description=Pre-registered OAuth client ID for servers without dynamic client registration"`

	// OAuthClientSecret is the optional secret paired with
	// OAuthClientID for confidential clients. Values run through shell
	// expansion, so $VAR and $(cmd) work.
	OAuthClientSecret string `json:"oauth_client_secret,omitempty" jsonschema:"description=Pre-registered OAuth client secret paired with oauth_client_id"`

	// OAuthCallbackPort pins the localhost port used for the OAuth
	// redirect listener. Set this when the OAuth provider requires an
	// exact-match callback URL (e.g. GitHub OAuth Apps). When omitted,
	// Crush picks the first free port from its default range.
	OAuthCallbackPort int `json:"oauth_callback_port,omitempty" jsonschema:"description=Fixed localhost port for the OAuth callback, required by providers that enforce exact-match redirect URIs"`

	// OAuthToken is the persisted OAuth token for this server. It is
	// managed internally and stored in the global data config.
	OAuthToken *oauth.Token `json:"oauth_token,omitempty" jsonschema:"-"`

	// ChannelEnabled enables an MCP server as a channel directly from config,
	// equivalent to passing its name via --channels on the CLI. This lets
	// channels be declared persistently in crush.json without needing a CLI
	// flag on every launch.
	ChannelEnabled bool `json:"channel_enabled,omitempty" jsonschema:"description=Enable this MCP server as a channel (equivalent to --channels),default=false"`

	// ChannelReply, when set on a server enabled as a channel, makes Crush
	// route the final assistant response of every turn that originated from
	// this channel back through one of the server's own tools, so a message
	// received on the channel gets a reply on the channel even when the
	// model only produced terminal output.
	ChannelReply *MCPChannelReply `json:"channel_reply,omitempty" jsonschema:"description=Automatically route replies for turns originating from this channel back through one of the server's tools"`
}

// MCPChannelReply configures deterministic reply routing for an MCP server
// acting as a channel: which of the server's tools deliver a reply for
// direct and group pushes, and how the reply text and target are mapped
// onto tool arguments.
type MCPChannelReply struct {
	// User routes replies to direct (person-to-person) channel pushes.
	User *MCPChannelReplyRoute `json:"user,omitempty" jsonschema:"description=Reply route for direct messages"`
	// Group routes replies to group channel pushes. It is preferred over
	// User when the push carries the group route's meta attribute.
	Group *MCPChannelReplyRoute `json:"group,omitempty" jsonschema:"description=Reply route for group messages"`
	// MessageParam is the tool argument that receives the reply text.
	MessageParam string `json:"message_param,omitempty" jsonschema:"description=Tool argument name that receives the reply text,default=message"`
	// SuppressTools lists additional tool names (beyond the two route
	// tools) that count as the model having already replied on the channel
	// during the turn, e.g. an operator-shortcut send tool.
	SuppressTools []string `json:"suppress_tools,omitempty" jsonschema:"description=Additional tool names that suppress the automatic reply when the model already called one of them during the turn,example=send"`
}

// MCPChannelReplyRoute maps one kind of inbound channel push onto the MCP
// tool call that delivers a reply to it.
type MCPChannelReplyRoute struct {
	// Tool is the MCP tool (bare name, without the mcp__<server>__ prefix)
	// invoked to deliver the reply.
	Tool string `json:"tool" jsonschema:"required,description=MCP tool name that sends the reply,example=send_message_to_user"`
	// TargetParam is the tool argument that receives the reply target
	// (recipient or group ID).
	TargetParam string `json:"target_param" jsonschema:"required,description=Tool argument name that receives the reply target,example=user_id"`
	// TargetMeta is the <channel> meta attribute whose value identifies
	// the reply target. Defaults to "sender" for the user route and
	// "group" for the group route.
	TargetMeta string `json:"target_meta,omitempty" jsonschema:"description=Channel meta attribute carrying the reply target; defaults to sender (user route) or group (group route)"`
}

// isOrphanedToken reports whether this entry is a leftover OAuth token
// with no real server config.
func (m MCPConfig) isOrphanedToken() bool {
	return m.Type == "" && m.Command == "" && m.URL == "" && m.OAuthToken != nil
}

// redacted returns a copy of m with its secrets replaced.
func (m MCPConfig) redacted() MCPConfig {
	m.Env = redactMap(m.Env)
	m.Headers = redactMap(m.Headers)
	m.OAuthClientSecret = oauth.RedactSecret(m.OAuthClientSecret)
	m.OAuthToken = m.OAuthToken.Redacted()
	return m
}

type LSPConfig struct {
	Disabled    bool              `json:"disabled,omitempty" jsonschema:"description=Whether this LSP server is disabled,default=false"`
	Command     string            `json:"command,omitempty" jsonschema:"description=Command to execute for the LSP server,example=gopls"`
	Args        []string          `json:"args,omitempty" jsonschema:"description=Arguments to pass to the LSP server command"`
	Env         map[string]string `json:"env,omitempty" jsonschema:"description=Environment variables to set to the LSP server command"`
	FileTypes   []string          `json:"filetypes,omitempty" jsonschema:"description=File types this LSP server handles,example=go,example=mod,example=rs,example=c,example=js,example=ts"`
	RootMarkers []string          `json:"root_markers,omitempty" jsonschema:"description=Files or directories that indicate the project root,example=go.mod,example=package.json,example=Cargo.toml"`
	InitOptions map[string]any    `json:"init_options,omitempty" jsonschema:"description=Initialization options passed to the LSP server during initialize request"`
	Options     map[string]any    `json:"options,omitempty" jsonschema:"description=LSP server-specific settings passed during initialization"`
	Timeout     int               `json:"timeout,omitempty" jsonschema:"description=Timeout in seconds for LSP server initialization,default=30,example=60,example=120"`
}

// redacted returns a copy of l with its environment values replaced.
func (l LSPConfig) redacted() LSPConfig {
	l.Env = redactMap(l.Env)
	return l
}

// CompactionOptions controls how a long session is compressed to fit its
// context window.
type CompactionOptions struct {
	// PruneToolResults replaces the output of tool calls that are no longer
	// part of the recent working set with a one-line skeleton naming what ran
	// and how much was dropped. The tool call itself stays, so the model
	// knows what it already tried and can run it again. Stored transcripts
	// are never modified.
	PruneToolResults *bool `json:"prune_tool_results,omitempty" jsonschema:"description=Once the context window is 60% full replace the output of stale tool calls with a one-line skeleton naming what ran; stored history is never modified,default=true"`
	// TailTokens is how much of the most recent conversation a compaction
	// keeps verbatim instead of folding into its checkpoint.
	TailTokens int `json:"tail_tokens,omitempty" jsonschema:"description=Tokens of recent conversation a compaction keeps verbatim. When unset this is 15% of the model's context window; a set value is capped at 25% of the window,example=8000,example=40000"`
	// ObserveMemory distills each completed turn into a session memory
	// ledger using the small model. Recorded memory is attached to every
	// checkpoint verbatim, so decisions and constraints persist across
	// compactions instead of being re-summarized generation after
	// generation. It costs one small-model call per turn with enough new
	// material to be worth reading, so it is opt-in.
	ObserveMemory *bool `json:"observe_memory,omitempty" jsonschema:"description=Record session memory at the end of each turn; memory is kept verbatim beside every checkpoint, so decisions survive compaction,default=false"`
}

type TUIOptions struct {
	CompactMode bool            `json:"compact_mode,omitempty" jsonschema:"description=Enable compact mode for the TUI interface,default=false"`
	DiffMode    string          `json:"diff_mode,omitempty" jsonschema:"description=Diff mode for the TUI interface,enum=unified,enum=split"`
	ActiveTheme string          `json:"active_theme,omitempty" jsonschema:"description=Name of the currently active theme,default=charmtone-panther,example=charmtone-panther,example=gruvbox-dark,example=rose-pine,example=keanu,example=kitt"`
	Completions Completions     `json:"completions,omitzero" jsonschema:"description=Completions UI options"`
	Transparent *bool           `json:"transparent,omitempty" jsonschema:"description=Enable transparent background for the TUI interface,default=false"`
	Scrollbar   string          `json:"scrollbar,omitempty" jsonschema:"description=Chat scrollbar visibility,enum=default,enum=always,enum=never,default=default"`
	ScrollSpeed *float64        `json:"scroll_speed,omitempty" jsonschema:"description=Multiplier applied to mouse wheel scroll distance in the chat (1 is the default speed\\, lower values scroll slower\\, higher values scroll faster),default=1,example=2,example=3"`
	Mouse       *bool           `json:"mouse,omitempty" jsonschema:"description=Enable terminal mouse capture for selection\\, clicks\\, and scrolling in the TUI. Disable to let the terminal emulator or tmux handle text selection and copy/paste,default=true"`
	NerdFonts   *bool           `json:"nerd_fonts,omitempty" jsonschema:"description=Override Nerd Font glyph detection for the TUI: true forces glyphs on\\, false forces them off\\, and unset keeps automatic detection"`
	KeyGlyphs   *bool           `json:"key_glyphs,omitempty" jsonschema:"description=Show ctrl\\, alt\\, and shift as glyphs (⌃ ⌥ ⇧) in key hints (off by default)"`
	ExitBanner  ExitBanner      `json:"exit_banner,omitempty" jsonschema:"description=Exit banner style after quitting Crush,enum=default,enum=compact,enum=none,default=default"`
	EditorMode  string          `json:"editor_mode,omitempty" jsonschema:"description=Editing mode of the prompt editor: emacs types as you go\\, vim is modal like vim\\, helix is modal like Helix (select first\\, then act).,enum=emacs,enum=vim,enum=helix,default=emacs"`
	Verbosity   Verbosity       `json:"verbosity,omitempty" jsonschema:"description=How much of each turn the chat shows: max shows everything\\, medium folds thinking and read-only tools into an expandable summary\\, low also folds commands and file edits\\, leaving your prompts and what the agent writes,enum=low,enum=medium,enum=max,default=max"`
	Timestamps  TimestampFormat `json:"timestamps,omitempty" jsonschema:"description=Completion timestamp format. Off hides the timestamp.,enum=12h,enum=24h,enum=off,default=24h"`
	Images      *bool           `json:"images,omitempty" jsonschema:"description=Show pictures the agent views in the TUI. Terminals without graphics support get colored half blocks,default=true"`
}

// IsTransparent reports whether the TUI draws a transparent background. The
// nil receiver and the unset pointer both mean opaque, so callers can ask
// without unwrapping either.
func (t *TUIOptions) IsTransparent() bool {
	return t != nil && t.Transparent != nil && *t.Transparent
}

// ImagesEnabled reports whether the TUI shows pictures. The nil receiver and
// the unset pointer both mean enabled.
func (t *TUIOptions) ImagesEnabled() bool {
	return t == nil || t.Images == nil || *t.Images
}

// DefaultScrollSpeed is the wheel-to-lines multiplier used when the user has
// not configured one.
const DefaultScrollSpeed = 1.0

// ScrollSpeedValue returns the configured scroll speed multiplier. The nil
// receiver and the unset pointer both mean the default. Values are clamped to
// a small positive minimum so scrolling never inverts or stalls.
func (t *TUIOptions) ScrollSpeedValue() float64 {
	if t == nil || t.ScrollSpeed == nil {
		return DefaultScrollSpeed
	}
	return max(*t.ScrollSpeed, 0.1)
}

// UnmarshalJSON tolerates the legacy string form of the "theme" field.
// Older Crush builds stored the selected theme as `"theme":
// "gruvbox-dark"`. When that string is encountered it is promoted to the
// active theme name so existing configs keep loading.
func (t *TUIOptions) UnmarshalJSON(data []byte) error {
	type tuiOptionsAlias TUIOptions
	var loose struct {
		tuiOptionsAlias
		Theme json.RawMessage `json:"theme"`
	}
	if err := json.Unmarshal(data, &loose); err != nil {
		return err
	}
	*t = TUIOptions(loose.tuiOptionsAlias)
	if len(loose.Theme) == 0 || string(loose.Theme) == "null" {
		return nil
	}

	var legacyName string
	if err := json.Unmarshal(loose.Theme, &legacyName); err != nil {
		// Legacy inline theme maps are ignored now that files are the only
		// palette source, but they must remain loadable during migration.
		var legacyThemes map[string]json.RawMessage
		return json.Unmarshal(loose.Theme, &legacyThemes)
	}
	if legacyName != "" && t.ActiveTheme == "" {
		t.ActiveTheme = legacyName
	}
	return nil
}

// Completions defines options for the completions UI.
type Completions struct {
	MaxDepth *int `json:"max_depth,omitempty" jsonschema:"description=Maximum depth for the ls tool,default=0,example=10"`
	MaxItems *int `json:"max_items,omitempty" jsonschema:"description=Maximum number of items to return for the ls tool,default=1000,example=100"`
}

// Limits returns the configured completion limits. Zero means the user has not
// pinned that limit, and callers fall back to their own built-in cap.
func (c Completions) Limits() (depth, items int) {
	return ptrValOr(c.MaxDepth, 0), ptrValOr(c.MaxItems, 0)
}

// Diff mode options.
const (
	DiffModeUnified = "unified" // Inline unified diffs
	DiffModeSplit   = "split"   // Side-by-side diffs
)

// Scrollbar visibility options.
const (
	ScrollbarDefault = "default" // Auto-hide after 2 seconds
	ScrollbarAlways  = "always"  // Always show when content exceeds viewport
	ScrollbarNever   = "never"   // Never show scrollbar
)

// ExitBanner selects what Crush prints after the TUI exits.
type ExitBanner string

const (
	// ExitBannerDefault renders the full ASCII art logo with padding. It is
	// also what the zero value and any unrecognized value fall back to.
	ExitBannerDefault ExitBanner = "default"
	// ExitBannerCompact renders only the session and resume lines, with no
	// logo and no padding. With no active session it renders nothing at all,
	// so Crush exits silently.
	ExitBannerCompact ExitBanner = "compact"
	// ExitBannerNone renders nothing.
	ExitBannerNone ExitBanner = "none"
)

// Verbosity selects how much of the agent's work the chat shows. Work that
// is not shown is folded into an expandable one-line summary.
type Verbosity string

const (
	// VerbosityLow shows only the conversation, your prompts and what the
	// agent writes: its thinking and every tool call are folded away.
	VerbosityLow Verbosity = "low"
	// VerbosityMedium keeps file changes and commands in view and folds
	// thinking and read-only tools away.
	VerbosityMedium Verbosity = "medium"
	// VerbosityMax shows everything. It is also what the zero value and
	// any unrecognized value fall back to.
	VerbosityMax Verbosity = "max"
)

// ParseVerbosity returns the verbosity named by s, or false when s names
// none.
func ParseVerbosity(s string) (Verbosity, bool) {
	switch v := Verbosity(s); v {
	case VerbosityLow, VerbosityMedium, VerbosityMax:
		return v, true
	}
	return "", false
}

type Permissions struct {
	AllowedTools []string `json:"allowed_tools,omitempty" jsonschema:"description=List of tools that don't require permission prompts,example=bash,example=view"`
	// BlockedCommands adds to the built-in list of commands treated as
	// dangerous. Dangerous commands are prompted for in normal mode, and
	// blocked at exec time when they turn up indirectly.
	BlockedCommands []string `json:"blocked_commands,omitempty" jsonschema:"description=Extra shell commands to treat as dangerous (prompted for in normal mode),example=kubectl,example=terraform"`
	// AllowedCommands removes entries from the effective dangerous list,
	// including the built-in defaults.
	AllowedCommands []string `json:"allowed_commands,omitempty" jsonschema:"description=Shell commands to drop from the dangerous list so they stop prompting,example=curl,example=ssh"`
	// SafeCommands are exact command lines that skip the permission prompt
	// entirely, e.g. "go build" or "cargo check". An entry matches only when
	// the command is written exactly as given, with no extra arguments and
	// no flags, so "go build" never covers "go build -o /usr/local/bin/x".
	//
	// This is the narrow form on purpose. The built-in list carries a flag
	// policy per command, which is what lets `git log` through while holding
	// back `git push` and `git diff --output=FILE`. Expressing that in
	// configuration would be a small security language, and the thing people
	// actually want to say is "the exact command I run fifty times a day".
	SafeCommands []string `json:"safe_commands,omitempty" jsonschema:"description=Exact command lines that skip the permission prompt. Matched literally with no extra arguments,example=go build,example=cargo check"`
}

type TrailerStyle string

const (
	TrailerStyleNone         TrailerStyle = "none"
	TrailerStyleCoAuthoredBy TrailerStyle = "co-authored-by"
	TrailerStyleAssistedBy   TrailerStyle = "assisted-by"
)

type Attribution struct {
	TrailerStyle  TrailerStyle `json:"trailer_style,omitempty" jsonschema:"description=Style of attribution trailer to add to commits,enum=none,enum=co-authored-by,enum=assisted-by,default=assisted-by"`
	CoAuthoredBy  *bool        `json:"co_authored_by,omitempty" jsonschema:"description=Deprecated: use trailer_style instead"`
	GeneratedWith bool         `json:"generated_with,omitempty" jsonschema:"description=Add Generated with Crush line to commit messages and issues and PRs,default=true"`
}

// JSONSchemaExtend marks the co_authored_by field as deprecated in the schema.
func (Attribution) JSONSchemaExtend(schema *jsonschema.Schema) {
	if schema.Properties != nil {
		if prop, ok := schema.Properties.Get("co_authored_by"); ok {
			prop.Deprecated = true
		}
	}
}

type Options struct {
	ContextPaths         []string    `json:"context_paths,omitempty" jsonschema:"description=Paths to files containing context information for the AI,example=.cursorrules,example=CRUSH.md"`
	GlobalContextPaths   []string    `json:"global_context_paths,omitempty" jsonschema:"description=Paths to files containing global context information for the AI,default=~/.config/crush/CRUSH.md,default=~/.config/AGENTS.md"`
	SkillsPaths          []string    `json:"skills_paths,omitempty" jsonschema:"description=Paths to directories containing Agent Skills (folders with SKILL.md files),example=~/.config/crush/skills,example=./skills"`
	GlobalSkillsPaths    []string    `json:"global_skills_paths,omitempty" jsonschema:"description=Global Agent Skills directories. When set\\, these replace the default global directories (~/.config/crush/skills\\, ~/.config/agents/skills\\, ~/.agents/skills\\, ~/.claude/skills),example=~/.config/crush/skills"`
	TUI                  *TUIOptions `json:"tui,omitempty" jsonschema:"description=Terminal user interface options"`
	Debug                bool        `json:"debug,omitempty" jsonschema:"description=Enable debug logging,default=false"`
	DebugLSP             bool        `json:"debug_lsp,omitempty" jsonschema:"description=Enable debug logging for LSP servers,default=false"`
	DisableAutoSummarize bool        `json:"disable_auto_summarize,omitempty" jsonschema:"description=Disable automatic conversation summarization,default=false"`
	// AutoSummarizeThreshold is the share of the context window, in
	// percent, that may fill before the conversation is summarized. Unset
	// keeps the built-in thresholds.
	AutoSummarizeThreshold *int               `json:"auto_summarize_threshold,omitempty" jsonschema:"description=Percentage of the model's context window that may fill before the conversation is automatically summarized. Unset keeps the default: 20k tokens left for windows over 200k tokens\\, otherwise 80% used.,minimum=1,maximum=99,example=70,example=90"`
	Compaction             *CompactionOptions `json:"compaction,omitempty" jsonschema:"description=Context compaction options"`
	// DataDirectory is where Crush keeps per-project state such as
	// the SQLite database and workspace overrides. Relative paths are
	// resolved against the working directory; absolute paths are used
	// verbatim. After defaulting the stored value is always absolute.
	DataDirectory             string       `json:"data_directory,omitempty" jsonschema:"description=Directory for storing application data. Relative paths are resolved against the working directory; absolute paths are used as-is.,default=.crush,example=.crush"`
	DisabledTools             []string     `json:"disabled_tools,omitempty" jsonschema:"description=List of built-in tools to disable and hide from the agent,example=bash,example=sourcegraph"`
	EnabledTools              []string     `json:"enabled_tools,omitempty" jsonschema:"description=Opt-in built-in tools to give the agent. Only the LSP refactoring and lookup tools are opt-in.,example=lsp_rename,example=lsp_replace_symbol"`
	DisableProviderAutoUpdate bool         `json:"disable_provider_auto_update,omitempty" jsonschema:"description=Disable providers auto-update,default=false"`
	DisableSubagents          bool         `json:"disable_subagents,omitempty" jsonschema:"description=Prevent agents from starting subagents. Removes the agent\\, agent_dispatch\\, agent_send\\, agent_status\\, agent_stop\\, and agentic_fetch tools,default=false"`
	DisableDefaultProviders   bool         `json:"disable_default_providers,omitempty" jsonschema:"description=Ignore all default/embedded providers. When enabled\\, providers must be fully specified in the config file with base_url\\, models\\, and api_key - no merging with defaults occurs,default=false"`
	Attribution               *Attribution `json:"attribution,omitempty" jsonschema:"description=Attribution settings for generated content"`
	DisableMetrics            bool         `json:"disable_metrics,omitempty" jsonschema:"description=Disable sending metrics,default=false"`
	InitializeAs              string       `json:"initialize_as,omitempty" jsonschema:"description=Name of the context file to create/update during project initialization,default=AGENTS.md,example=AGENTS.md,example=CRUSH.md,example=CLAUDE.md,example=docs/LLMs.md"`
	AutoLSP                   *bool        `json:"auto_lsp,omitempty" jsonschema:"description=Automatically setup LSPs based on root markers,default=true"`
	RedactSecrets             *bool        `json:"redact_secrets,omitempty" jsonschema:"description=Hide API keys\\, tokens\\, passwords\\, and private keys found in tool output\\, shell commands\\, and attachments before they reach the model,default=true"`
	Progress                  *bool        `json:"progress,omitempty" jsonschema:"description=Show indeterminate progress updates during long operations,default=true"`
	Notifications             string       `json:"notifications,omitempty" jsonschema:"description=Notification style to use. Options: auto (default)\\, native\\, osc\\, bell\\, disabled. Auto selects based on environment: native for local sessions\\, osc for SSH (with automatic OSC 99/777/9 detection).,enum=auto,enum=native,enum=osc,enum=bell,enum=disabled,default=auto"`
	DisabledSkills            []string     `json:"disabled_skills,omitempty" jsonschema:"description=List of skill names to disable and hide from the agent,example=crush-config"`
	RequestTimeout            *int         `json:"request_timeout,omitempty" jsonschema:"description=Timeout in seconds for each LLM API request. Streaming responses are aborted only after this much inactivity between tokens\\, so slow but active streams are never killed; the wait for the first token gets at least five minutes for prompt prefill. 0 disables it\\, negative values are invalid.,default=60,example=120,example=300,example=0"`
	MaxBackgroundJobs         *int         `json:"max_background_jobs,omitempty" jsonschema:"description=How many background shell jobs may run at once in each session. Jobs that have finished never count against it. Across all sessions at most 500 run at once\\, or this many if it is higher. 0 or negative restores the default.,default=50,example=10,example=200"`
	MaxSubagentSteps          *int         `json:"max_subagent_steps,omitempty" jsonschema:"description=Maximum number of model steps a subagent may take in one turn before it must stop and report. 0 or negative restores the default.,default=350,example=100,example=300"`
	// PinentryIntegrated renders GPG passphrase/PIN prompts as a native
	// Crush dialog (loopback pinentry) instead of handing the terminal
	// over to an external pinentry program. No GPG or git configuration
	// is modified: the redirect only applies to processes Crush spawns.
	PinentryIntegrated   *bool                `json:"pinentry_integrated,omitempty" jsonschema:"description=Render GPG passphrase prompts as a native Crush dialog instead of an external pinentry program. Works with file-based keys and security keys and never modifies GPG or git configuration.,default=true"`
	PinentryCacheTimeout *int                 `json:"pinentry_cache_timeout,omitempty" jsonschema:"description=Seconds Crush keeps an entered GPG passphrase in memory so repeated signing operations do not re-prompt. 0 (the default) disables it; gpg-agent's own cache applies regardless.,default=0,example=300"`
	Prompts              PromptPaths          `json:"prompts,omitempty" jsonschema:"description=Files that replace Crush's built-in prompts\\, keyed by prompt name. A replacement is used verbatim\\, so anything the built-in template injected (skills\\, context files\\, LSP status) is lost unless the replacement asks for it too."`
	Experimental         *ExperimentalOptions `json:"experimental,omitempty" jsonschema:"description=Experimental features. They are unfinished and may change or be removed in any release."`
	Coreutils            CoreutilsMode        `json:"coreutils,omitempty" jsonschema:"description=How core utilities run in Crush shells.,enum=turtle,enum=system,enum=auto,enum=off,default=turtle"`
	CacheWarming         bool                 `json:"cache_warming,omitempty" jsonschema:"description=Keep the provider prompt cache warm while a tool runs for a long time by sending small background requests,default=false"`
	CacheWarmingInterval *int                 `json:"cache_warming_interval,omitempty" jsonschema:"description=Seconds a tool must run before each cache warming request. Keep it below the provider's cache lifetime.,default=240,example=240,example=3000"`
	SavePlans            *bool                `json:"save_plans,omitempty" jsonschema:"description=Save each finished plan from the plan agent as a Markdown file in .crush/plans,default=true"`
	CompactPrompt        *bool                `json:"compact_prompt,omitempty" jsonschema:"description=Use the compact coder system prompt\\, which keeps the core rules and drops the extended guidance to save context on every request. Models with a context window of 64K tokens or less also go without a few optional tools. Set to false for the full prompt.,default=true"`
	DefaultMode          DefaultMode          `json:"default_mode,omitempty" jsonschema:"description=Mode Crush starts in. auto has a safety classifier decide each command the cheaper rules leave open\\, asking a human only when unsure; yolo and sysadmin skip permission prompts (sysadmin also allows dangerous commands)\\, plan starts the planning agent. The -y and -yy flags\\, --sysadmin\\, and --normal take precedence over yolo and sysadmin. crush run ignores this setting.,enum=normal,enum=auto,enum=yolo,enum=sysadmin,enum=plan,default=normal"`
}

// DefaultMode is the mode Crush starts in.
type DefaultMode string

// Default mode values.
const (
	DefaultModeNormal DefaultMode = "normal"
	// DefaultModeAuto starts in auto mode: a safety classifier decides each
	// command the cheaper rules leave open, and a human is asked only when
	// the classifier is unsure.
	DefaultModeAuto     DefaultMode = "auto"
	DefaultModeYolo     DefaultMode = "yolo"
	DefaultModeSysadmin DefaultMode = "sysadmin"
	DefaultModePlan     DefaultMode = "plan"
)

// DefaultPermissionMode returns the permission mode the configured default
// mode starts in. Plan and normal both start with normal permissions.
func (o *Options) DefaultPermissionMode() permission.PermissionMode {
	if o == nil {
		return permission.PermissionModeNormal
	}
	switch o.DefaultMode {
	case DefaultModeAuto:
		return permission.PermissionModeAuto
	case DefaultModeYolo:
		return permission.PermissionModeYolo
	case DefaultModeSysadmin:
		return permission.PermissionModeSysadmin
	default:
		return permission.PermissionModeNormal
	}
}

// StartsInPlanMode reports whether Crush starts with the plan agent.
func (o *Options) StartsInPlanMode() bool {
	return o != nil && o.DefaultMode == DefaultModePlan
}

// CoreutilsMode is the shell package's coreutils mode, aliased so configs
// can hold it directly.
type CoreutilsMode = shell.CoreutilsMode

// Coreutils mode values.
const (
	CoreutilsTurtle = shell.CoreutilsTurtle
	CoreutilsSystem = shell.CoreutilsSystem
	CoreutilsAuto   = shell.CoreutilsAuto
	CoreutilsOff    = shell.CoreutilsOff
)

// DefaultCoreutils is the coreutils mode used when the configuration does
// not specify one.
const DefaultCoreutils = CoreutilsTurtle

// GetCoreutils returns the configured coreutils mode, or DefaultCoreutils
// when it is not set. Callers pass the result to the shell surfaces.
// SecretsRedacted reports whether secrets are hidden from the model, which
// they are unless redact_secrets is set to false.
func (o *Options) SecretsRedacted() bool {
	return o == nil || o.RedactSecrets == nil || *o.RedactSecrets
}

func (o *Options) GetCoreutils() CoreutilsMode {
	if o == nil || o.Coreutils == "" {
		return DefaultCoreutils
	}
	return o.Coreutils
}

// ExperimentalOptions holds unfinished features. Each mirrors an environment
// variable, which wins over the config value when set.
type ExperimentalOptions struct {
	ClientServer       *bool `json:"client_server,omitempty" jsonschema:"description=Run the agent in a background server that the TUI attaches to. Overridden by CRUSH_CLIENT_SERVER.,default=false"`
	ServerReadyTimeout *int  `json:"server_ready_timeout,omitempty" jsonschema:"description=Seconds a client waits for the server to become ready. Overridden by CRUSH_SERVER_READY_TIMEOUT.,example=30"`
	ServerIdleTimeout  *int  `json:"server_idle_timeout,omitempty" jsonschema:"description=Seconds the server stays alive after its last workspace closes. 0 shuts it down at once. Overridden by CRUSH_SERVER_IDLE_TIMEOUT.,default=60"`
	ServerDetachGrace  *int  `json:"server_detach_grace,omitempty" jsonschema:"description=Seconds a workspace survives after a client's connection drops. 0 tears it down at once. Overridden by CRUSH_SERVER_DETACH_GRACE.,default=10"`
}

// DefaultMaxBackgroundJobs is how many background shell jobs may run at once
// in each session when the user has not set max_background_jobs.
const DefaultMaxBackgroundJobs = 50

// DefaultMaxSubagentSteps is how many model steps a subagent may take in one
// turn when the user has not set max_subagent_steps. Over 90 days of local
// subagent sessions, about 5% passed 100 steps, 1.6% passed 150, and under 1%
// passed 200, so 350 leaves ample headroom for long tasks while still
// stopping a runaway subagent.
const DefaultMaxSubagentSteps = 350

// GetMaxBackgroundJobs returns the running-job ceiling, always positive.
func (o *Options) GetMaxBackgroundJobs() int {
	if o == nil || o.MaxBackgroundJobs == nil || *o.MaxBackgroundJobs <= 0 {
		return DefaultMaxBackgroundJobs
	}
	return *o.MaxBackgroundJobs
}

// GetMaxSubagentSteps returns the per-turn step ceiling for a subagent,
// always positive.
func (o *Options) GetMaxSubagentSteps() int {
	if o == nil || o.MaxSubagentSteps == nil || *o.MaxSubagentSteps <= 0 {
		return DefaultMaxSubagentSteps
	}
	return *o.MaxSubagentSteps
}

// GetAutoSummarizeThreshold returns the configured auto-summarize
// threshold in percent, or 0 when the built-in thresholds apply.
func (o *Options) GetAutoSummarizeThreshold() int {
	if o == nil || o.AutoSummarizeThreshold == nil {
		return 0
	}
	return *o.AutoSummarizeThreshold
}

// PromptPaths maps a built-in prompt name to a file that replaces it.
type PromptPaths map[string]string

// PromptNames are the built-in prompts that options.prompts can replace. The
// agent package owns the templates themselves and asserts it covers this list.
var PromptNames = []string{"coder", "task", "plan", "summary", "title", "initialize"}

// DefaultRequestTimeout bounds each LLM API request when the user has not
// configured a timeout. Slow or unreachable providers fail after it instead
// of blocking a session forever; streamed responses are only aborted after
// this much inactivity between tokens, and users running slow local models
// can raise or disable it via options.request_timeout.
const DefaultRequestTimeout = 2 * time.Minute

// GetRequestTimeout returns the per-request timeout for LLM API calls (a
// hard deadline for non-streaming requests and an idle timeout for
// streams, with a more generous budget for the first streamed token), or
// zero when disabled. The nil receiver and the unset field both mean
// DefaultRequestTimeout, so callers can ask without unwrapping either.
func (o *Options) GetRequestTimeout() time.Duration {
	if o == nil || o.RequestTimeout == nil {
		return DefaultRequestTimeout
	}
	if *o.RequestTimeout <= 0 {
		return 0
	}
	return time.Duration(*o.RequestTimeout) * time.Second
}

// GetPinentryIntegrated reports whether the integrated pinentry is
// enabled. Enabled by default; callers use it to decide whether to
// prompt in-app or let the external pinentry handle credentials.
func (o *Options) GetPinentryIntegrated() bool {
	if o == nil || o.PinentryIntegrated == nil {
		return true
	}
	return *o.PinentryIntegrated
}

// GetSavePlans reports whether finished plans are saved to disk. Enabled
// by default.
func (o *Options) GetSavePlans() bool {
	return o == nil || o.SavePlans == nil || *o.SavePlans
}

// UseCompactPrompt reports whether the coder prompt is the compact one: the
// core rules without the extended guidance. It is the default; setting
// compact_prompt to false restores the full prompt.
func (o *Options) UseCompactPrompt() bool {
	return o == nil || o.CompactPrompt == nil || *o.CompactPrompt
}

// GetPinentryCacheTimeout returns how long an entered GPG passphrase may
// stay in Crush's memory, or 0 when caching is disabled.
func (o *Options) GetPinentryCacheTimeout() time.Duration {
	if o == nil || o.PinentryCacheTimeout == nil {
		return 0
	}
	if *o.PinentryCacheTimeout <= 0 {
		return 0
	}
	return time.Duration(*o.PinentryCacheTimeout) * time.Second
}

// DefaultCacheWarmingInterval stays under Anthropic's five-minute prompt
// cache lifetime.
const DefaultCacheWarmingInterval = 4 * time.Minute

// GetCacheWarmingInterval returns how long a tool runs before each cache
// warming request, or zero when cache warming is off.
func (o *Options) GetCacheWarmingInterval() time.Duration {
	if o == nil || !o.CacheWarming {
		return 0
	}
	if o.CacheWarmingInterval == nil || *o.CacheWarmingInterval <= 0 {
		return DefaultCacheWarmingInterval
	}
	return time.Duration(*o.CacheWarmingInterval) * time.Second
}

type MCPs map[string]MCPConfig

type MCP struct {
	Name string    `json:"name"`
	MCP  MCPConfig `json:"mcp"`
}

func (m MCPs) Sorted() []MCP {
	sorted := make([]MCP, 0, len(m))
	for k, v := range m {
		sorted = append(sorted, MCP{
			Name: k,
			MCP:  v,
		})
	}
	slices.SortFunc(sorted, func(a, b MCP) int {
		return strings.Compare(a.Name, b.Name)
	})
	return sorted
}

type LSPs map[string]LSPConfig

type LSP struct {
	Name string    `json:"name"`
	LSP  LSPConfig `json:"lsp"`
}

func (l LSPs) Sorted() []LSP {
	sorted := make([]LSP, 0, len(l))
	for k, v := range l {
		sorted = append(sorted, LSP{
			Name: k,
			LSP:  v,
		})
	}
	slices.SortFunc(sorted, func(a, b LSP) int {
		return strings.Compare(a.Name, b.Name)
	})
	return sorted
}

// ResolvedEnv returns m.Env with every value expanded through the
// given resolver. The returned slice is of the form "KEY=value" sorted
// by key so callers get deterministic output; the receiver's Env map is
// not mutated. On the first resolution failure it returns nil and an
// error that identifies the offending key; the inner resolver error is
// already sanitized by ResolveValue and is wrapped with %w so
// errors.Is/As continues to work. Callers are expected to surface it
// (for MCP, via StateError on the status card) rather than silently
// spawn the server with an empty credential.
//
// The resolver choice matters: in server mode pass the shell resolver
// so $VAR / $(cmd) expand; in client mode pass IdentityResolver so the
// template is forwarded verbatim and expansion happens on the server.
func (m MCPConfig) ResolvedEnv(r VariableResolver) ([]string, error) {
	return resolveEnvs(m.Env, r)
}

// ResolvedArgs returns m.Args with every element expanded through the
// given resolver. A fresh slice is allocated; m.Args is never mutated.
// On the first resolution failure it returns nil and an error
// identifying the offending positional index; the inner resolver error
// is already sanitized by ResolveValue and is wrapped with %w so
// errors.Is/As continues to work.
//
// See ResolvedEnv for guidance on picking a resolver.
func (m MCPConfig) ResolvedArgs(r VariableResolver) ([]string, error) {
	if len(m.Args) == 0 {
		return nil, nil
	}
	out := make([]string, len(m.Args))
	for i, a := range m.Args {
		v, err := r.ResolveValue(a)
		if err != nil {
			return nil, fmt.Errorf("arg %d: %w", i, err)
		}
		out[i] = v
	}
	return out, nil
}

// ResolvedURL returns m.URL expanded through the given resolver. The
// receiver is not mutated. Errors from the resolver are already
// sanitized by ResolveValue and are wrapped with %w for errors.Is/As.
//
// URLs run through the same shell-expansion pipeline as the other
// fields, so a literal '$' (e.g. OData query strings containing
// $filter/$select) must be escaped as '\$' or '${DOLLAR:-$}' to avoid
// being interpreted as a variable reference. Same constraint already
// applies to command, args, env, and headers.
//
// See ResolvedEnv for guidance on picking a resolver.
func (m MCPConfig) ResolvedURL(r VariableResolver) (string, error) {
	if m.URL == "" {
		return "", nil
	}
	v, err := r.ResolveValue(m.URL)
	if err != nil {
		return "", fmt.Errorf("url: %w", err)
	}
	return v, nil
}

// knownSessionlessMCPs is the set of MCP endpoint URLs (normalized, no
// trailing slash) that are known not to maintain an MCP session — they
// never issue a Mcp-Session-Id and reject the SEP-2575
// "subscriptions/listen" stream. Add an entry when a server is confirmed to
// behave this way.
var knownSessionlessMCPs = map[string]struct{}{
	"https://api.github.com/mcp":        {},
	"https://api.githubcopilot.com/mcp": {},
}

// IsSessionless reports whether the server should be treated as sessionless.
// An explicit Sessionless value wins; when unset, the resolved URL is matched
// against knownSessionlessMCPs (trailing slash ignored). The URL is resolved
// through r so $VAR-expanded endpoints are detected too; on a resolution
// error the explicit value (or false) is used.
func (m MCPConfig) IsSessionless(r VariableResolver) bool {
	if m.Sessionless != nil {
		return *m.Sessionless
	}
	url, err := m.ResolvedURL(r)
	if err != nil {
		return false
	}
	_, ok := knownSessionlessMCPs[strings.TrimSuffix(url, "/")]
	return ok
}

// ResolvedHeaders returns m.Headers with every value expanded through
// the given resolver. A fresh map is allocated; m.Headers is never
// mutated. On the first resolution failure it returns nil and an error
// identifying the offending header name; the inner resolver error is
// already sanitized by ResolveValue and is wrapped with %w so
// errors.Is/As continues to work.
//
// A header whose value resolves to the empty string (unset bare $VAR
// under lenient nounset, $(echo), or literal "") is omitted from the
// returned map — sending "X-Auth:" with an empty value is rejected by
// some providers and the user's intent in "optional, env-gated
// header" is clearly "absent when the var isn't set."
//
// See ResolvedEnv for guidance on picking a resolver.
func (m MCPConfig) ResolvedHeaders(r VariableResolver) (map[string]string, error) {
	if len(m.Headers) == 0 {
		return map[string]string{}, nil
	}
	out := make(map[string]string, len(m.Headers))
	// Sort keys so failures are reported deterministically when more
	// than one header would fail.
	keys := make([]string, 0, len(m.Headers))
	for k := range m.Headers {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		v, err := r.ResolveValue(m.Headers[k])
		if err != nil {
			return nil, fmt.Errorf("header %s: %w", k, err)
		}
		if v == "" {
			continue
		}
		out[k] = v
	}
	return out, nil
}

// ResolvedArgs returns l.Args with every element expanded through the
// given resolver. A fresh slice is allocated; l.Args is never mutated.
// On the first resolution failure it returns nil and an error
// identifying the offending positional index; the inner resolver error
// is already sanitized by ResolveValue and is wrapped with %w so
// errors.Is/As continues to work.
//
// Empty resolved values are kept (a deliberate "empty positional arg"
// like --flag "" is sometimes valid), matching MCPConfig.ResolvedArgs.
//
// The resolver choice matters: in server mode pass the shell resolver
// so $VAR / $(cmd) expand; in client mode pass IdentityResolver so the
// template is forwarded verbatim.
func (l LSPConfig) ResolvedArgs(r VariableResolver) ([]string, error) {
	if len(l.Args) == 0 {
		return nil, nil
	}
	out := make([]string, len(l.Args))
	for i, a := range l.Args {
		v, err := r.ResolveValue(a)
		if err != nil {
			return nil, fmt.Errorf("arg %d: %w", i, err)
		}
		out[i] = v
	}
	return out, nil
}

// ResolvedEnv returns l.Env with every value expanded through the
// given resolver. A fresh map is allocated; l.Env is never mutated.
// On the first resolution failure it returns nil and an error that
// identifies the offending key; the inner resolver error is already
// sanitized by ResolveValue and is wrapped with %w so errors.Is/As
// continues to work.
//
// Empty resolved values are kept ("FOO=" is a legitimate request;
// opt out via ${VAR:+...}), matching MCPConfig.ResolvedEnv.
//
// Shape note: this returns map[string]string rather than the []string
// shape MCPConfig.ResolvedEnv uses because the consumer
// (powernap.ClientConfig.Environment in internal/lsp/client.go) takes
// a map directly — returning a []string here would only force a
// round-trip back to a map at the call site.
//
// See ResolvedArgs for guidance on picking a resolver.
func (l LSPConfig) ResolvedEnv(r VariableResolver) (map[string]string, error) {
	if len(l.Env) == 0 {
		return map[string]string{}, nil
	}
	out := make(map[string]string, len(l.Env))
	// Sort keys so failures are reported deterministically when more
	// than one value would fail.
	keys := make([]string, 0, len(l.Env))
	for k := range l.Env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		v, err := r.ResolveValue(l.Env[k])
		if err != nil {
			return nil, fmt.Errorf("env %q: %w", k, err)
		}
		out[k] = v
	}
	return out, nil
}

type Agent struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	// This is the id of the system prompt used by the agent
	Disabled bool `json:"disabled,omitempty"`

	Model SelectedModelType `json:"model" jsonschema:"required,description=The model type to use for this agent,enum=large,enum=small,default=large"`

	// The available tools for the agent
	//  if this is nil, all tools are available
	AllowedTools []string `json:"allowed_tools,omitempty"`

	// this tells us which MCPs are available for this agent
	//  if this is empty all mcps are available
	//  the string array is the list of tools from the AllowedMCP the agent has available
	//  if the string array is nil, all tools from the AllowedMCP are available
	AllowedMCP map[string][]string `json:"allowed_mcp,omitempty"`

	// Overrides the context paths for this agent
	ContextPaths []string `json:"context_paths,omitempty"`

	// ReadOnly marks a subagent of an agent that must not change anything.
	ReadOnly bool `json:"-"`
}

type Tools struct {
	Ls   ToolLs   `json:"ls,omitzero"`
	Grep ToolGrep `json:"grep,omitzero"`
	Glob ToolGlob `json:"glob,omitzero"`
}

type ToolLs struct {
	MaxDepth *int `json:"max_depth,omitempty" jsonschema:"description=Maximum depth for the ls tool,default=0,example=10"`
	MaxItems *int `json:"max_items,omitempty" jsonschema:"description=Maximum number of items to return for the ls tool,default=1000,example=100"`
}

// Limits returns the user-defined max-depth and max-items, or their defaults.
func (t ToolLs) Limits() (depth, items int) {
	return ptrValOr(t.MaxDepth, 0), ptrValOr(t.MaxItems, 0)
}

type ToolGrep struct {
	Timeout *time.Duration `json:"timeout,omitempty" jsonschema:"description=Timeout for the grep tool call,default=5s,example=10s"`
}

// GetTimeout returns the user-defined timeout or the default.
func (t ToolGrep) GetTimeout() time.Duration {
	return ptrValOr(t.Timeout, 5*time.Second)
}

type ToolGlob struct {
	Timeout *time.Duration `json:"timeout,omitempty" jsonschema:"description=Timeout for the glob tool call,default=30s,example=10s"`
}

// GetTimeout returns the user-defined timeout or the default.
func (t ToolGlob) GetTimeout() time.Duration {
	return ptrValOr(t.Timeout, 30*time.Second)
}

// HookConfig is a user-configured hook command. The hooks package owns
// the type because it owns the event list it is validated against.
type HookConfig = hooks.HookConfig

// CustomToolConfig declares an agent tool whose implementation is a shell
// command, which is how a plugin adds a tool without a Crush release. The
// command runs in the embedded shell with the call's JSON input on stdin.
type CustomToolConfig struct {
	// Description tells the model what the tool does and when to use it.
	Description string `json:"description" jsonschema:"required,description=What the tool does, shown to the model"`
	// Command is the shell source run on every call, unless the chosen
	// action has its own.
	Command string `json:"command,omitempty" jsonschema:"description=Shell command run when the agent calls the tool; declared parameters arrive as shell variables and the JSON input on stdin"`
	// Schema is a full JSON Schema object for the input. Mutually exclusive
	// with Params.
	Schema map[string]any `json:"schema,omitempty" jsonschema:"description=JSON Schema object describing the tool input"`
	// Params is shorthand for string parameters: name to description.
	Params map[string]string `json:"params,omitempty" jsonschema:"description=String parameters by name, mapped to their descriptions"`
	// Required lists the parameters the model must supply.
	Required []string `json:"required,omitempty" jsonschema:"description=Names of required parameters"`
	// Timeout in seconds. Default 60.
	Timeout int `json:"timeout,omitempty" jsonschema:"description=Timeout in seconds for one call,default=60"`
	// Env is extra environment for the command.
	Env map[string]string `json:"env,omitempty" jsonschema:"description=Extra environment variables for the command"`
	// Disabled hides the tool from every agent.
	Disabled bool `json:"disabled,omitempty" jsonschema:"description=Hide the tool from agents"`
	// SkipPermission runs calls without asking. Plugins are trusted code
	// already, so this grants nothing a plugin could not do at load.
	SkipPermission bool `json:"skip_permission,omitempty" jsonschema:"description=Run calls without a permission prompt"`
	// Title and Summary are templates for how a call is shown in the chat,
	// filled from its parameters. See CustomToolTemplate.
	Title   string `json:"title,omitempty" jsonschema:"description=Template for the name a call is shown with"`
	Summary string `json:"summary,omitempty" jsonschema:"description=Template for the one-line description a call is shown with"`
	// Actions splits one tool into named operations the model picks with
	// an "action" parameter. Params and Required on the tool are shared by
	// every action.
	Actions map[string]CustomToolAction `json:"actions,omitempty" jsonschema:"description=Named operations of the tool, chosen with the action parameter"`
	// Source is the script that declared the command, recorded at load.
	Source string `json:"source,omitempty" jsonschema:"-"`
}

// redacted returns a copy of t with its environment values replaced.
func (t CustomToolConfig) redacted() CustomToolConfig {
	t.Env = redactMap(t.Env)
	return t
}

// CustomToolAction is one operation of a custom tool with actions.
type CustomToolAction struct {
	// Description tells the model what the action does.
	Description string `json:"description" jsonschema:"required,description=What the action does, shown to the model"`
	// Command overrides the tool's command for this action.
	Command string `json:"command,omitempty" jsonschema:"description=Shell command for this action; defaults to the tool's command"`
	// Params are string parameters only this action uses.
	Params map[string]string `json:"params,omitempty" jsonschema:"description=String parameters of this action, mapped to their descriptions"`
	// Required lists the parameters this action needs.
	Required []string `json:"required,omitempty" jsonschema:"description=Parameters this action requires"`
	// SkipPermission runs this action without asking.
	SkipPermission bool `json:"skip_permission,omitempty" jsonschema:"description=Run this action without a permission prompt"`
	// Title and Summary override the tool's display templates.
	Title   string `json:"title,omitempty" jsonschema:"description=Template for the name a call is shown with"`
	Summary string `json:"summary,omitempty" jsonschema:"description=Template for the one-line description a call is shown with"`
}

// customToolTemplateFuncs are the helpers display templates may use on top
// of text/template's builtins (or, eq, if, ...).
var customToolTemplateFuncs = template.FuncMap{
	// plural renders "1 pull request" or "5 pull requests"; a count that is
	// not a number falls back to the given default.
	"plural": func(count any, fallback int, word string) string {
		n, err := strconv.Atoi(fmt.Sprint(count))
		if err != nil {
			n = fallback
		}
		if n == 1 {
			return "1 " + word
		}
		return fmt.Sprintf("%d %ss", n, word)
	},
	// truncate shortens text to n characters on one line, ending in an
	// ellipsis when it cut something, for previews like a comment body.
	"truncate": func(n int, text string) string {
		runes := []rune(strings.Join(strings.Fields(text), " "))
		if len(runes) <= n {
			return string(runes)
		}
		return strings.TrimSpace(string(runes[:max(n-1, 0)])) + "…"
	},
}

// CustomToolTemplate parses a Title or Summary. The template sees every
// declared parameter as a string, empty when the call left it out, e.g.
// `Last {{plural .limit 20 "pull request"}} ({{or .state "open"}})`.
func CustomToolTemplate(text string) (*template.Template, error) {
	return template.New("display").Funcs(customToolTemplateFuncs).Parse(text)
}

// TimeoutDuration returns the tool timeout, defaulting to 60s.
func (t CustomToolConfig) TimeoutDuration() time.Duration {
	if t.Timeout <= 0 {
		return 60 * time.Second
	}
	return time.Duration(t.Timeout) * time.Second
}

// enabledCustomToolNames returns the names of the custom tools not disabled,
// sorted so agent tool lists are stable.
func (c *Config) enabledCustomToolNames() []string {
	var names []string
	for name, t := range c.CustomTools {
		if !t.Disabled {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// Config holds the configuration for crush.
type Config struct {
	Schema string `json:"$schema,omitempty"`

	// We currently only support large/small as values here.
	Models map[SelectedModelType]SelectedModel `json:"models,omitempty" jsonschema:"description=Model configurations for different model types,example={\"large\":{\"model\":\"gpt-4o\",\"provider\":\"openai\"}}"`

	// Recently used models stored in the data directory config.
	RecentModels map[SelectedModelType][]SelectedModel `json:"recent_models,omitempty" jsonschema:"-"`

	// The providers that are configured
	Providers *csync.Map[string, ProviderConfig] `json:"providers,omitempty" jsonschema:"description=AI provider configurations"`

	MCP MCPs `json:"mcp,omitempty" jsonschema:"description=Model Context Protocol server configurations"`

	LSP LSPs `json:"lsp,omitempty" jsonschema:"description=Language Server Protocol configurations"`

	Options *Options `json:"options,omitempty" jsonschema:"description=General application options"`

	Permissions *Permissions `json:"permissions,omitempty" jsonschema:"description=Permission settings for tool usage"`

	Tools Tools `json:"tools,omitzero" jsonschema:"description=Tool configurations"`

	Hooks map[string][]HookConfig `json:"hooks,omitempty" jsonschema:"description=User-defined shell commands that fire on hook events (e.g. PreToolUse)"`

	// AutoMode tunes the classifier that decides requests while the
	// permission mode is auto. Starting in it is options.default_mode =
	// "auto"; this section only changes how it decides.
	AutoMode *AutoModeConfig `json:"auto_mode,omitempty" jsonschema:"description=Settings for the auto permission mode's classifier"`

	CustomTools map[string]CustomToolConfig `json:"custom_tools,omitempty" jsonschema:"description=Agent tools backed by shell commands, usually declared by plugins"`

	Widgets map[string]WidgetConfig `json:"widgets,omitempty" jsonschema:"description=Text drawn in the TUI by plugins\\, animated by frames or refreshed from a command"`

	Schedules map[string]ScheduleConfig `json:"schedules,omitempty" jsonschema:"description=Jobs run on an interval or a cron schedule while Crush is open"`

	PaletteCommands map[string]PaletteCommandConfig `json:"palette_commands,omitempty" jsonschema:"description=Command palette entries that run a shell command or send a prompt"`

	// Plugins has what the user set for the Lua plugins, by name.
	Plugins map[string]PluginConfig `json:"plugins,omitempty" jsonschema:"description=Settings of the Lua plugins by their names"`

	// Env is a map of environment variables set on startup.
	Env map[string]string `json:"env,omitempty" jsonschema:"description=Environment variables to set on startup"`

	// Routers are named classifier-driven model routers.
	Routers map[string]RouterConfig `json:"routers,omitempty" jsonschema:"description=Named model routers that use a classifier model to pick a model per prompt"`

	// ActiveRouter names the router used in place of the large model.
	ActiveRouter string `json:"active_router,omitempty" jsonschema:"description=Name of the router to use instead of the large model"`

	Agents map[string]Agent `json:"-"`

	// luaProviders are what the Lua plugins served when this was loaded.
	luaProviders []*lua.Provider
	// missing has the selected models that others in Models stand in for.
	missing map[SelectedModelType]SelectedModel
}

// RouterRoute is one destination of a router.
type RouterRoute struct {
	Name        string        `json:"name" jsonschema:"required,description=Route name the classifier answers with"`
	Description string        `json:"description" jsonschema:"required,description=When the classifier should pick this route"`
	Model       SelectedModel `json:"model" jsonschema:"required,description=Model used for prompts routed here"`
}

// RouterConfig configures a classifier-driven model router.
type RouterConfig struct {
	Classifier   SelectedModel `json:"classifier" jsonschema:"required,description=Model that classifies each prompt"`
	Routes       []RouterRoute `json:"routes" jsonschema:"required,minItems=1,description=Routes the classifier can choose from"`
	Default      string        `json:"default,omitempty" jsonschema:"description=Route used when classification fails; defaults to the first route"`
	Instructions string        `json:"instructions,omitempty" jsonschema:"description=Extra instructions appended to the classifier prompt"`
	Timeout      int           `json:"timeout,omitempty" jsonschema:"description=Classifier timeout in seconds,default=10"`
}

// DefaultRoute returns the default route, falling back to the first route.
func (r RouterConfig) DefaultRoute() RouterRoute {
	for _, route := range r.Routes {
		if route.Name == r.Default {
			return route
		}
	}
	if len(r.Routes) > 0 {
		return r.Routes[0]
	}
	return RouterRoute{}
}

// TimeoutDuration returns the classifier timeout, defaulting to 10s.
func (r RouterConfig) TimeoutDuration() time.Duration {
	if r.Timeout <= 0 {
		return 10 * time.Second
	}
	return time.Duration(r.Timeout) * time.Second
}

// ActiveRouterConfig returns the active router, if one is set and exists.
func (c *Config) ActiveRouterConfig() (string, RouterConfig, bool) {
	if c == nil || c.ActiveRouter == "" {
		return "", RouterConfig{}, false
	}
	r, ok := c.Routers[c.ActiveRouter]
	return c.ActiveRouter, r, ok
}

// cloneForWrite returns a copy of c that the store's typed field mutators
// may modify without racing readers of the currently published Config.
//
// Reads of a published Config take no lock beyond the pointer load, so a
// mutator must never write through the live pointer. Instead it clones,
// mutates the clone, and atomically swaps it in. The clone gives fresh
// copies of every field a typed mutator touches in place — Models,
// RecentModels, AutoMode (with its nested classifier), MCP, missing, and
// Options (with its nested TUI pointer). Providers is a *csync.Map
// (internally synchronized) and is shared by reference; the remaining fields
// are immutable after load from the mutators' standpoint and are likewise
// shared.
func (c *Config) cloneForWrite() *Config {
	nc := *c
	nc.Models = maps.Clone(c.Models)
	nc.RecentModels = maps.Clone(c.RecentModels)
	nc.MCP = maps.Clone(c.MCP)
	nc.Routers = maps.Clone(c.Routers)
	if c.AutoMode != nil {
		autoMode := *c.AutoMode
		if c.AutoMode.Classifier != nil {
			classifier := *c.AutoMode.Classifier
			autoMode.Classifier = &classifier
		}
		nc.AutoMode = &autoMode
	}
	nc.missing = maps.Clone(c.missing)
	if c.Options != nil {
		opts := *c.Options
		if c.Options.TUI != nil {
			tui := *c.Options.TUI
			opts.TUI = &tui
		}
		nc.Options = &opts
	}
	return &nc
}

// ensureTUI returns c.Options.TUI, allocating Options and TUI as needed so
// callers can assign TUI fields without nil checks.
func (c *Config) ensureTUI() *TUIOptions {
	if c.Options == nil {
		c.Options = &Options{}
	}
	if c.Options.TUI == nil {
		c.Options.TUI = &TUIOptions{}
	}
	return c.Options.TUI
}

// EnabledProviders returns the providers declared and not disabled. A
// provider that declares an OAuth flow but has not signed in yet still
// counts: its models belong in the picker, behind a sign-in prompt.
func (c *Config) EnabledProviders() []ProviderConfig {
	var enabled []ProviderConfig
	for p := range c.Providers.Seq() {
		if !p.Disable {
			enabled = append(enabled, p)
		}
	}
	return enabled
}

// UsableProviders returns the providers that can serve a request right now:
// enabled and holding a credential. A provider waiting on a sign-in is
// excluded, because there is nothing to authenticate with and some SDKs
// refuse to even construct a client for it, which would make every startup
// fail before the sign-in could run.
func (c *Config) UsableProviders() []ProviderConfig {
	var usable []ProviderConfig
	for p := range c.Providers.Seq() {
		if p.Disable || p.NeedsSignIn() {
			continue
		}
		usable = append(usable, p)
	}
	return usable
}

// NeedsSignIn reports whether the provider declares an OAuth flow and holds
// neither a token nor a key: it is configured, but signing in is the only
// path to serving a request.
func (c *ProviderConfig) NeedsSignIn() bool {
	return c != nil && c.UsesOAuth() && c.OAuthToken == nil && c.APIKey == ""
}

// HasUsableSelection reports whether the large model selection points at a
// provider that can serve a request. It is false while the selected
// provider waits on a sign-in, or when nothing is selected yet.
func (c *Config) HasUsableSelection() bool {
	large, ok := c.Models[SelectedModelTypeLarge]
	if !ok || large.Provider == "" {
		return false
	}
	pc, ok := c.Providers.Get(large.Provider)
	return ok && !pc.NeedsSignIn()
}

// IsConfigured  return true if at least one provider is configured
func (c *Config) IsConfigured() bool {
	return len(c.EnabledProviders()) > 0
}

func (c *Config) GetModel(provider, model string) *catwalk.Model {
	if providerConfig, ok := c.Providers.Get(provider); ok {
		for _, m := range providerConfig.Models {
			if m.ID == model {
				return &m
			}
		}
		for _, m := range providerConfig.ChatGPTModels {
			if m.ID == model {
				return &m
			}
		}
		for _, m := range providerConfig.GrokModels {
			if m.ID == model {
				return &m
			}
		}
	}
	return nil
}

// ValidateReasoningEffort checks that effort is a reasoning level the
// given provider/model supports. It returns an error listing the accepted
// levels when the model cannot use it.
func (c *Config) ValidateReasoningEffort(provider, modelID, effort string) error {
	model := c.GetModel(provider, modelID)
	if model == nil {
		return fmt.Errorf("model %q not found for provider %q", modelID, provider)
	}
	levels := model.ReasoningEffortLevels()
	if len(levels) == 0 {
		return fmt.Errorf("model %q does not support reasoning effort", modelID)
	}
	if slices.Contains(levels, effort) {
		return nil
	}
	return fmt.Errorf(
		"model %q does not support reasoning effort %q, accepted values: %s",
		modelID, effort, strings.Join(levels, ", "),
	)
}

// IsModelAvailable returns true if the provider is enabled and the model
// exists in its catalog. Unlike GetModel, it rejects disabled providers.
func (c *Config) IsModelAvailable(provider, model string) bool {
	providerConfig, ok := c.Providers.Get(provider)
	if !ok || providerConfig.Disable {
		return false
	}
	// A model is available in any of the provider's catalogs: the
	// API-key list, or the ChatGPT/Grok subscription list fetched on
	// login. Subscription models live outside Models, so checking only
	// there would reject a model that is selectable and usable.
	for _, m := range providerConfig.Models {
		if m.ID == model {
			return true
		}
	}
	for _, m := range providerConfig.ChatGPTModels {
		if m.ID == model {
			return true
		}
	}
	for _, m := range providerConfig.GrokModels {
		if m.ID == model {
			return true
		}
	}
	return false
}

// UsableModels returns the models the current credential can serve: a
// ChatGPT or Grok login only reaches its subscription's models.
func (p ProviderConfig) UsableModels() []catwalk.Model {
	if models, ok := p.SubscriptionModels(); ok {
		return models
	}
	return p.Models
}

// SubscriptionModels returns the models a ChatGPT or Grok login grants, and
// whether the provider is signed in with one at all.
func (p ProviderConfig) SubscriptionModels() ([]catwalk.Model, bool) {
	if p.OAuthToken == nil {
		return nil, false
	}
	switch catwalk.InferenceProvider(p.ID) {
	case catwalk.InferenceProviderOpenAI:
		return p.ChatGPTModels, true
	case catwalk.InferenceProviderXAI:
		return p.GrokModels, true
	}
	return nil, false
}

// MissingModel returns the model that was selected for a slot while another
// one stands in for it because no Lua plugin has added it yet. Whoever saves
// or announces the one in Models must not take it for the user's choice.
// Without plugins there is nothing to wait for, and the one in Models counts.
func (c *Config) MissingModel(modelType SelectedModelType) (SelectedModel, bool) {
	model, ok := c.missing[modelType]
	return model, ok
}

func (c *Config) GetProviderForModel(modelType SelectedModelType) *ProviderConfig {
	model, ok := c.Models[modelType]
	if !ok {
		return nil
	}
	if providerConfig, ok := c.Providers.Get(model.Provider); ok {
		return &providerConfig
	}
	return nil
}

func (c *Config) GetModelByType(modelType SelectedModelType) *catwalk.Model {
	model, ok := c.Models[modelType]
	if !ok {
		return nil
	}
	return c.GetModel(model.Provider, model.Model)
}

func (c *Config) LargeModel() *catwalk.Model {
	model, ok := c.Models[SelectedModelTypeLarge]
	if !ok {
		return nil
	}
	return c.GetModel(model.Provider, model.Model)
}

func (c *Config) SmallModel() *catwalk.Model {
	model, ok := c.Models[SelectedModelTypeSmall]
	if !ok {
		return nil
	}
	return c.GetModel(model.Provider, model.Model)
}

const maxRecentModelsPerType = 5

func allToolNames() []string {
	return []string{
		"agent",
		"agent_dispatch",
		"agent_send",
		"agent_status",
		"agent_stop",
		"bash",
		"crush_info",
		"job_output",
		"job_kill",
		"terminal",
		"edit",
		"lsp_diagnostics",
		"lsp_references",
		"lsp_restart",
		"lsp_symbols",
		"lsp_definition",
		"lsp_call_hierarchy",
		"lsp_rename",
		"lsp_replace_symbol",
		"fetch",
		"agentic_fetch",
		"glob",
		"grep",
		"ls",
		"question",
		"sourcegraph",
		"todos",
		"view",
		"write",
		"list_mcp_resources",
		"read_mcp_resource",
	}
}

// ToolNames returns the names of the built-in and the custom tools. An agent
// may be without some of them.
func (c *Config) ToolNames() []string {
	return append(allToolNames(), c.enabledCustomToolNames()...)
}

// optInToolNames are built-in tools left out unless enabled_tools names
// them. Real sessions call them rarely and they fail often, so most agents
// would pay for their descriptions on every request without using them.
var optInToolNames = []string{
	"lsp_call_hierarchy",
	"lsp_definition",
	"lsp_references",
	"lsp_rename",
	"lsp_replace_symbol",
	"lsp_restart",
	"lsp_symbols",
}

// OptInToolNames returns the built-in tools enabled_tools can turn on.
func OptInToolNames() []string { return slices.Clone(optInToolNames) }

// subagentToolNames are the tools that start or manage subagents.
var subagentToolNames = []string{"agent", "agent_dispatch", "agent_send", "agent_status", "agent_stop", "agentic_fetch"}

func resolveAllowedTools(allTools []string, disabledTools []string) []string {
	if disabledTools == nil {
		return allTools
	}
	// filter out disabled tools (exclude mode)
	return filterSlice(allTools, disabledTools, false)
}

func resolveReadOnlyTools(tools []string) []string {
	readOnlyTools := []string{"glob", "grep", "ls", "lsp_call_hierarchy", "lsp_definition", "lsp_symbols", "sourcegraph", "view"}
	// filter to only include tools that are in allowedtools (include mode)
	return filterSlice(tools, readOnlyTools, true)
}

func resolvePlanTools(tools []string) []string {
	// The read-only LSP lookups apply only when enabled_tools turns them on.
	// Both delegation styles are listed; the coordinator keeps whichever one
	// suits the run mode.
	planTools := []string{
		"agent",
		"agent_dispatch",
		"agent_send",
		"agent_status",
		"agent_stop",
		"glob",
		"grep",
		"ls",
		"lsp_call_hierarchy",
		"lsp_definition",
		"lsp_symbols",
		"question",
		"sourcegraph",
		"view",
	}
	return filterSlice(tools, planTools, true)
}

// resolveTaskTools returns the tools available to the task subagent: the
// read-only set plus bash, so it can run git diff, tests, and rg while
// reviewing. It still cannot edit or write files.
func resolveTaskTools(tools []string) []string {
	return filterSlice(tools, append(resolveReadOnlyTools(tools), "bash"), true)
}

func filterSlice(data []string, mask []string, include bool) []string {
	var filtered []string
	for _, s := range data {
		// if include is true, we include items that ARE in the mask
		// if include is false, we include items that are NOT in the mask
		if include == slices.Contains(mask, s) {
			filtered = append(filtered, s)
		}
	}
	return filtered
}

func (c *Config) SetupAgents() {
	disabled := slices.Clone(c.Options.DisabledTools)
	if c.Options.DisableSubagents {
		disabled = append(disabled, subagentToolNames...)
	}
	disabled = append(disabled, filterSlice(optInToolNames, c.Options.EnabledTools, false)...)
	// Custom tools join the coder's list only: the task and plan agents
	// filter to fixed read-only sets, so they never see them.
	allowedTools := resolveAllowedTools(c.ToolNames(), disabled)

	agents := map[string]Agent{
		AgentCoder: {
			ID:           AgentCoder,
			Name:         "Coder",
			Description:  "An agent that helps with executing coding tasks.",
			Model:        SelectedModelTypeLarge,
			ContextPaths: c.Options.ContextPaths,
			AllowedTools: allowedTools,
		},

		AgentTask: {
			ID:           AgentTask,
			Name:         "Task",
			Description:  "An agent that helps with searching for context and finding implementation details.",
			Model:        SelectedModelTypeLarge,
			ContextPaths: c.Options.ContextPaths,
			AllowedTools: resolveTaskTools(allowedTools),
			// NO MCPs or LSPs by default
			AllowedMCP: map[string][]string{},
		},

		AgentPlan: {
			ID:           AgentPlan,
			Name:         "Plan",
			Description:  "An agent that performs deep analysis and prepares implementation plans without modifying files.",
			Model:        SelectedModelTypeLarge,
			ContextPaths: c.Options.ContextPaths,
			AllowedTools: resolvePlanTools(allowedTools),
			// NO MCPs or LSPs by default
			AllowedMCP: map[string][]string{},
		},
	}
	c.Agents = agents
}

func (c *ProviderConfig) TestConnection(resolver VariableResolver) error {
	var (
		providerID = catwalk.InferenceProvider(c.ID)
		testURL    = ""
		headers    = make(map[string]string)
		apiKey, _  = resolver.ResolveValue(c.APIKey)
		baseURL, _ = resolver.ResolveValue(c.BaseURL)
		// Only rejections count as failures, for providers whose test
		// endpoint may not exist for a valid key.
		authOnly = providerID == catwalk.InferenceProviderZAI
		// Probe chat completions with an empty body when the models endpoint
		// answers 200, because some providers serve it without checking the
		// key. They reject a bad key with 401 before looking at the body.
		probeCompletions = false
	)
	baseURL = strings.TrimRight(baseURL, "/")

	switch providerID {
	case catwalk.InferenceProviderMiniMax, catwalk.InferenceProviderMiniMaxChina:
		// NOTE: MiniMax has no good endpoint we can use to validate the API key.
		return nil
	case catwalk.InferenceProviderBedrock, catwalk.InferenceProviderBedrockEurope:
		// NOTE: Bedrock has a `/foundation-models` endpoint that we could in
		// theory use, but apparently the authorization is region-specific,
		// so it's not so trivial.
		if strings.HasPrefix(apiKey, "ABSK") { // Bedrock API keys
			return nil
		}
		return errors.New("not a valid bedrock api key")
	case catwalk.InferenceProviderGemini:
		baseURL = cmp.Or(baseURL, "https://generativelanguage.googleapis.com")
		testURL = baseURL + "/v1beta/models?key=" + url.QueryEscape(apiKey)
	case catwalk.InferenceProviderAzure:
		// The endpoint may be the bare resource URL, where /models does not
		// exist, but Azure still rejects a bad key there.
		testURL = baseURL + "/models"
		headers["api-key"] = apiKey
		authOnly = true
	}

	if testURL == "" {
		// The models API endpoint is determined by the provider type, which
		// describes the API format the provider speaks.
		switch c.Type {
		case catwalk.TypeMessages:
			baseURL = cmp.Or(baseURL, "https://api.anthropic.com")
			testURL = baseURL + "/v1/models"
			headers["x-api-key"] = apiKey
			headers["anthropic-version"] = "2023-06-01"
		default:
			// Completions, responses, and custom provider types all expose
			// an OpenAI-style /models endpoint.
			baseURL = cmp.Or(baseURL, "https://api.openai.com/v1")
			if providerID == catwalk.InferenceProviderOpenRouter {
				testURL = baseURL + "/credits"
			} else {
				testURL = baseURL + "/models"
				probeCompletions = true
			}
			headers["Authorization"] = "Bearer " + apiKey
		}
	}

	status, err := c.testRequest(http.MethodGet, testURL, headers, "")
	if err != nil {
		return err
	}
	if status == http.StatusOK && probeCompletions {
		headers["Content-Type"] = "application/json"
		status, err = c.testRequest(http.MethodPost, baseURL+"/chat/completions", headers, "{}")
		if err != nil {
			return err
		}
		authOnly = true
	}

	rejected := status == http.StatusUnauthorized || status == http.StatusForbidden
	if rejected || (!authOnly && status != http.StatusOK) {
		return fmt.Errorf("failed to connect to provider %s: %s", c.ID, http.StatusText(status))
	}
	return nil
}

// testConnectionClient has its own transport, so nothing else that closes the shared default transport's idle connections can break a check mid-request.
var testConnectionClient = &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}

func (c *ProviderConfig) testRequest(method, testURL string, headers map[string]string, body string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, testURL, strings.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("failed to create request for provider %s: %w", c.ID, err)
	}
	for k, v := range c.ExtraHeaders {
		req.Header.Set(k, v)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := testConnectionClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("failed to reach provider %s: %w", c.ID, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

// resolveEnvs expands every value in envs through the given resolver
// and returns a fresh "KEY=value" slice sorted by key. The input map is
// not mutated. On the first resolution failure it returns nil and an
// error identifying the offending variable; the inner resolver error is
// already sanitized by ResolveValue and is wrapped with %w.
func resolveEnvs(envs map[string]string, r VariableResolver) ([]string, error) {
	if len(envs) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(envs))
	for k := range envs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	res := make([]string, 0, len(envs))
	for _, k := range keys {
		v, err := r.ResolveValue(envs[k])
		if err != nil {
			return nil, fmt.Errorf("env %s: %w", k, err)
		}
		res = append(res, fmt.Sprintf("%s=%s", k, v))
	}
	return res, nil
}

func ptrValOr[T any](t *T, el T) T {
	if t == nil {
		return el
	}
	return *t
}

// AutoModeClassifier picks the model that grades requests while the
// permission mode is auto.
type AutoModeClassifier struct {
	Provider string `json:"provider" jsonschema:"required,description=Provider the classifier model comes from"`
	Model    string `json:"model" jsonschema:"required,description=Classifier model id"`
}

// AutoModeConfig tunes how the auto permission mode decides. It has no
// enable flag: the permission mode is the switch, so a session is in auto
// mode exactly when its mode says so. Without a classifier model it runs
// rules-only, with anything ambiguous going to the prompt.
type AutoModeConfig struct {
	// Classifier selects the grading model, referencing a provider and
	// model already in this config. Falling back to the small model slot
	// and then the primary model keeps one model setting working for both.
	Classifier *AutoModeClassifier `json:"classifier,omitempty" jsonschema:"description=Classifier model selection"`
	// MaxTokens caps the classifier completion length. Reasoning models
	// need a generous budget. Default 1024.
	MaxTokens int `json:"max_tokens,omitempty" jsonschema:"description=Max completion tokens for the classifier,default=1024"`
	// TimeoutSeconds bounds each classification (both LLM stages).
	// Default 60.
	TimeoutSeconds int `json:"timeout_seconds,omitempty" jsonschema:"description=Per-evaluation timeout in seconds,default=60"`
	// FailOpen allows on classifier failure instead of escalating to the
	// prompt. Default false, because allowing on a crash is the direction
	// that surprises people.
	FailOpen bool `json:"fail_open,omitempty" jsonschema:"description=Allow on classifier failure instead of escalating,default=false"`
	// MaxConsecutiveDenials and MaxTotalDenials pause the classifier once
	// exceeded, so a runaway agent falls back to asking a human instead of
	// grinding through denials. Defaults 3 and 20.
	MaxConsecutiveDenials int `json:"max_consecutive_denials,omitempty" jsonschema:"description=Consecutive denials before auto mode pauses and asks,default=3"`
	MaxTotalDenials       int `json:"max_total_denials,omitempty" jsonschema:"description=Total denials before auto mode pauses and asks,default=20"`
	// Environment is prose describing trusted repos, domains, buckets and
	// services, injected into the classifier prompts.
	Environment []string `json:"environment,omitempty" jsonschema:"description=Prose describing the trusted environment, injected into classifier prompts"`
	// PromptStage1File and PromptStage2File replace the built-in classifier
	// prompts with template files. Placeholders: {{cwd}}, {{tool}},
	// {{params}}, {{environment}}, {{transcript}}.
	PromptStage1File string `json:"prompt_stage1_file,omitempty" jsonschema:"description=Optional stage 1 (fast filter) prompt template file"`
	PromptStage2File string `json:"prompt_stage2_file,omitempty" jsonschema:"description=Optional stage 2 (chain of thought) prompt template file"`
	// TranscriptMaxChars caps the conversation excerpt the classifier
	// sees. Default 24000.
	TranscriptMaxChars int `json:"transcript_max_chars,omitempty" jsonschema:"description=Max characters of transcript passed to the classifier,default=24000"`
}

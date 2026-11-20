package proto

import (
	"encoding/json"
	"errors"
)

// AgentEventType represents the type of agent event.
type AgentEventType string

const (
	AgentEventTypeError     AgentEventType = "error"
	AgentEventTypeResponse  AgentEventType = "response"
	AgentEventTypeSummarize AgentEventType = "summarize"
	AgentEventTypeRetrying  AgentEventType = "retrying"
)

// MarshalText implements the [encoding.TextMarshaler] interface.
func (t AgentEventType) MarshalText() ([]byte, error) {
	return []byte(t), nil
}

// UnmarshalText implements the [encoding.TextUnmarshaler] interface.
func (t *AgentEventType) UnmarshalText(text []byte) error {
	*t = AgentEventType(text)
	return nil
}

// AgentEvent represents an event emitted by the agent.
type AgentEvent struct {
	Type    AgentEventType `json:"type"`
	Message Message        `json:"message"`
	Error   error          `json:"error,omitempty"`

	// RunID echoes the caller-supplied AgentMessage.RunID for the run
	// that produced this event. It lets observers (notably
	// `crush run`) attribute an error event to a specific request
	// instead of to any in-flight run on the session. Empty when no
	// caller set one.
	RunID string `json:"run_id,omitempty"`

	// ProviderID identifies the provider that needs reauthentication.
	ProviderID string `json:"provider_id,omitempty"`

	// When summarizing.
	SessionID    string `json:"session_id,omitempty"`
	SessionTitle string `json:"session_title,omitempty"`
	Progress     string `json:"progress,omitempty"`
	Done         bool   `json:"done,omitempty"`

	// AWS SSO progress fields, carried for TypeAWSSSOAuth and
	// TypeAWSSSOAuthResult so the refresh dialog works in client/server
	// mode. The command runs on the server; these ferry its progress to
	// the client. AWSSOCommand is the refresh command being run; AWSSOURL
	// is the verification URL once it appears in the command output. The
	// result's failure text travels through Error, like TypeAgentError.
	AWSSOCommand string `json:"aws_sso_command,omitempty"`
	AWSSOURL     string `json:"aws_sso_url,omitempty"`
}

// MarshalJSON implements the [json.Marshaler] interface.
func (e AgentEvent) MarshalJSON() ([]byte, error) {
	type Alias AgentEvent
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
func (e *AgentEvent) UnmarshalJSON(data []byte) error {
	type Alias AgentEvent
	aux := &struct {
		Error string `json:"error,omitempty"`
		Alias
	}{
		Alias: Alias(*e),
	}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	*e = AgentEvent(aux.Alias)
	if aux.Error != "" {
		e.Error = errors.New(aux.Error)
	}
	return nil
}

// CredentialsRequired asks the owner of a managed provider credential to
// push a fresh one via PUT /v1/credentials/{provider}.
type CredentialsRequired struct {
	// Provider is the config provider ID (e.g. "anthropic", "hyper").
	Provider string `json:"provider"`
	// Reason is "expiring" or "unauthorized".
	Reason string `json:"reason"`
}

// CredentialPush is the body of PUT /v1/credentials/{provider}.
type CredentialPush struct {
	AccessToken string `json:"access_token"`
	// ExpiresAt is an optional RFC 3339 timestamp.
	ExpiresAt string `json:"expires_at,omitempty"`
	// Kind is "oauth" or "api-key". When empty it is inferred: oauth
	// when the provider is signed in by OAuth here, api-key otherwise.
	Kind string `json:"kind,omitempty"`
}

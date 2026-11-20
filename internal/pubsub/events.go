package pubsub

import (
	"context"
	"encoding/json"
)

const (
	CreatedEvent EventType = "created"
	UpdatedEvent EventType = "updated"
	DeletedEvent EventType = "deleted"
)

// PayloadType identifies the type of event payload for discriminated
// deserialization over JSON.
type PayloadType = string

const (
	PayloadTypeLSPEvent               PayloadType = "lsp_event"
	PayloadTypeMCPEvent               PayloadType = "mcp_event"
	PayloadTypePermissionRequest      PayloadType = "permission_request"
	PayloadTypePermissionNotification PayloadType = "permission_notification"
	PayloadTypeMessage                PayloadType = "message"
	PayloadTypeSession                PayloadType = "session"
	PayloadTypeFile                   PayloadType = "file"
	PayloadTypeAgentEvent             PayloadType = "agent_event"
	PayloadTypeConfigChanged          PayloadType = "config_changed"
	PayloadTypeSkillsEvent            PayloadType = "skills_event"
	PayloadTypeRunComplete            PayloadType = "run_complete"
	PayloadTypeUpdateAvailable        PayloadType = "update_available"
	PayloadTypeQuestionRequest        PayloadType = "question_batch_request"
	PayloadTypeQuestionNotification   PayloadType = "question_batch_notification"
	PayloadTypeHostTheme              PayloadType = "host_theme"
	PayloadTypeClientSession          PayloadType = "client_session"
	PayloadTypePinentryPromptRequest  PayloadType = "pinentry_prompt_request"
	PayloadTypePinentryNotification   PayloadType = "pinentry_prompt_notification"
	PayloadTypeSSHPromptRequest       PayloadType = "ssh_prompt_request"
	PayloadTypeSSHNotification        PayloadType = "ssh_prompt_notification"
	PayloadTypePermissionModeChanged  PayloadType = "permission_mode_changed"
	PayloadTypeToolProgress           PayloadType = "tool_progress"
	PayloadTypeShellProgress          PayloadType = "shell_progress"
	PayloadTypePromptQueueChanged     PayloadType = "prompt_queue_changed"
	PayloadTypeTerminalCall           PayloadType = "terminal_call"
	PayloadTypeHostCall               PayloadType = "host_call"
	// PayloadTypeTerminal announces a terminal the server runs for the
	// clients that only show terminals: opened, changed, or gone.
	PayloadTypeTerminal PayloadType = "terminal"
	// PayloadTypeResync tells a client resuming its event stream that the
	// events it missed cannot be replayed, so it must re-read its state.
	PayloadTypeResync PayloadType = "resync"
	// PayloadTypeCredentialsRequired asks the host that owns a managed
	// credential to supply it; other clients skip it.
	PayloadTypeCredentialsRequired PayloadType = "credentials_required"
)

// Payload wraps a discriminated JSON payload with a type tag.
type Payload struct {
	Type    PayloadType     `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// Subscriber can subscribe to events of type T.
type Subscriber[T any] interface {
	Subscribe(context.Context) <-chan Event[T]
}

type (
	// EventType identifies the type of event.
	EventType string

	// Event represents an event in the lifecycle of a resource.
	Event[T any] struct {
		Type    EventType `json:"type"`
		Payload T         `json:"payload"`
		// MustDeliver is set on events published via PublishMustDeliver.
		// It is only meaningful to re-publishers, such as the app fan-in,
		// that must keep the same delivery semantics.
		MustDeliver bool `json:"-"`
	}

	// Publisher can publish events of type T.
	//
	// Publish is best-effort and lossy under back-pressure;
	// PublishMustDeliver applies the bounded-blocking semantics used
	// for terminal events that must reach subscribers (finish, tool
	// result, error, cancel, RunComplete). See [Broker.Publish] and
	// [Broker.PublishMustDeliver].
	Publisher[T any] interface {
		Publish(EventType, T)
		PublishMustDeliver(context.Context, EventType, T)
	}
)

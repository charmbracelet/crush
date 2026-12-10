package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"os/exec"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
)

type (
	sessionIDContextKey string
	messageIDContextKey string
	supportsImagesKey   string
	modelNameKey        string
	channelContextKey   string
	runModelKey         string
)

const (
	// SessionIDContextKey is the key for the session ID in the context.
	SessionIDContextKey sessionIDContextKey = "session_id"
	// MessageIDContextKey is the key for the message ID in the context.
	MessageIDContextKey messageIDContextKey = "message_id"
	// SupportsImagesContextKey is the key for the model's image support capability.
	SupportsImagesContextKey supportsImagesKey = "supports_images"
	// ModelNameContextKey is the key for the model name in the context.
	ModelNameContextKey modelNameKey = "model_name"
	// ChannelContextKey is the key for the channel that originated the turn.
	ChannelContextKey channelContextKey = "channel"
	// RunModelContextKey is the key for the current call's model selection.
	RunModelContextKey runModelKey = "run_model"
)

// getContextValue is a generic helper that retrieves a typed value from context.
// If the value is not found or has the wrong type, it returns the default value.
func getContextValue[T any](ctx context.Context, key any, defaultValue T) T {
	value := ctx.Value(key)
	if value == nil {
		return defaultValue
	}
	if typedValue, ok := value.(T); ok {
		return typedValue
	}
	return defaultValue
}

// GetSessionFromContext retrieves the session ID from the context.
func GetSessionFromContext(ctx context.Context) string {
	return getContextValue(ctx, SessionIDContextKey, "")
}

// GetChannelFromContext retrieves the channel that originated the current turn.
func GetChannelFromContext(ctx context.Context) string {
	return getContextValue(ctx, ChannelContextKey, "")
}

// GetMessageFromContext retrieves the message ID from the context.
func GetMessageFromContext(ctx context.Context) string {
	return getContextValue(ctx, MessageIDContextKey, "")
}

// GetSupportsImagesFromContext retrieves whether the model supports images from the context.
func GetSupportsImagesFromContext(ctx context.Context) bool {
	return getContextValue(ctx, SupportsImagesContextKey, false)
}

// GetModelNameFromContext retrieves the model name from the context.
func GetModelNameFromContext(ctx context.Context) string {
	return getContextValue(ctx, ModelNameContextKey, "")
}

// GetRunModelFromContext retrieves the current call's model selection,
// zero when the call set none.
func GetRunModelFromContext(ctx context.Context) config.SelectedModel {
	return getContextValue(ctx, RunModelContextKey, config.SelectedModel{})
}

// UnsupportedMediaResponse tells the model it cannot receive a tool's media.
func UnsupportedMediaResponse(modelName string) fantasy.ToolResponse {
	return fantasy.NewTextErrorResponse(fmt.Sprintf("This model (%s) does not support image data.", modelName))
}

// NewPermissionDeniedResponse returns a tool response indicating the user
// denied permission, with StopTurn set so the agent loop does not retry.
func NewPermissionDeniedResponse(metadata ...any) fantasy.ToolResponse {
	resp := fantasy.NewTextErrorResponse("User denied permission")
	resp.StopTurn = true
	if len(metadata) > 0 {
		resp = fantasy.WithResponseMetadata(resp, metadata[0])
	}
	return withToolOutcome(resp, message.ToolResultOutcomeDenied)
}

// withToolOutcome records presentation semantics alongside ordinary tool
// metadata without overwriting fields the tool already set.
func withToolOutcome(resp fantasy.ToolResponse, outcome message.ToolResultOutcome) fantasy.ToolResponse {
	fields := map[string]json.RawMessage{}
	if resp.Metadata != "" {
		_ = json.Unmarshal([]byte(resp.Metadata), &fields)
	}
	encodedOutcome, _ := json.Marshal(outcome)
	fields["outcome"] = encodedOutcome
	encoded, _ := json.Marshal(fields)
	resp.Metadata = string(encoded)
	return resp
}

// PermissionDeniedResponse describes a request that was not granted. When
// policy refused it, the reason is what the model needs: without it the
// model retries the same call in a new shape. A refusal the classifier
// explained leaves the turn running so the model can pick another approach,
// while a human denial still halts.
func PermissionDeniedResponse(perms permission.Service, toolCallID string, metadata ...any) fantasy.ToolResponse {
	reason := ""
	if perms != nil {
		reason = perms.DenialReason(toolCallID)
	}
	if reason == "" {
		return NewPermissionDeniedResponse(metadata...)
	}
	resp := fantasy.NewTextErrorResponse("Permission denied: " + reason)
	if len(metadata) > 0 {
		resp = fantasy.WithResponseMetadata(resp, metadata[0])
	}
	return withToolOutcome(resp, message.ToolResultOutcomeDenied)
}

// ghAvailable indicates whether the `gh` CLI is available on PATH.
var ghAvailable = func() bool {
	if testing.Testing() {
		return false
	}
	_, err := exec.LookPath("gh")
	return err == nil
}()

// toolDescriptionData is the common data structure for tool description templates.
type toolDescriptionData struct {
	GhAvailable bool
}

// renderToolDescription renders a tool description template with the given data.
func renderToolDescription(tmpl *template.Template) string {
	data := toolDescriptionData{
		GhAvailable: ghAvailable,
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, data); err != nil {
		panic("failed to execute tool description template: " + err.Error())
	}
	return out.String()
}

// renderTemplate renders a Go template with the given data.
func renderTemplate(tmpl *template.Template, data any) string {
	var out bytes.Buffer
	if err := tmpl.Execute(&out, data); err != nil {
		panic("failed to execute tool description template: " + err.Error())
	}
	return out.String()
}

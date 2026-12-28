package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"text/template"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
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

// NewTool builds a v2 agent tool from a typed function that also sees the
// model's tool call (its ID and raw input), which it reads from the context
// v2 injects. It delegates to fantasyagent.NewTool, so T's schema and strict
// nested decoding (missing required members, unknown members, nulls) come
// from v2 rather than a Crush-local copy. The one leniency is a null for an
// optional member, at any depth, which means the member was left out.
func NewTool[T any](name, desc string, fn func(ctx context.Context, params T, call fantasy.ToolCall) (fantasyagent.Result, error)) fantasyagent.Tool {
	return newTool(name, desc, false, fn)
}

// NewParallelTool is NewTool for a tool safe to run alongside other calls.
func NewParallelTool[T any](name, desc string, fn func(ctx context.Context, params T, call fantasy.ToolCall) (fantasyagent.Result, error)) fantasyagent.Tool {
	return newTool(name, desc, true, fn)
}

func newTool[T any](name, desc string, parallel bool, fn func(ctx context.Context, params T, call fantasy.ToolCall) (fantasyagent.Result, error)) fantasyagent.Tool {
	tool := fantasyagent.NewTool[T, fantasyagent.Result](name, desc, func(ctx context.Context, params T) (fantasyagent.Result, error) {
		call, _ := fantasyagent.CallFromContext(ctx)
		return fn(ctx, params, call)
	})
	tool.Parallel = parallel
	return tool.With(dropOptionalNulls(tool.Schema))
}

// dropOptionalNulls removes the nulls a call sends for members schema
// declares but does not require, which many models do instead of omitting
// them and v2's strict decoding rejects. It follows properties and items.
// Nulls for required members stay, to be rejected.
func dropOptionalNulls(schema jsontext.Value) fantasyagent.Middleware {
	var doc map[string]any
	if err := json.Unmarshal(schema, &doc); err != nil {
		panic("failed to read tool schema: " + err.Error())
	}

	return func(next fantasyagent.RunFunc) fantasyagent.RunFunc {
		return func(ctx context.Context, call fantasy.ToolCall) (fantasyagent.Result, error) {
			call.Input = withoutOptionalNulls(call.Input, doc)
			return next(ctx, call)
		}
	}
}

// withoutOptionalNulls returns value without the nulls of the members schema
// leaves optional. A value with none comes back untouched.
func withoutOptionalNulls(value jsontext.Value, schema map[string]any) jsontext.Value {
	switch value.Kind() {
	case '{':
		properties, _ := schema["properties"].(map[string]any)
		required, _ := schema["required"].([]any)
		if len(properties) == 0 {
			return value
		}
		return editObject(value, func(members map[string]jsontext.Value) bool {
			changed := false
			for name, member := range members {
				property, declared := properties[name]
				if !declared {
					continue
				}
				if member.Kind() == 'n' {
					if !slices.Contains(required, any(name)) {
						delete(members, name)
						changed = true
					}
					continue
				}
				sub, _ := property.(map[string]any)
				if out := withoutOptionalNulls(member, sub); !bytes.Equal(out, member) {
					members[name] = out
					changed = true
				}
			}
			return changed
		})
	case '[':
		itemSchema, ok := schema["items"].(map[string]any)
		var items []jsontext.Value
		if !ok || jsonv2.Unmarshal(value, &items) != nil {
			return value
		}
		changed := false
		for i, item := range items {
			if out := withoutOptionalNulls(item, itemSchema); !bytes.Equal(out, item) {
				items[i] = out
				changed = true
			}
		}
		if !changed {
			return value
		}
		out, err := jsonv2.Marshal(items)
		if err != nil {
			return value
		}
		return out
	}
	return value
}

// editObject applies edit to the members of the JSON object in input and
// returns the result. Input comes back untouched when it is not a valid
// object or edit reports no change, leaving its errors to the decoder.
func editObject(input jsontext.Value, edit func(map[string]jsontext.Value) bool) jsontext.Value {
	var members map[string]jsontext.Value
	if err := jsonv2.Unmarshal(input, &members); err != nil || !edit(members) {
		return input
	}
	out, err := jsonv2.Marshal(members, jsonv2.Deterministic(true))
	if err != nil {
		return input
	}
	return out
}

// TextResult returns a result holding s as its text.
func TextResult(s string) fantasyagent.Result {
	return fantasyagent.Text(s)
}

// ErrorResult returns an error result: the error marks the tool result as
// an error and its message is what the model sees. Optional metadata is
// kept alongside it for the app.
func ErrorResult(s string, metadata ...any) (fantasyagent.Result, error) {
	res := fantasyagent.Text(s)
	if len(metadata) > 0 {
		res = WithMetadata(res, metadata[0])
	}
	return res, errors.New(s)
}

// MediaResult returns a result holding media (an image, audio, ...) as a
// file part.
func MediaResult(mediaType string, data []byte) fantasyagent.Result {
	return fantasyagent.Result{Parts: []fantasy.Part{fantasy.FilePart(mediaType, data)}}
}

// WithMetadata attaches metadata to res for the app, encoded as JSON like
// the metadata crush stores with a tool result. It never reaches the model.
func WithMetadata(res fantasyagent.Result, metadata any) fantasyagent.Result {
	if metadata == nil {
		return res
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return res
	}
	res.Meta = string(encoded)
	return res
}

// objectSchema builds a JSON Schema object from properties and required
// member names, for tools whose schema comes from config or an MCP server
// rather than a Go type. It normalizes a copy of the properties into the
// shapes every provider accepts.
func objectSchema(properties map[string]any, required []string) jsontext.Value {
	if properties == nil {
		properties = map[string]any{}
	}
	if required == nil {
		required = []string{}
	}
	raw, err := json.Marshal(map[string]any{
		"type":       "object",
		"properties": properties,
		"required":   required,
	})
	if err != nil {
		panic("failed to marshal tool schema: " + err.Error())
	}
	// Decoding what was just encoded gives a deep copy made only of maps and
	// []any, whatever the source used. UseNumber keeps large bounds exact.
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		panic("failed to decode tool schema: " + err.Error())
	}
	normalizeSchema(doc)
	raw, err = json.Marshal(doc)
	if err != nil {
		panic("failed to marshal tool schema: " + err.Error())
	}
	return jsontext.Value(raw)
}

// normalizeSchema rewrites node in place for providers, OpenAI among them,
// that reject some valid JSON Schema: a list of types becomes anyOf, and an
// array without items gets "items": {}.
func normalizeSchema(node map[string]any) {
	for _, child := range node {
		switch v := child.(type) {
		case map[string]any:
			normalizeSchema(v)
		case []any:
			for _, item := range v {
				if m, ok := item.(map[string]any); ok {
					normalizeSchema(m)
				}
			}
		}
	}

	types, ok := node["type"].([]any)
	if !ok {
		if _, has := node["items"]; node["type"] == "array" && !has {
			node["items"] = map[string]any{}
		}
		return
	}
	anyOf := make([]any, 0, len(types))
	for _, t := range types {
		variant := map[string]any{"type": t}
		if t == "array" {
			variant["items"] = map[string]any{}
		}
		anyOf = append(anyOf, variant)
	}
	delete(node, "type")
	node["anyOf"] = anyOf
}

// ResultText returns the text parts of res joined.
func ResultText(res fantasyagent.Result) string {
	var b strings.Builder
	for _, part := range res.Parts {
		if part.Kind == fantasy.PartText {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

// UnsupportedMediaResponse tells the model it cannot receive a tool's media.
func UnsupportedMediaResponse(modelName string) (fantasyagent.Result, error) {
	return ErrorResult(fmt.Sprintf("This model (%s) does not support image data.", modelName))
}

// permissionDeniedError is the error behind a denied permission result. It
// reads as "User denied permission" to the model, and matches ErrDenied and
// ErrHalt so the agent loop ends the turn instead of retrying.
type permissionDeniedError struct{}

func (permissionDeniedError) Error() string { return "User denied permission" }

func (permissionDeniedError) Is(target error) bool {
	return target == fantasyagent.ErrDenied || target == fantasyagent.ErrHalt
}

// NewPermissionDeniedResponse returns an error result indicating the user
// denied permission. The error ends the turn so the agent loop does not
// retry.
func NewPermissionDeniedResponse(metadata ...any) (fantasyagent.Result, error) {
	res := fantasyagent.Text("User denied permission")
	if len(metadata) > 0 {
		res = WithMetadata(res, metadata[0])
	}
	res = withToolOutcome(res, message.ToolResultOutcomeDenied)
	return res, permissionDeniedError{}
}

// withToolOutcome records presentation semantics alongside ordinary tool
// metadata without overwriting fields the tool already set.
func withToolOutcome(res fantasyagent.Result, outcome message.ToolResultOutcome) fantasyagent.Result {
	fields := map[string]json.RawMessage{}
	switch meta := res.Meta.(type) {
	case string:
		if meta != "" {
			_ = json.Unmarshal([]byte(meta), &fields)
		}
	case nil:
	default:
		if raw, err := json.Marshal(meta); err == nil {
			_ = json.Unmarshal(raw, &fields)
		}
	}
	encodedOutcome, _ := json.Marshal(outcome)
	fields["outcome"] = encodedOutcome
	encoded, _ := json.Marshal(fields)
	res.Meta = string(encoded)
	return res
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

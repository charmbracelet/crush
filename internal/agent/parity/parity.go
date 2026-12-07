// Package parity provides build-tag-agnostic helpers for comparing the
// stream output of the SDK providers against the lite providers.
//
// The harness is split across build tags: capture tests run in the default
// build (where the SDK providers exist) and compare tests run under
// -tags liteprovider. Both share the canonicalization and golden helpers
// here, so neither build imports the other's providers.
package parity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"charm.land/fantasy"
)

// ErrorInfo is a deterministic view of a stream part error.
type ErrorInfo struct {
	Message   string `json:"message"`
	Title     string `json:"title,omitempty"`
	ErrorType string `json:"error_type,omitempty"`
	Status    int    `json:"status,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Transient bool   `json:"transient,omitempty"`
	Auth      bool   `json:"auth,omitempty"`
	Retryable bool   `json:"retryable,omitempty"`
}

// Warning is a deterministic view of a fantasy.CallWarning.
type Warning struct {
	Type            fantasy.CallWarningType `json:"type"`
	Setting         string                  `json:"setting,omitempty"`
	Details         string                  `json:"details,omitempty"`
	Message         string                  `json:"message,omitempty"`
	RawFinishReason string                  `json:"raw_finish_reason,omitempty"`
	Tool            json.RawMessage         `json:"tool,omitempty"`
}

// Part is a deterministic, serializable view of a fantasy.StreamPart.
// Volatile fields such as ReceivedAt are intentionally omitted.
type Part struct {
	Type             fantasy.StreamPartType `json:"type"`
	ID               string                 `json:"id,omitempty"`
	ToolCallName     string                 `json:"tool_call_name,omitempty"`
	ToolCallInput    string                 `json:"tool_call_input,omitempty"`
	Delta            string                 `json:"delta,omitempty"`
	ProviderExecuted bool                   `json:"provider_executed,omitempty"`
	Usage            fantasy.Usage          `json:"usage,omitzero"`
	FinishReason     fantasy.FinishReason   `json:"finish_reason,omitempty"`
	Error            *ErrorInfo             `json:"error,omitempty"`
	Warnings         []Warning              `json:"warnings,omitempty"`
	SourceType       fantasy.SourceType     `json:"source_type,omitempty"`
	URL              string                 `json:"url,omitempty"`
	Title            string                 `json:"title,omitempty"`
	ProviderMetadata json.RawMessage        `json:"provider_metadata,omitempty"`
}

// GeneratedContent is a deterministic, serializable view of a
// fantasy.Content in a non-streaming fantasy.Response.
type GeneratedContent struct {
	Type             fantasy.ContentType `json:"type"`
	Text             string              `json:"text,omitempty"`
	ToolCallID       string              `json:"tool_call_id,omitempty"`
	ToolName         string              `json:"tool_name,omitempty"`
	Input            string              `json:"input,omitempty"`
	ProviderExecuted bool                `json:"provider_executed,omitempty"`
	Invalid          bool                `json:"invalid,omitempty"`
	SourceType       fantasy.SourceType  `json:"source_type,omitempty"`
	ID               string              `json:"id,omitempty"`
	URL              string              `json:"url,omitempty"`
	Title            string              `json:"title,omitempty"`
	MediaType        string              `json:"media_type,omitempty"`
	Filename         string              `json:"filename,omitempty"`
	Data             []byte              `json:"data,omitempty"`
	ProviderMetadata json.RawMessage     `json:"provider_metadata,omitempty"`
}

// GeneratedResponse is a deterministic, serializable view of a
// fantasy.Response. It omits nothing volatile because a response has no
// timestamp; provider metadata is canonicalized like stream parts.
type GeneratedResponse struct {
	Content          []GeneratedContent   `json:"content"`
	FinishReason     fantasy.FinishReason `json:"finish_reason"`
	Usage            fantasy.Usage        `json:"usage"`
	Warnings         []Warning            `json:"warnings,omitempty"`
	ProviderMetadata json.RawMessage      `json:"provider_metadata,omitempty"`
}

// GeneratedObjectResponse is a deterministic, serializable view of a
// fantasy.ObjectResponse. Object is kept as canonical JSON so decoded maps with
// the same keys compare equal regardless of struct type.
type GeneratedObjectResponse struct {
	Object           json.RawMessage      `json:"object,omitempty"`
	RawText          string               `json:"raw_text,omitempty"`
	Usage            fantasy.Usage        `json:"usage"`
	FinishReason     fantasy.FinishReason `json:"finish_reason"`
	Warnings         []Warning            `json:"warnings,omitempty"`
	ProviderMetadata json.RawMessage      `json:"provider_metadata,omitempty"`
}

// ObjectPart is a deterministic, serializable view of a
// fantasy.ObjectStreamPart.
type ObjectPart struct {
	Type             fantasy.ObjectStreamPartType `json:"type"`
	Object           json.RawMessage              `json:"object,omitempty"`
	Delta            string                       `json:"delta,omitempty"`
	Error            *ErrorInfo                   `json:"error,omitempty"`
	Usage            fantasy.Usage                `json:"usage,omitzero"`
	FinishReason     fantasy.FinishReason         `json:"finish_reason,omitempty"`
	Warnings         []Warning                    `json:"warnings,omitempty"`
	ProviderMetadata json.RawMessage              `json:"provider_metadata,omitempty"`
}

// StreamPartFields lists every fantasy.StreamPart field. Tests assert it
// matches the struct so a newly added field cannot be silently dropped from
// the golden comparison.
func StreamPartFields() []string {
	return []string{
		"ReceivedAt", // Volatile; intentionally ignored.
		"Type",
		"ID",
		"ToolCallName",
		"ToolCallInput",
		"Delta",
		"ProviderExecuted",
		"Usage",
		"FinishReason",
		"Error",
		"Warnings",
		"SourceType",
		"URL",
		"Title",
		"ProviderMetadata",
	}
}

// ResponseFields lists every fantasy.Response field. Tests assert it matches
// the struct so a newly added field cannot be silently dropped from the
// non-streaming golden comparison.
func ResponseFields() []string {
	return []string{
		"Content",
		"FinishReason",
		"Usage",
		"Warnings",
		"ProviderMetadata",
	}
}

// Canonical converts stream parts into their deterministic form.
func Canonical(parts []fantasy.StreamPart) []Part {
	out := make([]Part, len(parts))
	for i, part := range parts {
		out[i] = canonicalPart(part)
	}
	return out
}

func canonicalPart(part fantasy.StreamPart) Part {
	out := Part{
		Type:             part.Type,
		ID:               part.ID,
		ToolCallName:     part.ToolCallName,
		ToolCallInput:    part.ToolCallInput,
		Delta:            part.Delta,
		ProviderExecuted: part.ProviderExecuted,
		Usage:            part.Usage,
		FinishReason:     part.FinishReason,
		SourceType:       part.SourceType,
		URL:              part.URL,
		Title:            part.Title,
	}

	if part.Error != nil {
		out.Error = canonicalError(part.Error)
	}
	if len(part.Warnings) > 0 {
		out.Warnings = make([]Warning, len(part.Warnings))
		for i, warning := range part.Warnings {
			out.Warnings[i] = canonicalWarning(warning)
		}
	}
	if len(part.ProviderMetadata) > 0 {
		out.ProviderMetadata = canonicalJSON(part.ProviderMetadata)
	}

	return out
}

func canonicalError(err error) *ErrorInfo {
	info := &ErrorInfo{Message: err.Error()}
	var providerErr *fantasy.ProviderError
	if errors.As(err, &providerErr) {
		info.Message = canonicalProviderMessage(providerErr)
		info.Title = providerErr.Title
		info.ErrorType = providerErr.ErrorType
		info.Status = canonicalProviderStatus(providerErr)
		info.RequestID = canonicalRequestID(providerErr.ResponseHeaders)
		info.Transient = providerErr.TransientError
		info.Auth = providerErr.AuthError
		info.Retryable = providerErr.IsRetryable()
		return info
	}
	var appErr *fantasy.Error
	if errors.As(err, &appErr) {
		info.Message = appErr.Message
		info.Title = appErr.Title
	}
	return info
}

// CanonicalError returns the deterministic view of an error. It is exported so
// HTTP error-body parity tests can compare a Generate error directly.
func CanonicalError(err error) *ErrorInfo {
	return canonicalError(err)
}

// canonicalProviderMessage returns the payload's message when the error
// message wraps a JSON error envelope. The Anthropic SDK formats an HTTP error
// as `POST "url": 400 Bad Request {body}`, which embeds a run-dependent
// address; the OpenAI SDK already parses the body but may carry the raw bytes
// for a non-JSON response.
func canonicalProviderMessage(err *fantasy.ProviderError) string {
	if start := strings.IndexByte(err.Message, '{'); start >= 0 {
		if message, ok := jsonErrorEnvelopeMessage(err.Message[start:]); ok {
			return message
		}
	}
	if err.StatusCode < http.StatusBadRequest {
		return err.Message
	}

	// Strip an SDK HTTP envelope of the form
	// `METHOD "url": CODE STATUS_TEXT`, then any request markers that the
	// Anthropic SDK inserts, leaving the raw body.
	marker := fmt.Sprintf(": %d %s", err.StatusCode, http.StatusText(err.StatusCode))
	index := strings.Index(err.Message, marker)
	if index < 0 {
		return err.Message
	}
	return trimRequestMarkers(strings.TrimSpace(err.Message[index+len(marker):]))
}

func jsonErrorEnvelopeMessage(payload string) (string, bool) {
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.NewDecoder(strings.NewReader(payload)).Decode(&envelope); err != nil {
		return "", false
	}
	if len(envelope.Error) == 0 {
		return "", false
	}
	var message string
	if err := json.Unmarshal(envelope.Error, &message); err == nil {
		return message, true
	}
	var body struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(envelope.Error, &body); err != nil || body.Message == "" {
		return "", false
	}
	return body.Message, true
}

func trimRequestMarkers(message string) string {
	for {
		switch {
		case strings.HasPrefix(message, "(Request-ID: "):
			end := strings.IndexByte(message, ')')
			if end < 0 {
				return message
			}
			message = strings.TrimSpace(message[end+1:])
		case strings.HasPrefix(message, "(Workspace-ID: "):
			end := strings.IndexByte(message, ')')
			if end < 0 {
				return message
			}
			message = strings.TrimSpace(message[end+1:])
		default:
			return message
		}
	}
}

// canonicalRequestID extracts a request ID from the response headers that both
// SDKs populate on a ProviderError.
func canonicalRequestID(headers map[string]string) string {
	for _, key := range []string{"x-request-id", "request-id", "anthropic-request-id"} {
		if value := headers[key]; value != "" {
			return value
		}
	}
	return ""
}

// canonicalProviderStatus treats a 2xx as no error status. A mid-stream SSE
// error event rides inside an already-successful response, so its status
// describes the transport, not the failure; providers differ on whether they
// carry it (the Anthropic SDK reports 200, the lite provider reports 0).
func canonicalProviderStatus(err *fantasy.ProviderError) int {
	if err.StatusCode >= 200 && err.StatusCode < 300 && err.ErrorType != "" {
		return 0
	}
	return err.StatusCode
}

func canonicalWarning(warning fantasy.CallWarning) Warning {
	out := Warning{
		Type:            warning.Type,
		Setting:         warning.Setting,
		Details:         warning.Details,
		Message:         warning.Message,
		RawFinishReason: warning.RawFinishReason,
	}
	if warning.Tool != nil {
		out.Tool = canonicalJSON(warning.Tool)
	}
	return out
}

func canonicalJSON(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage(fmt.Sprintf("%q", fmt.Sprintf("%T", value)))
	}
	return data
}

// canonicalJSONString normalizes a JSON-encoded string so providers that
// re-marshal a decoded value compare equal to providers that pass the raw
// bytes through.
func canonicalJSONString(value string) string {
	if value == "" {
		return value
	}
	var v any
	if err := json.Unmarshal([]byte(value), &v); err != nil {
		return value
	}
	data, err := json.Marshal(v)
	if err != nil {
		return value
	}
	return string(data)
}

// CanonicalResponse converts a non-streaming response into its deterministic
// form.
func CanonicalResponse(resp *fantasy.Response) GeneratedResponse {
	out := GeneratedResponse{
		FinishReason: resp.FinishReason,
		Usage:        resp.Usage,
		Content:      make([]GeneratedContent, 0, len(resp.Content)),
	}
	if len(resp.ProviderMetadata) > 0 {
		out.ProviderMetadata = canonicalJSON(resp.ProviderMetadata)
	}
	if len(resp.Warnings) > 0 {
		out.Warnings = make([]Warning, len(resp.Warnings))
		for i, warning := range resp.Warnings {
			out.Warnings[i] = canonicalWarning(warning)
		}
	}
	for _, content := range resp.Content {
		out.Content = append(out.Content, canonicalContent(content))
	}
	return out
}

func canonicalContent(content fantasy.Content) GeneratedContent {
	out := GeneratedContent{Type: content.GetType()}
	switch content.GetType() {
	case fantasy.ContentTypeText:
		if text, ok := fantasy.AsContentType[fantasy.TextContent](content); ok {
			out.Text = text.Text
			out.ProviderMetadata = canonicalJSONIfAny(text.ProviderMetadata)
		}
	case fantasy.ContentTypeReasoning:
		if reasoning, ok := fantasy.AsContentType[fantasy.ReasoningContent](content); ok {
			out.Text = reasoning.Text
			out.ProviderMetadata = canonicalJSONIfAny(reasoning.ProviderMetadata)
		}
	case fantasy.ContentTypeToolCall:
		if call, ok := fantasy.AsContentType[fantasy.ToolCallContent](content); ok {
			out.ToolCallID = call.ToolCallID
			out.ToolName = call.ToolName
			out.Input = canonicalJSONString(call.Input)
			out.ProviderExecuted = call.ProviderExecuted
			out.Invalid = call.Invalid
			out.ProviderMetadata = canonicalJSONIfAny(call.ProviderMetadata)
		}
	case fantasy.ContentTypeToolResult:
		if result, ok := fantasy.AsContentType[fantasy.ToolResultContent](content); ok {
			out.ToolCallID = result.ToolCallID
			out.ToolName = result.ToolName
			out.ProviderExecuted = result.ProviderExecuted
			out.ProviderMetadata = canonicalJSONIfAny(result.ProviderMetadata)
		}
	case fantasy.ContentTypeSource:
		if source, ok := fantasy.AsContentType[fantasy.SourceContent](content); ok {
			out.SourceType = source.SourceType
			out.ID = source.ID
			out.URL = source.URL
			out.Title = source.Title
			out.MediaType = source.MediaType
			out.Filename = source.Filename
			out.ProviderMetadata = canonicalJSONIfAny(source.ProviderMetadata)
		}
	case fantasy.ContentTypeFile:
		if file, ok := fantasy.AsContentType[fantasy.FileContent](content); ok {
			out.MediaType = file.MediaType
			out.Data = file.Data
			out.ProviderMetadata = canonicalJSONIfAny(file.ProviderMetadata)
		}
	}
	return out
}

func canonicalJSONIfAny(value fantasy.ProviderMetadata) json.RawMessage {
	if len(value) == 0 {
		return nil
	}
	return canonicalJSON(value)
}

// MarshalResponse renders a canonical response as indented JSON.
func MarshalResponse(resp *fantasy.Response) ([]byte, error) {
	data, err := json.MarshalIndent(CanonicalResponse(resp), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// WriteGoldenResponse writes the canonical form of resp to path, creating
// parent directories as needed.
func WriteGoldenResponse(path string, resp *fantasy.Response) error {
	data, err := MarshalResponse(resp)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// ReadGoldenResponse reads and decodes a response golden file written by
// WriteGoldenResponse.
func ReadGoldenResponse(path string) (GeneratedResponse, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return GeneratedResponse{}, err
	}
	var response GeneratedResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return GeneratedResponse{}, fmt.Errorf("decode golden %s: %w", path, err)
	}
	// MarshalIndent re-indents RawMessage values, so compact them back to the
	// canonical form produced by CanonicalResponse.
	response.ProviderMetadata = compactRaw(response.ProviderMetadata)
	for i := range response.Content {
		response.Content[i].ProviderMetadata = compactRaw(response.Content[i].ProviderMetadata)
	}
	for i := range response.Warnings {
		response.Warnings[i].Tool = compactRaw(response.Warnings[i].Tool)
	}
	return response, nil
}

// CanonicalObjectResponse converts a non-streaming object response into its
// deterministic form.
func CanonicalObjectResponse(resp *fantasy.ObjectResponse) GeneratedObjectResponse {
	out := GeneratedObjectResponse{
		Object:       canonicalObject(resp.Object),
		RawText:      resp.RawText,
		Usage:        resp.Usage,
		FinishReason: resp.FinishReason,
	}
	if len(resp.Warnings) > 0 {
		out.Warnings = make([]Warning, len(resp.Warnings))
		for i, warning := range resp.Warnings {
			out.Warnings[i] = canonicalWarning(warning)
		}
	}
	if len(resp.ProviderMetadata) > 0 {
		out.ProviderMetadata = canonicalJSON(resp.ProviderMetadata)
	}
	return out
}

func canonicalObject(value any) json.RawMessage {
	if value == nil {
		return nil
	}
	return canonicalJSON(value)
}

// CanonicalObjectStream converts object stream parts into their deterministic
// form.
func CanonicalObjectStream(parts []fantasy.ObjectStreamPart) []ObjectPart {
	out := make([]ObjectPart, len(parts))
	for i, part := range parts {
		out[i] = canonicalObjectPart(part)
	}
	return out
}

func canonicalObjectPart(part fantasy.ObjectStreamPart) ObjectPart {
	out := ObjectPart{
		Type:         part.Type,
		Object:       canonicalObject(part.Object),
		Delta:        part.Delta,
		Usage:        part.Usage,
		FinishReason: part.FinishReason,
	}
	if part.Error != nil {
		out.Error = canonicalError(part.Error)
	}
	if len(part.Warnings) > 0 {
		out.Warnings = make([]Warning, len(part.Warnings))
		for i, warning := range part.Warnings {
			out.Warnings[i] = canonicalWarning(warning)
		}
	}
	if len(part.ProviderMetadata) > 0 {
		out.ProviderMetadata = canonicalJSON(part.ProviderMetadata)
	}
	return out
}

// MarshalObjectResponse renders a canonical object response as indented JSON.
func MarshalObjectResponse(resp *fantasy.ObjectResponse) ([]byte, error) {
	data, err := json.MarshalIndent(CanonicalObjectResponse(resp), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// WriteGoldenObjectResponse writes the canonical form of resp to path,
// creating parent directories as needed.
func WriteGoldenObjectResponse(path string, resp *fantasy.ObjectResponse) error {
	data, err := MarshalObjectResponse(resp)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// ReadGoldenObjectResponse reads and decodes an object response golden file
// written by WriteGoldenObjectResponse.
func ReadGoldenObjectResponse(path string) (GeneratedObjectResponse, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return GeneratedObjectResponse{}, err
	}
	var response GeneratedObjectResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return GeneratedObjectResponse{}, fmt.Errorf("decode golden %s: %w", path, err)
	}
	response.Object = compactRaw(response.Object)
	response.ProviderMetadata = compactRaw(response.ProviderMetadata)
	for i := range response.Warnings {
		response.Warnings[i].Tool = compactRaw(response.Warnings[i].Tool)
	}
	return response, nil
}

// MarshalObjectStream renders canonical object stream parts as indented JSON.
func MarshalObjectStream(parts []fantasy.ObjectStreamPart) ([]byte, error) {
	data, err := json.MarshalIndent(CanonicalObjectStream(parts), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// WriteGoldenObjectStream writes the canonical form of parts to path, creating
// parent directories as needed.
func WriteGoldenObjectStream(path string, parts []fantasy.ObjectStreamPart) error {
	data, err := MarshalObjectStream(parts)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// ReadGoldenObjectStream reads and decodes an object stream golden file written
// by WriteGoldenObjectStream.
func ReadGoldenObjectStream(path string) ([]ObjectPart, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var parts []ObjectPart
	if err := json.Unmarshal(data, &parts); err != nil {
		return nil, fmt.Errorf("decode golden %s: %w", path, err)
	}
	for i := range parts {
		parts[i].Object = compactRaw(parts[i].Object)
		parts[i].ProviderMetadata = compactRaw(parts[i].ProviderMetadata)
		for j := range parts[i].Warnings {
			parts[i].Warnings[j].Tool = compactRaw(parts[i].Warnings[j].Tool)
		}
	}
	return parts, nil
}

// WriteGoldenError writes the canonical form of err to path, creating parent
// directories as needed.
func WriteGoldenError(path string, err error) error {
	data, marshalErr := json.MarshalIndent(CanonicalError(err), "", "  ")
	if marshalErr != nil {
		return marshalErr
	}
	data = append(data, '\n')
	if mkdirErr := os.MkdirAll(filepath.Dir(path), 0o755); mkdirErr != nil {
		return mkdirErr
	}
	return os.WriteFile(path, data, 0o644)
}

// ReadGoldenError reads and decodes an error golden file written by
// WriteGoldenError.
func ReadGoldenError(path string) (*ErrorInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var info ErrorInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("decode golden %s: %w", path, err)
	}
	return &info, nil
}

// Marshal renders canonical stream parts as indented JSON.
func Marshal(parts []fantasy.StreamPart) ([]byte, error) {
	data, err := json.MarshalIndent(Canonical(parts), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// WriteGolden writes the canonical form of parts to path, creating parent
// directories as needed.
func WriteGolden(path string, parts []fantasy.StreamPart) error {
	data, err := Marshal(parts)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// ReadGolden reads and decodes a golden file written by WriteGolden.
func ReadGolden(path string) ([]Part, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var parts []Part
	if err := json.Unmarshal(data, &parts); err != nil {
		return nil, fmt.Errorf("decode golden %s: %w", path, err)
	}
	// MarshalIndent re-indents RawMessage values, so compact them back to the
	// canonical form produced by Canonical.
	for i := range parts {
		parts[i].ProviderMetadata = compactRaw(parts[i].ProviderMetadata)
		for j := range parts[i].Warnings {
			parts[i].Warnings[j].Tool = compactRaw(parts[i].Warnings[j].Tool)
		}
	}
	return parts, nil
}

func compactRaw(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return raw
	}
	return json.RawMessage(buf.Bytes())
}

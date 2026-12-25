package proto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/charmbracelet/crush/internal/permission"
)

// PermissionModeToProto converts an internal permission.PermissionMode to the
// proto wire representation.
func PermissionModeToProto(mode permission.PermissionMode) WorkspacePermissionMode {
	switch mode {
	case permission.PermissionModeSysadmin:
		return WorkspacePermissionModeSysadmin
	case permission.PermissionModeAuto:
		return WorkspacePermissionModeAuto
	case permission.PermissionModeYolo:
		return WorkspacePermissionModeYolo
	default:
		return WorkspacePermissionModeNormal
	}
}

// ErrInvalidPermissionMode is returned for a mode outside normal, auto, yolo, and sysadmin.
var ErrInvalidPermissionMode = errors.New("invalid permission mode")

// ProtoModeToPermission converts a wire mode to the internal one, falling back to normal with an error for unknown values.
func ProtoModeToPermission(mode WorkspacePermissionMode) (permission.PermissionMode, error) {
	switch mode {
	case WorkspacePermissionModeNormal:
		return permission.PermissionModeNormal, nil
	case WorkspacePermissionModeSysadmin:
		return permission.PermissionModeSysadmin, nil
	case WorkspacePermissionModeAuto:
		return permission.PermissionModeAuto, nil
	case WorkspacePermissionModeYolo:
		return permission.PermissionModeYolo, nil
	default:
		return permission.PermissionModeNormal, fmt.Errorf("%w: %q", ErrInvalidPermissionMode, mode)
	}
}

// CreatePermissionRequest represents a request to create a permission.
type CreatePermissionRequest struct {
	SessionID   string `json:"session_id"`
	ToolCallID  string `json:"tool_call_id"`
	ToolName    string `json:"tool_name"`
	Description string `json:"description"`
	Action      string `json:"action"`
	Params      any    `json:"params"`
	Path        string `json:"path"`
	Danger      string `json:"danger,omitempty"`
}

// PermissionNotification represents a notification about a permission change.
type PermissionNotification struct {
	RequestID  string `json:"request_id,omitempty"`
	SessionID  string `json:"session_id"`
	ToolCallID string `json:"tool_call_id"`
	Granted    bool   `json:"granted"`
	Denied     bool   `json:"denied"`
	Cancelled  bool   `json:"cancelled"`
	// Reason explains a denial, e.g. a classifier verdict.
	Reason string `json:"reason,omitempty"`
	// Classifying brackets the auto-mode classifier: true while it decides,
	// false when it stops, with no change to the request itself.
	Classifying bool `json:"classifying,omitempty"`
}

// PermissionRequest represents a pending permission request.
type PermissionRequest struct {
	ID          string `json:"id"`
	SessionID   string `json:"session_id"`
	ToolCallID  string `json:"tool_call_id"`
	ToolName    string `json:"tool_name"`
	Description string `json:"description"`
	Action      string `json:"action"`
	Params      any    `json:"params"`
	Path        string `json:"path"`
	Danger      string `json:"danger,omitempty"`
}

// UnmarshalJSON implements the json.Unmarshaler interface. This is needed
// because the Params field is of type any, so we need to unmarshal it into
// its appropriate type based on the [PermissionRequest.ToolName].
func (p *PermissionRequest) UnmarshalJSON(data []byte) error {
	type Alias PermissionRequest
	aux := &struct {
		Params json.RawMessage `json:"params"`
		*Alias
	}{
		Alias: (*Alias)(p),
	}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}

	params, err := unmarshalToolParams(p.ToolName, aux.Params)
	if err != nil {
		return err
	}
	p.Params = params
	return nil
}

// UnmarshalJSON implements the json.Unmarshaler interface. This is needed
// because the Params field is of type any, so we need to unmarshal it into
// its appropriate type based on the [CreatePermissionRequest.ToolName].
func (p *CreatePermissionRequest) UnmarshalJSON(data []byte) error {
	type Alias CreatePermissionRequest
	aux := &struct {
		Params json.RawMessage `json:"params"`
		*Alias
	}{
		Alias: (*Alias)(p),
	}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}

	params, err := unmarshalToolParams(p.ToolName, aux.Params)
	if err != nil {
		return err
	}
	p.Params = params
	return nil
}

func unmarshalToolParams(toolName string, raw json.RawMessage) (any, error) {
	if bytes.HasPrefix(raw, []byte{'"'}) {
		// A plugin that took the place of a tool describes the call as text.
		toolName = ""
	}
	switch toolName {
	case BashToolName:
		var params BashPermissionsParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		return params, nil
	case DownloadToolName:
		var params DownloadPermissionsParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		return params, nil
	case EditToolName:
		var params EditPermissionsParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		return params, nil
	case WriteToolName:
		var params WritePermissionsParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		return params, nil
	case FetchToolName:
		var params FetchPermissionsParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		return params, nil
	case AgenticFetchToolName:
		var params AgenticFetchPermissionsParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		return params, nil
	case ViewToolName:
		var params ViewPermissionsParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		return params, nil
	case LSToolName:
		var params LSPermissionsParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		return params, nil
	case TerminalToolName:
		var params TerminalPermissionsParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		return params, nil
	case ReplaceSymbolToolName:
		var params ReplaceSymbolPermissionsParams
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		return params, nil
	default:
		// For unknown tools, keep the params as the generic JSON value
		// they hold. That is not always an object: MCP tools send their
		// raw JSON input as a string. Never fail the whole request over
		// params we have no type for; fall back to the raw JSON text.
		var generic any
		if err := json.Unmarshal(raw, &generic); err != nil {
			return string(raw), nil
		}
		return generic, nil
	}
}

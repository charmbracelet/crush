package proto_test

import (
	"encoding/json"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// TestPermissionRequestParamsTypeAssertable guards the permission
// dialog's type assertions across the client/server boundary. The TUI
// asserts PermissionRequest.Params to tools.*PermissionsParams (or to a
// string for MCP tools); when the request round-trips over the SSE wire
// (server → client), the decoded value must be the same Go type,
// otherwise the dialog renders empty content.
func TestPermissionRequestParamsTypeAssertable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		toolName string
		params   any
		assert   func(t *testing.T, got any)
	}{
		{
			name:     "bash",
			toolName: tools.BashToolName,
			params: tools.BashPermissionsParams{
				Description:     "list files",
				Command:         "ls -la",
				WorkingDir:      "/tmp",
				RunInBackground: false,
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.BashPermissionsParams)
				require.True(t, ok, "params must decode as tools.BashPermissionsParams, got %T", got)
				require.Equal(t, "list files", v.Description)
				require.Equal(t, "ls -la", v.Command)
				require.Equal(t, "/tmp", v.WorkingDir)
			},
		},
		{
			name:     "terminal",
			toolName: tools.TerminalToolName,
			params: tools.TerminalPermissionsParams{
				Description: "Hand your terminal to the agent",
				Command:     "htop",
				WorkingDir:  "/tmp",
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.TerminalPermissionsParams)
				require.True(t, ok, "params must decode as tools.TerminalPermissionsParams, got %T", got)
				require.Equal(t, "htop", v.Command)
				require.Equal(t, "/tmp", v.WorkingDir)
			},
		},
		{
			name:     "edit",
			toolName: tools.EditToolName,
			params: tools.EditPermissionsParams{
				FilePath:   "/tmp/x.go",
				OldContent: "old",
				NewContent: "new",
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.EditPermissionsParams)
				require.True(t, ok, "params must decode as tools.EditPermissionsParams, got %T", got)
				require.Equal(t, "/tmp/x.go", v.FilePath)
				require.Equal(t, "old", v.OldContent)
				require.Equal(t, "new", v.NewContent)
			},
		},
		{
			name:     "write",
			toolName: tools.WriteToolName,
			params: tools.WritePermissionsParams{
				FilePath:   "/tmp/x.go",
				NewContent: "new",
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.WritePermissionsParams)
				require.True(t, ok, "params must decode as tools.WritePermissionsParams, got %T", got)
				require.Equal(t, "/tmp/x.go", v.FilePath)
				require.Equal(t, "new", v.NewContent)
			},
		},
		{
			name:     "ls",
			toolName: tools.LSToolName,
			params: tools.LSPermissionsParams{
				Path:   "/tmp",
				Ignore: []string{".git"},
				Depth:  2,
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.LSPermissionsParams)
				require.True(t, ok, "params must decode as tools.LSPermissionsParams, got %T", got)
				require.Equal(t, "/tmp", v.Path)
				require.Equal(t, []string{".git"}, v.Ignore)
				require.Equal(t, 2, v.Depth)
			},
		},
		{
			name:     "view",
			toolName: tools.ViewToolName,
			params: tools.ViewPermissionsParams{
				FilePath: "/tmp/x.go",
				Offset:   10,
				Limit:    100,
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.ViewPermissionsParams)
				require.True(t, ok, "params must decode as tools.ViewPermissionsParams, got %T", got)
				require.Equal(t, "/tmp/x.go", v.FilePath)
			},
		},
		{
			name:     "fetch",
			toolName: tools.FetchToolName,
			params: tools.FetchPermissionsParams{
				URL:    "https://example.com",
				Format: "text",
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.FetchPermissionsParams)
				require.True(t, ok, "params must decode as tools.FetchPermissionsParams, got %T", got)
				require.Equal(t, "https://example.com", v.URL)
			},
		},
		{
			name:     "download",
			toolName: tools.DownloadToolName,
			params: tools.DownloadPermissionsParams{
				URL:      "https://example.com/x.zip",
				FilePath: "/tmp/x.zip",
				Timeout:  30,
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.DownloadPermissionsParams)
				require.True(t, ok, "params must decode as tools.DownloadPermissionsParams, got %T", got)
				require.Equal(t, "https://example.com/x.zip", v.URL)
				require.Equal(t, "/tmp/x.zip", v.FilePath)
			},
		},
		{
			name:     "agentic_fetch",
			toolName: tools.AgenticFetchToolName,
			params: tools.AgenticFetchPermissionsParams{
				URL:    "https://example.com",
				Prompt: "summarize this page",
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.AgenticFetchPermissionsParams)
				require.True(t, ok, "params must decode as tools.AgenticFetchPermissionsParams, got %T", got)
				require.Equal(t, "https://example.com", v.URL)
				require.Equal(t, "summarize this page", v.Prompt)
			},
		},
		{
			name:     "replace_symbol",
			toolName: tools.ReplaceSymbolToolName,
			params:   tools.ReplaceSymbolPermissionsParams{FilePath: "/tmp/x.go"},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.ReplaceSymbolPermissionsParams)
				require.True(t, ok, "got %T", got)
				require.Equal(t, "/tmp/x.go", v.FilePath)
			},
		},
		{
			name:     "mcp",
			toolName: "mcp_github_create_issue",
			params:   `{"repo":"charmbracelet/crush"}`,
			assert: func(t *testing.T, got any) {
				require.Equal(t, `{"repo":"charmbracelet/crush"}`, got)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Build a server-side request with the tool's concrete
			// params type, marshal to JSON (the wire path), then
			// decode back through proto.PermissionRequest.
			outbound := proto.PermissionRequest{
				ID:         "perm-1",
				SessionID:  "sess-1",
				ToolCallID: "call-1",
				ToolName:   tc.toolName,
				Path:       "/tmp",
				Params:     tc.params,
			}
			data, err := json.Marshal(outbound)
			require.NoError(t, err)

			var inbound proto.PermissionRequest
			require.NoError(t, json.Unmarshal(data, &inbound))

			tc.assert(t, inbound.Params)
		})
	}
}

func TestProtoModeToPermissionRejectsUnknown(t *testing.T) {
	t.Parallel()

	for _, mode := range []proto.WorkspacePermissionMode{"", "bogus", "YOLO"} {
		got, err := proto.ProtoModeToPermission(mode)
		require.ErrorIs(t, err, proto.ErrInvalidPermissionMode, "mode %q", mode)
		require.Equal(t, permission.PermissionModeNormal, got)
	}
	for _, mode := range []permission.PermissionMode{
		permission.PermissionModeNormal, permission.PermissionModeYolo, permission.PermissionModeSysadmin,
		permission.PermissionModeAuto,
	} {
		got, err := proto.ProtoModeToPermission(proto.PermissionModeToProto(mode))
		require.NoError(t, err)
		require.Equal(t, mode, got)
	}
}

// Auto mode crosses the wire as "auto", the value the HTTP API documents.
func TestPermissionModeAutoWireValue(t *testing.T) {
	t.Parallel()

	data, err := json.Marshal(proto.Workspace{PermissionMode: proto.PermissionModeToProto(permission.PermissionModeAuto)})
	require.NoError(t, err)
	var wire struct {
		PermissionMode string `json:"permission_mode"`
	}
	require.NoError(t, json.Unmarshal(data, &wire))
	require.Equal(t, "auto", wire.PermissionMode)

	mode, err := proto.ProtoModeToPermission("auto")
	require.NoError(t, err)
	require.Equal(t, permission.PermissionModeAuto, mode)
}

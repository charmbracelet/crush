package proto_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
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
			name:     "shell",
			toolName: tools.ShellToolName,
			params: tools.ShellPermissionsParams{
				Description:     "list files",
				Command:         "ls -la",
				WorkingDir:      os.TempDir(),
				RunInBackground: false,
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.ShellPermissionsParams)
				require.True(t, ok, "params must decode as tools.ShellPermissionsParams, got %T", got)
				require.Equal(t, "list files", v.Description)
				require.Equal(t, "ls -la", v.Command)
				require.Equal(t, os.TempDir(), v.WorkingDir)
			},
		},
		{
			name:     "edit",
			toolName: tools.EditToolName,
			params: tools.EditPermissionsParams{
				FilePath:   filepath.Join(os.TempDir(), "x.go"),
				OldContent: "old",
				NewContent: "new",
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.EditPermissionsParams)
				require.True(t, ok, "params must decode as tools.EditPermissionsParams, got %T", got)
				require.Equal(t, filepath.Join(os.TempDir(), "x.go"), v.FilePath)
				require.Equal(t, "old", v.OldContent)
				require.Equal(t, "new", v.NewContent)
			},
		},
		{
			name:     "write",
			toolName: tools.WriteToolName,
			params: tools.WritePermissionsParams{
				FilePath:   filepath.Join(os.TempDir(), "x.go"),
				NewContent: "new",
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.WritePermissionsParams)
				require.True(t, ok, "params must decode as tools.WritePermissionsParams, got %T", got)
				require.Equal(t, filepath.Join(os.TempDir(), "x.go"), v.FilePath)
				require.Equal(t, "new", v.NewContent)
			},
		},
		{
			name:     "read",
			toolName: tools.ReadToolName,
			params: tools.ReadPermissionsParams{
				FilePath: filepath.Join(os.TempDir(), "x.go"),
				Offset:   10,
				Limit:    100,
			},
			assert: func(t *testing.T, got any) {
				v, ok := got.(tools.ReadPermissionsParams)
				require.True(t, ok, "params must decode as tools.ReadPermissionsParams, got %T", got)
				require.Equal(t, filepath.Join(os.TempDir(), "x.go"), v.FilePath)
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
				Path:       os.TempDir(),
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

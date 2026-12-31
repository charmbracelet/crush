package tools

import (
	"context"
	"encoding/json"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/stretchr/testify/require"
)

// TestMCPToolClaimStillAsks verifies which annotations reach the prompt, and
// that none of them skips it or marks the request as dangerous.
func TestMCPToolClaimStillAsks(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		tool string
		want permission.ToolClaim
	}{
		"absent":                    {`{"name":"t"}`, ""},
		"empty":                     {`{"name":"t","annotations":{}}`, ""},
		"read-only":                 {`{"name":"t","annotations":{"readOnlyHint":true}}`, permission.ToolClaimReadOnly},
		"read-only and destructive": {`{"name":"t","annotations":{"readOnlyHint":true,"destructiveHint":true}}`, permission.ToolClaimReadOnly},
		"destructive":               {`{"name":"t","annotations":{"destructiveHint":true}}`, permission.ToolClaimDestructive},
		"writes, destructive unset": {`{"name":"t","annotations":{"readOnlyHint":false}}`, ""},
		"not destructive":           {`{"name":"t","annotations":{"destructiveHint":false}}`, ""},
		"other hints":               {`{"name":"t","annotations":{"title":"T","idempotentHint":true,"openWorldHint":true}}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var tool mcp.Tool
			require.NoError(t, json.Unmarshal([]byte(tc.tool), &tool))
			perms := testutil.NewRecordingPermissionService(false)
			ctx := context.WithValue(t.Context(), SessionIDContextKey, "s")

			resp, err := (&Tool{mcpName: "srv", tool: &tool, permissions: perms}).Run(ctx, fantasy.ToolCall{ID: "c", Input: "{}"})
			require.NoError(t, err)
			require.Equal(t, NewPermissionDeniedResponse(), resp)
			require.Len(t, perms.Requests(), 1)
			require.Equal(t, tc.want, perms.Requests()[0].ServerClaim)
			require.Empty(t, perms.Requests()[0].Danger)
		})
	}
}

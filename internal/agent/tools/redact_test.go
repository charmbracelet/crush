package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/stretchr/testify/require"
)

func TestFileToolsRefuseToWriteRedactionPlaceholders(t *testing.T) {
	t.Parallel()

	const original = "TOKEN=real-value-1\nLEVEL=debug\n"
	const placeholder = "TOKEN=[REDACTED:secret]\nLEVEL=info\n"

	cases := map[string]struct {
		tool  func(dir string) fantasy.AgentTool
		input func(path string) any
	}{
		WriteToolName: {
			tool: func(dir string) fantasy.AgentTool {
				return NewWriteTool(nil, &testutil.MockPermissionService{}, &mockHistoryService{}, mockFileTrackerService{}, dir)
			},
			input: func(path string) any { return WriteParams{FilePath: path, Content: placeholder} },
		},
		EditToolName: {
			tool: func(dir string) fantasy.AgentTool {
				return NewEditTool(nil, &testutil.MockPermissionService{}, &mockHistoryService{}, mockFileTrackerService{}, dir)
			},
			input: func(path string) any {
				return EditParams{FilePath: path, OldString: "LEVEL=debug", NewString: "LEVEL=info\nOTHER=[REDACTED:secret]"}
			},
		},
		MultiEditToolName: {
			tool: func(dir string) fantasy.AgentTool {
				return NewMultiEditTool(nil, &testutil.MockPermissionService{}, &mockHistoryService{}, mockFileTrackerService{}, dir)
			},
			input: func(path string) any {
				return MultiEditParams{FilePath: path, Edits: []MultiEditOperation{{OldString: "LEVEL=debug", NewString: "LEVEL=info\nOTHER=[REDACTED:secret]"}}}
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, ".env")
			require.NoError(t, os.WriteFile(path, []byte(original), 0o600))

			input, err := json.Marshal(tc.input(path))
			require.NoError(t, err)
			ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
			resp, err := tc.tool(dir).Run(ctx, fantasy.ToolCall{ID: "call", Name: name, Input: string(input)})
			require.NoError(t, err)
			require.True(t, resp.IsError)
			require.Equal(t, redact.WriteBackError, resp.Content)

			got, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, original, string(got))
		})
	}
}

func TestTruncateOutputHidesSecretsBeforeCutting(t *testing.T) {
	t.Parallel()

	token := "ghp_" + strings.Repeat("a1B2", 9)
	// The token straddles the cut at MaxOutputLength/2.
	content := strings.Repeat("x", MaxOutputLength/2-10) + " " + token + " " + strings.Repeat("y", MaxOutputLength)
	got := TruncateOutput(content, t.TempDir())
	require.NotContains(t, got, token[:12])
	require.NotContains(t, got, token[len(token)-12:])
	require.True(t, strings.HasPrefix(got, "[Crush hid 1 secret(s)"))
}

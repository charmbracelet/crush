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
	"github.com/charmbracelet/crush/internal/pubsub"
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

func TestTruncateOutputNeverSplitsASecret(t *testing.T) {
	t.Parallel()

	head := "ghp_" + strings.Repeat("a1B2", 9)
	tail := "ghp_" + strings.Repeat("Q7z9", 9)
	key := strings.Repeat("Zq8wXk2p", 4)
	// Minified output with no whitespace near either cut, which a token
	// and a "key":"value" pair straddle.
	content := strings.Repeat("x", MaxOutputLength/2-10) + `,"t":"` + head + `"` + strings.Repeat("y", MaxOutputLength) +
		`{"api_key":"` + key + `"}` + `,"t":"` + tail + `"` + strings.Repeat("z", MaxOutputLength/2-40)
	got := TruncateOutput(t.Context(), content, t.TempDir())
	require.Less(t, len(got), len(content))
	require.True(t, strings.HasPrefix(got, "[Crush hid 3 secret(s)"), got[:80])
	for _, secret := range []string{head, tail, key} {
		require.NotContains(t, got, secret[:8])
		require.NotContains(t, got, secret[len(secret)-8:])
	}

	off := TruncateOutput(redact.WithDisabled(t.Context(), true), content, t.TempDir())
	require.False(t, strings.HasPrefix(off, "[Crush hid"))
}

func TestViewNeverSplitsASecretInALongLine(t *testing.T) {
	t.Parallel()

	token := "ghp_" + strings.Repeat("a1B2", 9)
	path := filepath.Join(t.TempDir(), "min.js")
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("x", MaxLineLength-10)+`"`+token+`"`+"\n"), 0o600))

	got, _, err := readTextFile(t.Context(), path, 0, 10, MaxViewSize)
	require.NoError(t, err)
	require.NotContains(t, got, token[:8])
}

func TestProgressHidesSecrets(t *testing.T) {
	t.Parallel()

	token := "ghp_" + strings.Repeat("a1B2", 9)
	broker := pubsub.NewBroker[ToolProgress]()
	events := broker.Subscribe(t.Context())
	newProgressReporter(t.Context(), broker, "s1", "call1").publishOutput("001", "GITHUB_TOKEN="+token, "")
	ev := <-events
	require.Equal(t, "GITHUB_TOKEN=[REDACTED:github-token]", ev.Payload.Output)

	newProgressReporter(redact.WithDisabled(t.Context(), true), broker, "s1", "call2").publishOutput("001", "GITHUB_TOKEN="+token, "")
	ev = <-events
	require.Equal(t, "GITHUB_TOKEN="+token, ev.Payload.Output)
}

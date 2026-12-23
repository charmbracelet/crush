package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// envWithSecret is a .env holding a real secret and a literal placeholder.
var envWithSecret = "GITHUB_TOKEN=ghp_" + strings.Repeat("a1B2", 9) + "\nLEVEL=debug\n# docs show [REDACTED:secret]\n"

// fileToolCases runs write, edit, and multiedit against a .env holding
// original. Each gets the text the model saw with secrets hidden and turns
// it into its own input.
func fileToolCases(t *testing.T, original string, input func(name, path, seen string) any, check func(t *testing.T, resp fantasy.ToolResponse, before, after string)) {
	t.Helper()
	tools := map[string]func(dir string) fantasy.AgentTool{
		WriteToolName: func(dir string) fantasy.AgentTool {
			return NewWriteTool(nil, &testutil.MockPermissionService{}, &mockHistoryService{}, mockFileTrackerService{}, dir)
		},
		EditToolName: func(dir string) fantasy.AgentTool {
			return NewEditTool(nil, &testutil.MockPermissionService{}, &mockHistoryService{}, mockFileTrackerService{}, dir)
		},
		editBatchCase: func(dir string) fantasy.AgentTool {
			return NewEditTool(nil, &testutil.MockPermissionService{}, &mockHistoryService{}, mockFileTrackerService{}, dir)
		},
	}
	for name, tool := range tools {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, ".env")
			require.NoError(t, os.WriteFile(path, []byte(original), 0o600))

			data, err := json.Marshal(input(name, path, redact.Hide(t.Context(), original)))
			require.NoError(t, err)
			ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
			resp, err := tool(dir).Run(ctx, fantasy.ToolCall{ID: "call", Name: tool(dir).Info().Name, Input: string(data)})
			require.NoError(t, err)
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			check(t, resp, original, string(got))
		})
	}
}

// editBatchCase names the edit tool called with an edits array.
const editBatchCase = "edit batch"

// editOf returns the input for name that replaces old with new in path,
// whose whole content after the edit is all.
func editOf(name, path, old, new, all string) any {
	switch name {
	case WriteToolName:
		return WriteParams{FilePath: path, Content: all}
	case EditToolName:
		return EditParams{FilePath: path, OldString: old, NewString: new}
	default:
		return EditParams{FilePath: path, Edits: []MultiEditOperation{{OldString: old, NewString: new}}}
	}
}

func TestFileToolsEditAroundHiddenSecrets(t *testing.T) {
	t.Parallel()

	// The model edits the line with the secret, copying its placeholder.
	fileToolCases(t, envWithSecret, func(name, path, seen string) any {
		line := strings.SplitN(seen, "\n", 2)[0]
		return editOf(name, path, line, "export "+line, "export "+seen)
	}, func(t *testing.T, resp fantasy.ToolResponse, before, after string) {
		require.False(t, resp.IsError, resp.Content)
		require.Equal(t, "export "+before, after)
	})
}

func TestFileToolsRefuseForeignPlaceholders(t *testing.T) {
	t.Parallel()

	// A placeholder for a secret from somewhere else cannot be written,
	// although the file already shows a literal placeholder.
	foreign := redact.Hide(t.Context(), "ghs_"+strings.Repeat("Q7z9", 9))
	fileToolCases(t, envWithSecret, func(name, path, seen string) any {
		return editOf(name, path, "LEVEL=debug", "LEVEL="+foreign, strings.Replace(seen, "LEVEL=debug", "LEVEL="+foreign, 1))
	}, func(t *testing.T, resp fantasy.ToolResponse, before, after string) {
		require.True(t, resp.IsError)
		require.Equal(t, redact.ErrUnknownPlaceholder.Error(), resp.Content)
		require.Equal(t, before, after)
	})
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
	require.Contains(t, got, "[REDACTED:")
	for _, secret := range []string{head, tail, key} {
		require.NotContains(t, got, secret[:8])
		require.NotContains(t, got, secret[len(secret)-8:])
	}

	off := TruncateOutput(redact.WithEnabled(t.Context(), false), content, t.TempDir())
	require.NotContains(t, off, "[REDACTED:")
}

func TestViewNeverSplitsASecretInALongLine(t *testing.T) {
	t.Parallel()

	token := "ghp_" + strings.Repeat("a1B2", 9)
	path := filepath.Join(t.TempDir(), "min.js")
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("x", MaxLineLength-10)+`"`+token+`"`+"\n"), 0o600))

	got, _, err := readTextFile(t.Context(), path, path, 0, 10, MaxViewSize)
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
	require.True(t, strings.HasPrefix(ev.Payload.Output, "GITHUB_TOKEN=[REDACTED:github-token#"), ev.Payload.Output)

	newProgressReporter(redact.WithEnabled(t.Context(), false), broker, "s1", "call2").publishOutput("001", "GITHUB_TOKEN="+token, "")
	ev = <-events
	require.Equal(t, "GITHUB_TOKEN="+token, ev.Payload.Output)
}

func TestFileToolsRefuseToExposeASecret(t *testing.T) {
	t.Parallel()

	// Renaming the key would leave its value where it is no longer hidden.
	fileToolCases(t, "DB_PASSWORD=hunter2hunter2\nLEVEL=debug\n", func(name, path, seen string) any {
		return editOf(name, path, "DB_PASSWORD=", "DB_PW=", strings.Replace(seen, "DB_PASSWORD=", "DB_PW=", 1))
	}, func(t *testing.T, resp fantasy.ToolResponse, before, after string) {
		require.True(t, resp.IsError, resp.Content)
		require.Equal(t, redact.ErrExposed.Error(), resp.Content)
		require.Equal(t, before, after)
	})
}

func TestEditBatchFailureKeepsPlaceholders(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	const original = "DB_PASSWORD=hunter2hunter2\nLEVEL=debug\n"
	require.NoError(t, os.WriteFile(path, []byte(original), 0o600))
	line := strings.SplitN(redact.Hide(t.Context(), original), "\n", 2)[0]

	// Two edits, so the failure is reported with its metadata.
	data, err := json.Marshal(EditParams{FilePath: path, Edits: []MultiEditOperation{
		{OldString: line + " missing", NewString: "x"},
		{OldString: "LEVEL=debug", NewString: "LEVEL=info"},
	}})
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "session")
	tool := NewEditTool(nil, &testutil.MockPermissionService{}, &mockHistoryService{}, mockFileTrackerService{}, dir)
	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call", Name: EditToolName, Input: string(data)})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.NotContains(t, resp.Metadata, "hunter2hunter2")
	require.Contains(t, resp.Metadata, "[REDACTED:secret#")
}

// TestCutsNeverLeavePartOfASecret verifies the job list and fetch hide a
// secret before cutting, so a cut through one leaves no visible piece.
func TestCutsNeverLeavePartOfASecret(t *testing.T) {
	t.Parallel()
	token := "ghp_" + strings.Repeat("a1B2", 9)

	t.Run("job list command", func(t *testing.T) {
		t.Parallel()
		// The token straddles the listing's width.
		cmd := strings.Repeat("x", maxJobListCommandWidth-30) + " TOKEN=" + token
		require.NotContains(t, jobListCommand(t.Context(), JobListEntry{Command: cmd}), "ghp_")
	})

	t.Run("fetched page", func(t *testing.T) {
		t.Parallel()
		// A bare token, with no key name for the generic rule to catch,
		// straddles the fetch size limit, in text and in one long line.
		body := strings.Repeat("x ", (MaxFetchSize-20)/2) + token + strings.Repeat(" y", 4<<10)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		defer server.Close()
		resp, err := runFetchTool(t, server.Client(), server.URL)
		require.NoError(t, err)
		require.NotContains(t, resp.Content, "ghp_")
		require.Contains(t, resp.Content, "[Content truncated")
		require.LessOrEqual(t, len(resp.Content), MaxFetchSize+64)
	})
}

// TestFetchShortTextFromALargePageIsNotTruncated verifies reading past the
// size limit, to hide a straddling secret, does not mark a page truncated
// when the text extracted from it is short.
func TestFetchShortTextFromALargePageIsNotTruncated(t *testing.T) {
	t.Parallel()
	page := "<html><head><script>" + strings.Repeat("var x = 1;\n", MaxFetchSize/8) +
		"</script></head><body><p>John Doe</p></body></html>"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(page))
	}))
	defer server.Close()
	resp, err := runFetchTool(t, server.Client(), server.URL)
	require.NoError(t, err)
	require.NotContains(t, resp.Content, "[Content truncated")
}

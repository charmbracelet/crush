package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/stretchr/testify/require"
)

func TestCapToolResultsBoundsOversizedResult(t *testing.T) {
	t.Parallel()

	const limit = 1000
	full := strings.Repeat("a", 2000) + strings.Repeat("m", 5000) + strings.Repeat("z", 2000)
	inner := &fakeTool{name: "bash", resp: fantasy.NewTextResponse(full)}
	tool := capToolResults([]fantasy.AgentTool{inner}, t.TempDir(), limit)[0]

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: "bash"})
	require.NoError(t, err)
	require.Less(t, len(resp.Content), limit+512)
	require.True(t, strings.HasPrefix(resp.Content, strings.Repeat("a", limit/2)), "keeps the head")
	require.True(t, strings.HasSuffix(resp.Content, strings.Repeat("z", limit/2)), "keeps the tail, where results and errors are")
	require.NotContains(t, resp.Content, "mm")

	match := regexp.MustCompile(`Full output: (\S+);`).FindStringSubmatch(resp.Content)
	require.Len(t, match, 2)
	spilled, err := os.ReadFile(match[1])
	require.NoError(t, err)
	require.Equal(t, full, string(spilled))
}

func TestCapToolResultsKeepsSmallResult(t *testing.T) {
	t.Parallel()

	inner := &fakeTool{name: "view", resp: fantasy.NewTextResponse("ok")}
	tool := capToolResults([]fantasy.AgentTool{inner}, t.TempDir(), maxToolResultBytes)[0]

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: "view"})
	require.NoError(t, err)
	require.Equal(t, "ok", resp.Content)
	require.Equal(t, "view", tool.Info().Name)
}

func TestCapToolResultsHidesSecrets(t *testing.T) {
	t.Parallel()

	token := fake("ghp_", 36)
	run := func(t *testing.T, inner fantasy.AgentTool) (fantasy.ToolResponse, error) {
		t.Helper()
		return capToolResults([]fantasy.AgentTool{inner}, t.TempDir(), maxToolResultBytes)[0].Run(t.Context(), fantasy.ToolCall{ID: "call-1"})
	}

	t.Run("text and error responses", func(t *testing.T) {
		t.Parallel()
		for _, resp := range []fantasy.ToolResponse{
			fantasy.NewTextResponse("GITHUB_TOKEN=" + token),
			fantasy.NewTextErrorResponse("auth failed for " + token),
		} {
			got, err := run(t, &fakeTool{name: "bash", resp: resp})
			require.NoError(t, err)
			require.NotContains(t, got.Content, token)
			require.Contains(t, noIDs(got.Content), "[REDACTED:github-token]")
			require.Equal(t, resp.IsError, got.IsError)
		}
	})

	t.Run("returned errors", func(t *testing.T) {
		t.Parallel()
		_, err := run(t, &errTool{fakeTool: fakeTool{name: "mcp"}, err: errors.New("bad token " + token)})
		require.Error(t, err)
		require.NotContains(t, err.Error(), token)
	})

	t.Run("note survives the cap", func(t *testing.T) {
		t.Parallel()
		got, err := run(t, &fakeTool{name: "mcp", resp: fantasy.NewTextResponse(token + " " + strings.Repeat("x", maxToolResultBytes))})
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(got.Content, "[Crush hid 1 secret(s)"))
		require.NotContains(t, got.Content, "ghp_")
	})
}

type errTool struct {
	fakeTool
	err error
}

func (e *errTool) Run(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
	return fantasy.ToolResponse{}, e.err
}

func TestCapToolResultsHidesSecretsInMetadata(t *testing.T) {
	t.Parallel()

	token := fake("ghp_", 36)
	resp := fantasy.NewTextResponse("ok")
	resp.Metadata = `{"output":"GITHUB_TOKEN=` + token + `"}`
	tool := capToolResults([]fantasy.AgentTool{&fakeTool{name: "bash", resp: resp}}, t.TempDir(), maxToolResultBytes)[0]

	got, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1"})
	require.NoError(t, err)
	require.JSONEq(t, `{"output":"GITHUB_TOKEN=[REDACTED:github-token]"}`, noIDs(got.Metadata))

	got, err = tool.Run(redact.WithEnabled(t.Context(), false), fantasy.ToolCall{ID: "call-2"})
	require.NoError(t, err)
	require.Equal(t, resp.Metadata, got.Metadata)
}

// TestRedactedErrorKeepsItsChain verifies hiding a secret in a tool error
// leaves errors.Is able to see what it wraps, such as a cancel.
func TestRedactedErrorKeepsItsChain(t *testing.T) {
	t.Parallel()
	token := fake("ghp_", 36)
	inner := &errTool{fakeTool: fakeTool{name: "mcp"}, err: fmt.Errorf("call with %s: %w", token, context.Canceled)}
	_, err := capToolResults([]fantasy.AgentTool{inner}, t.TempDir(), maxToolResultBytes)[0].Run(t.Context(), fantasy.ToolCall{ID: "call-1"})
	require.ErrorIs(t, err, context.Canceled)
	require.NotContains(t, err.Error(), token)
}

// TestToolResultLimit verifies the cap scales with the context window
// within its floor and ceiling.
func TestToolResultLimit(t *testing.T) {
	t.Parallel()
	require.Equal(t, maxToolResultBytes, toolResultLimit(0))
	require.Equal(t, maxToolResultBytes, toolResultLimit(1_000_000))
	require.Equal(t, 13107, toolResultLimit(32768))
	require.Equal(t, minToolResultBytes, toolResultLimit(8192))
}

// TestTailUTF8 verifies the tail never starts inside a rune.
func TestTailUTF8(t *testing.T) {
	t.Parallel()
	require.Equal(t, "é", tailUTF8("aé", 2))
	require.Equal(t, "", tailUTF8("é", 1))
	require.Equal(t, "abc", tailUTF8("abc", 10))
}

// TestSmallLimitStillHidesWhatItKeeps verifies a small model's cap hides
// secrets in the head and tail it keeps of a large result, since redaction
// only scans the part the cap keeps.
func TestSmallLimitStillHidesWhatItKeeps(t *testing.T) {
	t.Parallel()
	head, tail := fake("ghp_", 36), fake("ghp_", 40)
	filler := strings.Repeat("log line without secrets\n", 40_000)
	resp := fantasy.NewTextResponse("TOKEN=" + head + "\n" + filler + "TOKEN=" + tail + "\n")
	tool := capToolResults([]fantasy.AgentTool{&fakeTool{name: "bash", resp: resp}}, t.TempDir(), minToolResultBytes)[0]
	got, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1"})
	require.NoError(t, err)
	require.Less(t, len(got.Content), 2*minToolResultBytes)
	require.NotContains(t, got.Content, "ghp_")
	require.Contains(t, got.Content, "[Crush hid 2 secret(s)")
}

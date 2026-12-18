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

	full := strings.Repeat("a", maxToolResultBytes) + strings.Repeat("b", 1<<20)
	inner := &fakeTool{name: "sourcegraph", resp: fantasy.NewTextResponse(full)}
	tool := capToolResults([]fantasy.AgentTool{inner}, t.TempDir())[0]

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: "sourcegraph"})
	require.NoError(t, err)
	require.Less(t, len(resp.Content), maxToolResultBytes+1024)
	require.True(t, strings.HasPrefix(resp.Content, strings.Repeat("a", maxToolResultBytes)))
	require.False(t, strings.Contains(resp.Content, "bb"))

	match := regexp.MustCompile(`Full output: (\S+)\]$`).FindStringSubmatch(resp.Content)
	require.Len(t, match, 2)
	spilled, err := os.ReadFile(match[1])
	require.NoError(t, err)
	require.Equal(t, full, string(spilled))
}

func TestCapToolResultsKeepsSmallResult(t *testing.T) {
	t.Parallel()

	inner := &fakeTool{name: "view", resp: fantasy.NewTextResponse("ok")}
	tool := capToolResults([]fantasy.AgentTool{inner}, t.TempDir())[0]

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
		return capToolResults([]fantasy.AgentTool{inner}, t.TempDir())[0].Run(t.Context(), fantasy.ToolCall{ID: "call-1"})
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
	tool := capToolResults([]fantasy.AgentTool{&fakeTool{name: "bash", resp: resp}}, t.TempDir())[0]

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
	_, err := capToolResults([]fantasy.AgentTool{inner}, t.TempDir())[0].Run(t.Context(), fantasy.ToolCall{ID: "call-1"})
	require.ErrorIs(t, err, context.Canceled)
	require.NotContains(t, err.Error(), token)
}

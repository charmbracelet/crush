package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/stretchr/testify/require"
)

func TestCapToolResultsBoundsOversizedResult(t *testing.T) {
	t.Parallel()

	const limit = 1000
	full := strings.Repeat("a", 2000) + strings.Repeat("m", 5000) + strings.Repeat("z", 2000)
	inner := &fakeTool{name: "bash", res: fantasyagent.Text(full)}
	tool := capToolResults([]fantasyagent.Tool{fakeAgentTool(inner)}, t.TempDir(), limit)[0]

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: "bash"})
	require.NoError(t, err)
	content := resultText(resp)
	require.Less(t, len(content), limit+512)
	require.True(t, strings.HasPrefix(content, strings.Repeat("a", limit/2)), "keeps the head")
	require.True(t, strings.HasSuffix(content, strings.Repeat("z", limit/2)), "keeps the tail, where results and errors are")
	require.NotContains(t, content, "mm")

	match := regexp.MustCompile(`Full output: (\S+);`).FindStringSubmatch(content)
	require.Len(t, match, 2)
	spilled, err := os.ReadFile(match[1])
	require.NoError(t, err)
	require.Equal(t, full, string(spilled))
}

func TestCapToolResultsKeepsSmallResult(t *testing.T) {
	t.Parallel()

	inner := &fakeTool{name: "view", res: fantasyagent.Text("ok")}
	tool := capToolResults([]fantasyagent.Tool{fakeAgentTool(inner)}, t.TempDir(), maxToolResultBytes)[0]

	resp, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: "view"})
	require.NoError(t, err)
	require.Equal(t, "ok", resultText(resp))
	require.Equal(t, "view", tool.Name)
}

func TestCapToolResultsHidesSecrets(t *testing.T) {
	t.Parallel()

	token := fake("ghp_", 36)
	run := func(t *testing.T, inner fantasyagent.Tool) (fantasyagent.Result, error) {
		t.Helper()
		return capToolResults([]fantasyagent.Tool{inner}, t.TempDir(), maxToolResultBytes)[0].Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: inner.Name})
	}

	t.Run("text and error responses", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			ft   *fakeTool
			werr bool
		}{
			{name: "text", ft: &fakeTool{name: "bash", res: fantasyagent.Text("GITHUB_TOKEN=" + token)}},
			{name: "error", ft: &fakeTool{name: "bash", res: fantasyagent.Text("auth failed for " + token), err: errors.New("auth failed for " + token)}, werr: true},
		} {
			got, err := run(t, fakeAgentTool(tc.ft))
			if tc.werr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			content := resultText(got)
			require.NotContains(t, content, token)
			require.Contains(t, noIDs(content), "[REDACTED:github-token]")
		}
	})

	t.Run("returned errors", func(t *testing.T) {
		t.Parallel()
		_, err := run(t, fakeAgentTool(&fakeTool{name: "mcp", err: errors.New("bad token " + token)}))
		require.Error(t, err)
		require.NotContains(t, err.Error(), token)
	})

	t.Run("note survives the cap", func(t *testing.T) {
		t.Parallel()
		ft := &fakeTool{name: "mcp", res: fantasyagent.Text(token + " " + strings.Repeat("x", maxToolResultBytes))}
		got, err := run(t, fakeAgentTool(ft))
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(resultText(got), "[Crush hid 1 secret(s)"))
		require.NotContains(t, resultText(got), "ghp_")
	})
}

func TestCapToolResultsHidesSecretsInMetadata(t *testing.T) {
	t.Parallel()

	token := fake("ghp_", 36)
	inner := &fakeTool{name: "bash", res: fantasyagent.Text("ok")}
	inner.res.Meta = `{"output":"GITHUB_TOKEN=` + token + `"}`
	tool := capToolResults([]fantasyagent.Tool{fakeAgentTool(inner)}, t.TempDir(), maxToolResultBytes)[0]

	got, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1"})
	require.NoError(t, err)
	meta, _ := got.Meta.(string)
	require.JSONEq(t, `{"output":"GITHUB_TOKEN=[REDACTED:github-token]"}`, noIDs(meta))

	got, err = tool.Run(redact.WithEnabled(t.Context(), false), fantasy.ToolCall{ID: "call-2"})
	require.NoError(t, err)
	meta, _ = got.Meta.(string)
	require.Equal(t, inner.res.Meta, meta)
}

// TestRedactedErrorKeepsItsChain verifies hiding a secret in a tool error
// leaves errors.Is able to see what it wraps, such as a cancel.
func TestRedactedErrorKeepsItsChain(t *testing.T) {
	t.Parallel()
	token := fake("ghp_", 36)
	inner := &fakeTool{name: "mcp", err: fmt.Errorf("call with %s: %w", token, context.Canceled)}
	_, err := capToolResults([]fantasyagent.Tool{fakeAgentTool(inner)}, t.TempDir(), maxToolResultBytes)[0].Run(t.Context(), fantasy.ToolCall{ID: "call-1"})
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
	inner := &fakeTool{name: "bash", res: fantasyagent.Text("TOKEN=" + head + "\n" + filler + "TOKEN=" + tail + "\n")}
	tool := capToolResults([]fantasyagent.Tool{fakeAgentTool(inner)}, t.TempDir(), minToolResultBytes)[0]
	got, err := tool.Run(t.Context(), fantasy.ToolCall{ID: "call-1"})
	require.NoError(t, err)
	content := resultText(got)
	require.Less(t, len(content), 2*minToolResultBytes)
	require.NotContains(t, content, "ghp_")
	require.Contains(t, content, "[Crush hid 2 secret(s)")
}

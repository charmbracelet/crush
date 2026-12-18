package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

func TestOnlyAllowedToolsHidesFetchSubagentTools(t *testing.T) {
	t.Parallel()

	stub := func(name string) fantasy.AgentTool {
		return fantasy.NewAgentTool(name, "stub", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse(""), nil
		})
	}
	all := []fantasy.AgentTool{stub("glob"), stub("grep"), stub("view"), stub("sourcegraph")}

	got := onlyAllowedTools(all, []string{"bash", "grep", "edit"})

	var names []string
	for _, tool := range got {
		names = append(names, tool.Info().Name)
	}
	require.Equal(t, []string{"grep"}, names)
}

func TestAgenticFetchPromptNamesOnlyGivenReadTools(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	cfg, err := config.Init(t.Context(), env.workingDir, "", false)
	require.NoError(t, err)

	build := func(names ...string) string {
		p, err := prompt.NewPrompt("agentic_fetch", string(agenticFetchPromptTmpl), prompt.WithToolNames(names))
		require.NoError(t, err)
		out, err := p.Build(t.Context(), "mock", "mock-model", cfg)
		require.NoError(t, err)
		return out
	}

	require.Contains(t, build("web_fetch", "view", "grep"), "use the grep and view tools")
	require.Contains(t, build("web_fetch", "view"), "use the view tool")
	grepOnly := build("web_fetch", "grep")
	require.NotContains(t, grepOnly, "use the grep")
	require.NotContains(t, grepOnly, "save it to a file")
	require.Contains(t, grepOnly, "Analyze the content provided inline")
	require.Contains(t, grepOnly, "truncated if large")
	none := build("web_fetch")
	require.NotContains(t, none, "use the grep")
	require.NotContains(t, none, "use the view")
	require.Contains(t, none, "Analyze the content provided inline")
}

func TestFetchSubagentWebFetchFollowsAllowedReaders(t *testing.T) {
	t.Parallel()

	page := strings.Repeat("a", tools.LargeContentThreshold) + strings.Repeat("b", 100)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)

	env := testEnv(t)
	coord := newTestCoordinator(t, env, "test-provider", config.ProviderConfig{})

	// fetch builds the subagent's tools the way agentic_fetch does and runs
	// its web_fetch on a large page, returning the result and whether a
	// copy was saved.
	fetch := func(t *testing.T, allowed ...string) (fantasy.AgentTool, string, bool) {
		t.Helper()
		tmpDir := t.TempDir()
		var webFetch fantasy.AgentTool
		for _, tool := range coord.fetchSubagentTools(tmpDir, server.Client(), allowed) {
			if tool.Info().Name == tools.WebFetchToolName {
				webFetch = tool
			}
		}
		require.NotNil(t, webFetch)

		input, err := json.Marshal(tools.WebFetchParams{URL: server.URL})
		require.NoError(t, err)
		resp, err := webFetch.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: tools.WebFetchToolName, Input: string(input)})
		require.NoError(t, err)
		require.False(t, resp.IsError, resp.Content)

		entries, err := os.ReadDir(tmpDir)
		require.NoError(t, err)
		return webFetch, resp.Content, len(entries) > 0
	}

	t.Run("grep only inlines", func(t *testing.T) {
		t.Parallel()

		webFetch, content, saved := fetch(t, tools.GrepToolName, tools.AgenticFetchToolName)
		require.False(t, saved, "grep alone cannot read a saved page, so none should be written")
		require.NotContains(t, content, "saved to")
		require.Contains(t, content, "truncated to its first 50000 of 50100 bytes")
		require.Contains(t, webFetch.Info().Description, "truncated to their first 50KB.")
	})

	t.Run("view and grep save to a file", func(t *testing.T) {
		t.Parallel()

		webFetch, content, saved := fetch(t, tools.ViewToolName, tools.GrepToolName, tools.AgenticFetchToolName)
		require.True(t, saved)
		require.Contains(t, content, "Use the view and grep tools to analyze this file.")
		require.Contains(t, webFetch.Info().Description, "saved to a temp file for view and grep.")
	})
}

func TestAgenticFetchSubagentRunsWithoutPanicking(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("hello"))
	}))
	t.Cleanup(server.Close)

	c, env := newOverrideTestCoordinator(t)
	ctx := t.Context()
	require.NoError(t, os.MkdirAll(c.cfg.Config().Options.DataDirectory, 0o755))

	tool, err := c.agenticFetchTool(ctx, server.Client(), nil)
	require.NoError(t, err)

	parent, err := env.sessions.Create(ctx, "parent")
	require.NoError(t, err)
	assistant, err := env.messages.Create(ctx, parent.ID, message.CreateMessageParams{
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "fetching"}},
	})
	require.NoError(t, err)
	callCtx := context.WithValue(ctx, tools.SessionIDContextKey, parent.ID)
	callCtx = context.WithValue(callCtx, tools.MessageIDContextKey, assistant.ID)

	input, err := json.Marshal(tools.AgenticFetchParams{URL: server.URL, Prompt: "summarize"})
	require.NoError(t, err)

	callCtx, cancel := context.WithTimeout(callCtx, 2*time.Second)
	defer cancel()
	resp, err := tool.Run(callCtx, fantasy.ToolCall{ID: "f1", Name: tools.AgenticFetchToolName, Input: string(input)})
	require.NoError(t, err)
	require.True(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "Failed to generate response")
}

package agent

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOnlyAllowedToolsHidesFetchSubagentTools(t *testing.T) {
	t.Parallel()

	stub := func(name string) fantasyagent.Tool {
		return fantasyagent.NewTool(name, "stub", func(context.Context, struct{}) (string, error) {
			return "", nil
		})
	}
	all := []fantasyagent.Tool{stub("glob"), stub("grep"), stub("view"), stub("sourcegraph")}

	got := onlyAllowedTools(all, []string{"bash", "grep", "edit"})

	var names []string
	for _, tool := range got {
		names = append(names, tool.Name)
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
	fetch := func(t *testing.T, allowed ...string) (fantasyagent.Tool, string, bool) {
		t.Helper()
		tmpDir := t.TempDir()
		var webFetch *fantasyagent.Tool
		all := coord.fetchSubagentTools(tmpDir, server.Client(), allowed, Model{})
		for i := range all {
			if all[i].Name == tools.WebFetchToolName {
				webFetch = &all[i]
			}
		}
		require.NotNil(t, webFetch)

		input, err := json.Marshal(tools.WebFetchParams{URL: server.URL})
		require.NoError(t, err)
		resp, err := webFetch.Run(t.Context(), fantasy.ToolCall{ID: "call-1", Name: tools.WebFetchToolName, Input: input})
		require.NoError(t, err)
		require.NoError(t, err, resultText(resp))

		entries, err := os.ReadDir(tmpDir)
		require.NoError(t, err)
		return *webFetch, resultText(resp), len(entries) > 0
	}

	t.Run("grep only inlines", func(t *testing.T) {
		t.Parallel()

		webFetch, content, saved := fetch(t, tools.GrepToolName, tools.AgenticFetchToolName)
		require.False(t, saved, "grep alone cannot read a saved page, so none should be written")
		require.NotContains(t, content, "saved to")
		require.Contains(t, content, "truncated to its first 50000 of 50100 bytes")
		require.Contains(t, webFetch.Description, "truncated to their first 50KB.")
	})

	t.Run("view and grep save to a file", func(t *testing.T) {
		t.Parallel()

		webFetch, content, saved := fetch(t, tools.ViewToolName, tools.GrepToolName, tools.AgenticFetchToolName)
		require.True(t, saved)
		require.Contains(t, content, "Use the view and grep tools to analyze this file.")
		require.Contains(t, webFetch.Description, "saved to a temp file for view and grep.")
	})
}

// A fetch subagent reads the MCP server states at the start of its turn, so
// building one without the coordinator's manager crashed the run.
func TestFetchSubAgentCarriesMCPManager(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	coord := newTestCoordinator(t, env, "test-provider", config.ProviderConfig{})

	agent, ok := coord.fetchSubAgent("session", "prompt", nil).(*sessionAgent)
	require.True(t, ok)
	require.Same(t, coord.mcp, agent.mcp)
}

// A fetch that moves to the background is still using its directory after the
// tool call returned.
func TestAgenticFetchKeepsDirectoryWhileInBackground(t *testing.T) {
	t.Parallel()
	requested := make(chan struct{}, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // Lets the server notice the client leave.
		select {
		case requested <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	t.Cleanup(provider.Close)

	c, env := newOverrideTestCoordinator(t)
	require.NoError(t, os.MkdirAll(c.cfg.Config().Options.DataDirectory, 0o755))
	c.interactive = true
	c.backgroundAfter = time.Millisecond
	mock, ok := c.cfg.Config().Providers.Get("mock")
	require.True(t, ok)
	mock.BaseURL = provider.URL
	c.cfg.Config().Providers.Set("mock", mock)
	require.NoError(t, c.rebuildModels(t.Context()))
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)

	tool, err := c.agenticFetchTool(t.Context(), nil, []string{tools.ViewToolName})
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, parent.ID)
	ctx = context.WithValue(ctx, tools.MessageIDContextKey, "msg-1")
	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: tools.AgenticFetchToolName, Input: jsontext.Value(`{"prompt":"look it up"}`)})
	require.NoError(t, err)
	require.Contains(t, resultText(resp), "moved to the background")
	receive(t, requested, "the subagent's request")

	dirs := func() []string {
		found, err := filepath.Glob(filepath.Join(c.cfg.Config().Options.DataDirectory, "crush-fetch-*"))
		require.NoError(t, err)
		return found
	}
	require.Len(t, dirs(), 1, "the running subagent still needs its directory")
	c.stopAllDispatched(stopForShutdown, 10*time.Second)
	require.Empty(t, dirs(), "the directory goes when the run ends")
}

package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/permission/testutil"
	"github.com/charmbracelet/crush/internal/skills"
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

func TestGrepFilesystemRootByAgentScope(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		isSubAgent bool
		fetch      bool
	}{
		{name: "top-level"},
		{name: "task", isSubAgent: true},
		{name: "fetch", isSubAgent: true, fetch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			cfg, err := config.Init(t.Context(), workspace, "", false)
			require.NoError(t, err)

			// Deny unexpected outside requests so a regression never scans a real root.
			perms := testutil.NewRecordingPermissionService(false)
			c := &coordinator{cfg: cfg, permissions: perms, skillsMgr: skills.NewManager(nil, nil, nil)}
			allowed := []string{tools.GrepToolName}
			scope := workspace
			var built []fantasy.AgentTool
			if tc.fetch {
				scope = t.TempDir()
				built = c.fetchSubagentTools(scope, nil, allowed)
			} else {
				built, err = c.buildTools(t.Context(), config.Agent{AllowedTools: allowed}, tc.isSubAgent)
				require.NoError(t, err)
			}

			var grep fantasy.AgentTool
			for _, tool := range built {
				if tool.Info().Name == tools.GrepToolName {
					grep = tool
					break
				}
			}
			require.NotNil(t, grep)

			const needle = "delegated grep needle"
			const fileName = "notes.md"
			dir := filepath.Join(scope, "scoped")
			require.NoError(t, os.Mkdir(dir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, fileName), []byte(needle+"\n"), 0o644))

			runGrep := func(path string) fantasy.ToolResponse {
				t.Helper()
				input, err := json.Marshal(tools.GrepParams{Pattern: needle, Path: path, Include: fileName})
				require.NoError(t, err)
				ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "session")
				resp, err := grep.Run(ctx, fantasy.ToolCall{ID: "grep-call", Name: tools.GrepToolName, Input: string(input)})
				require.NoError(t, err)
				return resp
			}

			for _, path := range []string{"", "scoped"} {
				resp := runGrep(path)
				require.False(t, resp.IsError, resp.Content)
				require.Contains(t, resp.Content, fileName)
				require.Contains(t, resp.Content, needle)
			}
			require.Empty(t, perms.Requests())

			volumeRoot := filepath.VolumeName(scope) + string(filepath.Separator)
			relativeRoot, err := filepath.Rel(scope, volumeRoot)
			require.NoError(t, err)
			rootPaths := []string{"/", "/./", volumeRoot, relativeRoot}
			for _, path := range rootPaths {
				resp := runGrep(path)
				require.True(t, resp.IsError, path)
				if tc.isSubAgent {
					require.Contains(t, resp.Content, "Cannot grep a filesystem root", path)
					require.Contains(t, resp.Content, strconv.Quote(scope))
				} else {
					require.True(t, resp.StopTurn, path)
				}
			}
			if tc.isSubAgent {
				require.Empty(t, perms.Requests(), "reject delegated root searches before asking permission")
				require.True(t, runGrep(t.TempDir()).StopTurn, "normal outside paths still ask permission")
				require.Len(t, perms.Requests(), 1)
			} else {
				require.Len(t, perms.Requests(), len(rootPaths))
			}
		})
	}
}

package agent

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/stretchr/testify/require"
)

// A pinned turn driven through coordinator.run bakes the session's model
// into the bash trailer and serves crush_info the same model from the tool
// context.
func TestPinnedRunUsesSessionModelInTools(t *testing.T) {
	t.Parallel()

	const chunk = `{"id":"c","object":"chat.completion.chunk","created":0,"model":"other-model","choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`
	const toolChunk = `{"id":"c","object":"chat.completion.chunk","created":0,"model":"other-model","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"crush_info","arguments":"{}"}}]},"finish_reason":null}]}`

	// The first turn request asks for a crush_info call; every later
	// request, including title generation, finishes with text.
	var askedForTool atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		if !strings.Contains(string(body), "Generate a concise title") && askedForTool.CompareAndSwap(false, true) {
			fmt.Fprintf(w, "data: "+toolChunk+"\n\n")
			fmt.Fprintf(w, "data: "+chunk+"\n\n", `{}`, `"tool_calls"`)
		} else {
			fmt.Fprintf(w, "data: "+chunk+"\n\n", `{"role":"assistant","content":"done"}`, "null")
			fmt.Fprintf(w, "data: "+chunk+"\n\n", `{}`, `"stop"`)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)

	coord, env := newProviderCoordinator(t, srv.URL)
	sess, err := env.sessions.Create(t.Context(), "pinned")
	require.NoError(t, err)
	require.NoError(t, coord.SetSessionModel(t.Context(), sess.ID, config.SelectedModel{Provider: "other", Model: "other-model"}))

	_, err = coord.run(t.Context(), nil, nil, sess.ID, "report your model")
	require.NoError(t, err)

	bash := bashToolOf(t, coord.mainAgent)
	require.NotNil(t, bash)
	require.Contains(t, bash.Info().Description, "Assisted-by: Crush:other-model")
	require.NotContains(t, bash.Info().Description, "Assisted-by: Crush:mock-reasoner")

	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var infoOutput string
	for _, msg := range msgs {
		for _, part := range msg.Parts {
			if tr, ok := part.(message.ToolResult); ok && tr.Name == tools.CrushInfoToolName {
				infoOutput = tr.Content
			}
		}
	}
	require.NotEmpty(t, infoOutput, "the run called crush_info")
	require.Contains(t, infoOutput, "large = other-model (other)")
	require.NotContains(t, infoOutput, "large = mock-reasoner (mock)")
}

// newProviderCoordinator returns a coordinator whose models are all served by
// the OpenAI-compatible server at url. The project has the given Lua plugins,
// called plugin1 and so on.
func newProviderCoordinator(t *testing.T, url string, plugins ...string) (*coordinator, fakeEnv) {
	t.Helper()
	env := testEnv(t)
	for i, source := range plugins {
		file := filepath.Join(env.workingDir, ".crush", "plugins", fmt.Sprintf("plugin%d.lua", i+1))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte(source), 0o644))
	}
	crushJSON := fmt.Sprintf(`{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true},
  "providers": {
    "mock": {"id": "mock", "name": "Mock", "type": "openai-compat",
      "base_url": %q, "api_key": "k",
      "models": [{"id": "mock-model", "name": "M", "context_window": 200000, "default_max_tokens": 128},
                 {"id": "mock-reasoner", "name": "R", "context_window": 200000, "default_max_tokens": 128}]},
    "other": {"id": "other", "name": "Other", "type": "openai-compat",
      "base_url": %q, "api_key": "k",
      "models": [{"id": "other-model", "name": "O", "context_window": 200000, "default_max_tokens": 128}]}
  },
  "models": {"large": {"provider": "mock", "model": "mock-reasoner"},
             "small": {"provider": "mock", "model": "mock-model"}}
}`, url, url)
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "crush.json"), []byte(crushJSON), 0o644))

	cfg, err := config.Init(t.Context(), env.workingDir, "", false)
	require.NoError(t, err)
	cfg.SetupAgents()

	coord := &coordinator{
		mcp:         mcp.NewManager(cfg),
		cfg:         cfg,
		sessions:    env.sessions,
		messages:    env.messages,
		permissions: env.permissions,
		history:     env.history,
		filetracker: *env.filetracker,
		agents:      make(map[string]SessionAgent),
	}
	p, err := loadPrompt(cfg, "coder", prompt.WithWorkingDir(env.workingDir))
	require.NoError(t, err)
	agent, err := coord.buildAgent(t.Context(), &coord.readyWg, p, cfg.Config().Agents[config.AgentCoder], false)
	require.NoError(t, err)
	coord.mainAgent = agent
	coord.mainAgentName = config.AgentCoder
	coord.agents[config.AgentCoder] = agent
	require.NoError(t, coord.readyWg.Wait())

	return coord, env
}

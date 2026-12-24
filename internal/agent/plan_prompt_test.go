package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// TestPlanPromptListsConfiguredTools verifies the plan system prompt
// advertises the tools the plan agent is actually given. The list is
// generated from the effective tool names rather than hard-coded, so the
// prompt can never promise a tool the user disabled or the run mode
// withheld.
func TestPlanPromptListsConfiguredTools(t *testing.T) {
	env := testEnv(t)

	// Minimal hermetic config so config.Init and the prompt build both
	// succeed without touching the user's real provider config.
	crushJSON := `{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true},
  "providers": {"mock": {"id": "mock", "name": "Mock", "type": "openai",
    "base_url": "http://127.0.0.1:9/v1", "api_key": "test-key",
    "models": [{"id": "mock-model", "name": "Mock", "context_window": 200000, "default_max_tokens": 128}]}},
  "models": {"large": {"provider": "mock", "model": "mock-model"},
             "small": {"provider": "mock", "model": "mock-model"}}
}`
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "crush.json"), []byte(crushJSON), 0o644))

	cfg, err := config.Init(t.Context(), env.workingDir, "", false)
	require.NoError(t, err)
	cfg.Config().Options.EnabledTools = config.OptInToolNames()
	cfg.SetupAgents()

	// buildPrompt renders the plan prompt as the coordinator would for the
	// given run mode, so the advertised list goes through the same gate
	// that decides which tools are attached.
	buildPrompt := func(t *testing.T, interactive bool) string {
		t.Helper()
		c := &coordinator{cfg: cfg, interactive: interactive}
		planCfg := cfg.Config().Agents[config.AgentPlan]
		p, err := loadPrompt(cfg, "plan",
			prompt.WithWorkingDir(env.workingDir),
			prompt.WithToolNames(c.effectiveToolNames(planCfg, false)),
		)
		require.NoError(t, err)
		systemPrompt, err := p.Build(context.Background(), "mock", "mock-model", cfg)
		require.NoError(t, err)
		return systemPrompt
	}

	// Interactive: subagents report back on their own, so the detached
	// pair is advertised and the blocking tool is not.
	require.Contains(t, buildPrompt(t, true),
		"Your available tools are: agent_dispatch, agent_send, agent_status, agent_stop, lsp_symbols, lsp_definition, lsp_call_hierarchy, glob, grep, ls, question, sourcegraph, view.")

	// Headless: nothing is left to receive a later report, so delegation
	// blocks instead, and there is nobody to answer a question.
	require.Contains(t, buildPrompt(t, false),
		"Your available tools are: agent, lsp_symbols, lsp_definition, lsp_call_hierarchy, glob, grep, ls, sourcegraph, view.")

	// A tool the user disabled disappears from the advertised list.
	// (The word "question" still appears elsewhere in the prompt's rules,
	// so assert on the exact generated tools line instead.)
	cfg.Config().Options.DisabledTools = []string{"question"}
	cfg.SetupAgents()
	systemPrompt := buildPrompt(t, true)
	require.Contains(t, systemPrompt,
		"Your available tools are: agent_dispatch, agent_send, agent_status, agent_stop, lsp_symbols, lsp_definition, lsp_call_hierarchy, glob, grep, ls, sourcegraph, view.")
	require.NotContains(t, systemPrompt, "ls, question,")
}

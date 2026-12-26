package agent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// TestCoderPromptRespectsDisabledEditTools verifies that the coder system
// prompt only advertises edit tools that are actually enabled for the agent.
func TestCoderPromptRespectsDisabledEditTools(t *testing.T) {
	t.Parallel()

	env := testEnv(t)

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

	buildPrompt := func(t *testing.T, disabled []string) string {
		t.Helper()
		cfg.Config().Options.DisabledTools = disabled
		cfg.SetupAgents()

		c := &coordinator{cfg: cfg, interactive: true}
		coderCfg := cfg.Config().Agents[config.AgentCoder]
		p, err := loadPrompt(cfg, "coder",
			prompt.WithWorkingDir(env.workingDir),
			prompt.WithToolNames(c.effectiveToolNames(coderCfg, false)),
		)
		require.NoError(t, err)
		systemPrompt, err := p.Build(t.Context(), "mock", "mock-model", cfg)
		require.NoError(t, err)
		return systemPrompt
	}

	// Default: all edit tools are listed.
	defaultPrompt := buildPrompt(t, nil)
	require.Contains(t, defaultPrompt, "**Available edit tools:**")
	require.Contains(t, defaultPrompt, "- `edit` - Find/replace in a file (exact text matching); pass `edits`")
	require.NotContains(t, defaultPrompt, "multiedit")
	require.Contains(t, defaultPrompt, "- `write` - Create/overwrite entire file")
	require.Contains(t, defaultPrompt, "- `lsp_replace_symbol` -")
	require.Contains(t, defaultPrompt, "- `lsp_rename` -")
	require.Contains(t, defaultPrompt, "Use 'edit' instead.")
	require.Contains(t, defaultPrompt, "Fall back to `edit` for:")
	require.Contains(t, defaultPrompt, "If an edit fails with")

	// Disabling edit removes it and its find/replace guidance while keeping
	// the remaining edit tools.
	noEdit := buildPrompt(t, []string{"edit"})
	require.Contains(t, noEdit, "**Available edit tools:**")
	require.NotContains(t, noEdit, "- `edit` -")
	require.Contains(t, noEdit, "- `write` - Create/overwrite entire file")
	require.NotContains(t, noEdit, "Use 'edit' instead.")
	require.NotContains(t, noEdit, "Fall back to `edit`")
	require.NotContains(t, noEdit, "If an edit fails with")

	// Disabling all edit tools omits the available edit tools header.
	noEditTools := buildPrompt(t, []string{"edit", "write", "lsp_replace_symbol", "lsp_rename"})
	require.NotContains(t, noEditTools, "**Available edit tools:**")
	require.NotContains(t, noEditTools, "- `write` -")

	// With LSP off, the LSP tools are never attached, so the prompt must not
	// advertise them.
	cfg.Config().Options.AutoLSP = new(false)
	noLSP := buildPrompt(t, nil)
	require.NotContains(t, noLSP, "- `lsp_replace_symbol` -")
	require.NotContains(t, noLSP, "**Prefer LSP tools when available:**")
	require.Contains(t, noLSP, "- `edit` - Find/replace in a file (exact text matching)")
}

// TestCoderPromptCompact verifies that the compact coder prompt is the
// default, that compact_prompt=false restores the full one, and that only
// small-context models drop the optional tools.
func TestCoderPromptCompact(t *testing.T) {
	t.Parallel()

	env := testEnv(t)

	crushJSON := `{
  "options": {"disable_default_providers": true, "disable_provider_auto_update": true},
  "providers": {"mock": {"id": "mock", "name": "Mock", "type": "openai",
    "base_url": "http://127.0.0.1:9/v1", "api_key": "test-key",
    "models": [{"id": "big", "name": "Big", "context_window": 200000, "default_max_tokens": 128},
               {"id": "small", "name": "Small", "context_window": 32768, "default_max_tokens": 128}]}},
  "models": {"large": {"provider": "mock", "model": "big"},
             "small": {"provider": "mock", "model": "small"}}
}`
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "crush.json"), []byte(crushJSON), 0o644))

	cfg, err := config.Init(t.Context(), env.workingDir, "", false)
	require.NoError(t, err)
	cfg.SetupAgents()

	c := &coordinator{cfg: cfg, interactive: true}
	coderCfg := cfg.Config().Agents[config.AgentCoder]
	p, err := loadPrompt(cfg, "coder",
		prompt.WithWorkingDir(env.workingDir),
		prompt.WithToolNames(c.effectiveToolNames(coderCfg, false)),
	)
	require.NoError(t, err)

	// The provider is the backend's name, as fantasy reports it, which is
	// not the config ID: the prompt must not depend on looking it up.
	build := func(t *testing.T, contextWindow int64) string {
		t.Helper()
		model := Model{CatwalkCfg: catwalk.Model{ContextWindow: contextWindow}}
		s, err := p.Build(t.Context(), "openai-compat", "local-model", cfg, c.omittedTools(model)...)
		require.NoError(t, err)
		return s
	}
	requireCompact := func(t *testing.T, s string, compact bool) {
		t.Helper()
		// The core survives in both forms.
		require.Contains(t, s, "<critical_rules>")
		require.Contains(t, s, "<communication_style>")
		require.Contains(t, s, "<editing_files>")
		require.Contains(t, s, "<env>")
		// Tool-use guidance stays: without it some models write tool calls
		// as plain text instead of making them.
		require.Contains(t, s, "<tool_usage>")
		for _, extended := range []string{
			"<workflow>", "<decision_making>", "<error_handling>", "<memory_instructions>",
			"<code_conventions>", "<testing>",
			"<proactiveness>", "<final_answers>", "<task_completion>", "<code_references>",
		} {
			if compact {
				require.NotContains(t, s, extended)
			} else {
				require.Contains(t, s, extended)
			}
		}
	}

	// Compact is the default for every model; only small ones also lose
	// the optional tools, so their prompt stops advertising them.
	big, small := build(t, 200000), build(t, 32768)
	requireCompact(t, big, true)
	requireCompact(t, small, true)
	// LSP tools may be opt-in; whenever the agent has them, only the large
	// model's prompt advertises them.
	if slices.Contains(c.effectiveToolNames(coderCfg, false), "lsp_replace_symbol") {
		require.Contains(t, big, "`lsp_replace_symbol`")
	}
	require.NotContains(t, small, "`lsp_replace_symbol`")

	cfg.Config().Options.CompactPrompt = new(false)
	full := build(t, 200000)
	requireCompact(t, full, false)
	require.Contains(t, full, "- Read the relevant context of a file before editing it")
	require.NotContains(t, full, "Read entire file before editing it")
	require.Less(t, len(big), len(full)*2/3)
	// Turning compact off also keeps every tool for small models.
	fullSmall := build(t, 32768)
	requireCompact(t, fullSmall, false)
	if slices.Contains(c.effectiveToolNames(coderCfg, false), "lsp_replace_symbol") {
		require.Contains(t, fullSmall, "`lsp_replace_symbol`")
	}
}

// TestBuildToolsCompactOmitsOptionalTools verifies that only small-context
// models are built without the optional tools.
func TestBuildToolsCompactOmitsOptionalTools(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	c.interactive = true
	agentCfg := c.cfg.Config().Agents[config.AgentCoder]

	names := func(t *testing.T, contextWindow int64) []string {
		t.Helper()
		model := Model{CatwalkCfg: catwalk.Model{ContextWindow: contextWindow}}
		built, err := c.buildTools(t.Context(), agentCfg, false, model)
		require.NoError(t, err)
		var out []string
		for _, tl := range built {
			out = append(out, tl.Info().Name)
		}
		return out
	}

	// A large model keeps every tool under the default compact prompt.
	large := names(t, 200000)
	require.Contains(t, large, "sourcegraph")

	small := names(t, 32768)
	for _, omitted := range compactOmittedTools {
		require.NotContains(t, small, omitted)
	}
	// Interactive sessions reach subagents only through dispatch.
	require.Contains(t, small, AgentDispatchToolName)
	require.Contains(t, small, "bash")
	require.Contains(t, small, "edit")
	require.Less(t, len(small), len(large))

	c.cfg.Config().Options.CompactPrompt = new(false)
	require.Contains(t, names(t, 32768), "sourcegraph")
}

// TestBuildToolsSizesViewToTheWindow verifies a small-window model gets a
// view tool that reads 100 lines by default and a larger one keeps 200.
func TestBuildToolsSizesViewToTheWindow(t *testing.T) {
	t.Parallel()
	c, _ := newOverrideTestCoordinator(t)
	agentCfg := c.cfg.Config().Agents[config.AgentCoder]

	viewDescription := func(t *testing.T, contextWindow int64) string {
		t.Helper()
		built, err := c.buildTools(t.Context(), agentCfg, false, Model{CatwalkCfg: catwalk.Model{ContextWindow: contextWindow}})
		require.NoError(t, err)
		for _, tl := range built {
			if tl.Info().Name == tools.ViewToolName {
				return tl.Info().Description
			}
		}
		t.Fatal("no view tool")
		return ""
	}
	require.Contains(t, viewDescription(t, 16*1024), "default 100,")
	require.Contains(t, viewDescription(t, 16*1024+1), "default 200,")
	require.Contains(t, viewDescription(t, 200000), "default 200,")
	require.Contains(t, viewDescription(t, 0), "default 200,", "an unknown window keeps the default")

	// The fetch subagent runs on the small model and sizes view to it.
	for _, tl := range c.fetchSubagentTools(t.TempDir(), nil, []string{tools.ViewToolName}, Model{CatwalkCfg: catwalk.Model{ContextWindow: 16 * 1024}}) {
		if tl.Info().Name == tools.ViewToolName {
			require.Contains(t, tl.Info().Description, "default 100,")
		}
	}
}

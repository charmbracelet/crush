package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// writeAgentFile writes a custom agent Markdown file under dir.
func writeAgentFile(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
}

// setupAgentsWithDir builds a bare config whose only agent path is dir and runs
// SetupAgents on it.
func setupAgentsWithDir(t *testing.T, dir string) *Config {
	t.Helper()
	cfg := &Config{Options: &Options{AgentsPaths: []string{dir}}}
	cfg.SetupAgents()
	return cfg
}

func TestSetupAgentsMergesCustomSubagent(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeAgentFile(t, dir, "reviewer.md", `---
description: Reviews code changes
base: task
mode: subagent
tools: [read, grep]
---
Review carefully.
`)

	cfg := setupAgentsWithDir(t, dir)
	agent, ok := cfg.Agents["reviewer"]
	require.True(t, ok)
	require.Equal(t, AgentModeSubagent, agent.Mode)
	require.Equal(t, AgentTask, agent.BasePrompt)
	require.Equal(t, "Review carefully.", agent.SystemPrompt)
	require.Equal(t, []string{"read", "grep"}, agent.AllowedTools)
	require.Equal(t, SelectedModelTypeLarge, agent.Model)
	require.NotEmpty(t, agent.SourcePath)
}

func TestSetupAgentsMergesCustomPrimary(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeAgentFile(t, dir, "planner.md", `---
name: planner
description: Plans changes
mode: primary
---
Make a plan.
`)

	cfg := setupAgentsWithDir(t, dir)
	agent, ok := cfg.Agents["planner"]
	require.True(t, ok)
	require.Equal(t, AgentModeAgent, agent.Mode)
	// A primary defaults its base to the coder.
	require.Equal(t, AgentCoder, agent.BasePrompt)
	require.Equal(t, "planner", agent.Name)
}

func TestSetupAgentsCustomInheritsBaseTools(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeAgentFile(t, dir, "child.md", `---
description: Inherits task tools
base: task
---
Body.
`)

	cfg := setupAgentsWithDir(t, dir)
	agent, ok := cfg.Agents["child"]
	require.True(t, ok)
	require.Equal(t, cfg.Agents[AgentTask].AllowedTools, agent.AllowedTools)
}

func TestSetupAgentsCustomResolvesCustomBase(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeAgentFile(t, dir, "base.md", `---
description: Base custom
mode: primary
tools: [read]
---
Base body.
`)
	writeAgentFile(t, dir, "derived.md", `---
description: Derived custom
base: base
mode: primary
---
Derived body.
`)

	cfg := setupAgentsWithDir(t, dir)
	derived, ok := cfg.Agents["derived"]
	require.True(t, ok)
	// A custom base resolves through to its built-in prompt scaffold.
	require.Equal(t, AgentCoder, derived.BasePrompt)
	require.Equal(t, []string{"read"}, derived.AllowedTools)
}

func TestSetupAgentsSkipsReservedIDs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeAgentFile(t, dir, "coder.md", `---
description: Shadows the coder
mode: primary
---
Body.
`)

	cfg := setupAgentsWithDir(t, dir)
	// The built-in coder must survive untouched.
	require.Equal(t, "Coder", cfg.Agents[AgentCoder].Name)
}

func TestSetupAgentsSkipsInvalidModelRef(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeAgentFile(t, dir, "bad.md", `---
description: Bad model
model: no-slash-here
---
Body.
`)

	cfg := setupAgentsWithDir(t, dir)
	require.NotContains(t, cfg.Agents, "bad")
}

func TestSetupAgentsSkipsBaseCycle(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeAgentFile(t, dir, "a.md", `---
description: A
base: b
---
A body.
`)
	writeAgentFile(t, dir, "b.md", `---
description: B
base: a
---
B body.
`)

	cfg := setupAgentsWithDir(t, dir)
	require.NotContains(t, cfg.Agents, "a")
	require.NotContains(t, cfg.Agents, "b")
}

func TestSetupAgentsParsesModelRef(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeAgentFile(t, dir, "modeled.md", `---
description: Has a model
model: anthropic/claude#high
---
Body.
`)

	cfg := setupAgentsWithDir(t, dir)
	agent, ok := cfg.Agents["modeled"]
	require.True(t, ok)
	require.NotNil(t, agent.ModelSelection)
	require.Equal(t, "anthropic", agent.ModelSelection.Provider)
	require.Equal(t, "claude", agent.ModelSelection.Model)
	require.Equal(t, "high", agent.ModelSelection.ReasoningEffort)
	require.Equal(t, "high", agent.ModelEffort)
}

package agent

import (
	"testing"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/assert"
)

// TestCustomReadOnly pins the plan-mode gate: only an explicit, fully
// read-only tool list may run under a read-only parent. A nil list means every
// tool, so it is never safe.
func TestCustomReadOnly(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		tools []string
		want  bool
	}{
		{name: "nil means every tool", tools: nil, want: false},
		{name: "read only", tools: []string{"read"}, want: true},
		{name: "search tools", tools: []string{"read", "grep", "glob"}, want: true},
		{name: "empty set is read only", tools: []string{}, want: true},
		{name: "shell is not read only", tools: []string{"read", tools.ShellToolName}, want: false},
		{name: "write is not read only", tools: []string{"write"}, want: false},
		{name: "edit is not read only", tools: []string{"edit"}, want: false},
		{name: "delegation and questions are ignored", tools: []string{SubagentToolName, tools.QuestionToolName, "read"}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, customReadOnly(config.Agent{AllowedTools: tt.tools}))
		})
	}
}

// TestCustomCanWrite pins the access label: only an explicit write or edit
// tool grants write access; an unrestricted set is not treated as writable.
func TestCustomCanWrite(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		tools []string
		want  bool
	}{
		{name: "nil is not write", tools: nil, want: false},
		{name: "read is not write", tools: []string{"read"}, want: false},
		{name: "shell is not write", tools: []string{tools.ShellToolName}, want: false},
		{name: "write grants access", tools: []string{"write"}, want: true},
		{name: "edit grants access", tools: []string{"read", "edit"}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, customCanWrite(config.Agent{AllowedTools: tt.tools}))
		})
	}
}

// TestCustomSubagent pins which agents the subagent catalog exposes: only
// non-disabled custom agents whose mode allows subagent invocation.
func TestCustomSubagent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		agent config.Agent
		want  bool
	}{
		{name: "subagent mode", agent: config.Agent{SourcePath: "x.md", Mode: config.AgentModeSubagent}, want: true},
		{name: "all mode", agent: config.Agent{SourcePath: "x.md", Mode: config.AgentModeAll}, want: true},
		{name: "primary is not a subagent", agent: config.Agent{SourcePath: "x.md", Mode: config.AgentModeAgent}, want: false},
		{name: "builtins have no source path", agent: config.Agent{Mode: config.AgentModeSubagent}, want: false},
		{name: "disabled is excluded", agent: config.Agent{SourcePath: "x.md", Mode: config.AgentModeSubagent, Disabled: true}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, customSubagent(tt.agent))
		})
	}
}

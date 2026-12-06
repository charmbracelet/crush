package prompt

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewPromptDetectsNeededFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		tpl          string
		contextFiles bool
		skills       bool
		gitStatus    bool
	}{
		{"none", "hello {{.ToolNames}}", false, false, false},
		{"context", "{{range .ContextFiles}}{{end}}", true, false, false},
		{"global context", "{{range .GlobalContextFiles}}{{end}}", true, false, false},
		{"skills", "{{.AvailSkillXML}}", false, true, false},
		{"git", "{{.GitStatus}}", false, false, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p, err := NewPrompt(tt.name, tt.tpl)
			require.NoError(t, err)
			require.Equal(t, tt.contextFiles, p.needsContextFiles)
			require.Equal(t, tt.skills, p.needsSkills)
			require.Equal(t, tt.gitStatus, p.needsGitStatus)
		})
	}
}

func TestWithAgentInstructionsRendersBodyLiterally(t *testing.T) {
	t.Parallel()

	body := "Follow the style guide.\nKeep {{.Foo}} as literal text."
	p, err := NewPrompt("agent", "Base prompt.", WithAgentInstructions(body))
	require.NoError(t, err)

	var sb strings.Builder
	require.NoError(t, p.template.Execute(&sb, PromptDat{AgentInstructions: p.agentInstructions}))
	out := sb.String()

	require.Contains(t, out, "Base prompt.")
	require.Contains(t, out, "<agent_instructions>")
	require.Contains(t, out, body)
}

func TestWithAgentInstructionsComposesWithSkills(t *testing.T) {
	t.Parallel()

	p, err := NewPrompt("agent", "{{.AvailSkillXML}}", WithSkills(nil), WithAgentInstructions("hi"))
	require.NoError(t, err)

	require.True(t, p.needsSkills)
	require.Equal(t, "hi", p.agentInstructions)
}

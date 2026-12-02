package prompt

import (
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

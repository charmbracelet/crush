package prompt

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// Collecting the git status spawns git twice, so a prompt only pays for it
// when its template can render it.
func TestNewPromptNeedsGitStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		template string
		want     bool
	}{
		{name: "field", template: "{{.GitStatus}}", want: true},
		{name: "conditional", template: "{{if .GitStatus}}x{{end}}", want: true},
		{name: "index", template: `{{index . "GitStatus"}}`, want: true},
		{name: "repo flag only", template: "{{if .IsGitRepo}}yes{{end}}", want: false},
		{name: "plain", template: "hello", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p, err := NewPrompt(tt.name, tt.template)
			require.NoError(t, err)
			require.Equal(t, tt.want, p.needsGitStatus)
		})
	}
}

// The task subagent prompt is rebuilt on every turn, so it must not run git
// for a status it never shows. The coder prompt does show it.
func TestBuiltinTemplatesNeedGitStatus(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		"coder.md.tpl":                true,
		"task.md.tpl":                 false,
		"plan.md.tpl":                 false,
		"initialize.md.tpl":           false,
		"agentic_fetch_prompt.md.tpl": false,
	}
	for file, want := range tests {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			text, err := os.ReadFile(filepath.Join("..", "templates", file))
			require.NoError(t, err)
			p, err := NewPrompt(file, string(text))
			require.NoError(t, err)
			require.Equal(t, want, p.needsGitStatus)
		})
	}
}

// TestContextFilesKeepConfiguredOrder verifies that context files render in
// the configured order on every build, since a reordered system prompt busts
// the provider's prompt cache.
func TestContextFilesKeepConfiguredOrder(t *testing.T) {
	workDir, dataDir := isolateSkillEnv(t)
	store, err := config.Load(t.Context(), workDir, dataDir, false)
	require.NoError(t, err)

	names := []string{"CRUSH.md", "AGENTS.md", "CLAUDE.md", "GEMINI.md", "NOTES.md"}
	for _, name := range names {
		path := filepath.Join(workDir, name)
		require.NoError(t, os.WriteFile(path, []byte(name), 0o644))
	}
	// The duplicate differs only in case and must be dropped.
	store.Config().Options.ContextPaths = append(slices.Clone(names), "agents.md")
	store.Config().Options.GlobalContextPaths = nil

	p, err := NewPrompt("test", "{{range .ContextFiles}}{{.Content}}\n{{end}}")
	require.NoError(t, err)

	want := strings.Join(names, "\n") + "\n"
	for range 20 {
		out, err := p.Build(t.Context(), "test", "test", store)
		require.NoError(t, err)
		require.Equal(t, want, out)
	}
}

func TestLoadContextFilesIncludesEachFileOnce(t *testing.T) {
	workDir, dataDir := isolateSkillEnv(t)
	store, err := config.Load(t.Context(), workDir, dataDir, false)
	require.NoError(t, err)

	agents := filepath.Join(workDir, "AGENTS.md")
	require.NoError(t, os.WriteFile(agents, []byte("rules"), 0o644))
	if err := os.Symlink("AGENTS.md", filepath.Join(workDir, "CLAUDE.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	files := loadContextFiles([]string{"CLAUDE.md", "AGENTS.md"}, store)
	require.Len(t, files, 1)
	require.Equal(t, filepath.Join(workDir, "CLAUDE.md"), files[0].Path)
}

// A missing spelling must not hide a file that only exists under another one,
// which matters on case-sensitive file systems.
func TestLoadContextFilesMissingSpellingDoesNotHideFile(t *testing.T) {
	workDir, dataDir := isolateSkillEnv(t)
	store, err := config.Load(t.Context(), workDir, dataDir, false)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(workDir, "agents.md"), []byte("rules"), 0o644))

	files := loadContextFiles([]string{"AGENTS.md", "agents.md"}, store)
	require.Len(t, files, 1)
	require.Equal(t, "rules", files[0].Content)
}

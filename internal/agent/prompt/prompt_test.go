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

// gatedSkill is the builtin skill that declares `requires: honcho`, and
// so is the one that must appear or vanish with the feature.
const gatedSkill = "honcho-memory"

// buildSkillXML renders a prompt whose whole body is the skill block, so
// the assertions below read the exact text the model would receive.
func buildSkillXML(t *testing.T, opts ...Option) string {
	t.Helper()

	store, err := config.Init(t.Context(), t.TempDir(), "", false)
	require.NoError(t, err)

	p, err := NewPrompt("test", "{{.AvailSkillXML}}", opts...)
	require.NoError(t, err)

	out, err := p.Build(t.Context(), "", "", store)
	require.NoError(t, err)
	return out
}

func TestSkillGatingHidesSkillWithoutFeature(t *testing.T) {
	t.Parallel()

	// An unset features func means no integrations are live, which is
	// the default every one-off prompt gets.
	xml := buildSkillXML(t)

	require.NotContains(t, xml, gatedSkill,
		"a skill requiring an unavailable integration must stay out of the prompt")
	// Guard against the assertion passing because skill discovery
	// produced nothing at all.
	require.Contains(t, xml, "crush-config",
		"ungated skills must still be present")
}

func TestSkillGatingShowsSkillWithFeature(t *testing.T) {
	t.Parallel()

	xml := buildSkillXML(t, WithFeatures(func() []string { return []string{"honcho"} }))

	require.Contains(t, xml, gatedSkill,
		"a skill whose required integration is live must be offered")
}

// TestSkillGatingIsReEvaluatedPerBuild is the regression guard for
// connecting memory mid-session. The features func is deliberately not a
// slice captured at construction: a backend connected after the prompt
// was built must show up on the next build without a restart.
func TestSkillGatingIsReEvaluatedPerBuild(t *testing.T) {
	t.Parallel()

	store, err := config.Init(t.Context(), t.TempDir(), "", false)
	require.NoError(t, err)

	// live stands in for the memory backend being connected partway
	// through the session.
	live := false
	p, err := NewPrompt("test", "{{.AvailSkillXML}}", WithFeatures(func() []string {
		if !live {
			return nil
		}
		return []string{"honcho"}
	}))
	require.NoError(t, err)

	before, err := p.Build(t.Context(), "", "", store)
	require.NoError(t, err)
	require.NotContains(t, before, gatedSkill, "skill must be hidden before connecting")

	live = true

	after, err := p.Build(t.Context(), "", "", store)
	require.NoError(t, err)
	require.Contains(t, after, gatedSkill, "skill must appear once connected, without a rebuild")
}

// TestSkillGatingDoesNotConsultConfig pins the behaviour that motivated
// the change: gating follows the live integration, not what the user
// asked for. An integration can be enabled in config and still fail to
// start, and a prompt that trusted config would promise the model tools
// it was never given.
func TestSkillGatingDoesNotConsultConfig(t *testing.T) {
	t.Parallel()

	store, err := config.Init(t.Context(), t.TempDir(), "", false)
	require.NoError(t, err)

	// Enable memory in config while leaving the features func unset,
	// which is what "configured but failed to start" looks like here.
	store.Config().Honcho = &config.Honcho{Enabled: true}

	p, err := NewPrompt("test", "{{.AvailSkillXML}}")
	require.NoError(t, err)

	xml, err := p.Build(t.Context(), "", "", store)
	require.NoError(t, err)

	require.NotContains(t, xml, gatedSkill,
		"config alone must not unlock a skill when the integration is not actually live")
}

// TestSkillGatingLeavesDisabledSkillsAlone checks the two filters
// compose, since both run over the same slice in sequence.
func TestSkillGatingLeavesDisabledSkillsAlone(t *testing.T) {
	t.Parallel()

	store, err := config.Init(t.Context(), t.TempDir(), "", false)
	require.NoError(t, err)
	store.Config().Options.DisabledSkills = []string{"crush-config"}

	p, err := NewPrompt("test", "{{.AvailSkillXML}}",
		WithFeatures(func() []string { return []string{"honcho"} }))
	require.NoError(t, err)

	xml, err := p.Build(t.Context(), "", "", store)
	require.NoError(t, err)

	require.NotContains(t, xml, "crush-config", "explicitly disabled skills stay out")
	require.Contains(t, xml, gatedSkill, "gating must not disturb the disabled-skill filter")
	require.True(t, strings.Contains(xml, "jq"), "unrelated skills survive both filters")
}

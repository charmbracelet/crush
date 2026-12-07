package tools

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/skills"
)

func TestSkillToolInfo(t *testing.T) {
	t.Parallel()

	info := NewSkillTool(nil, nil).Info()
	require.Equal(t, SkillToolName, info.Name)
	require.NotEmpty(t, info.Description, "the model needs a description")

	names := make([]string, 0, len(info.Parameters))
	for name := range info.Parameters {
		names = append(names, name)
	}
	sort.Strings(names)
	require.Equal(t, []string{"id"}, names, "parameter set drifted from the OpenCode contract")

	required := append([]string(nil), info.Required...)
	sort.Strings(required)
	require.Equal(t, []string{"id"}, required, "required set drifted from the OpenCode contract")
}

func TestFindSkill(t *testing.T) {
	t.Parallel()

	skill := &skills.Skill{
		Name:          "go-doc",
		Description:   "Go doc skill",
		Instructions:  "Use go doc to look things up.",
		SkillFilePath: filepath.Join(os.TempDir(), "skills", filepath.FromSlash("go-doc/SKILL.md")),
	}
	active := []*skills.Skill{skill}

	byName, err := findSkill(active, "go-doc")
	require.NoError(t, err)
	require.Same(t, skill, byName)

	byPath, err := findSkill(active, filepath.Join(os.TempDir(), "skills", filepath.FromSlash("go-doc/SKILL.md")))
	require.NoError(t, err)
	require.Same(t, skill, byPath)

	byPrefix, err := findSkill(active, "crush:go-doc")
	require.NoError(t, err)
	require.Same(t, skill, byPrefix)
}

func TestFindSkillNotFound(t *testing.T) {
	t.Parallel()

	active := []*skills.Skill{
		{Name: "go-doc", SkillFilePath: filepath.Join(os.TempDir(), "skills", filepath.FromSlash("go-doc/SKILL.md"))},
		{Name: "bash", SkillFilePath: filepath.Join(os.TempDir(), "skills", filepath.FromSlash("bash/SKILL.md"))},
	}

	_, err := findSkill(active, "missing")
	require.Error(t, err)
	require.Contains(t, err.Error(), `skill "missing" not found`)
	require.Contains(t, err.Error(), "Available skills: bash, go-doc")

	_, err = findSkill(nil, "missing")
	require.Error(t, err)
	require.Contains(t, err.Error(), "Available skills: none")
}

func TestSkillDirectory(t *testing.T) {
	t.Parallel()

	require.Equal(t,
		"crush://skills/crush-config",
		skillDirectory(&skills.Skill{Builtin: true, SkillFilePath: "crush://skills/crush-config/SKILL.md"}),
	)
	require.Equal(t,
		filepath.Join(os.TempDir(), "skills", "go-doc"),
		skillDirectory(&skills.Skill{SkillFilePath: filepath.Join(os.TempDir(), "skills", filepath.FromSlash("go-doc/SKILL.md"))}),
	)
}

func TestFormatSkillContent(t *testing.T) {
	t.Parallel()

	skill := &skills.Skill{Name: "go-doc", Instructions: "  Do the thing.  "}
	content := formatSkillContent(skill, filepath.Join(os.TempDir(), "skills", filepath.FromSlash("go-doc")))

	require.Contains(t, content, `<skill_content name="go-doc">`)
	require.Contains(t, content, "# Skill: go-doc")
	require.Contains(t, content, "Do the thing.")
	require.Contains(t, content, "Base directory for this skill: "+filepath.Join(os.TempDir(), "skills", "go-doc"))
	require.Contains(t, content, "Relative paths in this skill (e.g., scripts/, reference/) are relative to this base directory.")
	require.Contains(t, content, "</skill_content>")
}

func TestSkillToolRunMarksLoaded(t *testing.T) {
	t.Parallel()

	skill := &skills.Skill{
		Name:          "go-doc",
		Instructions:  "Use go doc to look things up.",
		SkillFilePath: filepath.Join(os.TempDir(), "skills", filepath.FromSlash("go-doc/SKILL.md")),
	}
	active := []*skills.Skill{skill}
	tr := skills.NewTracker(active)
	tool := NewSkillTool(active, tr)

	resp, err := tool.Run(context.Background(), fantasy.ToolCall{Input: `{"id":"go-doc"}`})
	require.NoError(t, err)
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, `<skill_content name="go-doc">`)
	require.Contains(t, resp.Content, "Use go doc to look things up.")
	require.True(t, tr.IsLoaded("go-doc"))
}

func TestSkillToolRunErrors(t *testing.T) {
	t.Parallel()

	active := []*skills.Skill{
		{Name: "go-doc", SkillFilePath: filepath.Join(os.TempDir(), "skills", filepath.FromSlash("go-doc/SKILL.md"))},
	}
	tool := NewSkillTool(active, nil)

	resp, err := tool.Run(context.Background(), fantasy.ToolCall{Input: `{"id":"  "}`})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Equal(t, "id is required", resp.Content)

	resp, err = tool.Run(context.Background(), fantasy.ToolCall{Input: `{"id":"missing"}`})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, `skill "missing" not found`)
	require.Contains(t, resp.Content, "go-doc")
}

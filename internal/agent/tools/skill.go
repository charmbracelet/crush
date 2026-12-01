package tools

import (
	"context"
	_ "embed"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/skills"
)

const SkillToolName = "skill"

//go:embed skill.md
var skillDescription string

// SkillParams defines the parameters for the skill tool. It mirrors
// OpenCode's schema exactly.
type SkillParams struct {
	ID string `json:"id" description:"The ID of an available skill or a skill explicitly referenced by the user"`
}

// SkillResponseMetadata carries the resolved skill name and base directory so
// the UI can render the invocation without parsing the LLM-facing text.
type SkillResponseMetadata struct {
	Name      string `json:"name"`
	Directory string `json:"directory"`
}

// NewSkillTool creates a new skill tool that loads the instructions for an
// active skill into the current conversation.
func NewSkillTool(activeSkills []*skills.Skill, tracker *skills.Tracker) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		SkillToolName,
		skillDescription,
		func(ctx context.Context, params SkillParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			id := strings.TrimSpace(params.ID)
			if id == "" {
				return fantasy.NewTextErrorResponse("id is required"), nil
			}

			skill, err := findSkill(activeSkills, id)
			if err != nil {
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}

			tracker.MarkLoaded(skill.Name)

			dir := skillDirectory(skill)
			resp := fantasy.NewTextResponse(formatSkillContent(skill, dir))
			return fantasy.WithResponseMetadata(resp, SkillResponseMetadata{
				Name:      skill.Name,
				Directory: dir,
			}), nil
		},
	)
}

// findSkill resolves id against the active skill set. It first tries the
// catalog ID (SkillFilePath), then falls back to the skill name, accepting an
// optional "crush:" prefix.
func findSkill(activeSkills []*skills.Skill, id string) (*skills.Skill, error) {
	if skill, err := skills.FindEffective(activeSkills, id); err == nil {
		return skill, nil
	}

	name := strings.TrimPrefix(id, "crush:")
	for _, skill := range activeSkills {
		if skill.Name == id || skill.Name == name {
			return skill, nil
		}
	}

	return nil, fmt.Errorf("skill %q not found. Available skills: %s", id, availableSkillNames(activeSkills))
}

// availableSkillNames returns the sorted, comma-separated names of the active
// skills, or "none" when there are no skills.
func availableSkillNames(activeSkills []*skills.Skill) string {
	if len(activeSkills) == 0 {
		return "none"
	}

	names := make([]string, 0, len(activeSkills))
	for _, skill := range activeSkills {
		names = append(names, skill.Name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// skillDirectory returns the base directory for a skill. Builtin skills use
// slash-separated crush:// paths; on-disk skills use the OS path separator.
func skillDirectory(skill *skills.Skill) string {
	if skill.Builtin {
		// path.Dir would collapse the "crush://" scheme's double slash, so
		// strip the file name instead.
		return strings.TrimSuffix(skill.SkillFilePath, "/"+path.Base(skill.SkillFilePath))
	}
	return filepath.Dir(skill.SkillFilePath)
}

// formatSkillContent renders a skill's instructions in the OpenCode-compatible
// skill_content envelope.
func formatSkillContent(skill *skills.Skill, dir string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "<skill_content name=%q>\n", skill.Name)
	fmt.Fprintf(&sb, "# Skill: %s\n\n", skill.Name)
	sb.WriteString(strings.TrimSpace(skill.Instructions))
	sb.WriteString("\n\nBase directory for this skill: ")
	sb.WriteString(dir)
	sb.WriteString("\nRelative paths in this skill (e.g., scripts/, reference/) are relative to this base directory.\n</skill_content>")
	return sb.String()
}

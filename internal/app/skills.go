package app

import (
	"context"
	"fmt"

	"github.com/charmbracelet/crush/internal/skills"
)

// RefreshSkills rebuilds the active skill list from the config's
// disabled skills and the repository-scoped overrides, so slash
// commands, skill attach, crush_info and the load tracker follow a
// toggle without a restart.
func (app *App) RefreshSkills(ctx context.Context) error {
	repoDisabled, err := app.Sessions.SkillsDisabled(ctx)
	if err != nil {
		return fmt.Errorf("read disabled skills: %w", err)
	}
	repoEnabled, err := app.Sessions.SkillsEnabled(ctx)
	if err != nil {
		return fmt.Errorf("read enabled skills: %w", err)
	}
	var disabled []string
	if opts := app.config.Config().Options; opts != nil {
		disabled = opts.DisabledSkills
	}
	app.Skills.SetDisabled(skills.EffectiveDisabled(disabled, repoDisabled, repoEnabled))
	return nil
}

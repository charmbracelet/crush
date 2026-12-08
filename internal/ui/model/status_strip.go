package model

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/ui/common"
)

// compactStatusStripWidth caps the info strip so it never crowds the help
// hints even on a wide terminal.
const compactStatusStripWidth = 80

// compactStatusStrip renders the always-on summary shown in the status bar in
// compact mode, where the sidebar is hidden: model name, mode, context usage
// and cost, and the cwd:branch. It returns an empty string outside compact
// chat, so full-layout behavior is unchanged.
func (m *UI) compactStatusStrip() string {
	if !m.isCompact || m.state != uiChat || !m.hasSession() {
		return ""
	}

	t := m.com.Styles

	// Model name, from the same source the sidebar uses.
	var modelName string
	if model := m.selectedLargeModel(); model != nil {
		modelName = model.CatwalkCfg.Name
	}

	// Mode, mirroring the editor prompt precedence: planning wins over the
	// permission mode.
	mode := ""
	switch {
	case m.mode == uiInputModePlan:
		mode = "plan"
	default:
		switch m.permModeCached() {
		case permission.PermissionModeYolo:
			mode = "yolo"
		case permission.PermissionModeSysadmin:
			mode = "sysadmin"
		}
	}

	// Context usage and cost, from the session totals.
	ctx := ""
	if m.session != nil {
		used := m.session.CompletionTokens + m.session.PromptTokens
		ctx = fmt.Sprintf("%s $%.2f", formatCompactTokens(used), m.session.Cost)
	}

	// cwd:branch, home-shortened and truncated to the strip.
	path := common.PrettyPathInline(t, m.com.Workspace.WorkingDir(), m.gitBranchLabel(), compactStatusStripWidth)

	parts := make([]string, 0, 3)
	for _, p := range []string{modelName, mode, ctx} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	summary := strings.Join(parts, " · ")

	strip := t.Sidebar.WorkingDir.Render(summary)
	if summary != "" {
		strip += " "
	}
	strip += path

	return lipgloss.NewStyle().MaxWidth(compactStatusStripWidth).Render(strip)
}

// formatCompactTokens shortens a token count to K/M units for the strip.
func formatCompactTokens(tokens int64) string {
	switch {
	case tokens >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(tokens)/1_000_000)
	case tokens >= 1_000:
		return fmt.Sprintf("%.1fK", float64(tokens)/1_000)
	default:
		return fmt.Sprintf("%d", tokens)
	}
}

package model

import (
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/workspace"
)

// selectedLargeModel returns the currently selected large language model as
// memoized by the off-thread busy/agent probe (see workspace_cache.go), or
// nil when the agent isn't ready. It must never probe the workspace: it is
// called on every frame and AgentIsReady/AgentModel are synchronous HTTP
// round-trips in client/server mode.
func (m *UI) selectedLargeModel() *workspace.AgentModel {
	if m.agentReady {
		model := m.agentModel
		return &model
	}
	return nil
}

// showsWorkspaceStatus reports whether the landing page lists LSP, MCP and
// skills. It does not while the user is going through first run: with no
// provider yet, or with a project that still needs its context file. Those
// moments are about setting up, and the extra columns would only compete with
// the prompt.
func (m *UI) showsWorkspaceStatus() bool {
	return !m.isOnboarding() && !m.firstRun.needsInit
}

// landingView renders the landing page view showing the current working
// directory, model information, and LSP/MCP status in a two-column layout.
func (m *UI) landingView() string {
	t := m.com.Styles
	width := m.layout.main.Dx()
	cwd := common.PrettyPathInline(t, m.com.Workspace.WorkingDir(), m.gitBranchLabel(), width)
	model := m.modelInfo(width)

	if short, ok := m.shortLandingView(cwd, model); ok {
		return short
	}

	parts := []string{cwd}

	if m.isOnboarding() {
		// Nothing is set up yet, so LSP, MCP and skills status would only
		// be noise next to the first-run prompts. The instruction (or the
		// held message) sits at the bottom, right above the editor.
		if welcome := m.welcomeView(width); welcome != "" {
			parts = append(parts, "", welcome)
		}
		top := lipgloss.JoinVertical(lipgloss.Left, parts...)
		return anchorBottom(width, m.layout.main.Dy()-1, top, m.firstRunPromptView(width))
	}

	parts = append(parts, "", model)
	if welcome := m.welcomeView(width); welcome != "" {
		parts = append(parts, "", welcome)
	}
	infoSection := lipgloss.JoinVertical(lipgloss.Left, parts...)

	if !m.showsWorkspaceStatus() {
		// The project is still being set up (the /init hint is showing), so
		// the page stays with the welcome and leaves LSP, MCP and skills
		// out of it.
		return lipgloss.NewStyle().
			Width(width).
			Height(m.layout.main.Dy() - 1).
			PaddingTop(1).
			Render(infoSection)
	}

	// The columns get whatever the page frame (top padding, info section,
	// spacer) leaves over, and are left out when that is too little to
	// show a row.
	pageHeight := m.layout.main.Dy() - 1
	page := infoSection
	if content := m.landingSections(width, pageHeight-1-lipgloss.Height(infoSection)-1); content != "" {
		page = lipgloss.JoinVertical(lipgloss.Left, infoSection, "", content)
	}

	return lipgloss.NewStyle().
		Width(width).
		Height(pageHeight).
		MaxHeight(max(1, pageHeight)).
		PaddingTop(1).
		Render(page)
}

// landingSections renders the LSP, MCP, skills and channels columns in
// height rows, or nothing when height cannot fit a heading, its blank
// line and one item.
func (m *UI) landingSections(width, height int) string {
	// Rows left for list items once each column's heading and blank line
	// are spent. Overshooting this clips the "and N more" hint off the
	// bottom.
	sectionHeight := height - 2
	if sectionHeight < 1 {
		return ""
	}

	// Channels are experimental and opt-in, so their column only appears
	// once a server is opted in; otherwise the other columns keep their
	// full width.
	channels := m.channelStatusItems()
	columns := 3
	if len(channels) > 0 {
		columns = 4
	}
	mcpLspSectionWidth := min(30, (width-(columns-1))/columns)

	lspSection := m.lspInfo(mcpLspSectionWidth, sectionHeight, false)
	mcpSection := m.mcpInfo(mcpLspSectionWidth, sectionHeight, false)
	skillsSection := m.skillsInfo(mcpLspSectionWidth, sectionHeight, false)
	sections := []string{lspSection, " ", mcpSection, " ", skillsSection}
	if len(channels) > 0 {
		sections = append(sections, " ", m.channelsInfo(channels, mcpLspSectionWidth, sectionHeight, false))
	}
	return lipgloss.JoinHorizontal(lipgloss.Left, sections...)
}

// landingFullHeight is the main-area height the full landing layout
// needs: padding, cwd, blank, model info, blank, status columns and the
// gap above the editor.
func landingFullHeight(modelRows int) int {
	return 1 + 1 + 1 + modelRows + 1 + landingSectionsMinHeight + 1
}

// landingSectionsMinHeight is the height the status columns need to
// show anything useful: a title, a blank row and one item.
const landingSectionsMinHeight = 3

// shortLandingView renders the landing page when the main area is too
// short for its full layout, and reports whether it did. The padding
// rows go first, then the status columns, then the model info; the
// working directory stays longest. Spacers return only when there is
// room left for them.
func (m *UI) shortLandingView(cwd, model string) (string, bool) {
	height := m.layout.main.Dy()
	modelRows := lipgloss.Height(model)
	if height >= landingFullHeight(modelRows) {
		return "", false
	}
	width := m.layout.main.Dx()
	budget := height
	var parts []string
	if budget >= 1 {
		parts = append(parts, cwd)
		budget--
	}
	if budget >= modelRows {
		if budget > modelRows {
			parts = append(parts, "")
			budget--
		}
		parts = append(parts, model)
		budget -= modelRows
		if budget >= landingSectionsMinHeight {
			if budget > landingSectionsMinHeight {
				parts = append(parts, "")
				budget--
			}
			parts = append(parts, m.landingSections(width, budget))
			budget = 0
		}
	}
	style := lipgloss.NewStyle().Width(width).MaxHeight(max(0, height))
	if budget > 0 {
		style = style.PaddingTop(1)
	}
	return style.Render(lipgloss.JoinVertical(lipgloss.Left, parts...)), true
}

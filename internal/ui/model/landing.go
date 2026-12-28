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

// landingView renders the landing page view showing the current working
// directory, model information, and LSP/MCP status in a two-column layout.
func (m *UI) landingView() string {
	t := m.com.Styles
	width := m.layout.main.Dx()
	cwd := common.PrettyPathInline(t, m.com.Workspace.WorkingDir(), m.gitBranchLabel(), width)
	model := m.modelInfo(width)
	if m.hides("landing.path") {
		cwd = ""
	}
	if m.hides("landing.model") {
		model = ""
	}

	if short, ok := m.shortLandingView(cwd, model); ok {
		return short
	}

	page := stackLanding(cwd, model)

	// The columns get whatever the page frame (top padding, info section,
	// spacer) leaves over, and are left out when that is too little to
	// show a row.
	pageHeight := m.layout.main.Dy() - 1
	page = stackLanding(page, m.landingSections(width, pageHeight-1-lipgloss.Height(page)-1))

	return lipgloss.NewStyle().
		Width(width).
		Height(pageHeight).
		MaxHeight(max(1, pageHeight)).
		PaddingTop(1).
		Render(page)
}

// stackLanding puts a blank line between two parts of the landing page,
// either of which may be empty.
func stackLanding(top, bottom string) string {
	if top == "" || bottom == "" {
		return top + bottom
	}
	return lipgloss.JoinVertical(lipgloss.Left, top, "", bottom)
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

	var columns []func(width, maxItems int, isSection bool) string
	if !m.hides("landing.lsp") {
		columns = append(columns, m.lspInfo)
	}
	if !m.hides("landing.mcp") {
		columns = append(columns, m.mcpInfo)
	}
	if !m.hides("landing.skills") {
		columns = append(columns, m.skillsInfo)
	}
	// Channels are experimental and opt-in, so their column only appears
	// once a server is opted in; otherwise the other columns keep their
	// full width.
	if channels := m.channelStatusItems(); len(channels) > 0 && !m.hides("landing.channels") {
		columns = append(columns, func(width, maxItems int, isSection bool) string {
			return m.channelsInfo(channels, width, maxItems, isSection)
		})
	}
	if len(columns) == 0 {
		return ""
	}
	columnWidth := min(30, (width-(len(columns)-1))/len(columns))
	var sections []string
	for i, column := range columns {
		if i > 0 {
			sections = append(sections, " ")
		}
		sections = append(sections, column(columnWidth, sectionHeight, false))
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
	if budget >= 1 && cwd != "" {
		parts = append(parts, cwd)
		budget--
	}
	if model == "" {
		modelRows = 0
	}
	if budget >= modelRows {
		if budget > modelRows && len(parts) > 0 {
			parts = append(parts, "")
			budget--
		}
		if model != "" {
			parts = append(parts, model)
		}
		budget -= modelRows
		if budget >= landingSectionsMinHeight {
			if budget > landingSectionsMinHeight && model != "" {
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

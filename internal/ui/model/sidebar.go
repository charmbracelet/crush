package model

import (
	"cmp"
	"fmt"
	"image"
	"strings"
	"unsafe"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	mcp "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/logo"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/ultraviolet/layout"
)

// modelInfo renders the current model information including reasoning
// settings and context usage/cost for the sidebar.
func (m *UI) modelInfo(width int) string {
	model := m.selectedLargeModel()
	reasoningInfo := ""
	providerName := ""

	// Layout measures the model info too, so it must not depend on a
	// loaded config.
	if cfg := m.com.Config(); model != nil && cfg != nil && cfg.Providers != nil {
		// Get provider name first
		providerConfig, ok := cfg.Providers.Get(model.ModelCfg.Provider)
		if ok {
			providerName = providerConfig.Name

			// Only check reasoning if model can reason
			if model.CatwalkCfg.CanReason() {
				if len(model.CatwalkCfg.Reasoning.EffortLevels) == 0 {
					if model.ModelCfg.Think {
						reasoningInfo = "Thinking On"
					} else {
						reasoningInfo = "Thinking Off"
					}
				} else {
					reasoningEffort := cmp.Or(model.ModelCfg.ReasoningEffort, model.CatwalkCfg.Reasoning.DefaultEffortLevel)
					reasoningInfo = fmt.Sprintf("Reasoning %s", common.FormatReasoningEffort(reasoningEffort))
				}
			}
		}
	}

	var modelContext *common.ModelContextInfo
	if model != nil && m.session != nil {
		modelContext = &common.ModelContextInfo{
			ContextUsed:    m.session.CompletionTokens + m.session.PromptTokens,
			Cost:           m.session.Cost,
			ModelContext:   model.CatwalkCfg.ContextWindow,
			EstimatedUsage: m.session.EstimatedUsage,
		}
	}
	var modelName string
	if model != nil {
		modelName = model.CatwalkCfg.Name
	}
	return common.ModelInfo(m.com.Styles, modelName, providerName, reasoningInfo, modelContext, width, m.hyperCredits, m.usageForCurrentModel())
}

// sidebarFilesKey identifies the inputs of a rendered sidebar files section.
// m.sessionFiles is only ever replaced as a whole, never changed in place, so
// its backing array and length identify its contents. The key's pointer
// keeps that array alive, so a later slice can never reuse its address.
type sidebarFilesKey struct {
	files  *SessionFile
	n      int
	cwd    string
	width  int
	styles *styles.Styles
}

// sidebarFilesCache holds the last rendered sidebar files section. It is
// reset by refreshStyles, since a theme change replaces the styles in place.
type sidebarFilesCache struct {
	key     sidebarFilesKey
	section string
	valid   bool
}

// sidebarFilesSection returns the sidebar's modified files section,
// rendering it only when the session files, working directory, width or
// styles changed. The section lists every changed file, so rebuilding it on
// every frame would make each frame cost grow with the number of files.
func (m *UI) sidebarFilesSection(cwd string, width int) string {
	key := sidebarFilesKey{
		files:  unsafe.SliceData(m.sessionFiles),
		n:      len(m.sessionFiles),
		cwd:    cwd,
		width:  width,
		styles: m.com.Styles,
	}
	if m.sidebarFiles.valid && m.sidebarFiles.key == key {
		return m.sidebarFiles.section
	}
	section := m.filesInfo(cwd, width, fileChangeCount(m.sessionFiles), true)
	m.sidebarFiles = sidebarFilesCache{key: key, section: section, valid: true}
	return section
}

// updateSidebarScrollState renders the sidebar content and computes scroll
// state (scrollability, max offset, clamp) before drawing. This keeps all
// state mutation in the update path rather than in the draw function.
func (m *UI) updateSidebarScrollState() {
	if m.session == nil || m.isCompact {
		m.clearSidebarScrollbarInteraction()
		return
	}

	const logoHeightBreakpoint = 30

	t := m.com.Styles
	width := m.layout.sidebar.Dx()
	height := m.layout.sidebar.Dy()

	contentWidth := max(width-2, 1)

	title := t.Sidebar.SessionTitle.Width(contentWidth).MaxHeight(2).Render(m.session.Title)
	cwd := common.PrettyPathWithBranch(t, m.com.Workspace.WorkingDir(), m.gitBranchLabel(), contentWidth)
	sidebarLogo := m.sidebarLogo
	if height < logoHeightBreakpoint {
		sidebarLogo = lipgloss.JoinVertical(lipgloss.Left, logo.SmallRender(m.com.Styles, contentWidth, logo.Opts{
			Hyper: m.com.IsHyper(),
		}), "")
	}

	var logoRect, contentRect image.Rectangle
	layout.Vertical(
		layout.Len(lipgloss.Height(sidebarLogo)),
		layout.Fill(1),
	).Split(m.layout.sidebar).Assign(&logoRect, &contentRect)

	contentHeight := contentRect.Dy()
	if m.sidebarScrollbarArea != contentRect {
		m.clearSidebarScrollbarInteraction()
		m.sidebarScrollbarArea = contentRect
	}

	// Render all items without truncation; virtual scrolling handles overflow.
	lspSection := m.lspInfo(contentWidth, len(m.lspStates), true)
	mcpSection := m.mcpInfo(contentWidth, mcpCount(m.com.Config().MCP.Sorted(), m.mcpStates), true)
	skillsSection := m.skillsInfo(contentWidth, len(m.skillStatusItems()), true)
	channels := m.channelStatusItems()
	filesSection := m.sidebarFilesSection(m.com.Workspace.WorkingDir(), contentWidth)

	// Build the scrollable content. The subagent section renders empty
	// until something is dispatched, so it takes no space in a session
	// that never uses them.
	sections := []string{
		title,
		"",
		cwd,
		"",
		m.modelInfo(contentWidth),
		"",
	}
	subAgents := m.subAgentStatuses()
	if subAgentSection := m.subAgentsInfo(subAgents, contentWidth, len(subAgents), true); subAgentSection != "" {
		sections = append(sections, subAgentSection, "")
	}
	if m.backgroundJobs > 0 {
		sections = append(sections, t.Resource.AdditionalText.Render(backgroundJobsLabel(m.backgroundJobs)+" running in background"), "")
	}
	sections = append(sections,
		filesSection,
		"",
		lspSection,
		"",
		mcpSection,
		"",
		skillsSection,
	)
	// Channels are experimental and opt-in: only give them a section once
	// at least one server is opted in.
	if len(channels) > 0 {
		sections = append(sections, "", m.channelsInfo(channels, contentWidth, len(channels), true))
	}
	content := lipgloss.JoinVertical(lipgloss.Left, sections...)

	totalLines := strings.Count(content, "\n") + 1
	m.sidebarContent = content
	m.sidebarTotalLines = totalLines
	m.sidebarContentWidth = contentWidth
	m.sidebarContentHeight = contentHeight
	m.sidebarDrawLogo = sidebarLogo
	m.sidebarScrollable = totalLines > contentHeight
	m.sidebarMaxOffsetVal = max(0, totalLines-contentHeight)
	if !m.sidebarScrollable {
		m.clearSidebarScrollbarInteraction()
	}

	// If the sidebar is focused but no longer scrollable (e.g. after a
	// resize), return focus to the chat.
	if m.focus == uiFocusSidebar && !m.sidebarScrollable {
		m.focus = uiFocusMain
		m.chat.Focus()
	}

	// Clamp sidebarOffset.
	if m.sidebarOffset > m.sidebarMaxOffsetVal {
		m.sidebarOffset = m.sidebarMaxOffsetVal
	}
}

// drawSidebar renders the chat sidebar with a fixed logo and a
// virtual-scrolling content area with an auto-hiding scrollbar. While the
// sidebar is focused, the scrollbar stays visible.
func (m *UI) drawSidebar(scr uv.Screen, area uv.Rectangle) {
	if m.session == nil {
		return
	}

	sidebarLogo := m.sidebarDrawLogo
	contentWidth := m.sidebarContentWidth
	contentHeight := m.sidebarContentHeight
	totalLines := m.sidebarTotalLines

	var logoRect, contentRect image.Rectangle
	layout.Vertical(
		layout.Len(lipgloss.Height(sidebarLogo)),
		layout.Fill(1),
	).Split(area).Assign(&logoRect, &contentRect)

	// Slice visible lines.
	end := min(m.sidebarOffset+contentHeight, totalLines)
	lines := strings.Split(m.sidebarContent, "\n")
	visibleLines := lines[m.sidebarOffset:end]
	visibleStr := strings.Join(visibleLines, "\n")

	// Determine scrollbar visibility: always visible when focused, otherwise
	// auto-hide.
	scrollbarVisible := totalLines > contentHeight && (m.sidebarScrollbarVisible || m.sidebarScrollbarNearby || m.focus == uiFocusSidebar)

	// Draw the fixed logo.
	uv.NewStyledString(
		lipgloss.NewStyle().
			MaxWidth(contentWidth).
			MaxHeight(lipgloss.Height(sidebarLogo)).
			Render(sidebarLogo),
	).Draw(scr, logoRect)

	// Draw the visible content in the scrollable area.
	uv.NewStyledString(
		lipgloss.NewStyle().
			MaxWidth(contentWidth).
			MaxHeight(contentHeight).
			Render(visibleStr),
	).Draw(scr, contentRect)

	// Draw scrollbar in the reserved column.
	if scrollbarVisible {
		geometry := common.NewScrollbarGeometry(contentHeight, totalLines, contentHeight, m.sidebarOffset)
		scrollbar := geometry.Render(m.com.Styles, m.sidebarScrollbarMouse.Hovered())
		if scrollbar != "" {
			scrollbarArea := image.Rectangle{
				Min: image.Point{X: area.Max.X - 1, Y: contentRect.Min.Y},
				Max: image.Point{X: area.Max.X, Y: area.Max.Y},
			}
			uv.NewStyledString(scrollbar).Draw(scr, scrollbarArea)
			if m.sidebarScrollbarMouse.Gripped() {
				clip := area
				clip.Max.X++
				geometry.DrawGrip(m.com.Styles, scr, clip, scrollbarArea.Min.X, scrollbarArea.Min.Y)
			}
		}
	}
}

func (m *UI) sidebarScrollbarAvailable() bool {
	return m.state == uiChat && m.session != nil && !m.isCompact && m.sidebarScrollable && !m.sidebarScrollbarArea.Empty()
}

func (m *UI) clearSidebarScrollbarInteraction() {
	if m.sidebarScrollbarNearby || m.sidebarScrollbarMouse.Hovered() != common.ScrollbarNone || m.sidebarScrollbarMouse.Dragging() {
		m.sidebarScrollbarSeq++
	}
	m.sidebarScrollbarNearby = false
	m.sidebarScrollbarMouse.Reset()
}

func (m *UI) handleSidebarScrollbar(msg tea.MouseMsg) bool {
	if !m.sidebarScrollbarAvailable() || (m.chat.mouseDown || m.textareaMouseSelecting) && !m.sidebarScrollbarMouse.Dragging() {
		m.clearSidebarScrollbarInteraction()
		return false
	}
	mouse := msg.Mouse()
	switch msg.(type) {
	case tea.MouseMotionMsg, tea.MouseReleaseMsg:
		nearby := m.sidebarScrollbarMouse.Nearby(mouse, m.sidebarScrollbarArea)
		if nearby != m.sidebarScrollbarNearby {
			m.sidebarScrollbarNearby = nearby
			m.sidebarScrollbarSeq++
			if nearby {
				m.sidebarScrollbarVisible = true
			}
		}
	}
	var geometry common.ScrollbarGeometry
	if m.sidebarScrollbarVisible || m.sidebarScrollbarNearby || m.focus == uiFocusSidebar {
		geometry = common.NewScrollbarGeometry(m.sidebarContentHeight, m.sidebarTotalLines, m.sidebarContentHeight, m.sidebarOffset)
	}
	hovered := m.sidebarScrollbarMouse.Hovered()
	offset, scroll, handled := m.sidebarScrollbarMouse.HandleMouse(msg, geometry, m.sidebarScrollbarArea.Max.X-1, m.sidebarScrollbarArea.Min.Y)
	if hovered != m.sidebarScrollbarMouse.Hovered() {
		m.sidebarScrollbarSeq++
	}
	if scroll {
		m.sidebarOffset = offset
		m.sidebarScrollbarVisible = true
		m.sidebarScrollbarSeq++
	}
	if _, release := msg.(tea.MouseReleaseMsg); release && handled {
		m.sidebarScrollbarVisible = true
		m.sidebarScrollbarSeq++
	}
	return handled
}

func (m *UI) ensureSidebarScrollbarHide() tea.Cmd {
	var geometry common.ScrollbarGeometry
	if m.sidebarScrollbarVisible || m.sidebarScrollbarNearby || m.focus == uiFocusSidebar {
		geometry = common.NewScrollbarGeometry(m.sidebarContentHeight, m.sidebarTotalLines, m.sidebarContentHeight, m.sidebarOffset)
	}
	if m.sidebarScrollbarMouse.Refresh(geometry) {
		m.sidebarScrollbarSeq++
	}
	if !m.sidebarScrollbarVisible || m.sidebarScrollbarNearby || m.sidebarScrollbarMouse.Hovered() != common.ScrollbarNone || m.sidebarScrollbarMouse.Dragging() || m.focus == uiFocusSidebar || m.sidebarScrollbarArmed == m.sidebarScrollbarSeq {
		return nil
	}
	m.sidebarScrollbarArmed = m.sidebarScrollbarSeq
	return sidebarScrollbarHideCmd(m.sidebarScrollbarSeq)
}

// fileChangeCount returns the number of session files with non-zero additions
// or deletions.
func fileChangeCount(files []SessionFile) int {
	count := 0
	for _, f := range files {
		if f.Additions == 0 && f.Deletions == 0 {
			continue
		}
		count++
	}
	return count
}

// mcpCount returns the number of MCP servers that have a state entry.
func mcpCount(mcpCfgs []config.MCP, states map[string]mcp.ClientInfo) int {
	count := 0
	for _, cfg := range mcpCfgs {
		if _, ok := states[cfg.Name]; ok {
			count++
		}
	}
	return count
}

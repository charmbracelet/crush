package model

import (
	"cmp"
	"fmt"
	"image"
	"slices"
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

	// With a router active the model changes per step: show the router
	// and the model that answered last, and size the context gauge
	// against that model.
	if cfg := m.com.Config(); cfg != nil {
		if name, _, ok := cfg.ActiveRouterConfig(); ok {
			modelName = "⇄ " + name
			providerName = "Router · picks per step"
			reasoningInfo = ""
			last := m.lastAssistantModel
			if lm := cfg.GetModel(last.Provider, last.Model); lm != nil {
				providerName = "Router · last: " + lm.Name
				if modelContext != nil {
					modelContext.ModelContext = lm.ContextWindow
				}
			}
		}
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

// sidebarSkillsSection returns the sidebar's skills section, rendering it
// only when the skill list or width changed. It lists every skill, built-in
// ones included, so it is the costliest section to rebuild per frame.
func (m *UI) sidebarSkillsSection(width int) string {
	items := m.skillStatusItems()
	if m.skillsSection == "" || m.skillsSectionWidth != width {
		m.skillsSection = m.skillsInfo(width, len(items), true)
		m.skillsSectionWidth = width
	}
	return m.skillsSection
}

// sidebarMemo holds what the sidebar was last joined and clipped from, and
// the results, so frames that change none of it reuse them.
type sidebarMemo struct {
	// sections are the sections sidebarContent was joined from.
	sections []string
	// logoOut and contentOut are the clipped logo and content drawn for the
	// inputs beside them.
	logo, content         string
	offset, width, height int
	logoOut, contentOut   string
}

// updateSidebarScrollState renders the sidebar content and computes scroll
// state (scrollability, max offset, clamp) before drawing. This keeps all
// state mutation in the update path rather than in the draw function.
func (m *UI) updateSidebarScrollState() {
	if m.session == nil || m.isCompact {
		return
	}
	if m.layout.sidebar.Empty() {
		m.sidebarScrollable = false
		m.leaveFixedSidebar()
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
	if m.hides("sidebar.logo") {
		sidebarLogo = ""
	}

	var logoRect, contentRect image.Rectangle
	layout.Vertical(
		layout.Len(rowsOf(sidebarLogo)),
		layout.Fill(1),
	).Split(m.layout.sidebar).Assign(&logoRect, &contentRect)

	contentHeight := contentRect.Dy()

	// Render all items without truncation; virtual scrolling handles overflow.
	lspSection := m.lspInfo(contentWidth, len(m.lspStates), true)
	mcpSection := m.mcpInfo(contentWidth, mcpCount(m.com.Config().MCP.Sorted(), m.mcpStates), true)
	skillsSection := m.sidebarSkillsSection(contentWidth)
	channels := m.channelStatusItems()
	filesSection := m.sidebarFilesSection(m.com.Workspace.WorkingDir(), contentWidth)

	// Build the scrollable content. The subagent section renders empty
	// until something is dispatched, so it takes no space in a session
	// that never uses them.
	subAgents := m.subAgentStatuses()
	subAgentSection := m.subAgentsInfo(subAgents, contentWidth, len(subAgents), true)
	if m.backgroundJobs > 0 {
		if subAgentSection != "" {
			subAgentSection += "\n\n"
		}
		subAgentSection += t.Resource.AdditionalText.Render(backgroundJobsLabel(m.backgroundJobs) + " running in background")
	}
	// Channels are experimental and opt-in: only give them a section once
	// at least one server is opted in.
	channelsSection := ""
	if len(channels) > 0 {
		channelsSection = m.channelsInfo(channels, contentWidth, len(channels), true)
	}
	sections := m.sidebarSections(map[string]string{
		"session":  title,
		"path":     cwd,
		"model":    m.modelInfo(contentWidth),
		"agents":   subAgentSection,
		"files":    filesSection,
		"lsp":      lspSection,
		"mcp":      mcpSection,
		"skills":   skillsSection,
		"channels": channelsSection,
	}, contentWidth)
	// Sections rarely change between frames, and joining them pads every
	// line to the widest one.
	content := m.sidebarContent
	if !slices.Equal(sections, m.sidebarMemo.sections) {
		content = lipgloss.JoinVertical(lipgloss.Left, sections...)
		m.sidebarMemo.sections = sections
	}

	totalLines := strings.Count(content, "\n") + 1
	m.sidebarContent = content
	m.sidebarTotalLines = totalLines
	m.sidebarContentWidth = contentWidth
	m.sidebarContentHeight = contentHeight
	m.sidebarDrawLogo = sidebarLogo
	m.sidebarScrollable = totalLines > contentHeight
	m.sidebarMaxOffsetVal = max(0, totalLines-contentHeight)

	m.leaveFixedSidebar()

	// Clamp sidebarOffset.
	if m.sidebarOffset > m.sidebarMaxOffsetVal {
		m.sidebarOffset = m.sidebarMaxOffsetVal
	}
}

// leaveFixedSidebar returns focus to the chat if the sidebar is focused but
// no longer scrollable (e.g. after a resize).
func (m *UI) leaveFixedSidebar() {
	if m.focus == uiFocusSidebar && !m.sidebarScrollable {
		m.focus = uiFocusMain
		m.chat.Focus()
	}
}

// rowsOf is the height of a part of the screen, which is empty when a plugin
// hid it.
func rowsOf(text string) int {
	if text == "" {
		return 0
	}
	return lipgloss.Height(text)
}

// drawSidebar renders the chat sidebar with a fixed logo and a
// virtual-scrolling content area with an auto-hiding scrollbar. While the
// sidebar is focused, the scrollbar stays visible.
func (m *UI) drawSidebar(scr uv.Screen, area uv.Rectangle) {
	if m.session == nil || area.Empty() {
		return
	}

	sidebarLogo := m.sidebarDrawLogo
	contentWidth := m.sidebarContentWidth
	contentHeight := m.sidebarContentHeight
	totalLines := m.sidebarTotalLines

	logoHeight := rowsOf(sidebarLogo)
	var logoRect, contentRect image.Rectangle
	layout.Vertical(
		layout.Len(logoHeight),
		layout.Fill(1),
	).Split(area).Assign(&logoRect, &contentRect)

	// Determine scrollbar visibility: always visible when focused, otherwise
	// auto-hide.
	scrollbarVisible := totalLines > contentHeight && (m.sidebarScrollbarVisible || m.focus == uiFocusSidebar)

	// Clipping the logo and the visible content restyles every line, so it
	// is redone only when what is drawn changed.
	c := &m.sidebarMemo
	if c.logo != sidebarLogo || c.content != m.sidebarContent || c.offset != m.sidebarOffset ||
		c.width != contentWidth || c.height != contentHeight {
		end := min(m.sidebarOffset+contentHeight, totalLines)
		lines := strings.Split(m.sidebarContent, "\n")
		visibleStr := strings.Join(lines[m.sidebarOffset:end], "\n")
		c.logo, c.content, c.offset = sidebarLogo, m.sidebarContent, m.sidebarOffset
		c.width, c.height = contentWidth, contentHeight
		c.logoOut = lipgloss.NewStyle().
			MaxWidth(contentWidth).
			MaxHeight(logoHeight).
			Render(sidebarLogo)
		c.contentOut = lipgloss.NewStyle().
			MaxWidth(contentWidth).
			MaxHeight(contentHeight).
			Render(visibleStr)
	}

	// Draw the fixed logo.
	uv.NewStyledString(c.logoOut).Draw(scr, logoRect)

	// Draw the visible content in the scrollable area.
	uv.NewStyledString(c.contentOut).Draw(scr, contentRect)
	m.showSidebarPanels(contentRect.Min.Sub(image.Pt(0, m.sidebarOffset)), contentRect)

	// Draw scrollbar in the reserved column.
	if scrollbarVisible {
		scrollbar := m.sidebarBar.View(m.com.Styles, contentHeight, totalLines, m.sidebarOffset)
		if scrollbar != "" {
			scrollbarArea := image.Rectangle{
				Min: image.Point{X: area.Max.X - 1, Y: contentRect.Min.Y},
				Max: image.Point{X: area.Max.X, Y: area.Max.Y},
			}
			uv.NewStyledString(scrollbar).Draw(scr, scrollbarArea)
			m.sidebarBar.PaintGrip(scr, m.com.Styles, scrollbarArea.Min)
		}
	}
}

// sidebarBarRow is the row of the sidebar's scrollbar at x, y on the
// screen, and whether x, y is on it, its grip included.
func (m *UI) sidebarBarRow(x, y int) (int, bool) {
	row, dx, ok := m.sidebarBarAt(x, y)
	return row, ok && m.sidebarBar.Reaches(dx, row)
}

// sidebarBarAt is the row of the sidebar's scrollbar at x, y on the
// screen, how many columns right of the bar x is, and whether the sidebar
// has a scrollbar beside row y.
func (m *UI) sidebarBarAt(x, y int) (row, dx int, ok bool) {
	area := m.layout.sidebar
	top := area.Max.Y - m.sidebarContentHeight
	ok = m.state == uiChat && !m.isCompact && m.session != nil && m.sidebarScrollable &&
		y >= top && y < area.Max.Y
	return y - top, x - (area.Max.X - 1), ok
}

// showSidebarScrollbar reveals the sidebar's scrollbar and restarts its
// auto-hide timeout, which ensureSidebarScrollbarHide arms.
func (m *UI) showSidebarScrollbar() {
	m.sidebarScrollbarSeq++
	m.sidebarScrollbarVisible = true
}

// ensureSidebarScrollbarHide arms the hide timer of a shown sidebar
// scrollbar whose latest showing has none running.
func (m *UI) ensureSidebarScrollbarHide() tea.Cmd {
	if !m.sidebarScrollbarVisible || m.sidebarScrollbarArmed == m.sidebarScrollbarSeq {
		return nil
	}
	m.sidebarScrollbarArmed = m.sidebarScrollbarSeq
	return sidebarScrollbarHideCmd(m.sidebarScrollbarSeq)
}

// hoverSidebarScrollbar shows the sidebar's scrollbar while the pointer at
// x, y is on it or within the two columns left of it, and lights it while
// the pointer is on it. It reports whether that changed what is drawn.
func (m *UI) hoverSidebarScrollbar(x, y int) bool {
	shown := m.sidebarScrollbarVisible
	row, dx, ok := m.sidebarBarAt(x, y)
	near := ok && dx >= -2 && dx <= 0
	if near != m.sidebarScrollbarNear || near && !shown {
		// Coming near shows the bar, and going away restarts its timeout.
		m.sidebarScrollbarNear = near
		m.showSidebarScrollbar()
	}
	if m.sidebarBar.Hover(ok && m.sidebarBar.Reaches(dx, row)) {
		m.showSidebarScrollbar()
		return true
	}
	return m.sidebarScrollbarVisible != shown
}

// pressSidebarScrollbar starts dragging the sidebar's scrollbar when x, y
// is on it, and reports whether it was.
func (m *UI) pressSidebarScrollbar(x, y int) bool {
	row, on := m.sidebarBarRow(x, y)
	if !on {
		return false
	}
	m.sidebarOffset = m.sidebarBar.Press(row, m.sidebarOffset, m.sidebarTotalLines, m.sidebarContentHeight)
	return true
}

// dragSidebarScrollbar scrolls the sidebar to follow a drag of its
// scrollbar to row y of the screen, and reports whether one is going on.
func (m *UI) dragSidebarScrollbar(y int) bool {
	if !m.sidebarBar.Dragging() {
		return false
	}
	m.sidebarBar.Place(m.sidebarOffset, m.sidebarTotalLines, m.sidebarContentHeight)
	m.sidebarOffset = m.sidebarBar.Drag(y - (m.layout.sidebar.Max.Y - m.sidebarContentHeight))
	return true
}

// releaseSidebarScrollbar ends a drag of the sidebar's scrollbar on a
// release of button at x, y, and reports whether it ended one.
func (m *UI) releaseSidebarScrollbar(button tea.MouseButton, x, y int) bool {
	_, on := m.sidebarBarRow(x, y)
	return m.sidebarBar.Release(button, on)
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

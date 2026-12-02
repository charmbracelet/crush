package model

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

const (
	// pillHeightWithBorder is the height of the queue dock row, which draws
	// a heavy left border but no top or bottom edge.
	pillHeightWithBorder = 1
	// maxQueueDisplayLength is the maximum length of a queue item in the list.
	maxQueueDisplayLength = 60
)

// queueDock renders the queued-prompt dock that sits above the composer.
// The first prompt is collapsed onto the single dock row and the count
// leads. The cancel affordance and help hint are appended by renderPills.
func queueDock(queue int, first string, hover bool, width int, t *styles.Styles) string {
	if queue <= 0 || width <= 0 {
		return ""
	}
	style := t.Pills.Dock
	if hover {
		style = t.Pills.DockHover
	}
	count := t.Pills.DockCount.Render(fmt.Sprintf("%d queued", queue))
	dot := t.Pills.DockDot.Render(" · ")
	// Reserve the dock's left border and padding so the prompt truncates
	// instead of overflowing the row.
	promptWidth := max(0, width-3-lipgloss.Width(count)-lipgloss.Width(dot))
	content := count
	if first != "" && promptWidth > 0 {
		content += dot + t.Pills.DockPrompt.Render(ansi.Truncate(singleLine(first), promptWidth, "…"))
	}
	return style.Render(content)
}

// queueList renders the expanded queue items list.
func queueList(queueItems []string, t *styles.Styles) string {
	if len(queueItems) == 0 {
		return ""
	}

	prefix := t.Pills.QueueItemPrefix.Render() + " "
	lines := make([]string, 0, len(queueItems))
	for _, item := range queueItems {
		lines = append(lines, prefix+ansi.Truncate(queueItem(item, t), maxQueueDisplayLength, "…"))
	}

	return strings.Join(lines, "\n")
}

// queueItem renders one queued prompt on a single line. A subagent report
// reads like its transcript header, not the raw markup the model gets.
func queueItem(item string, t *styles.Styles) string {
	report, ok := message.ParseSubAgentReportPrompt(item)
	if !ok {
		return t.Pills.QueueItemText.Render(singleLine(item))
	}
	return chat.SubagentReportTitle(t, report.Label)
}

// singleLine collapses runs of whitespace, newlines included, so a queued
// item takes exactly the one row the pills area reserves for it.
func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// pillsHeightReasonableTerminalHeight is the minimum terminal height at which
// we auto-expand pills when there are queued prompts.
const pillsHeightReasonableTerminalHeight = 40

// autoExpandPillsIfReasonable expands the pills panel if the terminal has
// enough vertical space to show the expanded list comfortably.
func (m *UI) autoExpandPillsIfReasonable() tea.Cmd {
	if !m.hasSession() {
		return nil
	}
	if m.activeInline != nil {
		return nil
	}
	if m.height < pillsHeightReasonableTerminalHeight {
		return nil
	}
	if m.promptQueue.Shown() == 0 {
		return nil
	}
	if m.pillsExpanded {
		return nil
	}
	if m.pillsAutoExpanded {
		return nil
	}
	m.pillsExpanded = true
	m.pillsAutoExpanded = true
	m.updateLayoutAndSize()
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
	return nil
}

// togglePillsExpanded toggles the pills panel expansion state.
func (m *UI) togglePillsExpanded() tea.Cmd {
	if !m.hasSession() {
		return nil
	}
	if m.promptQueue.Shown() == 0 {
		return nil
	}
	m.pillsExpanded = !m.pillsExpanded
	m.updateLayoutAndSize()

	// Make sure to follow scroll if follow is enabled when toggling pills.
	// Note: uses ScrollToBottom (no scrollbar) since this is layout adjustment,
	// not user-initiated scrolling.
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}

	return nil
}

// pillsAttachmentGap reports whether the open list needs a blank row above
// the attachments, which otherwise sit flush against it.
func (m *UI) pillsAttachmentGap() bool {
	return m.pillsExpanded && m.hasAttachments()
}

// hasAttachments reports whether the editor holds any attachments.
func (m *UI) hasAttachments() bool {
	return m.attachments != nil && len(m.attachments.List()) > 0
}

// changeAttachments runs change and relays out if it moved the pills gap or
// the preview strip. The returned command kicks off thumbnail decoding for
// any new images.
func (m *UI) changeAttachments(change func() bool) (bool, tea.Cmd) {
	hadGap := m.pillsAttachmentGap()
	var hadPreview int
	if m.attachments != nil {
		hadPreview = m.attachments.PreviewHeight()
	}
	changed := change()
	if !changed {
		return false, nil
	}
	if m.pillsAttachmentGap() != hadGap || (m.attachments != nil && m.attachments.PreviewHeight() != hadPreview) {
		m.updateLayoutAndSize()
	}
	m.invalidateFrames()
	return true, m.attachmentPreviewCmd()
}

// cancelQueuedPrompts clears the server queue and returns its prompts to
// the composer, so the cancel can be undone by editing and sending them
// again.
func (m *UI) cancelQueuedPrompts() tea.Cmd {
	items := m.promptQueue.Items()
	if len(items) == 0 {
		return nil
	}
	if m.hasSession() {
		m.com.Workspace.AgentClearQueue(m.session.ID)
	}
	m.promptQueue.Reset()
	m.invalidatePromptQueue()
	m.pillsExpanded = false
	m.pillsAutoExpanded = false

	value := strings.Join(items, "\n")
	if existing := strings.TrimSpace(m.textarea.Value()); existing != "" {
		value = existing + "\n" + value
	}
	prevHeight := m.textarea.Height()
	m.textarea.SetValue(value)
	m.textarea.CursorEnd()
	m.updateLayoutAndSize()
	m.renderPills()
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
	return tea.Batch(m.handleTextareaHeightChange(prevHeight), m.dispatchPromptQueueRefresh())
}

// pillsAreaHeight calculates the total height needed for the pills area.
func (m *UI) pillsAreaHeight() int {
	if !m.hasSession() {
		return 0
	}
	// Suppress pills when an inline editor (e.g. question form) is active
	// to avoid competing for screen space.
	if m.activeInline != nil {
		return 0
	}
	// A permission prompt replaces the composer, so the dock steps aside.
	if m.dialog != nil && m.dialog.ContainsDialog(dialog.PermissionsID) {
		return 0
	}
	if m.promptQueue.Shown() == 0 {
		return 0
	}

	pillsAreaHeight := pillHeightWithBorder
	if m.pillsExpanded {
		pillsAreaHeight += m.promptQueue.Shown()
		if m.pillsAttachmentGap() {
			pillsAreaHeight++
		}
	}
	return pillsAreaHeight
}

// renderPills renders the queued-prompt dock and stores it in m.pillsView.
func (m *UI) renderPills() {
	m.pillsView = ""
	m.pillsCancelStart, m.pillsCancelEnd = 0, 0
	if !m.hasSession() {
		return
	}
	// Suppress pills when an inline editor (e.g. question form) is active.
	if m.activeInline != nil {
		return
	}
	// A permission prompt replaces the composer, so the dock steps aside.
	if m.dialog != nil && m.dialog.ContainsDialog(dialog.PermissionsID) {
		return
	}

	width := m.layout.pills.Dx()
	if width <= 0 {
		return
	}

	queue := m.promptQueue.Shown()
	if queue == 0 {
		return
	}

	paddingLeft := 3

	t := m.com.Styles

	// Render from the memoized queue (fetched off-thread, see
	// workspace_cache.go): renderPills runs on the Update/View path and
	// must never block on a workspace round-trip.
	items := m.promptQueue.Items()
	first := ""
	if len(items) > 0 {
		first = items[0]
	}

	helpDesc := "open"
	if m.pillsExpanded {
		helpDesc = "close"
	}
	helpKey := t.Pills.HelpKey.Render("ctrl+t")
	helpText := t.Pills.HelpText.Render(helpDesc)
	helpHint := lipgloss.JoinHorizontal(lipgloss.Center, helpKey, " ", helpText)
	cancel := t.Pills.DockCancel.Render("cancel")

	inner := max(0, width-paddingLeft-lipgloss.Width(helpHint)-lipgloss.Width(cancel)-2)
	dock := queueDock(queue, first, m.pillsHover, inner, t)
	if dock == "" {
		return
	}

	m.pillsCancelStart = m.layout.pills.Min.X + paddingLeft + lipgloss.Width(dock) + 1
	m.pillsCancelEnd = m.pillsCancelStart + lipgloss.Width(cancel)
	pillsRow := lipgloss.JoinHorizontal(lipgloss.Center, dock, " ", cancel, " ", helpHint)

	var expandedList string
	if m.pillsExpanded && len(items) > 0 {
		expandedList = queueList(items, t)
	}

	pillsArea := pillsRow
	if expandedList != "" {
		pillsArea = lipgloss.JoinVertical(lipgloss.Left, pillsRow, expandedList)
	}
	if m.pillsAttachmentGap() {
		pillsArea += "\n"
	}

	m.pillsView = t.Pills.Area.MaxWidth(width).PaddingLeft(paddingLeft).Render(pillsArea)
}

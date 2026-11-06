package model

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

const (
	// pillHeightWithBorder is the height of a pill including its border.
	pillHeightWithBorder = 3
	// maxTaskDisplayLength is the maximum length of a task name in the pill.
	maxTaskDisplayLength = 40
	// maxQueueDisplayLength is the maximum length of a queue item in the list.
	maxQueueDisplayLength = 60
)

// pillSection represents which section of the pills panel is focused.
type pillSection int

const (
	pillSectionTodos pillSection = iota
	pillSectionQueue
)

// hasIncompleteTodos returns true if there are any non-completed todos.
func hasIncompleteTodos(todos []session.Todo) bool {
	return session.HasIncompleteTodos(todos)
}

// hasInProgressTodo returns true if there is at least one in-progress todo.
func hasInProgressTodo(todos []session.Todo) bool {
	for _, todo := range todos {
		if todo.Status == session.TodoStatusInProgress {
			return true
		}
	}
	return false
}

// queuePill renders the queue count pill with gradient triangles. Pills always
// render with a border; focus within the expanded panel is conveyed by the list
// shown below the pills, not by hiding a pill's border.
func queuePill(queue int, t *styles.Styles, box lipgloss.Style) string {
	if queue <= 0 {
		return ""
	}
	triangles := styles.ForegroundGrad(t.Pills.QueueIconBase, "▶▶▶▶▶▶▶▶▶", false, t.Pills.QueueGradFromColor, t.Pills.QueueGradToColor)
	if queue < len(triangles) {
		triangles = triangles[:queue]
	}

	text := t.Pills.QueueLabel.Render(fmt.Sprintf("%d Queued", queue))
	content := fmt.Sprintf("%s %s", strings.Join(triangles, ""), text)
	return box.Render(content)
}

// todoPill renders the todo progress pill with optional spinner and task name.
// maxWidth bounds the whole pill, frame included, so the task text shrinks
// (or drops) before it pushes the ctrl+t hint off the row.
func todoPill(todos []session.Todo, spinnerView string, panelFocused bool, t *styles.Styles, box lipgloss.Style, maxWidth int) string {
	if !hasIncompleteTodos(todos) {
		return ""
	}

	completed := 0
	var currentTodo *session.Todo
	for i := range todos {
		switch todos[i].Status {
		case session.TodoStatusCompleted:
			completed++
		case session.TodoStatusInProgress:
			if currentTodo == nil {
				currentTodo = &todos[i]
			}
		}
	}

	total := len(todos)

	label := t.Pills.TodoLabel.Render("To-Do")
	progress := t.Pills.TodoProgress.Render(fmt.Sprintf("%d/%d", completed, total))

	var content string
	if panelFocused {
		content = fmt.Sprintf("%s %s", label, progress)
	} else if currentTodo != nil {
		taskText := currentTodo.Content
		if currentTodo.ActiveForm != "" {
			taskText = currentTodo.ActiveForm
		}
		content = fmt.Sprintf("%s %s %s", spinnerView, label, progress)
		taskWidth := min(maxTaskDisplayLength, maxWidth-box.GetHorizontalFrameSize()-lipgloss.Width(content)-2)
		if taskWidth >= 4 {
			if ansi.StringWidth(taskText) > taskWidth {
				taskText = ansi.Truncate(taskText, taskWidth-1, "…")
			}
			content += "  " + t.Pills.TodoCurrentTask.Render(taskText)
		}
	} else {
		content = fmt.Sprintf("%s %s", label, progress)
	}

	return box.Render(content)
}

// compactionPill renders an in-flight compaction in the todo pill's shape. The
// note's " · " separated parts read from most to least important: what is
// happening, how much, then the current phase.
func compactionPill(note, spinnerView string, t *styles.Styles, maxWidth int) string {
	parts := strings.Split(note, " \u00b7 ")
	segments := make([]string, len(parts))
	for i, part := range parts {
		switch i {
		case 0:
			segments[i] = t.Pills.TodoLabel.Render(part)
		case 1:
			segments[i] = t.Pills.TodoProgress.Render(part)
		default:
			segments[i] = t.Pills.TodoCurrentTask.Render(part)
		}
	}
	content := spinnerView + " " + strings.Join(segments, t.Pills.HelpText.Render(" \u2022 "))
	contentWidth := max(1, maxWidth-t.Pills.Focused.GetHorizontalFrameSize())
	return t.Pills.Focused.Render(ansi.Truncate(content, contentWidth, "\u2026"))
}

// todoList renders the expanded todo list.
func todoList(sessionTodos []session.Todo, spinnerView string, t *styles.Styles, width int) string {
	return chat.FormatTodosList(t, sessionTodos, spinnerView, width)
}

// queueList renders the expanded queue items list.
func queueList(queueItems []string, t *styles.Styles, width int) string {
	if len(queueItems) == 0 {
		return ""
	}

	prefix := t.Pills.QueueItemPrefix.Render() + " "
	lines := make([]string, 0, len(queueItems))
	for _, item := range queueItems {
		lines = append(lines, prefix+ansi.Truncate(queueItem(item, t), max(0, min(maxQueueDisplayLength, width-lipgloss.Width(prefix))), "…"))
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
	return chat.ReportTitle(t, report)
}

// singleLine collapses runs of whitespace, newlines included, so a queued
// item takes exactly the one row the pills area reserves for it.
func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// pillsHeightReasonableTerminalHeight is the minimum terminal height at which
// we auto-expand pills when there are incomplete todos.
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
	hasPills := hasIncompleteTodos(m.session.Todos) || m.promptQueue.Shown() > 0
	if !hasPills {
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
	if hasIncompleteTodos(m.session.Todos) {
		m.focusedPillSection = pillSectionTodos
	} else {
		m.focusedPillSection = pillSectionQueue
	}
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
	hasPills := hasIncompleteTodos(m.session.Todos) || m.promptQueue.Shown() > 0
	if !hasPills {
		return nil
	}
	m.pillsExpanded = !m.pillsExpanded
	if m.pillsExpanded {
		if hasIncompleteTodos(m.session.Todos) {
			m.focusedPillSection = pillSectionTodos
		} else {
			m.focusedPillSection = pillSectionQueue
		}
	}
	m.updateLayoutAndSize()

	// Make sure to follow scroll if follow is enabled when toggling pills.
	// Note: uses ScrollToBottom (no scrollbar) since this is layout adjustment,
	// not user-initiated scrolling.
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}

	return nil
}

// switchPillSection changes focus between todo and queue sections.
func (m *UI) switchPillSection(dir int) tea.Cmd {
	if !m.pillsExpanded || !m.hasSession() {
		return nil
	}
	hasIncompleteTodos := hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue.Shown() > 0

	if dir < 0 && m.focusedPillSection == pillSectionQueue && hasIncompleteTodos {
		m.focusedPillSection = pillSectionTodos
		m.updateLayoutAndSize()
		return nil
	}
	if dir > 0 && m.focusedPillSection == pillSectionTodos && hasQueue {
		m.focusedPillSection = pillSectionQueue
		m.updateLayoutAndSize()
		return nil
	}
	return nil
}

// effectiveFocusedSection returns the pill section that should be treated as
// focused for rendering. The stored focusedPillSection can go stale when its
// section loses all content (for example todos complete while the panel is open,
// or it defaults to todos before any todos exist). In that case we fall through
// to whichever section still has content so the expanded list stays populated.
func (m *UI) effectiveFocusedSection() pillSection {
	hasIncomplete := hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue.Shown() > 0
	switch m.focusedPillSection {
	case pillSectionQueue:
		if hasQueue {
			return pillSectionQueue
		}
		if hasIncomplete {
			return pillSectionTodos
		}
	default: // pillSectionTodos
		if hasIncomplete {
			return pillSectionTodos
		}
		if hasQueue {
			return pillSectionQueue
		}
	}
	return m.focusedPillSection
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

// changeAttachments runs change and relays out if it moved the pills gap.
func (m *UI) changeAttachments(change func() bool) bool {
	hadGap := m.pillsAttachmentGap()
	changed := change()
	if m.pillsAttachmentGap() != hadGap {
		m.updateLayoutAndSize()
		m.invalidateFrames()
	}
	return changed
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
	archiveHeight := 0
	if m.session.Archived {
		archiveHeight = 2
	}
	if m.compactionVisible() {
		return pillHeightWithBorder + archiveHeight
	}
	hasIncomplete := hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue.Shown() > 0
	hasPills := hasIncomplete || hasQueue
	if !hasPills {
		return archiveHeight
	}

	pillsAreaHeight := pillHeightWithBorder + archiveHeight
	if m.pillsExpanded {
		switch m.effectiveFocusedSection() {
		case pillSectionTodos:
			if hasIncomplete {
				pillsAreaHeight += len(m.session.Todos)
			}
		case pillSectionQueue:
			if hasQueue {
				pillsAreaHeight += m.promptQueue.Shown()
			}
		}
		if m.pillsAttachmentGap() {
			pillsAreaHeight++
		}
	}
	return pillsAreaHeight
}

// todoSpinnerVisible reports whether the pills show a spinning in-progress
// todo or compaction, so the animation clock must keep ticking for it. Like the subagent
// spinner its frame is derived from the time (see spinnerFrameIndex). The
// pills stay visible behind dialogs, so an open dialog does not stop it.
func (m *UI) todoSpinnerVisible() bool {
	return m.state == uiChat &&
		m.hasSession() &&
		(m.compactionVisible() || m.todoIsSpinning && hasInProgressTodo(m.session.Todos)) &&
		m.activeInline == nil &&
		m.layout.pills.Dx() > 0
}

// pillBox brightens the box of the pill under the pointer.
func pillBox(t *styles.Styles, hovered bool) lipgloss.Style {
	if hovered {
		return t.Pills.Hovered
	}
	return t.Pills.Focused
}

// renderPills renders the pills panel and stores it in m.pillsView.
func (m *UI) renderPills() {
	yOffset := 0
	if m.hasSession() && m.session.Archived && m.activeInline == nil && max(0, m.layout.pills.Dx()-3) > 0 {
		yOffset = 2
	}
	m.renderTaskPills(yOffset)
	if yOffset == 0 {
		return
	}
	width := max(0, m.layout.pills.Dx()-3)
	t := m.com.Styles
	badge := t.Status.ArchiveBadge.String()
	textWidth := max(0, width-lipgloss.Width(badge))
	text := ansi.Truncate("Send a message to restore this session", max(0, textWidth-t.Status.ArchiveMessage.GetHorizontalFrameSize()), "…")
	strip := ansi.Truncate(badge+t.Status.ArchiveMessage.Width(textWidth).Render(text), width, "")
	notice := t.Pills.Area.PaddingLeft(3).Render(strip)
	if m.pillsView == "" {
		m.pillsView = notice + "\n"
		return
	}
	m.pillsView = notice + "\n\n" + m.pillsView
}

func (m *UI) renderTaskPills(yOffset int) {
	m.pillsView = ""
	mouse := &m.chromeMouse
	for target := chromeTodos; target <= chromePillsToggle; target++ {
		mouse.bounds[target] = uv.Rectangle{}
	}
	if !m.hasSession() {
		return
	}
	// Suppress pills when an inline editor (e.g. question form) is active.
	if m.activeInline != nil {
		return
	}

	width := m.layout.pills.Dx()
	if width <= 0 {
		return
	}

	paddingLeft := 3
	contentWidth := max(width-paddingLeft, 0)
	t := m.com.Styles

	// A running compaction replaces the todos and the queue: until it
	// finishes neither can move, and the wait is what needs explaining.
	if m.compactionVisible() {
		m.lastTodoSpinnerFrame = spinnerFrameIndex(m.animClock.clock())
		spinner := t.Pills.TodoSpinner.Render(subAgentSpinnerFrames[m.lastTodoSpinnerFrame])
		m.pillsView = t.Pills.Area.MaxWidth(width).PaddingLeft(paddingLeft).Render(
			compactionPill(m.summarizingNote, spinner, t, contentWidth),
		)
		return
	}

	hasIncomplete := hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue.Shown() > 0

	if !hasIncomplete && !hasQueue {
		return
	}

	effective := m.effectiveFocusedSection()
	todosFocused := m.pillsExpanded && effective == pillSectionTodos
	queueFocused := m.pillsExpanded && effective == pillSectionQueue

	inProgressIcon := t.Tool.TodoInProgressIcon.Render(styles.SpinnerIcon)
	if m.todoIsSpinning {
		m.lastTodoSpinnerFrame = spinnerFrameIndex(m.animClock.clock())
		inProgressIcon = t.Pills.TodoSpinner.Render(subAgentSpinnerFrames[m.lastTodoSpinnerFrame])
	}

	helpDesc := "open"
	if m.pillsExpanded {
		helpDesc = "close"
	}
	helpKey := t.Pills.HelpKey.Underline(mouse.hovered == chromePillsToggle).Render(keyhint.Label("ctrl+t"))
	helpText := t.Pills.HelpText.Underline(mouse.hovered == chromePillsToggle).Render(helpDesc)
	helpHint := lipgloss.JoinHorizontal(lipgloss.Center, helpKey, " ", helpText)

	var queue string
	if hasQueue {
		queue = queuePill(m.promptQueue.Shown(), t, pillBox(t, mouse.hovered == chromeQueue))
	}

	var pills []string
	var targets []chromeTarget
	if hasIncomplete {
		todoWidth := contentWidth - lipgloss.Width(queue) - lipgloss.Width(helpHint) - 1
		pills = append(pills, todoPill(m.session.Todos, inProgressIcon, m.pillsExpanded, t, pillBox(t, mouse.hovered == chromeTodos), todoWidth))
		targets = append(targets, chromeTodos)
	}
	if hasQueue {
		pills = append(pills, queue)
		targets = append(targets, chromeQueue)
	}

	var expandedList string
	if m.pillsExpanded {
		if todosFocused && hasIncomplete {
			expandedList = todoList(m.session.Todos, inProgressIcon, t, contentWidth)
		} else if queueFocused && hasQueue {
			// Render from the memoized queue (fetched off-thread, see
			// workspace_cache.go): renderPills runs on the Update/View
			// path and must never block on a workspace round-trip.
			if items := m.promptQueue.Items(); len(items) > 0 {
				expandedList = queueList(items, t, contentWidth)
			}
		}
	}

	if len(pills) == 0 {
		return
	}

	pillsRow := lipgloss.JoinHorizontal(lipgloss.Top, pills...)

	// Measure the painted strings; clipped controls must not accept clicks.
	clip := m.layout.pills.Intersect(uv.Rect(0, 0, m.width, m.height))
	x, y := m.layout.pills.Min.X+paddingLeft, m.layout.pills.Min.Y+yOffset
	for i, pill := range pills {
		bounds := uv.Rect(x, y, lipgloss.Width(pill), lipgloss.Height(pill))
		if bounds.In(clip) {
			mouse.bounds[targets[i]] = bounds
		}
		x += lipgloss.Width(pill)
	}
	hintBounds := uv.Rect(x+1, y+(lipgloss.Height(pillsRow)-lipgloss.Height(helpHint))/2, lipgloss.Width(helpHint), lipgloss.Height(helpHint))
	if hintBounds.In(clip) {
		mouse.bounds[chromePillsToggle] = hintBounds
	}
	pillsRow = lipgloss.JoinHorizontal(lipgloss.Center, pillsRow, " ", helpHint)

	pillsArea := pillsRow
	if expandedList != "" {
		pillsArea = lipgloss.JoinVertical(lipgloss.Left, pillsRow, expandedList)
	}
	if m.pillsAttachmentGap() {
		pillsArea += "\n"
	}

	m.pillsView = t.Pills.Area.MaxWidth(width).PaddingLeft(paddingLeft).Render(pillsArea)
}

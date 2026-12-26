package model

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/goal"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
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
	pillSectionGoal pillSection = iota
	pillSectionTodos
	pillSectionQueue
)

// hasInProgressGoal returns true if there is an active goal.
func hasInProgressGoal(g *goal.Goal) bool {
	return g != nil && g.Status == goal.GoalActive
}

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

func (m *UI) showGoalPill() bool {
	return m.isCompact && m.currentGoal != nil
}

func goalStatus(g *goal.Goal) string {
	elapsed := time.Duration(g.ActiveSeconds) * time.Second
	if hasInProgressGoal(g) && !g.UpdatedAt.IsZero() {
		elapsed += max(0, time.Since(g.UpdatedAt))
	}
	return fmt.Sprintf("%s · %s", g.Status, elapsed.Truncate(time.Second))
}

func goalIcon(g *goal.Goal, spinner string, t *styles.Styles) string {
	icon := spinner
	switch g.Status {
	case goal.GoalPaused:
		icon = t.Pills.TodoProgress.Render("Ⅱ")
	case goal.GoalComplete:
		icon = t.Tool.TodoCompletedIcon.Render(styles.TodoCompletedIcon)
	}
	return icon
}

// goalPill renders the goal status pill.
func goalPill(g *goal.Goal, spinner string, t *styles.Styles, width int) string {
	icon := goalIcon(g, spinner, t)
	label := icon + " " + t.Pills.TodoLabel.Render("Goal")
	available := width - t.Pills.Focused.GetHorizontalFrameSize() - lipgloss.Width(label) - 2
	if available > 2 {
		text := strings.Join(strings.Fields(ansi.Strip(g.Objective)), " ")
		label += ": " + t.Pills.TodoCurrentTask.Render(ansi.Truncate(text, min(available, maxTaskDisplayLength), "…"))
	}
	return t.Pills.Focused.Render(label)
}

// queuePill renders the queue count pill with gradient triangles. Pills always
// render with a border; focus within the expanded panel is conveyed by the list
// shown below the pills, not by hiding a pill's border.
func queuePill(queue int, t *styles.Styles) string {
	if queue <= 0 {
		return ""
	}
	triangles := styles.ForegroundGrad(t.Pills.QueueIconBase, "▶▶▶▶▶▶▶▶▶", false, t.Pills.QueueGradFromColor, t.Pills.QueueGradToColor)
	if queue < len(triangles) {
		triangles = triangles[:queue]
	}

	text := t.Pills.QueueLabel.Render(fmt.Sprintf("%d Queued", queue))
	content := fmt.Sprintf("%s %s", strings.Join(triangles, ""), text)
	return t.Pills.Focused.Render(content)
}

// todoPill renders the todo progress pill with optional spinner and task name.
// maxWidth bounds the whole pill, frame included, so the task text shrinks
// (or drops) before it pushes the ctrl+t hint off the row.
func todoPill(todos []session.Todo, spinnerView string, panelFocused bool, t *styles.Styles, maxWidth int) string {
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
		taskWidth := min(maxTaskDisplayLength, maxWidth-t.Pills.Focused.GetHorizontalFrameSize()-lipgloss.Width(content)-2)
		if taskWidth >= 4 {
			if ansi.StringWidth(taskText) > taskWidth {
				taskText = ansi.Truncate(taskText, taskWidth-1, "…")
			}
			content += "  " + t.Pills.TodoCurrentTask.Render(taskText)
		}
	} else {
		content = fmt.Sprintf("%s %s", label, progress)
	}

	return t.Pills.Focused.Render(content)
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
	hasPills := hasIncompleteTodos(m.session.Todos) || m.promptQueue.Shown() > 0 || m.showGoalPill()
	if !hasPills {
		return nil
	}
	m.pillsExpanded = !m.pillsExpanded
	if m.pillsExpanded {
		if m.showGoalPill() {
			m.focusedPillSection = pillSectionGoal
		} else if hasIncompleteTodos(m.session.Todos) {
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

// switchPillSection changes focus between goal, todo and queue sections.
func (m *UI) switchPillSection(dir int) tea.Cmd {
	if !m.pillsExpanded || !m.hasSession() {
		return nil
	}
	hasGoal := m.showGoalPill()
	hasIncompleteTodos := hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue.Shown() > 0

	var sections []pillSection
	if hasGoal {
		sections = append(sections, pillSectionGoal)
	}
	if hasIncompleteTodos {
		sections = append(sections, pillSectionTodos)
	}
	if hasQueue {
		sections = append(sections, pillSectionQueue)
	}

	if len(sections) <= 1 {
		return nil
	}

	currentIndex := -1
	for i, s := range sections {
		if s == m.effectiveFocusedSection() {
			currentIndex = i
			break
		}
	}

	if currentIndex == -1 {
		return nil
	}

	nextIndex := (currentIndex + dir + len(sections)) % len(sections)
	m.focusedPillSection = sections[nextIndex]
	m.updateLayoutAndSize()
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
	if m.showGoalPill() && (m.focusedPillSection == pillSectionGoal || (!hasIncomplete && !hasQueue)) {
		return pillSectionGoal
	}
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

// syncAttachmentsFocus hides the textarea cursor while the keyboard is on
// the attachment chips and brings it back when it leaves them. wasFocused
// is whether the chips had the keyboard before the change.
func (m *UI) syncAttachmentsFocus(wasFocused bool) tea.Cmd {
	switch focused := m.attachments.Focused(); {
	case focused == wasFocused:
		return nil
	case focused:
		m.textarea.Blur()
		return nil
	case m.focus == uiFocusEditor:
		return m.textarea.Focus()
	}
	return nil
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
	if m.compactionVisible() {
		return pillHeightWithBorder
	}
	hasIncomplete := hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue.Shown() > 0
	hasGoal := m.showGoalPill()
	hasPills := hasIncomplete || hasQueue || hasGoal
	if !hasPills {
		return 0
	}

	pillsAreaHeight := pillHeightWithBorder
	if m.pillsExpanded {
		switch m.effectiveFocusedSection() {
		case pillSectionGoal:
			pillsAreaHeight++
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

// todoSpinnerVisible keeps the shared clock running for either goal
// placement, in-progress todos and compaction.
func (m *UI) todoSpinnerVisible() bool {
	if m.state != uiChat || !m.hasSession() {
		return false
	}
	if hasInProgressGoal(m.currentGoal) && !m.isCompact {
		return m.layout.sidebar.Dx() > 0
	}
	return m.activeInline == nil && m.layout.pills.Dx() > 0 &&
		(m.compactionVisible() || hasInProgressGoal(m.currentGoal) || m.todoIsSpinning && hasInProgressTodo(m.session.Todos))
}

func (m *UI) progressSpinner() string {
	m.lastTodoSpinnerFrame = spinnerFrameIndex(m.animClock.clock())
	return m.com.Styles.Pills.TodoSpinner.Render(subAgentSpinnerFrames[m.lastTodoSpinnerFrame])
}

// renderPills renders the pills panel and stores it in m.pillsView.
func (m *UI) renderPills() {
	m.pillsView = ""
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
		spinner := m.progressSpinner()
		m.pillsView = t.Pills.Area.MaxWidth(width).PaddingLeft(paddingLeft).Render(
			compactionPill(m.summarizingNote, spinner, t, contentWidth),
		)
		return
	}

	hasIncomplete := hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue.Shown() > 0
	hasGoal := m.showGoalPill()

	if !hasIncomplete && !hasQueue && !hasGoal {
		return
	}

	effective := m.effectiveFocusedSection()
	todosFocused := m.pillsExpanded && effective == pillSectionTodos
	queueFocused := m.pillsExpanded && effective == pillSectionQueue
	goalFocused := m.pillsExpanded && effective == pillSectionGoal

	inProgressIcon := t.Tool.TodoInProgressIcon.Render(styles.SpinnerIcon)
	if m.todoIsSpinning || hasGoal && hasInProgressGoal(m.currentGoal) {
		inProgressIcon = m.progressSpinner()
	}

	helpDesc := "open"
	if m.pillsExpanded {
		helpDesc = "close"
	}
	helpKey := t.Pills.HelpKey.Render(keyhint.Label("ctrl+t"))
	helpText := t.Pills.HelpText.Render(helpDesc)
	helpHint := lipgloss.JoinHorizontal(lipgloss.Center, helpKey, " ", helpText)

	var queue string
	if hasQueue {
		queue = queuePill(m.promptQueue.Shown(), t)
	}

	var pills []string
	todoWidth := contentWidth - lipgloss.Width(queue) - lipgloss.Width(helpHint) - 1
	if hasGoal {
		budget := todoWidth
		if hasIncomplete {
			budget -= lipgloss.Width(todoPill(m.session.Todos, inProgressIcon, m.pillsExpanded, t, 0))
		}
		pill := goalPill(m.currentGoal, inProgressIcon, t, budget)
		pills = append(pills, pill)
		todoWidth -= lipgloss.Width(pill)
	}
	if hasIncomplete {
		pills = append(pills, todoPill(m.session.Todos, inProgressIcon, m.pillsExpanded, t, todoWidth))
	}
	if hasQueue {
		pills = append(pills, queue)
	}

	var expandedList string
	if m.pillsExpanded {
		if goalFocused && hasGoal {
			expandedList = t.Sidebar.WorkingDir.Render(ansi.Truncate(goalStatus(m.currentGoal)+" · /goal", contentWidth, "…"))
		} else if todosFocused && hasIncomplete {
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

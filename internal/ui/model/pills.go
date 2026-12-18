package model

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/x/nerdfont"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/scheduler"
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
	pillSectionTodos pillSection = iota
	pillSectionQueue
	pillSectionCron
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

// cronPill renders the scheduled-task count pill. Its glyph matches the
// one-shot marker in the chat tool-call bodies and the scheduled list:
// the Nerd Font stopwatch where the terminal renders Nerd Font glyphs,
// and the geometric glyph elsewhere.
func cronPill(tasks []scheduler.Task, t *styles.Styles) string {
	if len(tasks) == 0 {
		return ""
	}
	icon := t.Pills.QueueLabel.Render(nerdfont.Glyph(styles.CronOneShotNerdIcon, styles.CronOneShotIcon))
	label := t.Pills.QueueLabel.Render(fmt.Sprintf("%d Scheduled", len(tasks)))
	content := fmt.Sprintf("%s %s", icon, label)
	return t.Pills.Focused.Render(content)
}

// cronList renders the expanded scheduled-task list. Each item's prefix
// glyph distinguishes recurring (↻) from one-shot (◓) tasks so the
// recurrence state is legible at a glance without expanding the full
// tool-call body.
func cronList(tasks []scheduler.Task, t *styles.Styles) string {
	if len(tasks) == 0 {
		return ""
	}

	var lines []string
	for _, task := range tasks {
		nextRun := task.NextRunAt.Local().Format("15:04")
		if task.NextRunAt.Local().Day() != time.Now().Local().Day() {
			nextRun = task.NextRunAt.Local().Format("Jan 2 15:04")
		}
		prompt := task.Prompt
		if ansi.StringWidth(prompt) > maxQueueDisplayLength {
			prompt = ansi.Truncate(prompt, maxQueueDisplayLength-1, "…")
		}
		// The glyph leads the row in the ID's color, and keeps scheduled
		// items distinct from the queued-prompt list above. The time stays
		// brighter than the ID so the row reads glyph, ID, when, what.
		text := fmt.Sprintf("%s %s %s %s",
			cronItemPrefix(task, t),
			t.Tool.CronTaskID.Render(task.ID),
			t.Tool.CronNextRun.Render(nextRun),
			t.Pills.QueueItemText.Render(prompt),
		)
		lines = append(lines, text)
	}

	return strings.Join(lines, "\n")
}

// cronItemPrefix returns the glyph prefix for a scheduled-task list
// item: ↻ for recurring, ◓ for one-shot.
func cronItemPrefix(task scheduler.Task, t *styles.Styles) string {
	// Neither prefix style carries a SetString, so the glyph has to be
	// passed in. Rendering with no argument styles the empty string and
	// the row loses its prefix entirely.
	if task.Recurring {
		return t.Tool.CronTaskID.Render(styles.CronRecurringIcon)
	}
	// The one-shot glyph is the Nerd Font stopwatch where the terminal
	// renders Nerd Font glyphs, and the geometric glyph otherwise.
	return t.Tool.CronTaskID.Render(nerdfont.Glyph(styles.CronOneShotNerdIcon, styles.CronOneShotIcon))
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
	hasPills := hasIncompleteTodos(m.session.Todos) || m.promptQueue.Shown() > 0 || len(m.cronTasks) > 0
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
	m.focusFirstPillSection()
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
	hasPills := hasIncompleteTodos(m.session.Todos) || m.promptQueue.Shown() > 0 || len(m.cronTasks) > 0
	if !hasPills {
		return nil
	}
	m.pillsExpanded = !m.pillsExpanded
	if m.pillsExpanded {
		m.focusFirstPillSection()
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

// focusFirstPillSection points the panel's focus at the first section
// that has content, in display order: todos, queued prompts, then
// scheduled tasks.
func (m *UI) focusFirstPillSection() {
	if sections := m.pillSectionsWithContent(); len(sections) > 0 {
		m.focusedPillSection = sections[0]
	}
}

// pillSectionsWithContent lists the pill sections that currently have
// something to show, in display order.
func (m *UI) pillSectionsWithContent() []pillSection {
	var sections []pillSection
	if hasIncompleteTodos(m.session.Todos) {
		sections = append(sections, pillSectionTodos)
	}
	if m.promptQueue.Shown() > 0 {
		sections = append(sections, pillSectionQueue)
	}
	if len(m.cronTasks) > 0 {
		sections = append(sections, pillSectionCron)
	}
	return sections
}

// switchPillSection moves focus between the pill sections that have
// content (todos, queued prompts, scheduled tasks) in display order.
func (m *UI) switchPillSection(dir int) tea.Cmd {
	if !m.pillsExpanded || !m.hasSession() {
		return nil
	}
	sections := m.pillSectionsWithContent()
	if len(sections) < 2 {
		return nil
	}
	idx := slices.Index(sections, m.focusedPillSection)
	if idx < 0 {
		m.focusedPillSection = sections[0]
	} else {
		m.focusedPillSection = sections[(idx+len(sections)+dir)%len(sections)]
	}
	m.updateLayoutAndSize()
	return nil
}

// effectiveFocusedSection returns the pill section that should be treated
// as focused for rendering. The stored focusedPillSection can go stale when
// its section loses all content (for example todos complete while the panel
// is open, or it defaults to todos before any todos exist). In that case we
// fall through to whichever section still has content so the expanded list
// stays populated.
func (m *UI) effectiveFocusedSection() pillSection {
	sections := m.pillSectionsWithContent()
	if len(sections) == 0 {
		return m.focusedPillSection
	}
	if slices.Contains(sections, m.focusedPillSection) {
		return m.focusedPillSection
	}
	return sections[0]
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
	hasCron := len(m.cronTasks) > 0
	hasPills := hasIncomplete || hasQueue || hasCron
	if !hasPills {
		return 0
	}

	pillsAreaHeight := pillHeightWithBorder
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
		case pillSectionCron:
			if hasCron {
				pillsAreaHeight += len(m.cronTasks)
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
		m.lastTodoSpinnerFrame = spinnerFrameIndex(m.animClock.clock())
		spinner := t.Pills.TodoSpinner.Render(subAgentSpinnerFrames[m.lastTodoSpinnerFrame])
		m.pillsView = t.Pills.Area.MaxWidth(width).PaddingLeft(paddingLeft).Render(
			compactionPill(m.summarizingNote, spinner, t, contentWidth),
		)
		return
	}

	hasIncomplete := hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue.Shown() > 0
	hasCron := len(m.cronTasks) > 0

	if !hasIncomplete && !hasQueue && !hasCron {
		return
	}

	effective := m.effectiveFocusedSection()
	todosFocused := m.pillsExpanded && effective == pillSectionTodos
	queueFocused := m.pillsExpanded && effective == pillSectionQueue
	cronFocused := m.pillsExpanded && effective == pillSectionCron

	inProgressIcon := t.Tool.TodoInProgressIcon.Render(styles.SpinnerIcon)
	if m.todoIsSpinning {
		m.lastTodoSpinnerFrame = spinnerFrameIndex(m.animClock.clock())
		inProgressIcon = t.Pills.TodoSpinner.Render(subAgentSpinnerFrames[m.lastTodoSpinnerFrame])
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
	if hasIncomplete {
		todoWidth := contentWidth - lipgloss.Width(queue) - lipgloss.Width(helpHint) - 1
		pills = append(pills, todoPill(m.session.Todos, inProgressIcon, todosFocused, t, todoWidth))
	}
	if hasQueue {
		pills = append(pills, queue)
	}
	if hasCron {
		pills = append(pills, cronPill(m.cronTasks, t))
	}

	// The expanded panel shows the focused section's list; ←/→ switches
	// between the sections that have content.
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
		} else if cronFocused && hasCron {
			expandedList = cronList(m.cronTasks, t)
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

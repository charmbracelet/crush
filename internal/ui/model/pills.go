package model

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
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
	// minTodoPillWidth fits the to-do pill without a task name.
	minTodoPillWidth = 16
	// maxTaskDisplayLength is the maximum length of a task name in the pill.
	maxTaskDisplayLength = 40
	// maxQueueDisplayLength is the maximum length of a queue item in the list.
	maxQueueDisplayLength = 60
)

// pillSection represents which section of the pills panel is focused.
type pillSection int

const (
	pillSectionTodos pillSection = iota
	pillSectionInterrupted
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
// A note says why nothing is moving and takes the place of the task name.
// maxWidth bounds the whole pill, frame included, so the text shrinks (or
// drops) before it pushes the ctrl+t hint off the row.
func todoPill(todos []session.Todo, note, spinnerView string, panelFocused bool, t *styles.Styles, maxWidth int) string {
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

	content := fmt.Sprintf("%s %s", label, progress)
	taskText := note
	if note == "" && !panelFocused && currentTodo != nil {
		content = spinnerView + " " + content
		taskText = currentTodo.Content
		if currentTodo.ActiveForm != "" {
			taskText = currentTodo.ActiveForm
		}
	}
	if taskText != "" {
		taskWidth := min(maxTaskDisplayLength, maxWidth-t.Pills.Focused.GetHorizontalFrameSize()-lipgloss.Width(content)-2)
		if taskWidth >= 4 {
			if ansi.StringWidth(taskText) > taskWidth {
				taskText = ansi.Truncate(taskText, taskWidth-1, "…")
			}
			content += "  " + t.Pills.TodoCurrentTask.Render(taskText)
		}
	}

	return t.Pills.Focused.Render(content)
}

// sessionWorking reports whether the session on screen runs a turn or a shell
// command. [UI.isAgentBusy] also counts other sessions.
func (m *UI) sessionWorking() bool {
	return m.bang.busy() || m.turnInFlight(m.currentSessionID())
}

// todoSpinning reports whether the session works on a todo.
func (m *UI) todoSpinning() bool {
	return m.hasSession() && hasInProgressTodo(m.session.Todos) && m.sessionWorking()
}

// todoNote says why the todos are not moving, or "" while the agent works on
// them.
func (m *UI) todoNote() string {
	if m.sessionWorking() {
		return ""
	}
	if reason := session.BlockedReason(m.session.Todos); reason != "" {
		return "needs you: " + singleLine(reason)
	}
	if n := m.subAgentsRunning; n == 1 {
		return "waiting on 1 agent"
	} else if n > 1 {
		return fmt.Sprintf("waiting on %d agents", n)
	}
	if m.backgroundJobs > 0 {
		return "waiting on " + backgroundJobsLabel(m.backgroundJobs)
	}
	return "paused"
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

// pillPanel is a pill's list, shown below the pills while it has the focus.
type pillPanel struct {
	section pillSection
	rows    int
	list    func(width int) string
}

// pillPanels returns the panels that have content, in the order their pills
// show.
func (m *UI) pillPanels() []pillPanel {
	if !m.hasSession() {
		return nil
	}
	t := m.com.Styles
	todos := 0
	if hasIncompleteTodos(m.session.Todos) {
		todos = len(m.session.Todos)
	}
	return slices.DeleteFunc([]pillPanel{
		{pillSectionTodos, todos, func(width int) string {
			return todoList(m.session.Todos, m.todoIcon(), t, width)
		}},
		{pillSectionInterrupted, len(m.interrupted), func(width int) string {
			return interruptedList(m.interrupted, m.mode == uiInputModePlan, t, width)
		}},
		// The queue is memoized: rendering must not wait on the workspace.
		{pillSectionQueue, m.promptQueue.Shown(), func(width int) string {
			return queueList(m.promptQueue.Items(), t, width)
		}},
	}, func(p pillPanel) bool { return p.rows == 0 })
}

func (m *UI) pillSections() []pillSection {
	var sections []pillSection
	for _, panel := range m.pillPanels() {
		sections = append(sections, panel.section)
	}
	return sections
}

// focusedPanel returns the panel that has the focus; there must be one.
func (m *UI) focusedPanel() pillPanel {
	panels := m.pillPanels()
	i := slices.IndexFunc(panels, func(p pillPanel) bool { return p.section == m.focusedPillSection })
	return panels[max(0, i)]
}

// todoIcon marks the item in progress, spinning while the agent works on it.
func (m *UI) todoIcon() string {
	t := m.com.Styles
	if !m.todoSpinning() {
		return t.Tool.TodoInProgressIcon.Render(styles.SpinnerIcon)
	}
	m.lastTodoSpinnerFrame = spinnerFrameIndex(m.animClock.clock())
	return t.Pills.TodoSpinner.Render(subAgentSpinnerFrames[m.lastTodoSpinnerFrame])
}

// openingPillSection prefers interrupted work, gone after the next message.
func openingPillSection(sections []pillSection) pillSection {
	if slices.Contains(sections, pillSectionInterrupted) {
		return pillSectionInterrupted
	}
	return sections[0]
}

// autoExpandPillsIfReasonable expands the pills panel if the terminal has
// enough vertical space to show the expanded list comfortably.
func (m *UI) autoExpandPillsIfReasonable() tea.Cmd {
	if m.activeInline != nil || m.height < pillsHeightReasonableTerminalHeight {
		return nil
	}
	sections := m.pillSections()
	if len(sections) == 0 || m.pillsExpanded || m.pillsAutoExpanded {
		return nil
	}
	m.pillsExpanded = true
	m.pillsAutoExpanded = true
	m.focusedPillSection = openingPillSection(sections)
	m.updateLayoutAndSize()
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
	return nil
}

// togglePillsExpanded toggles the pills panel expansion state.
func (m *UI) togglePillsExpanded() tea.Cmd {
	sections := m.pillSections()
	if len(sections) == 0 {
		return nil
	}
	m.pillsExpanded = !m.pillsExpanded
	if m.pillsExpanded {
		m.focusedPillSection = openingPillSection(sections)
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

// switchPillSection moves the focus to the section dir pills over.
func (m *UI) switchPillSection(dir int) tea.Cmd {
	if !m.pillsExpanded || !m.hasSession() {
		return nil
	}
	sections := m.pillSections()
	next := slices.Index(sections, m.effectiveFocusedSection()) + dir
	if next < 0 || next >= len(sections) {
		return nil
	}
	m.focusedPillSection = sections[next]
	m.updateLayoutAndSize()
	return nil
}

// effectiveFocusedSection returns the pill section that should be treated as
// focused for rendering. The stored focusedPillSection can go stale when its
// section loses all content (for example todos complete while the panel is open,
// or it defaults to todos before any todos exist). In that case we fall through
// to the first section that has content so the expanded list stays populated.
func (m *UI) effectiveFocusedSection() pillSection {
	sections := m.pillSections()
	if len(sections) == 0 || slices.Contains(sections, m.focusedPillSection) {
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
	if len(m.pillSections()) == 0 {
		return 0
	}

	pillsAreaHeight := pillHeightWithBorder
	if m.pillsExpanded {
		pillsAreaHeight += m.focusedPanel().rows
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
		(m.compactionVisible() || m.todoSpinning()) &&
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

	if len(m.pillSections()) == 0 {
		return
	}

	helpDesc := "open"
	if m.pillsExpanded {
		helpDesc = "close"
	}
	helpKey := t.Pills.HelpKey.Render(keyhint.Label("ctrl+t"))
	helpText := t.Pills.HelpText.Render(helpDesc)
	helpHint := lipgloss.JoinHorizontal(lipgloss.Center, helpKey, " ", helpText)

	queue := queuePill(m.promptQueue.Shown(), t)
	interrupted := interruptedPill(len(m.interrupted), false, t)
	room := contentWidth - lipgloss.Width(queue) - lipgloss.Width(helpHint) - 1
	if room < lipgloss.Width(interrupted)+minTodoPillWidth {
		interrupted = interruptedPill(len(m.interrupted), true, t)
	}
	todos := todoPill(m.session.Todos, m.todoNote(), m.todoIcon(), m.pillsExpanded, t, room-lipgloss.Width(interrupted))
	pills := slices.DeleteFunc([]string{todos, interrupted, queue}, func(pill string) bool { return pill == "" })

	var expandedList string
	if m.pillsExpanded {
		expandedList = m.focusedPanel().list(contentWidth)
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

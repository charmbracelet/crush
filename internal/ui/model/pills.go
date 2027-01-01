package model

import (
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

const (
	// pillHeightWithBorder is the height of a pill including its border.
	pillHeightWithBorder = 3
	// pillsPaddingLeft is the space left of the pills and their lists.
	pillsPaddingLeft = 3
	// maxTaskDisplayLength is the maximum length of a task name in the pill.
	maxTaskDisplayLength = 40
	// maxQueueDisplayLength is the maximum length of a queue item in the list.
	maxQueueDisplayLength = 60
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

// queuePill counts the prompts that wait. The short form is only the number.
func queuePill(queue int, short bool, t *styles.Styles, frame lipgloss.Style) string {
	if queue <= 0 {
		return ""
	}
	triangles := styles.ForegroundGrad(t.Pills.QueueIconBase, "▶▶▶▶▶▶▶▶▶", false, t.Pills.QueueGradFromColor, t.Pills.QueueGradToColor)
	if queue < len(triangles) {
		triangles = triangles[:queue]
	}

	label := fmt.Sprintf("%d Queued", queue)
	if short {
		triangles, label = triangles[:1], strconv.Itoa(queue)
	}
	text := t.Pills.QueueLabel.Render(label)
	content := fmt.Sprintf("%s %s", strings.Join(triangles, ""), text)
	return frame.Render(content)
}

// todoPill renders the todo progress pill with optional spinner and task name.
// A note says why nothing is moving and takes the place of the task name.
// maxWidth bounds the whole pill, frame included, so the text shrinks (or
// drops) before it pushes the ctrl+t hint off the row, and the spinner drops
// last.
func todoPill(todos []session.Todo, note, spinnerView string, expanded bool, t *styles.Styles, frame lipgloss.Style, maxWidth int) string {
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
	room := maxWidth - frame.GetHorizontalFrameSize()
	taskText := note
	if spun := spinnerView + " " + content; note == "" && !expanded && currentTodo != nil && lipgloss.Width(spun) <= room {
		content = spun
		taskText = currentTodo.Content
		if currentTodo.ActiveForm != "" {
			taskText = currentTodo.ActiveForm
		}
	}
	if taskWidth := min(maxTaskDisplayLength, room-lipgloss.Width(content)-1); taskText != "" && taskWidth >= 4 {
		content += " " + t.Pills.TodoCurrentTask.Render(ansi.Truncate(singleLine(taskText), taskWidth, "…"))
	}

	return frame.Render(content)
}

// sessionWorking reports whether the session on screen runs a turn or a shell
// command. [UI.isAgentBusy] also counts other sessions.
func (m *UI) sessionWorking() bool {
	id := m.currentSessionID()
	return m.hasSession() && (m.bang.busyIn(id) || m.turnInFlight(id))
}

// todoSpinning reports whether the session works on a todo.
func (m *UI) todoSpinning() bool {
	return m.sessionWorking() && hasInProgressTodo(m.session.Todos)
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

// queueList renders the expanded queue items list.
func queueList(queueItems []message.QueuedPrompt, t *styles.Styles, width int) string {
	prefix := t.Pills.QueueItemPrefix.Render() + " "
	room := max(0, min(maxQueueDisplayLength, width-lipgloss.Width(prefix)))
	lines := make([]string, len(queueItems))
	for i, item := range queueItems {
		lines[i] = prefix + queueItem(item, t, room)
	}
	return strings.Join(lines, "\n")
}

// queueItem renders one queued prompt on a single line. A report is named for
// the subagent or job that sent it.
func queueItem(item message.QueuedPrompt, t *styles.Styles, width int) string {
	if report, ok := message.ParseSubAgentReportPrompt(item.Text); ok {
		name := chat.RenderWorkLabel(t, singleLine(report.Label), report.IsJob())
		const outcome = " finished"
		return ansi.Truncate(ansi.Truncate(name, max(1, width-len(outcome)), "…")+t.Pills.HelpText.Render(outcome), width, "…")
	}
	text := t.Pills.QueueItemText.Render(singleLine(item.Text))
	files := queueAttachments(item.Attachments, t)
	switch {
	case files == "":
		return ansi.Truncate(text, width, "…")
	case singleLine(item.Text) == "":
		return ansi.Truncate(files, width, "…")
	}
	// Long text leaves up to half the row to what is attached.
	text = ansi.Truncate(text, width-1-min(lipgloss.Width(files), width/2), "…")
	return ansi.Truncate(text+" "+files, width, "…")
}

// queueAttachments names files and skills, each behind the icon of its chip.
func queueAttachments(files []message.QueuedAttachment, t *styles.Styles) string {
	names := make([]string, len(files))
	for i, file := range files {
		icon := attachments.Icon(t.Attachments, message.Attachment{MimeType: file.MimeType}).Value()
		names[i] = t.Pills.QueueAttachment.Render(icon) + " " + t.Pills.QueueItemText.Render(singleLine(file.Name))
	}
	return strings.Join(names, " ")
}

// singleLine collapses runs of whitespace, newlines included, so a queued
// item takes exactly the one row the pills area reserves for it.
func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// pillsOpenHeight is the terminal height from which a list starts open.
const pillsOpenHeight = 40

// pillsState is what the user chose with ctrl+t or a click. It holds for
// every session.
type pillsState int

const (
	pillsAuto pillsState = iota
	pillsOpened
	pillsClosed
)

// pillsExpanded reports whether a list is open below the pills.
func (m *UI) pillsExpanded() bool {
	if m.pills == pillsAuto {
		return m.height >= pillsOpenHeight
	}
	return m.pills == pillsOpened
}

type pillKind int

const (
	pillTodos pillKind = iota
	pillInterrupted
	pillQueue
)

// pillPanel is a pill and its list, one item to a line.
type pillPanel struct {
	kind pillKind
	// hint names the list where ctrl+t opens it next.
	hint string
	// total is how many items there are, and rows how many lines they get.
	total, rows int
	// done is how many of the first items are finished, and hidden first.
	done int
	pill func(short, open bool, frame lipgloss.Style, maxWidth int) string
	list func(width int) string
}

// pillHit is where a pill was drawn, for clicks.
type pillHit struct {
	kind pillKind
	area image.Rectangle
}

// render cuts the list to its rows, the last saying how many are hidden.
func (p pillPanel) render(t *styles.Styles, width int) string {
	list := p.list(width)
	if p.rows >= p.total {
		return list
	}
	lines, shown := strings.Split(list, "\n"), p.rows-1
	start := min(p.done, p.total-shown)
	more := t.Pills.HelpText.Render(fmt.Sprintf("+ %d more", p.total-shown))
	return strings.Join(append(slices.Clone(lines[start:start+shown]), ansi.Truncate(more, width, "…")), "\n")
}

// pillPanels returns the panels that have content, in the order their pills
// show.
func (m *UI) pillPanels() []pillPanel {
	if !m.hasSession() {
		return nil
	}
	t := m.com.Styles
	todos, done := 0, 0
	if hasIncompleteTodos(m.session.Todos) {
		todos = len(m.session.Todos)
		for _, todo := range m.session.Todos {
			if todo.Status == session.TodoStatusCompleted {
				done++
			}
		}
	}
	panels := slices.DeleteFunc([]pillPanel{
		{
			kind: pillTodos, hint: "to-do", total: todos, done: done,
			pill: func(_, open bool, frame lipgloss.Style, maxWidth int) string {
				return todoPill(m.session.Todos, m.todoNote(), m.todoIcon(), open, t, frame, maxWidth)
			},
			list: func(width int) string {
				return chat.FormatTodosList(t, m.session.Todos, m.todoIcon(), width)
			},
		},
		{
			kind: pillInterrupted, hint: "interrupted", total: len(m.interrupted),
			pill: func(short, _ bool, frame lipgloss.Style, _ int) string {
				return interruptedPill(len(m.interrupted), short, t, frame)
			},
			list: func(width int) string {
				return interruptedList(m.interrupted, m.mode == uiInputModePlan, t, width)
			},
		},
		// The queue is memoized: rendering must not wait on the workspace.
		{
			kind: pillQueue, hint: "queued", total: m.promptQueue.Shown(),
			pill: func(short, _ bool, frame lipgloss.Style, _ int) string {
				return queuePill(m.promptQueue.Shown(), short, t, frame)
			},
			list: func(width int) string {
				return queueList(m.promptQueue.Items(), t, width)
			},
		},
	}, func(p pillPanel) bool { return p.total == 0 })
	// A long list must not push the chat away.
	for i := range panels {
		panels[i].rows = min(panels[i].total, max(1, m.height/4))
	}
	return panels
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

// openPanel returns the index of the open list, or -1. A list that emptied
// makes way for the first.
func (m *UI) openPanel(panels []pillPanel) int {
	if len(panels) == 0 || !m.pillsExpanded() {
		return -1
	}
	return max(0, slices.IndexFunc(panels, func(p pillPanel) bool { return p.kind == m.pillOpen }))
}

// cyclePills opens the next list, and closes the last. A compaction hides the
// lists, so it leaves them as they are.
func (m *UI) cyclePills() {
	panels := m.pillPanels()
	if len(panels) == 0 || m.compactionVisible() {
		return
	}
	if next := m.openPanel(panels) + 1; next < len(panels) {
		m.setPills(pillsOpened, panels[next].kind)
	} else {
		m.setPills(pillsClosed, m.pillOpen)
	}
}

func (m *UI) setPills(state pillsState, open pillKind) {
	m.pills, m.pillOpen = state, open
	m.updateLayoutAndSize()
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
}

// clickPill opens the clicked pill's list, or closes it if it is open. The
// ctrl+t hint does what the key does.
func (m *UI) clickPill(p image.Point) bool {
	if m.isCompact && m.detailsOpen && p.In(m.layout.sessionDetails) {
		return false
	}
	if p.In(m.pillHint) {
		m.cyclePills()
		return true
	}
	i := slices.IndexFunc(m.pillHits, func(hit pillHit) bool { return p.In(hit.area) })
	if i < 0 {
		return false
	}
	kind := m.pillHits[i].kind
	panels := m.pillPanels()
	if open := m.openPanel(panels); open >= 0 && panels[open].kind == kind {
		m.setPills(pillsClosed, kind)
	} else {
		m.setPills(pillsOpened, kind)
	}
	return true
}

// pillsAttachmentGap reports whether the open list needs a blank row above
// the attachments, which otherwise sit flush against it.
func (m *UI) pillsAttachmentGap() bool {
	return m.pillsExpanded() && m.hasAttachments()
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
	panels := m.pillPanels()
	if len(panels) == 0 {
		return 0
	}

	pillsAreaHeight := pillHeightWithBorder
	if open := m.openPanel(panels); open >= 0 {
		pillsAreaHeight += panels[open].rows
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
	m.pillsView, m.pillHits, m.pillHint = "", nil, image.Rectangle{}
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

	contentWidth := max(width-pillsPaddingLeft, 0)
	t := m.com.Styles

	// A running compaction replaces the todos and the queue: until it
	// finishes neither can move, and the wait is what needs explaining.
	if m.compactionVisible() {
		m.lastTodoSpinnerFrame = spinnerFrameIndex(m.animClock.clock())
		spinner := t.Pills.TodoSpinner.Render(subAgentSpinnerFrames[m.lastTodoSpinnerFrame])
		m.pillsView = t.Pills.Area.MaxWidth(width).PaddingLeft(pillsPaddingLeft).Render(
			compactionPill(m.summarizingNote, spinner, t, contentWidth),
		)
		return
	}

	panels := m.pillPanels()
	if len(panels) == 0 {
		return
	}
	open := m.openPanel(panels)
	helpDesc := "open"
	switch {
	case open == len(panels)-1:
		helpDesc = "close"
	case open >= 0:
		helpDesc = panels[open+1].hint
	}
	helpKey := t.Pills.HelpKey.Render(keyhint.Label("ctrl+t"))
	helpText := t.Pills.HelpText.Render(helpDesc)
	helpHint := lipgloss.JoinHorizontal(lipgloss.Center, helpKey, " ", helpText)

	frames := make([]lipgloss.Style, len(panels))
	for i := range panels {
		frames[i] = t.Pills.Focused
		// The pill of the open list stands out when there are others.
		if i == open && len(panels) > 1 {
			frames[i] = t.Pills.Selected
		}
	}
	// least is how narrow the pills get, and with the hint what they need.
	least := func(short bool) (widths []int, spare int) {
		spare = contentWidth - lipgloss.Width(helpHint) - 1
		for i, panel := range panels {
			widths = append(widths, lipgloss.Width(panel.pill(short, i == open, frames[i], 0)))
			spare -= widths[i]
		}
		return widths, spare
	}
	short := false
	widths, spare := least(short)
	if spare < 0 {
		short = true
		widths, spare = least(short)
	}
	pills := make([]string, len(panels))
	x := m.layout.pills.Min.X + pillsPaddingLeft
	for i, panel := range panels {
		pills[i] = panel.pill(short, i == open, frames[i], widths[i]+max(0, spare))
		w := lipgloss.Width(pills[i])
		area := image.Rect(x, m.layout.pills.Min.Y, x+w, m.layout.pills.Min.Y+pillHeightWithBorder)
		m.pillHits = append(m.pillHits, pillHit{panel.kind, area.Intersect(m.layout.pills)})
		x += w
	}

	var expandedList string
	if open >= 0 {
		expandedList = panels[open].render(t, contentWidth)
	}

	pillsRow := lipgloss.JoinHorizontal(lipgloss.Top, pills...)
	if lipgloss.Width(pillsRow)+1+lipgloss.Width(helpHint) <= contentWidth {
		pillsRow = lipgloss.JoinHorizontal(lipgloss.Center, pillsRow, " ", helpHint)
		y := m.layout.pills.Min.Y + pillHeightWithBorder/2
		m.pillHint = image.Rect(x+1, y, x+1+lipgloss.Width(helpHint), y+1).Intersect(m.layout.pills)
	}

	pillsArea := pillsRow
	if expandedList != "" {
		pillsArea = lipgloss.JoinVertical(lipgloss.Left, pillsRow, expandedList)
	}
	if m.pillsAttachmentGap() {
		pillsArea += "\n"
	}

	m.pillsView = t.Pills.Area.MaxWidth(width).PaddingLeft(pillsPaddingLeft).Render(pillsArea)
}

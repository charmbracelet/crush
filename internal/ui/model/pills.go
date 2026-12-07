package model

import (
	"fmt"
	"image"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// The pills area sits between the chat and the editor. The prompts queued
// behind the running turn are pinned at its top, under the transcript, as
// the user messages they become once sent. The to-do pill follows, right
// above the editor, and opens the to-do list below it.

const (
	// pillHeightWithBorder is the height of a pill including its border.
	pillHeightWithBorder = 3
	// maxTaskDisplayLength is the maximum length of a task name in the pill.
	maxTaskDisplayLength = 40
	// pillsPaddingLeft sets the to-do pill in from the chat's left edge.
	pillsPaddingLeft = 3
	// maxQueuedLines caps the rows one queued prompt takes.
	maxQueuedLines = 4
	// progressFill fills the pill's top edge as to-dos get done.
	progressFill = "━"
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

// hasTodoPill reports whether the to-do pill shows.
func (m *UI) hasTodoPill() bool {
	return m.hasSession() && hasIncompleteTodos(m.session.Todos)
}

// todoPill renders the todo progress pill with optional spinner and task
// name, in a rounded frame whose top edge fills in as the to-dos get done
// (see progressEdge). maxWidth bounds the whole pill, frame included, so
// the task text shrinks (or drops) before it pushes the ctrl+t hint off the
// row.
func todoPill(todos []session.Todo, spinnerView string, panelFocused, hovered bool, glow int, t *styles.Styles, maxWidth int) string {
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

	frame := t.Pills.Focused
	if hovered {
		frame = t.Pills.Hovered
	}

	var content string
	if panelFocused {
		content = fmt.Sprintf("%s %s", label, progress)
	} else if currentTodo != nil {
		taskText := currentTodo.Content
		if currentTodo.ActiveForm != "" {
			taskText = currentTodo.ActiveForm
		}
		content = fmt.Sprintf("%s %s %s", spinnerView, label, progress)
		taskWidth := min(maxTaskDisplayLength, maxWidth-frame.GetHorizontalFrameSize()-lipgloss.Width(content)-2)
		if taskWidth >= 4 {
			if ansi.StringWidth(taskText) > taskWidth {
				taskText = ansi.Truncate(taskText, taskWidth-1, "…")
			}
			content += "  " + t.Pills.TodoCurrentTask.Render(taskText)
		}
	} else {
		content = fmt.Sprintf("%s %s", label, progress)
	}

	body := frame.Border(frame.GetBorderStyle(), false, true, true, true).Render(content)
	return progressEdge(todos, lipgloss.Width(body), glow, frame, t) + "\n" + body
}

// progressEdge renders the pill's top border, width cells wide, as a
// progress bar. The share of to-dos done fills in from the left in a
// gradient, the share of the one in progress follows with a light that
// runs along it while the agent works on it, and the rest stays plain
// border. glow is the light's step, or below zero to keep it off.
func progressEdge(todos []session.Todo, width, glow int, frame lipgloss.Style, t *styles.Styles) string {
	b := frame.GetBorderStyle()
	border := lipgloss.NewStyle().Foreground(frame.GetBorderTopForeground())
	inner := width - ansi.StringWidth(b.TopLeft) - ansi.StringWidth(b.TopRight)
	if inner <= 0 || len(todos) == 0 {
		return border.Render(b.TopLeft + strings.Repeat(b.Top, max(0, inner)) + b.TopRight)
	}

	done, started := 0, 0
	for _, todo := range todos {
		switch todo.Status {
		case session.TodoStatusCompleted:
			done++
		case session.TodoStatusInProgress:
			started++
		}
	}
	doneEnd := inner * done / len(todos)
	activeEnd := inner * (done + started) / len(todos)

	var s strings.Builder
	s.WriteString(border.Render(b.TopLeft))
	if doneEnd > 0 {
		fill := styles.ForegroundGrad(lipgloss.NewStyle(), strings.Repeat(progressFill, doneEnd), false, t.Pills.ProgressFromColor, t.Pills.ProgressToColor)
		s.WriteString(strings.Join(fill, ""))
	}
	for i := doneEnd; i < activeEnd; i++ {
		style := t.Pills.ProgressActive
		if glow >= 0 && i-doneEnd == glow%(activeEnd-doneEnd) {
			style = t.Pills.ProgressGlow
		}
		s.WriteString(style.Render(progressFill))
	}
	s.WriteString(border.Render(strings.Repeat(b.Top, inner-activeEnd) + b.TopRight))
	return s.String()
}

// todoList renders the expanded todo list.
func todoList(sessionTodos []session.Todo, spinnerView string, t *styles.Styles, width int) string {
	return chat.FormatTodosList(t, sessionTodos, spinnerView, width)
}

// queuedLines renders the prompts queued behind the running turn, width
// cells wide, as the user messages they become once sent: under a "Queued"
// divider, lined up with the chat's own items, with a grey dashed bar until
// they go out. A long prompt keeps its first lines, and the prompts that
// would take more than a third of the screen are counted instead.
func (m *UI) queuedLines(width int) []string {
	items := m.promptQueue.Items()
	if m.chat != nil {
		// The chat keeps a column for its scrollbar; so do these.
		width -= m.chat.scrollbarCols()
	}
	if len(items) == 0 || width <= 0 {
		m.queuedItems = nil
		return nil
	}

	t := m.com.Styles
	indent := t.Messages.SectionHeader.Render()
	bar := t.Messages.UserQueued.Render()
	lines := []string{indent + common.Section(t, "Queued", max(0, width-chat.MessageLeftPaddingTotal))}
	budget := max(pillHeightWithBorder, m.height/3)
	kept := make(map[string]chat.MessageItem, len(items))
	for i, prompt := range items {
		item, ok := m.queuedItems[prompt]
		if !ok {
			item = chat.NewUserMessageItem(t, &message.Message{
				Role:  message.User,
				Parts: []message.ContentPart{message.TextContent{Text: prompt}},
			}, nil)
		}
		kept[prompt] = item

		rows := strings.Split(item.RawRender(width), "\n")
		if len(rows) > maxQueuedLines {
			rows = append(rows[:maxQueuedLines-1], t.Section.Title.Render("…"))
		}
		if i > 0 && len(lines)+1+len(rows) > budget {
			lines = append(lines, "", indent+t.Section.Title.Render(fmt.Sprintf("+%d more", len(items)-i)))
			break
		}
		if i > 0 {
			lines = append(lines, "")
		}
		for _, row := range rows {
			lines = append(lines, bar+row)
		}
	}
	// Prompts that went out drop their items; ones still queued keep them,
	// so their markdown renders once.
	m.queuedItems = kept
	return lines
}

// pillsHeightReasonableTerminalHeight is the minimum terminal height at which
// we auto-expand pills when there are incomplete todos.
const pillsHeightReasonableTerminalHeight = 40

// autoExpandPillsIfReasonable expands the pills panel if the terminal has
// enough vertical space to show the expanded list comfortably.
func (m *UI) autoExpandPillsIfReasonable() tea.Cmd {
	if !m.hasTodoPill() || m.activeInline != nil {
		return nil
	}
	if m.height < pillsHeightReasonableTerminalHeight {
		return nil
	}
	if m.pillsExpanded || m.pillsAutoExpanded {
		return nil
	}
	m.pillsExpanded = true
	m.pillsAutoExpanded = true
	m.relayoutPills()
	return nil
}

// togglePillsExpanded opens or closes the to-do list.
func (m *UI) togglePillsExpanded() tea.Cmd {
	if !m.hasTodoPill() {
		return nil
	}
	m.pillsExpanded = !m.pillsExpanded
	m.relayoutPills()
	return nil
}

// relayoutPills makes room for the pills after their height changed. A
// chat that follows its end keeps following it; this is a layout change,
// not a user scroll, so no scrollbar shows.
func (m *UI) relayoutPills() {
	m.updateLayoutAndSize()
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
}

// todoPillAt reports whether x, y is on the to-do pill or its key hint,
// which open and close the to-do list.
func (m *UI) todoPillAt(x, y int) bool {
	return image.Pt(x, y).In(m.todoPillArea)
}

// hoverTodoPill lights up the pill's frame while the pointer is over it at
// x, y, and reports whether that changed the pill.
func (m *UI) hoverTodoPill(x, y int) bool {
	hovered := m.todoPillAt(x, y)
	if hovered == m.todoPillHovered {
		return false
	}
	m.todoPillHovered = hovered
	m.renderPills()
	return true
}

// pillsHoverable reports whether the to-do pill shows, which lights up
// under the pointer and so takes motion reports without a button held. An
// open dialog takes the pointer, so the pill waits until it closes.
func (m *UI) pillsHoverable() bool {
	return !m.todoPillArea.Empty() && !m.dialog.HasDialogs()
}

// pillsAttachmentGap reports whether the pills need a blank row above the
// attachments, which otherwise sit flush against the open to-do list or
// the queued prompts. The pill's frame keeps its own distance.
func (m *UI) pillsAttachmentGap() bool {
	if !m.hasAttachments() || !m.hasSession() {
		return false
	}
	if hasIncompleteTodos(m.session.Todos) {
		return m.pillsExpanded
	}
	return m.promptQueue.Shown() > 0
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
	return m.pillsHeight(m.layout.main.Dx())
}

// pillsHeight is the height of the pills area width cells wide, which is
// the width of the chat above it.
func (m *UI) pillsHeight(width int) int {
	// Suppress pills when an inline editor (e.g. question form) is active
	// to avoid competing for screen space.
	if !m.hasSession() || m.activeInline != nil {
		return 0
	}
	height := len(m.queuedLines(width))
	if hasIncompleteTodos(m.session.Todos) {
		if height > 0 {
			height++
		}
		height += pillHeightWithBorder
		if m.pillsExpanded {
			height += len(m.session.Todos)
		}
	}
	if height > 0 && m.pillsAttachmentGap() {
		height++
	}
	return height
}

// todoSpinnerVisible reports whether the pills show a spinning in-progress
// todo, so the animation clock must keep ticking for it. Like the subagent
// spinner its frame is derived from the time (see spinnerFrameIndex). The
// pills stay visible behind dialogs, so an open dialog does not stop it.
func (m *UI) todoSpinnerVisible() bool {
	return m.todoIsSpinning &&
		m.state == uiChat &&
		m.hasSession() &&
		hasInProgressTodo(m.session.Todos) &&
		m.activeInline == nil &&
		m.layout.pills.Dx() > 0
}

// renderPills renders the pills area into m.pillsView: the queued prompts,
// then the to-do pill with its key hint and, while open, its list. It
// notes where the pill landed, for the pointer.
func (m *UI) renderPills() {
	m.pillsView = ""
	m.todoPillArea = image.Rectangle{}
	area := m.layout.pills
	// Suppress pills when an inline editor (e.g. question form) is active.
	if !m.hasSession() || m.activeInline != nil || area.Dx() <= 0 || area.Dy() <= 0 {
		m.todoPillHovered = false
		return
	}

	width := area.Dx()
	rows := m.queuedLines(width)
	pillTop, pillWidth := -1, 0
	if hasIncompleteTodos(m.session.Todos) {
		t := m.com.Styles
		contentWidth := max(width-pillsPaddingLeft, 0)

		inProgressIcon := t.Tool.TodoInProgressIcon.Render(styles.SpinnerIcon)
		glow := -1
		if m.todoIsSpinning {
			now := m.animClock.clock()
			m.lastTodoSpinnerFrame = spinnerFrameIndex(now)
			inProgressIcon = t.Pills.TodoSpinner.Render(subAgentSpinnerFrames[m.lastTodoSpinnerFrame])
			glow = spinnerStep(now)
		}

		helpDesc := "open"
		if m.pillsExpanded {
			helpDesc = "close"
		}
		helpKey := t.Pills.HelpKey.Render("ctrl+t")
		helpText := t.Pills.HelpText.Render(helpDesc)
		helpHint := lipgloss.JoinHorizontal(lipgloss.Center, helpKey, " ", helpText)

		pill := todoPill(m.session.Todos, inProgressIcon, m.pillsExpanded, m.todoPillHovered, glow, t, contentWidth-lipgloss.Width(helpHint)-1)
		pillsRow := lipgloss.JoinHorizontal(lipgloss.Center, pill, " ", helpHint)
		pillsArea := pillsRow
		if m.pillsExpanded {
			pillsArea = lipgloss.JoinVertical(lipgloss.Left, pillsRow, todoList(m.session.Todos, inProgressIcon, t, contentWidth))
		}

		if len(rows) > 0 {
			rows = append(rows, "")
		}
		pillTop, pillWidth = len(rows), lipgloss.Width(pillsRow)
		rows = append(rows, strings.Split(t.Pills.Area.MaxWidth(width).PaddingLeft(pillsPaddingLeft).Render(pillsArea), "\n")...)
	}
	if len(rows) > 0 && m.pillsAttachmentGap() {
		rows = append(rows, "")
	}

	// On a terminal too short for every row, the rows nearest the editor
	// stay.
	cut := max(0, len(rows)-area.Dy())
	if pillTop -= cut; pillTop >= 0 {
		x, y := area.Min.X+pillsPaddingLeft, area.Min.Y+pillTop
		m.todoPillArea = image.Rect(x, y, x+pillWidth, y+pillHeightWithBorder)
	}
	if m.todoPillArea.Empty() {
		m.todoPillHovered = false
	}
	m.pillsView = strings.Join(rows[cut:], "\n")
}

package model

import (
	"fmt"
	"image"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/keyhint"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// The pills area sits between the chat and the editor. The to-do pill sits
// right above the editor and opens the to-do list below it. The prompts
// queued behind the running turn end the transcript instead, above it.

const (
	// pillHeightWithBorder is the height of a pill including its border.
	pillHeightWithBorder = 3
	// maxTaskDisplayLength is the maximum length of a task name in the pill.
	maxTaskDisplayLength = 40
	// pillsPaddingLeft sets the to-do pill in from the chat's left edge.
	pillsPaddingLeft = 3
)

// pillTarget is what the pointer is on in the pills row: a pill, or the
// ctrl+t hint beside them.
type pillTarget int

const (
	pillNone pillTarget = iota
	pillTodos
	pillQueue
	pillToggle
	pillTargets
)

// pillAt returns what of the pills row is at x, y of the screen.
func (m *UI) pillAt(x, y int) pillTarget {
	if m.state != uiChat {
		return pillNone
	}
	p := image.Pt(x, y).Sub(m.layout.pills.Min)
	for target, area := range m.pillAreas {
		if p.In(area) {
			return pillTarget(target)
		}
	}
	return pillNone
}

// clickPill acts on a click on the to-do pill or its key hint: both open
// and close the to-do list. Focus stays where it was, so the editor keeps
// what is being typed.
func (m *UI) clickPill(pillTarget) {
	_ = m.togglePillsExpanded()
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

// hasTodoPill reports whether the to-do pill shows.
func (m *UI) hasTodoPill() bool {
	return m.hasSession() && hasIncompleteTodos(m.session.Todos)
}

// todoPill renders the todo progress pill with optional spinner and task
// name, in a rounded frame whose top edge fills in as the to-dos get done
// (see progressEdge). maxWidth bounds the whole pill, frame included, so
// the task text shrinks (or drops) before it pushes the ctrl+t hint off the
// row.
func todoPill(todos []session.Todo, spinnerView string, panelFocused bool, glow int, t *styles.Styles, maxWidth int) string {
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

// progressEdge renders the pill's top border, width cells wide, with the
// progress drawn in the border itself, so the frame stays one line that
// only changes color. The share of to-dos done takes a gradient, the share
// of the one in progress follows with a light that runs along it while the
// agent works on it, and the rest keeps the frame's color. glow is the
// light's step, or below zero to keep it off.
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
		fill := styles.ForegroundGrad(lipgloss.NewStyle(), strings.Repeat(b.Top, doneEnd), false, t.Pills.ProgressFromColor, t.Pills.ProgressToColor)
		s.WriteString(strings.Join(fill, ""))
	}
	for i := doneEnd; i < activeEnd; i++ {
		style := t.Pills.ProgressActive
		if glow >= 0 && i-doneEnd == glow%(activeEnd-doneEnd) {
			style = t.Pills.ProgressGlow
		}
		s.WriteString(style.Render(b.Top))
	}
	s.WriteString(border.Render(strings.Repeat(b.Top, inner-activeEnd) + b.TopRight))
	return s.String()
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

// pillsAttachmentGap reports whether the open list needs a blank row above
// the attachments, which otherwise sit flush against it.
func (m *UI) pillsAttachmentGap() bool {
	return m.pillsExpanded && m.hasAttachments()
}

// hasAttachments reports whether the editor holds any attachments.
func (m *UI) hasAttachments() bool {
	return m.attachments != nil && len(m.attachments.List()) > 0
}

// syncAttachmentsFocus hides the prompt cursor while the keyboard is on
// the attachment chips and brings it back when it leaves them. wasFocused
// is whether the chips had the keyboard before the change.
func (m *UI) syncAttachmentsFocus(wasFocused bool) tea.Cmd {
	switch focused := m.attachments.Focused(); {
	case focused == wasFocused:
		return nil
	case focused:
		m.prompt.Blur()
		return nil
	case m.focus == uiFocusEditor:
		return m.prompt.Focus()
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
	// Suppress pills when an inline editor (e.g. question form) is active
	// to avoid competing for screen space.
	if m.activeInline != nil {
		return 0
	}
	if m.compactionVisible() {
		return pillHeightWithBorder
	}
	if !m.hasTodoPill() {
		return 0
	}
	height := pillHeightWithBorder
	if m.pillsExpanded {
		height += len(m.session.Todos)
		if m.pillsAttachmentGap() {
			height++
		}
	}
	return height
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

// renderPills renders the to-do pill, its key hint and, while open, its
// list into m.pillsView, and notes where the pill landed, for the pointer.
func (m *UI) renderPills() {
	m.pillsView = ""
	m.todoPillArea = image.Rectangle{}
	m.pillAreas = [pillTargets]image.Rectangle{}
	area := m.layout.pills
	// Suppress pills when an inline editor (e.g. question form) is active.
	compacting := m.compactionVisible()
	if !(m.hasTodoPill() || compacting) || m.activeInline != nil || area.Dx() <= 0 || area.Dy() <= 0 {
		return
	}

	t := m.com.Styles
	width := area.Dx()
	contentWidth := max(width-pillsPaddingLeft, 0)

	// A running compaction replaces the to-do pill: until it finishes the
	// to-dos cannot move, and the wait is what needs explaining.
	if compacting {
		m.lastTodoSpinnerFrame = spinnerFrameIndex(m.animClock.clock())
		spinner := t.Pills.TodoSpinner.Render(subAgentSpinnerFrames[m.lastTodoSpinnerFrame])
		rows := strings.Split(t.Pills.Area.MaxWidth(width).PaddingLeft(pillsPaddingLeft).Render(
			compactionPill(m.summarizingNote, spinner, t, contentWidth),
		), "\n")
		m.pillsView = strings.Join(rows[max(0, len(rows)-area.Dy()):], "\n")
		return
	}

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
	var helpHint string
	if toggle := m.keyMap.Chat.TogglePills.Help().Key; toggle != "" {
		helpHint = t.Pills.HelpKey.Render(keyhint.Label(toggle)) + " " + t.Pills.HelpText.Render(helpDesc)
	}

	pill := todoPill(m.session.Todos, inProgressIcon, m.pillsExpanded, glow, t, contentWidth-lipgloss.Width(helpHint)-1)
	pillsRow := lipgloss.JoinHorizontal(lipgloss.Center, pill, " ", helpHint)
	pillsArea := pillsRow
	if m.pillsExpanded {
		pillsArea = lipgloss.JoinVertical(lipgloss.Left, pillsRow, todoList(m.session.Todos, inProgressIcon, t, contentWidth))
	}
	rows := strings.Split(t.Pills.Area.MaxWidth(width).PaddingLeft(pillsPaddingLeft).Render(pillsArea), "\n")
	if m.pillsAttachmentGap() {
		rows = append(rows, "")
	}

	// On a terminal too short for every row, the rows nearest the editor
	// stay, and a pill cut short takes no clicks.
	cut := max(0, len(rows)-area.Dy())
	if cut == 0 {
		x, y := area.Min.X+pillsPaddingLeft, area.Min.Y
		m.todoPillArea = image.Rect(x, y, x+lipgloss.Width(pillsRow), y+pillHeightWithBorder)
		// The pointer's areas, from the pills row's corner: the pill, and
		// the key hint centered beside it.
		w := lipgloss.Width(pill)
		m.pillAreas[pillTodos] = image.Rect(pillsPaddingLeft, 0, pillsPaddingLeft+w, pillHeightWithBorder)
		hint := pillsPaddingLeft + w + 1
		m.pillAreas[pillToggle] = image.Rect(hint, 1, hint+lipgloss.Width(helpHint), 2)
	}
	m.pillsView = strings.Join(rows[cut:], "\n")
}

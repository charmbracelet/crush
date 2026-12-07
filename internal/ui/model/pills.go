package model

import (
	"fmt"
	"image"
	"image/color"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// The pills are the tray above the editor: a dock for the to-do list and
// one for the queued prompts. Each dock is a summary row that opens its
// list upward, so the row stays under the pointer that clicked it.

// pillSection is a dock in the tray.
type pillSection int

const (
	pillSectionTodos pillSection = iota
	pillSectionQueue
)

// pillHover is the summary row under the pointer, if any.
type pillHover struct {
	section pillSection
	ok      bool
}

const (
	// pillBar runs down the left edge of a dock.
	pillBar = "▌"
	// pillCaretClosed ends a summary row whose list is closed, pointing
	// the way the list opens, as the mode badge does; pillCaretOpen ends
	// the one that is open.
	pillCaretClosed = "▲"
	pillCaretOpen   = "▼"
	// pillIndent sets the rows of an open list in from its summary row.
	pillIndent = "  "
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

// hasPills reports whether the tray has a dock to show.
func (m *UI) hasPills() bool {
	return m.hasSession() && (hasIncompleteTodos(m.session.Todos) || m.promptQueue.Shown() > 0)
}

// span is a run of text in one style.
type span struct {
	text  string
	style lipgloss.Style
}

// spansWidth returns the width of spans laid end to end.
func spansWidth(spans []span) int {
	w := 0
	for _, s := range spans {
		w += ansi.StringWidth(s.text)
	}
	return w
}

// dockRow renders a dock row width cells wide on bg: the bar, then left,
// then right against the far edge. On a narrow row left gives way from its
// end, and right goes once left has no room at all.
func dockRow(width int, bg color.Color, bar lipgloss.Style, left, right []span) string {
	const (
		lead  = 2 // The bar and the space after it.
		trail = 1 // The space after right.
	)
	if width < lead+trail {
		return ""
	}
	room := width - lead - trail - spansWidth(right) - 1
	if room <= 0 {
		right = nil
		room = width - lead - trail
	}
	fill := lipgloss.NewStyle().Background(bg)
	var b strings.Builder
	b.WriteString(bar.Background(bg).Render(pillBar))
	b.WriteString(fill.Render(" "))
	used := lead
	for _, s := range left {
		if room <= 0 {
			break
		}
		text := s.text
		if ansi.StringWidth(text) > room {
			text = ansi.Truncate(text, room, "…")
		}
		b.WriteString(s.style.Background(bg).Render(text))
		w := ansi.StringWidth(text)
		room -= w
		used += w
	}
	b.WriteString(fill.Render(strings.Repeat(" ", max(0, width-used-spansWidth(right)-trail))))
	for _, s := range right {
		b.WriteString(s.style.Background(bg).Render(s.text))
	}
	b.WriteString(fill.Render(strings.Repeat(" ", trail)))
	return b.String()
}

// todoText is what a to-do reads as: what is being done, while it is.
func todoText(todo session.Todo) string {
	if todo.Status == session.TodoStatusInProgress && todo.ActiveForm != "" {
		return todo.ActiveForm
	}
	return todo.Content
}

// todoMark returns the mark of the to-do in progress: the spinner while
// the agent works on it.
func (m *UI) todoMark() span {
	t := m.com.Styles
	if !m.todoIsSpinning {
		return span{styles.SpinnerIcon, t.Tool.TodoInProgressIcon}
	}
	m.lastTodoSpinnerFrame = spinnerFrameIndex(m.animClock.clock())
	return span{subAgentSpinnerFrames[m.lastTodoSpinnerFrame], t.Pills.TodoSpinner}
}

// todoSummary is the to-do dock's summary row: mark, how many to-dos are
// done and, while the list is closed, the one in progress. With none in
// progress a pending dot leads instead.
func todoSummary(todos []session.Todo, mark span, open bool, t *styles.Styles) []span {
	done := 0
	var current *session.Todo
	for i := range todos {
		switch todos[i].Status {
		case session.TodoStatusCompleted:
			done++
		case session.TodoStatusInProgress:
			if current == nil {
				current = &todos[i]
			}
		}
	}
	if current == nil {
		mark = span{styles.TodoPendingIcon, t.Tool.TodoPendingIcon}
	}
	row := []span{
		mark,
		{" ", lipgloss.NewStyle()},
		{"To-Do", t.Pills.Label},
		{fmt.Sprintf(" %d/%d", done, len(todos)), t.Pills.Muted},
	}
	if current != nil && !open {
		row = append(row, span{" · ", t.Pills.Muted}, span{todoText(*current), t.Pills.Summary})
	}
	return row
}

// queueSummary is the queue dock's summary row: how many prompts wait and,
// while the list is closed, the next one.
func queueSummary(items []string, open bool, t *styles.Styles) []span {
	row := []span{{fmt.Sprintf("%d queued", len(items)), t.Pills.Label}}
	if !open {
		row = append(row, span{" · ", t.Pills.Muted}, queuedText(items[0], t.Pills.Summary, t))
	}
	return row
}

// queuedText is how a queued prompt reads on one row. A prompt sent with
// attachments alone has no text to show, so it says so.
func queuedText(item string, style lipgloss.Style, t *styles.Styles) span {
	if text := singleLine(item); text != "" {
		return span{text, style}
	}
	return span{"(attachments)", t.Pills.Muted}
}

// todoRows renders the open to-do list, a row per to-do.
func todoRows(todos []session.Todo, mark span, width int, bar lipgloss.Style, t *styles.Styles) []string {
	rows := make([]string, 0, len(todos))
	for _, todo := range chat.SortedTodos(todos) {
		icon, text := span{styles.TodoPendingIcon, t.Tool.TodoPendingIcon}, t.Pills.TodoPending
		switch todo.Status {
		case session.TodoStatusCompleted:
			icon, text = span{styles.TodoCompletedIcon, t.Tool.TodoCompletedIcon}, t.Pills.TodoDone
		case session.TodoStatusInProgress:
			icon, text = mark, t.Pills.TodoActive
		}
		left := []span{{pillIndent, lipgloss.NewStyle()}, icon, {" ", lipgloss.NewStyle()}, {todoText(todo), text}}
		rows = append(rows, dockRow(width, t.Pills.Background, bar, left, nil))
	}
	return rows
}

// queueRows renders the open queue, a row per prompt, numbered in the
// order they go out.
func queueRows(items []string, width int, bar lipgloss.Style, t *styles.Styles) []string {
	digits := len(strconv.Itoa(len(items)))
	rows := make([]string, 0, len(items))
	for i, item := range items {
		left := []span{
			{pillIndent, lipgloss.NewStyle()},
			{fmt.Sprintf("%*d", digits, i+1), t.Pills.Muted},
			{" ", lipgloss.NewStyle()},
			queuedText(item, t.Pills.QueueItem, t),
		}
		rows = append(rows, dockRow(width, t.Pills.Background, bar, left, nil))
	}
	return rows
}

// singleLine collapses runs of whitespace, newlines included, so a queued
// item takes exactly the one row the tray reserves for it.
func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// pillsHeightReasonableTerminalHeight is the minimum terminal height at which
// we auto-expand pills when there are incomplete todos.
const pillsHeightReasonableTerminalHeight = 40

// autoExpandPillsIfReasonable expands the pills panel if the terminal has
// enough vertical space to show the expanded list comfortably.
func (m *UI) autoExpandPillsIfReasonable() tea.Cmd {
	if !m.hasPills() || m.activeInline != nil {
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
	m.focusedPillSection = m.defaultPillSection()
	m.relayoutPills()
	return nil
}

// togglePillsExpanded toggles the pills panel expansion state.
func (m *UI) togglePillsExpanded() tea.Cmd {
	if !m.hasPills() {
		return nil
	}
	m.pillsExpanded = !m.pillsExpanded
	if m.pillsExpanded {
		m.focusedPillSection = m.defaultPillSection()
	}
	m.relayoutPills()
	return nil
}

// defaultPillSection is the dock whose list opens first: the to-do list,
// unless there is none.
func (m *UI) defaultPillSection() pillSection {
	if hasIncompleteTodos(m.session.Todos) {
		return pillSectionTodos
	}
	return pillSectionQueue
}

// relayoutPills makes room for the tray after its height changed. A chat
// that follows its end keeps following it; this is a layout change, not a
// user scroll, so no scrollbar shows.
func (m *UI) relayoutPills() {
	m.updateLayoutAndSize()
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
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
		m.relayoutPills()
		return nil
	}
	if dir > 0 && m.focusedPillSection == pillSectionTodos && hasQueue {
		m.focusedPillSection = pillSectionQueue
		m.relayoutPills()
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

// pillAt returns the dock whose summary row is at x, y.
func (m *UI) pillAt(x, y int) (pillSection, bool) {
	for s, r := range m.pillRows {
		if image.Pt(x, y).In(r) {
			return pillSection(s), true
		}
	}
	return 0, false
}

// hoverPill lights up the summary row under the pointer at x, y, and
// reports whether that changed the tray.
func (m *UI) hoverPill(x, y int) bool {
	s, ok := m.pillAt(x, y)
	hover := pillHover{section: s, ok: ok}
	if hover == m.pillHover {
		return false
	}
	m.pillHover = hover
	m.renderPills()
	return true
}

// clickPill opens the dock's list, or closes it when it is the one open.
// Only one list is open at a time, as with ctrl+t and the arrows.
func (m *UI) clickPill(s pillSection) {
	if m.pillsExpanded && m.effectiveFocusedSection() == s {
		m.pillsExpanded = false
	} else {
		m.pillsExpanded = true
		m.focusedPillSection = s
	}
	m.relayoutPills()
}

// pillsHoverable reports whether the tray shows a summary row the pointer
// can light up, which takes motion reports without a button held. An open
// dialog takes the pointer, so the tray waits until it closes.
func (m *UI) pillsHoverable() bool {
	return m.pillsView != "" && !m.dialog.HasDialogs()
}

// pillsAttachmentGap reports whether the tray needs a blank row above the
// attachments, which otherwise sit flush against its last row.
func (m *UI) pillsAttachmentGap() bool {
	return m.hasAttachments()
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
	// Suppress pills when an inline editor (e.g. question form) is active
	// to avoid competing for screen space.
	if !m.hasPills() || m.activeInline != nil {
		return 0
	}
	hasTodos := hasIncompleteTodos(m.session.Todos)
	queued := m.promptQueue.Shown()
	height := 0
	if hasTodos {
		height++
	}
	if queued > 0 {
		height++
	}
	if m.pillsExpanded {
		switch m.effectiveFocusedSection() {
		case pillSectionTodos:
			if hasTodos {
				height += len(m.session.Todos)
			}
		case pillSectionQueue:
			height += queued
		}
	}
	if m.pillsAttachmentGap() {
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

// renderPills renders the tray into m.pillsView and notes where each
// summary row landed, for the pointer.
func (m *UI) renderPills() {
	m.pillsView = ""
	m.pillRows = [2]image.Rectangle{}
	// Suppress pills when an inline editor (e.g. question form) is active.
	area := m.layout.pills
	if !m.hasPills() || m.activeInline != nil || area.Dx() <= 0 || area.Dy() <= 0 {
		m.pillHover = pillHover{}
		return
	}

	t := m.com.Styles
	width := area.Dx()
	todos := m.session.Todos
	queue := m.promptQueue.Items()
	hasTodos := hasIncompleteTodos(todos)
	open := m.effectiveFocusedSection()
	isOpen := func(s pillSection) bool { return m.pillsExpanded && open == s }
	mark := m.todoMark()

	var rows []string
	summaries := [2]int{-1, -1}
	summary := func(s pillSection, bar lipgloss.Style, left []span, last bool) {
		bg := t.Pills.Background
		if m.pillHover == (pillHover{section: s, ok: true}) {
			bg = t.Pills.HoverBackground
		}
		caret := pillCaretClosed
		if isOpen(s) {
			caret = pillCaretOpen
		}
		right := []span{{caret, t.Pills.Muted}}
		if last {
			right = append([]span{{"ctrl+t ", t.Pills.Muted}}, right...)
		}
		summaries[s] = len(rows)
		rows = append(rows, dockRow(width, bg, bar, left, right))
	}
	if hasTodos {
		if isOpen(pillSectionTodos) {
			rows = append(rows, todoRows(todos, mark, width, t.Pills.TodoBar, t)...)
		}
		summary(pillSectionTodos, t.Pills.TodoBar, todoSummary(todos, mark, isOpen(pillSectionTodos), t), len(queue) == 0)
	}
	if len(queue) > 0 {
		// Render from the memoized queue (fetched off-thread, see
		// workspace_cache.go): renderPills runs on the Update/View path
		// and must never block on a workspace round-trip.
		if isOpen(pillSectionQueue) {
			rows = append(rows, queueRows(queue, width, t.Pills.QueueBar, t)...)
		}
		summary(pillSectionQueue, t.Pills.QueueBar, queueSummary(queue, isOpen(pillSectionQueue), t), true)
	}
	if m.pillsAttachmentGap() {
		rows = append(rows, "")
	}

	// A tray taller than its area loses its top rows, the far end of an
	// open list, so the summary rows stay.
	cut := max(0, len(rows)-area.Dy())
	for s, row := range summaries {
		if row -= cut; row >= 0 {
			y := area.Min.Y + row
			m.pillRows[s] = image.Rect(area.Min.X, y, area.Max.X, y+1)
		}
	}
	m.pillsView = strings.Join(rows[cut:], "\n")
}

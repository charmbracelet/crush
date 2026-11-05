package model

import (
	"context"
	"image"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"
)

const (
	sessionSidebarWidthDefault = 32
	sessionSidebarWidthMin     = 24
	sessionSidebarCollapseAt   = 16
)

type sessionSidebar struct {
	input         textinput.Model
	list          *list.FilterableList
	sessions      []session.Session
	generation    uint64
	loading       bool
	loaded        bool
	width         int
	collapsed     bool
	dragging      bool
	dragWidth     int
	hovered       bool
	scrollbar     common.ScrollbarInteraction
	mousePosition image.Point
	// hoverShown is whether the row under the pointer is painted as
	// hovered. Sidebar keys hide it until the pointer moves again, and a
	// held button means a drag rather than a hover.
	hoverShown bool
	unread     map[string]bool
	activity   sessionSidebarActivity
	// reveal is a session this client restored. The cursor moves to it
	// when it rejoins the list, without opening it.
	reveal string
}

type sessionListLoadedMsg struct {
	generation uint64
	sessions   []session.Session
	err        error
}

func (m *UI) sessionSidebarFits(width, height int) bool {
	return (m.state == uiChat || m.state == uiLanding) &&
		width >= 80+sessionSidebarWidthDefault && height >= 24
}

func (m *UI) sessionSidebarWidth(width, height int) int {
	if m.sessions.collapsed || !m.sessionSidebarFits(width, height) {
		return 0
	}
	preferred := m.sessions.width
	if preferred == 0 {
		preferred = sessionSidebarWidthDefault
	}
	return min(preferred, width-80)
}

func (m *UI) toggleSessionSidebar() tea.Cmd {
	m.sessions.hovered = false
	m.sessions.hoverShown = false
	m.sessions.collapsed = !m.sessions.collapsed
	if m.sessions.collapsed {
		m.cancelSidebarSessionLoad()
		var cmd tea.Cmd
		if m.focus == uiFocusSessions {
			cmd = m.leaveSessionSidebar()
		}
		m.updateLayoutAndSize()
		return cmd
	}
	m.updateLayoutAndSize()
	return m.focusSessionSidebar()
}

func (m *UI) dragSessionSidebar(x int) tea.Cmd {
	if x+1 < sessionSidebarCollapseAt {
		// Preserve the width from before the gesture, not its narrowest point.
		m.sessions.width = m.sessions.dragWidth
		m.sessions.dragging = false
		return m.toggleSessionSidebar()
	}
	m.sessions.width = max(sessionSidebarWidthMin, min(x+1, m.width-80))
	cmd := m.chat.BeginResize()
	m.updateLayoutAndSize()
	return cmd
}

func (m *UI) initSessionSidebar() {
	if m.sessions.list != nil {
		return
	}
	m.sessions.list = list.NewFilterableList()
	m.sessions.list.RegisterRenderCallback(func(index, selected int, item list.Item) list.Item {
		if row, ok := item.(*sidebarSessionItem); ok {
			active := row.session.ID == m.currentSessionID()
			hasActive := m.currentSessionID() != ""
			unread := m.sessions.unread[row.session.ID]
			if row.active != active || row.hasActive != hasActive || row.unread != unread {
				row.active = active
				row.hasActive = hasActive
				row.unread = unread
				row.Bump()
			}
		}
		return item
	})
	m.sessions.input = textinput.New()
	m.sessions.input.SetStyles(m.com.Styles.TextInput)
	m.sessions.input.SetVirtualCursor(false)
	m.sessions.input.Placeholder = "Find a session"
	m.sessions.input.CharLimit = 256
	m.sessions.input.SetWidth(sessionSidebarWidthDefault - 7)
}

func (m *UI) fetchSessionList() tea.Cmd {
	if m.sessions.loading || m.com.Workspace == nil {
		return nil
	}
	m.initSessionSidebar()
	m.sessions.loading = true
	generation, ws := m.sessions.generation, m.com.Workspace
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		sessions, err := ws.ListSessions(ctx)
		return sessionListLoadedMsg{generation: generation, sessions: sessions, err: err}
	}
}

func (m *UI) applySessionList(msg sessionListLoadedMsg) tea.Cmd {
	m.sessions.loading = false
	if msg.generation != m.sessions.generation {
		return m.fetchSessionList()
	}
	if msg.err != nil {
		return util.ReportError(msg.err)
	}
	initial := !m.sessions.loaded
	selected := m.selectedSidebarSessionID()
	if initial {
		selected = m.currentSessionID()
	}
	m.sessions.loaded = true
	m.sessions.sessions = msg.sessions
	m.rebuildSessionList(selected)
	if initial {
		m.sessions.list.ScrollToSelected()
	}
	return nil
}

func (m *UI) updateSessionList(event pubsub.Event[session.Session]) {
	if event.Payload.ParentSessionID != "" {
		return
	}
	m.sessions.generation++
	if !m.sessions.loaded {
		return
	}
	selected := m.selectedSidebarSessionID()
	// Archiving leaves the list like deleting; restoring publishes the
	// session unarchived, which adds it back.
	m.sessions.sessions = dialog.SessionsAfterEvent(m.sessions.sessions, event, false)
	revealed := false
	if event.Payload.ID == m.sessions.reveal && !event.Payload.Archived {
		selected, m.sessions.reveal, revealed = m.sessions.reveal, "", true
	}
	m.rebuildSessionList(selected)
	if revealed {
		m.sessions.list.ScrollToSelected()
	}
}

func (m *UI) rebuildSessionList(selectedID string) {
	m.initSessionSidebar()
	selected := m.sessions.list.Selected()
	offset, _ := m.sessions.list.ScrollPosition()
	items := make([]list.FilterableItem, len(m.sessions.sessions))
	for i, s := range m.sessions.sessions {
		item := newSidebarSessionItem(s, m.com.Styles)
		item.setActivity(m.sessions.activity.snapshot[s.ID])
		items[i] = item
	}
	m.sessions.list.SetItems(items...)
	m.sessions.list.SetFilter(m.sessions.input.Value())
	m.sessions.list.SetSelected(min(max(0, selected), m.sessions.list.Len()-1))
	if m.sessions.list.Len() > 0 {
		m.sessions.list.ScrollToIndex(offset)
	}
	kept := false
	if selectedID != "" {
		for i, item := range m.sessions.list.FilteredItems() {
			if item, ok := item.(*sidebarSessionItem); ok && item.session.ID == selectedID {
				m.sessions.list.SetSelected(i)
				kept = true
				break
			}
		}
	}
	if !kept && selectedID != "" {
		// The cursor's session left, so show the one it fell through to.
		m.sessions.list.ScrollToSelected()
	}
}

func (m *UI) selectedSidebarSessionID() string {
	if m.sessions.list != nil {
		if item, ok := m.sessions.list.SelectedItem().(*sidebarSessionItem); ok {
			return item.session.ID
		}
	}
	return ""
}

func (m *UI) selectSidebarSession(id string) {
	if m.sessions.list == nil {
		return
	}
	for i, item := range m.sessions.list.FilteredItems() {
		if item, ok := item.(*sidebarSessionItem); ok && item.session.ID == id {
			m.sessions.list.SetSelected(i)
			m.sessions.list.ScrollToSelected()
			return
		}
	}
}

func (m *UI) focusSessionSidebar() tea.Cmd {
	m.initSessionSidebar()
	m.focus = uiFocusSessions
	m.textarea.Blur()
	m.chat.Blur()
	if m.activeInline != nil {
		m.activeInline.SetFocused(false)
	}
	m.closeCompletions()
	m.sessions.input.Focus()
	if m.status != nil && m.chat != nil && (m.activeInline != nil || m.status.ShowingAll()) {
		m.updateLayoutAndSize()
	}
	if !m.sessions.loaded {
		return m.fetchSessionList()
	}
	return nil
}

func (m *UI) leaveSessionSidebar() tea.Cmd {
	m.cancelSidebarSessionLoad()
	m.sessions.input.Blur()
	if m.activeInline != nil {
		m.focusActiveInline(uiFocusEditor)
		return nil
	}
	m.focus = uiFocusEditor
	if m.status != nil && m.chat != nil && m.status.ShowingAll() {
		m.updateLayoutAndSize()
	}
	return m.textarea.Focus()
}

func (m *UI) handleSessionSidebarKey(msg tea.KeyPressMsg) tea.Cmd {
	s := &m.sessions
	s.hoverShown = false
	k := &m.keyMap.SessionList
	switch {
	case key.Matches(msg, m.keyMap.Help):
		m.status.ToggleHelp()
		m.updateLayoutAndSize()
		return nil
	case key.Matches(msg, m.keyMap.Commands):
		return m.openCommandsDialog()
	case key.Matches(msg, m.keyMap.Chat.ToggleSidebar):
		if m.canToggleSidebar() {
			return m.toggleCompactMode()
		}
		return nil
	case key.Matches(msg, m.keyMap.Sessions):
		return m.toggleSessionSidebar()
	case key.Matches(msg, k.Close):
		return m.leaveSessionSidebar()
	case key.Matches(msg, m.keyMap.Chat.NewSession):
		cmd, started := m.startNewSession()
		if !started {
			return cmd
		}
		return tea.Batch(cmd, m.leaveSessionSidebar())
	case key.Matches(msg, k.Choose):
		return m.activateSidebarSession()
	case key.Matches(msg, k.Rename, k.Delete):
		item, ok := s.list.SelectedItem().(*sidebarSessionItem)
		if !ok {
			return nil
		}
		m.cancelSidebarSessionLoad()
		if key.Matches(msg, k.Delete) {
			m.dialog.OpenDialog(dialog.NewSessionDelete(m.com, item.session))
		} else {
			m.dialog.OpenDialog(dialog.NewSessionRename(m.com, item.session))
		}
		return nil
	case key.Matches(msg, k.Next):
		if s.list.IsSelectedLast() {
			s.list.SelectFirst()
		} else {
			s.list.SelectNext()
		}
	case key.Matches(msg, k.Previous):
		if s.list.IsSelectedFirst() {
			s.list.SelectLast()
		} else {
			s.list.SelectPrev()
		}
	case key.Matches(msg, k.PageDown):
		s.list.SetSelected(min(len(s.list.FilteredItems())-1, s.list.Selected()+max(1, s.list.Height())))
	case key.Matches(msg, k.PageUp):
		s.list.SetSelected(max(0, s.list.Selected()-max(1, s.list.Height())))
	default:
		previous := s.input.Value()
		var cmd tea.Cmd
		s.input, cmd = s.input.Update(msg)
		if previous == s.input.Value() {
			return cmd
		}
		s.list.SetFilter(s.input.Value())
		s.list.SetSelected(0)
	}
	s.list.ScrollToSelected()
	m.cancelSidebarSessionLoad()
	return nil
}

// cancelSidebarSessionLoad abandons a load the session sidebar started that
// has not landed yet, so leaving or filtering the sidebar keeps the open
// conversation. A load that already landed keeps reading its nested
// transcripts.
func (m *UI) cancelSidebarSessionLoad() {
	if m.sessionLoadFocusEditor {
		m.abandonSessionLoad()
	}
}

func (m *UI) activateSidebarSession() tea.Cmd {
	id := m.selectedSidebarSessionID()
	if id == "" {
		return nil
	}
	if id == m.currentSessionID() {
		// Cancel any pending load for another conversation so it cannot land
		// over the open one, while keeping nested transcript reads running.
		if m.sessionLoad.ctx != nil && !m.sessionLoad.nestedPending {
			m.abandonSessionLoad()
		}
		return m.leaveSessionSidebar()
	}
	cmd := m.loadSession(id)
	// Focus the composer once the requested conversation is ready.
	m.sessionLoadFocusEditor = true
	return cmd
}

// sessionSidebarHoverRow returns the row painted as hovered, or -1. Hover
// follows the pointer without moving the keyboard cursor, so rows that scroll
// beneath a still pointer take the hover in turn.
func (m *UI) sessionSidebarHoverRow() int {
	if !m.sessions.hoverShown || m.sessions.dragging || m.sessions.list == nil ||
		m.layout.sessions.Empty() || m.dialog.HasDialogs() {
		return -1
	}
	area := m.sessionListArea()
	pointer := m.sessions.mousePosition
	if !pointer.In(area) {
		return -1
	}
	index, _ := m.sessions.list.ItemIndexAtPosition(pointer.X-area.Min.X, pointer.Y-area.Min.Y)
	return index
}

// sessionSidebarPointer is the pointer-driven state that changes how the
// sidebar draws: the divider highlight, the hovered row, and the scrollbar.
type sessionSidebarPointer struct {
	divider           bool
	hoverRow          int
	selected          int
	offsetIndex       int
	offsetLine        int
	scrollbar         common.ScrollbarPart
	scrollbarDragging bool
}

func (m *UI) sessionSidebarPointer() sessionSidebarPointer {
	pointer := sessionSidebarPointer{
		divider:           m.sessions.hovered,
		hoverRow:          m.sessionSidebarHoverRow(),
		selected:          -1,
		scrollbar:         m.sessions.scrollbar.Hovered(),
		scrollbarDragging: m.sessions.scrollbar.Dragging(),
	}
	if m.sessions.list != nil {
		pointer.selected = m.sessions.list.Selected()
		pointer.offsetIndex, pointer.offsetLine = m.sessions.list.ScrollPosition()
	}
	return pointer
}

// sessionScrollbarGeometry maps the session list onto its scrollbar. Session
// rows occupy one line each, so the geometry needs no scan.
func (m *UI) sessionScrollbarGeometry() common.ScrollbarGeometry {
	if m.sessions.list == nil || m.layout.sessions.Empty() {
		return common.ScrollbarGeometry{}
	}
	area := m.sessionListArea()
	offset, line := m.sessions.list.ScrollPosition()
	return common.NewScrollbarGeometry(area.Dy(), m.sessions.list.Len(), area.Dy(), offset+line)
}

// handleSessionScrollbar routes a pointer gesture to the session list's
// scrollbar and reports whether the scrollbar took it. A drag keeps capture
// outside the scrollbar until the left button is released.
func (m *UI) handleSessionScrollbar(msg tea.MouseMsg) bool {
	bar := &m.sessions.scrollbar
	if m.sessions.list == nil || m.layout.sessions.Empty() || m.dialog.HasDialogs() && !bar.Dragging() {
		bar.Reset()
		return false
	}
	area := m.sessionListArea()
	column := area.Max.X
	mouse := msg.Mouse()
	var geometry common.ScrollbarGeometry
	// The divider right of the scrollbar keeps its own drag, so a grip
	// widened toward it never takes the pointer there.
	if bar.Dragging() || mouse.X <= column && bar.Reaches(mouse.X, column) {
		geometry = m.sessionScrollbarGeometry()
	}
	offset, scroll, handled := bar.HandleMouse(msg, geometry, column, area.Min.Y)
	if scroll {
		m.sessions.list.ScrollBy(offset - m.sessions.list.Offset())
	}
	return handled
}

func (m *UI) sessionListArea() image.Rectangle {
	area := m.layout.sessions
	area.Min.Y += 2
	area.Max.Y -= 6
	area.Max.X -= 2
	return area
}

func (m *UI) sessionDividerAt(x, y int) bool {
	return image.Pt(x, y).In(m.layout.sessions) && x == m.layout.sessions.Max.X-1
}

func (m *UI) clickSessionSidebar(msg tea.MouseClickMsg) tea.Cmd {
	if msg.Button != tea.MouseLeft {
		return nil
	}
	if m.sessionDividerAt(msg.X, msg.Y) {
		m.chat.ClearMouse()
		m.sessions.dragging = true
		m.sessions.dragWidth = m.layout.sessions.Dx()
		return nil
	}
	if m.handleSessionScrollbar(msg) {
		return nil
	}
	if msg.Y == m.layout.sessions.Max.Y-1 {
		if m.focus != uiFocusSessions {
			return m.focusSessionSidebar()
		}
		return m.toggleSessionSidebar()
	}
	area := m.sessionListArea()
	if image.Pt(msg.X, msg.Y).In(area) {
		index, _ := m.sessions.list.ItemIndexAtPosition(msg.X-area.Min.X, msg.Y-area.Min.Y)
		if index >= 0 {
			m.sessions.list.SetSelected(index)
			var cmd tea.Cmd
			if m.focus == uiFocusSessions {
				cmd = m.leaveSessionSidebar()
			}
			return tea.Batch(cmd, m.activateSidebarSession())
		}
	}
	if msg.Y == m.layout.sessions.Max.Y-2 {
		cmd, started := m.startNewSession()
		if !started {
			return cmd
		}
		return tea.Batch(cmd, m.leaveSessionSidebar())
	}
	return m.focusSessionSidebar()
}

func (m *UI) drawSessionSidebar(scr uv.Screen) *tea.Cursor {
	area := m.layout.sessions
	if area.Empty() || m.sessions.list == nil {
		return nil
	}
	t := m.com.Styles
	border := t.Dialog.ScrollbarTrack
	if !m.dialog.HasDialogs() && (m.sessions.hovered || m.sessions.dragging) {
		border = border.Foreground(t.Dialog.NormalItem.GetForeground())
	}
	for y := area.Min.Y; y < area.Max.Y; y++ {
		uv.NewStyledString(border.Render("│")).Draw(scr, image.Rect(area.Max.X-1, y, area.Max.X, y+1))
	}
	inputArea := image.Rect(area.Min.X+1, area.Min.Y, area.Max.X-2, area.Min.Y+1)
	m.sessions.input.SetWidth(max(1, area.Dx()-7))
	uv.NewStyledString(m.sessions.input.View()).Draw(scr, inputArea)
	listArea := m.sessionListArea()
	m.sessions.list.SetSize(listArea.Dx(), max(0, listArea.Dy()))
	if m.focus == uiFocusSessions {
		m.sessions.list.Focus()
	} else {
		m.sessions.list.Blur()
	}
	// Filtering happens on input changes, not during rendering; rebuilding
	// here would discard the list's intra-item scroll offset.
	uv.NewStyledString(m.sessions.list.List.Render()).Draw(scr, listArea)
	if row := m.sessionSidebarHoverRow(); row >= 0 {
		y := m.sessions.mousePosition.Y
		common.PaintHover(scr, t, image.Rect(listArea.Min.X, y, listArea.Max.X, y+1))
	}
	geometry := m.sessionScrollbarGeometry()
	// Rows can scroll beneath a still pointer, so hover follows the geometry.
	m.sessions.scrollbar.Refresh(geometry)
	if scrollbar := geometry.Render(t, m.sessions.scrollbar.Hovered()); scrollbar != "" {
		column := listArea.Max.X
		uv.NewStyledString(scrollbar).Draw(scr, image.Rect(column, listArea.Min.Y, column+1, listArea.Max.Y))
		if m.sessions.scrollbar.Gripped() {
			// The divider sits right of the scrollbar, so the grip widens only
			// into the list.
			clip := image.Rect(column-1, listArea.Min.Y, column+1, listArea.Max.Y)
			geometry.DrawGrip(t, scr, clip, column, listArea.Min.Y)
		}
	}
	if m.sessions.list.Len() == 0 {
		text := "No sessions found"
		if !m.sessions.loaded {
			text = "Loading sessions…"
		}
		uv.NewStyledString(t.Dialog.SecondaryText.Render(text)).Draw(scr, listArea)
	}
	hint := func(binding key.Binding) string {
		h := binding.Help()
		return t.Dialog.Help.ShortKey.Inline(true).Render(h.Key) + " " + t.Dialog.Help.ShortDesc.Inline(true).Render(h.Desc)
	}
	put := func(y int, text string) {
		uv.NewStyledString(ansi.Truncate(text, area.Dx()-3, "…")).Draw(scr, image.Rect(area.Min.X+1, y, area.Max.X-2, y+1))
	}
	if m.focus == uiFocusSessions {
		put(area.Max.Y-6, hint(m.keyMap.SessionList.Navigate)+t.Dialog.Help.ShortSeparator.Inline(true).Render(" • ")+hint(m.keyMap.SessionList.Choose))
		put(area.Max.Y-5, hint(m.keyMap.SessionList.Rename))
		put(area.Max.Y-4, hint(m.keyMap.SessionList.Delete))
	}
	put(area.Max.Y-2, hint(m.keyMap.Chat.NewSession))
	browse := m.keyMap.Sessions
	browse.SetHelp("ctrl+s", "find session")
	if m.focus == uiFocusSessions {
		browse.SetHelp("ctrl+s", "hide sessions")
	}
	put(area.Max.Y-1, hint(browse))
	if m.focus == uiFocusSessions {
		cursor := m.sessions.input.Cursor()
		if cursor != nil {
			cursor.X += inputArea.Min.X
			cursor.Y += inputArea.Min.Y
		}
		return cursor
	}
	return nil
}

type sidebarSessionItem struct {
	session session.Session
	// title is the session title on one line, which search matches index.
	title     string
	match     fuzzy.Match
	styles    *styles.Styles
	focused   bool
	active    bool
	hasActive bool
	unread    bool
	// A value, not a pointer, so a row built without NewVersioned still
	// tracks its version.
	list.Versioned

	activity  session.ActivityState
	startedAt time.Time
	frameTime time.Time
}

func newSidebarSessionItem(sess session.Session, t *styles.Styles) *sidebarSessionItem {
	return &sidebarSessionItem{
		session: sess,
		title:   strings.Join(strings.Fields(ansi.Strip(sess.Title)), " "),
		styles:  t,
	}
}

func (s *sidebarSessionItem) Filter() string { return s.title }

// SetMatch implements list.MatchSettable, so rows underline what a search
// matched.
func (s *sidebarSessionItem) SetMatch(match fuzzy.Match) {
	if !slices.Equal(s.match.MatchedIndexes, match.MatchedIndexes) {
		s.match = match
		s.Bump()
	}
}

func (s *sidebarSessionItem) SetFocused(focused bool) {
	if s.focused != focused {
		s.focused = focused
		s.Bump()
	}
}

func (s *sidebarSessionItem) Version() uint64 {
	return s.Versioned.Version() + uint64(time.Now().Unix()/60)
}

func (s *sidebarSessionItem) advance(now time.Time) bool {
	if !dialog.SessionShimmers(session.Activity{State: s.activity, StartedAt: s.startedAt}) {
		return false
	}
	s.frameTime = now
	s.Bump()
	return true
}

func (s *sidebarSessionItem) Render(width int) string {
	row := s.styles.DialogItemStyle(s.focused, s.active, s.hasActive).Padding(0)
	ageStyle := s.styles.Dialog.SecondaryText.Padding(0)
	if s.active || s.focused {
		ageStyle = row
	}
	attention := ""
	if dot := dialog.SessionStatusColor(s.styles, s.activity, s.unread); dot != nil {
		attention = row.Foreground(dot).Render("●")
	}
	// The dot sits before the age, inside the row's highlight.
	trailing := ""
	if attention != "" {
		trailing = attention + row.Render(" ")
	}
	age := common.FormatAge(time.Since(time.Unix(s.session.UpdatedAt, 0)))
	titleWidth := max(0, width-3-ansi.StringWidth(age)-ansi.StringWidth(trailing))
	title, matched := common.TruncateMiddle(s.title, titleWidth, s.match.MatchedIndexes)
	return row.Render(" ") + s.renderTitle(title, matched, row) +
		row.Render(strings.Repeat(" ", max(0, titleWidth-ansi.StringWidth(title))+1)) +
		trailing + ageStyle.Render(age) + row.Render(" ")
}

// renderTitle underlines search matches and shimmers a working title the
// same way the sessions picker does.
func (s *sidebarSessionItem) renderTitle(title string, matched []int, row lipgloss.Style) string {
	activity := session.Activity{State: s.activity, StartedAt: s.startedAt}
	return row.Render(dialog.SessionTitle(title, matched, activity, s.frameTime))
}

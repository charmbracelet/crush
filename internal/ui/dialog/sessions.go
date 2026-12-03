package dialog

import (
	"cmp"
	"image"
	"slices"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	uv "github.com/charmbracelet/ultraviolet"
)

// SessionsID is the identifier for the session selector dialog.
const SessionsID = "session"

// sessionInfoMaxPercent is the most of a row a timestamp may take before timestamps are hidden.
const sessionInfoMaxPercent = 35

// Session is a session selector dialog.
type Session struct {
	scrollbar
	com              *common.Common
	help             help.Model
	list             *list.FilterableList
	input            textinput.Model
	sessions         []session.Session
	currentSessionID string
	archived         bool
	// archivedOnly hides the Current tab while the session sidebar lists
	// current sessions beside the chat.
	archivedOnly bool
	pending      bool
	// loading is true until Load fills a dialog opened before its list
	// arrived.
	loading bool
	// activity and unread colour each session's status dot.
	activity map[string]session.Activity
	unread   map[string]bool

	scrolledToSelection bool
	mouse               listMouse
	infoWidth           int
	infoValid           bool

	keyMap struct {
		Select     key.Binding
		Next       key.Binding
		Previous   key.Binding
		PageDown   key.Binding
		PageUp     key.Binding
		NewSession key.Binding
		UpDown     key.Binding
		Delete     key.Binding
		Rename     key.Binding
		Close      key.Binding
		SwitchTab  key.Binding
		Help       key.Binding
		Archive    key.Binding
	}
}

var _ Dialog = (*Session)(nil)

// NewSessionsLoading creates a picker, open on the Current or Archived tab,
// that shows its list loading until [Session.Load] fills it. Callers list
// sessions off the event loop, because in client/server mode the list is an
// HTTP round trip, and open the picker at once so nothing typed meanwhile
// goes elsewhere.
func NewSessionsLoading(com *common.Common, selectedSessionID string, archived bool) *Session {
	s := NewSessionsFromList(com, nil, selectedSessionID, archived)
	s.loading = true
	return s
}

// NewSessionsFromList creates a picker from an already loaded session list,
// open on the Current or Archived tab.
func NewSessionsFromList(com *common.Common, sessions []session.Session, selectedSessionID string, archived bool) *Session {
	// Load fills the list below.
	s := &Session{com: com, currentSessionID: selectedSessionID, archived: archived, loading: true}

	help := help.New()
	help.Styles = com.Styles.DialogHelpStyles()

	s.help = help
	s.list = list.NewFilterableList()
	s.list.Focus()

	s.input = textinput.New()
	s.input.SetVirtualCursor(false)
	s.input.Placeholder = "Enter session name"
	s.input.SetStyles(com.Styles.TextInput)
	s.input.Focus()

	s.keyMap.Select = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "open"),
	)
	s.keyMap.Next = key.NewBinding(
		key.WithKeys("down", "ctrl+j"),
		key.WithHelp("↓", "next item"),
	)
	s.keyMap.Previous = key.NewBinding(
		key.WithKeys("up", "ctrl+k"),
		key.WithHelp("↑", "previous item"),
	)
	s.keyMap.PageDown = key.NewBinding(key.WithKeys("pgdown"))
	s.keyMap.PageUp = key.NewBinding(key.WithKeys("pgup"))
	// ctrl+n starts a new session everywhere, so it no longer moves the
	// cursor here.
	s.keyMap.NewSession = key.NewBinding(key.WithKeys("ctrl+n"))
	s.keyMap.UpDown = upDownKey("choose")
	s.keyMap.Delete = key.NewBinding(
		key.WithKeys("ctrl+x"),
		key.WithHelp("ctrl+x", "delete"),
	)
	s.keyMap.Rename = key.NewBinding(
		key.WithKeys("ctrl+r"),
		key.WithHelp("ctrl+r", "rename"),
	)
	s.keyMap.Close = CloseKey
	s.keyMap.SwitchTab = key.NewBinding(key.WithKeys("tab", "shift+tab"), key.WithHelp("tab", "switch tab"))
	s.keyMap.Help = key.NewBinding(key.WithKeys("ctrl+g"), key.WithHelp("ctrl+g", "more"))
	s.keyMap.Archive = key.NewBinding(key.WithKeys("alt+a"), key.WithHelp("alt+a", "archive"))

	s.Load(sessions, selectedSessionID)
	return s
}

// Load fills a picker opened with [NewSessionsLoading], with the cursor on
// the selected session, and keeps any filter typed while it loaded. A tab
// load that landed meanwhile already filled it, so Load then does nothing.
func (s *Session) Load(sessions []session.Session, selectedSessionID string) {
	if !s.loading {
		return
	}
	s.loading = false
	s.currentSessionID = selectedSessionID
	s.sessions = sessions
	s.list.SetItems(s.sessionItems()...)
	s.scrolledToSelection = false
	if query := s.input.Value(); query != "" {
		s.list.SetFilter(query)
		s.list.SetSelected(0)
		return
	}
	selected := 0
	for i, sess := range sessions {
		if sess.ID == selectedSessionID {
			selected = i
			break
		}
	}
	s.list.SetSelected(selected)
}

// Loading reports whether the picker still waits for its first list.
func (s *Session) Loading() bool {
	return s.loading
}

// ID implements Dialog.
func (s *Session) ID() string {
	return SessionsID
}

// HandlesHover keeps content hover available even without a scrollbar.
func (s *Session) HandlesHover() bool { return true }

// HandleMsg implements Dialog.
func (s *Session) HandleMsg(msg tea.Msg) Action {
	if offset, scroll, handled := s.handleMsg(msg); handled {
		s.mouse.shown = false
		if scroll {
			s.list.ScrollBy(offset - s.list.Offset())
		}
		return nil
	}
	// A pending tab load is about to replace the rows, so rows and tabs
	// take the pointer only while browsing a loaded tab.
	if s.pending {
		s.mouse.track(msg)
	} else if s.mouse.handle(msg, s.list.List) {
		return ActionSelectSession{s.selectedSessionItem().Session}
	} else if click, ok := msg.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft && image.Pt(click.X, click.Y).In(s.mouse.radios) {
		return s.clickTab(click.X)
	}
	switch msg := msg.(type) {
	case sessionsLoadedMsg:
		return s.applySessionsLoaded(msg)
	case tea.KeyPressMsg:
		if s.pending {
			if key.Matches(msg, s.keyMap.Close) {
				return ActionClose{}
			}
			return nil
		}
		switch {
		case key.Matches(msg, s.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, s.keyMap.SwitchTab):
			if !s.archivedOnly {
				return s.loadTab(!s.archived)
			}
		case key.Matches(msg, s.keyMap.Help):
			s.help.ShowAll = !s.help.ShowAll
		case key.Matches(msg, s.keyMap.Archive):
			item := s.selectedSessionItem()
			switch {
			case item == nil:
			case s.archived:
				// The UI restores it, so the sidebar can reveal it.
				return ActionRestoreSession{SessionID: item.ID()}
			default:
				return s.setArchived(item.ID(), true)
			}
		case key.Matches(msg, s.keyMap.Rename):
			// Nothing to rename when the filter matches no session.
			if item := s.selectedSessionItem(); item != nil {
				return ActionPromptSessionRename{Session: item.Session}
			}
		case key.Matches(msg, s.keyMap.Delete):
			if item := s.selectedSessionItem(); item != nil {
				return ActionConfirmSessionDelete{Session: item.Session}
			}
		case key.Matches(msg, s.keyMap.Previous):
			s.list.Focus()
			if s.list.IsSelectedFirst() {
				s.list.SelectLast()
			} else {
				s.list.SelectPrev()
			}
			s.list.ScrollToSelected()
		case key.Matches(msg, s.keyMap.Next):
			s.list.Focus()
			if s.list.IsSelectedLast() {
				s.list.SelectFirst()
			} else {
				s.list.SelectNext()
			}
			s.list.ScrollToSelected()
		case key.Matches(msg, s.keyMap.PageDown, s.keyMap.PageUp):
			if s.list.Len() == 0 {
				break
			}
			page := max(1, s.list.Height())
			if key.Matches(msg, s.keyMap.PageUp) {
				page = -page
			}
			s.list.Focus()
			s.list.SetSelected(min(max(0, s.list.Selected()+page), s.list.Len()-1))
			s.list.ScrollToSelected()
		case key.Matches(msg, s.keyMap.NewSession):
			return ActionNewSession{}
		case key.Matches(msg, s.keyMap.Select):
			if item := s.list.SelectedItem(); item != nil {
				sessionItem := item.(*SessionItem)
				return ActionSelectSession{sessionItem.Session}
			}
		default:
			prevValue := s.input.Value()
			var cmd tea.Cmd
			s.input, cmd = s.input.Update(msg)
			value := s.input.Value()
			if value != prevValue {
				s.mouse.bounds = image.Rectangle{}
				s.infoValid = false
				s.list.SetFilter(value)
				s.list.ScrollToTop()
				s.list.SetSelected(0)
			}
			return ActionCmd{cmd}
		}
	case common.CoalescedWheelMsg:
		if s.wheelOver(msg) {
			s.list.ScrollBy(int(msg.DeltaY))
		}
	}
	return nil
}

// SessionsAfterEvent returns sessions after a session event: a deleted
// session leaves, a session whose archived state no longer matches the list
// leaves, and anything else is added or replaced. The result stays ordered
// by last update, newest first, like the lists the workspace returns.
func SessionsAfterEvent(sessions []session.Session, event pubsub.Event[session.Session], archived bool) []session.Session {
	if event.Payload.ParentSessionID != "" {
		return sessions
	}
	index := slices.IndexFunc(sessions, func(s session.Session) bool { return s.ID == event.Payload.ID })
	switch {
	case event.Type == pubsub.DeletedEvent || event.Payload.Archived != archived:
		if index < 0 {
			return sessions
		}
		return slices.Delete(sessions, index, index+1)
	case index >= 0:
		sessions[index] = event.Payload
	default:
		sessions = append(sessions, event.Payload)
	}
	slices.SortStableFunc(sessions, func(a, b session.Session) int { return cmp.Compare(b.UpdatedAt, a.UpdatedAt) })
	return sessions
}

// ApplySessionEvent updates the open picker after a session changed
// elsewhere, such as in another client, keeping the cursor on its session.
func (s *Session) ApplySessionEvent(event pubsub.Event[session.Session]) {
	if event.Type == pubsub.DeletedEvent && event.Payload.ID == s.currentSessionID {
		s.currentSessionID = ""
	}
	s.sessions = SessionsAfterEvent(s.sessions, event, s.archived)
	selected := ""
	if item := s.selectedSessionItem(); item != nil {
		selected = item.ID()
	}
	index := s.list.Selected()
	// SetItems keeps the query and the scroll, so an event elsewhere in the
	// list leaves the view where the user put it.
	s.list.SetItems(s.sessionItems()...)
	s.list.SetSelected(min(max(0, index), s.list.Len()-1))
	kept := false
	for i, item := range s.list.FilteredItems() {
		if row, ok := item.(*SessionItem); ok && row.ID() == selected {
			s.list.SetSelected(i)
			kept = true
			break
		}
	}
	if !kept {
		// The cursor's session left, so show the one it fell through to.
		s.list.ScrollToSelected()
	}
	s.mouse.bounds = image.Rectangle{}
	s.infoValid = false
}

func (s *Session) sessionItems() []list.FilterableItem {
	items := sessionItems(s.com.Styles, s.currentSessionID, s.sessions...)
	for _, item := range items {
		if row, ok := item.(*SessionItem); ok {
			row.setActivity(s.activity[row.ID()], s.unread[row.ID()])
		}
	}
	return items
}

// SetSessionStatus shows each session's activity and unread replies the way
// the session sidebar does: a status dot, or a shimmer while it works.
func (s *Session) SetSessionStatus(activity map[string]session.Activity, unread map[string]bool) {
	s.activity, s.unread = activity, unread
	for _, item := range s.list.Items() {
		if row, ok := item.(*SessionItem); ok {
			row.setActivity(activity[row.ID()], unread[row.ID()])
		}
	}
}

// AdvanceShimmer moves the shimmer of the visible working rows to the frame
// at now and reports whether any row shimmers.
func (s *Session) AdvanceShimmer(now time.Time) bool {
	shimmers := false
	first, last := s.list.VisibleItemIndices()
	for index := first; index <= last; index++ {
		if row, ok := s.list.ItemAt(index).(*SessionItem); ok && row.advance(now) {
			shimmers = true
		}
	}
	return shimmers
}

// Cursor returns the cursor position relative to the dialog.
func (s *Session) Cursor() *tea.Cursor {
	return InputCursor(s.com.Styles, s.input.Cursor())
}

// Draw implements [Dialog].
func (s *Session) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := s.com.Styles
	f := newPickerFrame(t, area, defaultDialogMaxWidth, defaultDialogHeight, &s.input, &s.help, s)
	f.Title = "Sessions"
	f.TitleInfo = s.tabsView()
	if s.archivedOnly {
		f.Title, f.TitleInfo = "Archived sessions", ""
	}
	f.addInput()
	cur := s.Cursor()
	msg := emptyNoMatches
	switch {
	case s.loading:
		msg = "Loading sessions…"
	case len(s.sessions) == 0:
		msg = "No sessions yet."
	}
	f.scrollbar = &s.scrollbar
	// Hover redraws on every motion, so reuse the filtered rows the list
	// holds and measure the info column only when they or the width change.
	f.addList(s.list, s.list.Len() == 0, msg, func(listWidth int) {
		if !s.infoValid || s.infoWidth != listWidth {
			items := make([]list.Item, s.list.Len())
			for index := range items {
				items[index] = s.list.ItemAt(index)
			}
			applyInfoColumnVisibility(items, listWidth, sessionInfoMaxPercent)
			s.infoWidth, s.infoValid = listWidth, true
		}
		if !s.scrolledToSelection {
			s.scrolledToSelection = true
			s.list.ScrollToSelected()
		}
	})

	view := f.Render()
	s.mouse.place(f, area, view, s.list.List)
	s.content = s.mouse.bounds
	f.placeScrollbar(area, view)

	DrawCenterCursor(scr, area, view, cur)
	s.mouse.paint(scr, t, s.list.List)
	return cur
}

func (s *Session) selectedSessionItem() *SessionItem {
	if item := s.list.SelectedItem(); item != nil {
		return item.(*SessionItem)
	}
	return nil
}

// ShortHelp implements [help.KeyMap].
func (s *Session) ShortHelp() []key.Binding {
	return dialogHelp(s.keyMap.Select, s.keyMap.Close, s.keyMap.UpDown, s.archiveKey(), s.keyMap.Help)
}

// FullHelp implements [help.KeyMap]. Each group is drawn as one line.
func (s *Session) FullHelp() [][]key.Binding {
	less := s.keyMap.Help
	less.SetHelp("ctrl+g", "less")
	more := []key.Binding{s.archiveKey(), s.keyMap.Rename, s.keyMap.Delete}
	if !s.archivedOnly {
		more = append([]key.Binding{s.keyMap.SwitchTab}, more...)
	}
	return [][]key.Binding{
		dialogHelp(s.keyMap.Select, s.keyMap.Close, s.keyMap.UpDown, less),
		more,
	}
}

// archiveKey describes alt+a for the open tab: restore in Archived.
func (s *Session) archiveKey() key.Binding {
	archive := s.keyMap.Archive
	if s.archived {
		archive.SetHelp("alt+a", "restore")
	}
	return archive
}

// ShowOnlyArchived hides the Current tab of a picker opened on the Archived
// tab. The session sidebar lists current sessions while it shows.
func (s *Session) ShowOnlyArchived() {
	s.archivedOnly = s.archived
}

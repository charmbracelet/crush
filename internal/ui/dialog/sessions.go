package dialog

import (
	"cmp"
	"context"
	"image"
	"slices"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
)

// SessionsID is the identifier for the session selector dialog.
const SessionsID = "session"

// sessionInfoMaxPercent is the most of a row a timestamp may take before timestamps are hidden.
const sessionInfoMaxPercent = 35

type sessionsMode uint8

// Possible modes a session item can be in
const (
	sessionsModeNormal sessionsMode = iota
	sessionsModeDeleting
	sessionsModeUpdating
)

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
	pending          bool

	sessionsMode        sessionsMode
	scrolledToSelection bool
	mouse               listMouse
	infoWidth           int
	infoValid           bool

	keyMap struct {
		Select        key.Binding
		Next          key.Binding
		Previous      key.Binding
		PageDown      key.Binding
		PageUp        key.Binding
		NewSession    key.Binding
		UpDown        key.Binding
		Delete        key.Binding
		Rename        key.Binding
		ConfirmRename key.Binding
		CancelRename  key.Binding
		ConfirmDelete key.Binding
		CancelDelete  key.Binding
		Close         key.Binding
		SwitchTab     key.Binding
		Help          key.Binding
		Archive       key.Binding
	}
}

var _ Dialog = (*Session)(nil)

// NewSessionsFromList creates a picker from an already loaded session list,
// such as one fetched off-thread, open on the Current or Archived tab.
func NewSessionsFromList(com *common.Common, sessions []session.Session, selectedSessionID string, archived bool) *Session {
	s := &Session{com: com, currentSessionID: selectedSessionID, archived: archived}
	s.sessions = sessions
	var selectedInx int
	for i, sess := range sessions {
		if sess.ID == selectedSessionID {
			selectedInx = i
			break
		}
	}

	help := help.New()
	help.Styles = com.Styles.DialogHelpStyles()

	s.help = help
	s.list = list.NewFilterableList(s.sessionItems(sessionsModeNormal)...)
	s.list.Focus()
	s.list.SetSelected(selectedInx)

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
	s.keyMap.ConfirmRename = key.NewBinding(
		key.WithKeys("enter"),
		key.WithHelp("enter", "confirm"),
	)
	s.keyMap.CancelRename = cancelKey
	s.keyMap.ConfirmDelete = key.NewBinding(
		key.WithKeys("y", "enter"),
		key.WithHelp("y", "delete"),
	)
	s.keyMap.CancelDelete = key.NewBinding(
		key.WithKeys("n", "esc"),
		key.WithHelp("n", "cancel"),
	)
	s.keyMap.Close = CloseKey
	s.keyMap.SwitchTab = key.NewBinding(key.WithKeys("tab", "shift+tab"), key.WithHelp("tab", "switch tab"))
	s.keyMap.Help = key.NewBinding(key.WithKeys("ctrl+g"), key.WithHelp("ctrl+g", "more"))
	s.keyMap.Archive = key.NewBinding(key.WithKeys("alt+a"), key.WithHelp("alt+a", "archive"))

	return s
}

// ID implements Dialog.
func (s *Session) ID() string {
	return SessionsID
}

// HandlesHover keeps content hover available even without a scrollbar.
func (s *Session) HandlesHover() bool { return true }

// HandleMsg implements Dialog.
func (s *Session) HandleMsg(msg tea.Msg) Action {
	mode := s.sessionsMode
	defer func() {
		if mode != s.sessionsMode {
			// Mode changes replace the rows, so forget their painted
			// geometry and measured info column.
			s.mouse.bounds = image.Rectangle{}
			s.infoValid = false
		}
	}()
	if offset, scroll, handled := s.handleMsg(msg); handled {
		s.mouse.shown = false
		if scroll {
			s.list.ScrollBy(offset - s.list.Offset())
		}
		return nil
	}
	// Renaming and deleting belong to the cursor row, and a pending tab
	// load is about to replace the rows, so rows and tabs take the pointer
	// only while browsing a loaded tab.
	if s.sessionsMode != sessionsModeNormal || s.pending {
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
		switch s.sessionsMode {
		case sessionsModeDeleting:
			switch {
			case key.Matches(msg, s.keyMap.ConfirmDelete):
				action := s.confirmDeleteSession()
				s.list.SetItems(s.sessionItems(sessionsModeNormal)...)
				s.list.ScrollToSelected()
				return action
			case key.Matches(msg, s.keyMap.CancelDelete):
				s.sessionsMode = sessionsModeNormal
				s.list.SetItems(s.sessionItems(sessionsModeNormal)...)
			}
		case sessionsModeUpdating:
			switch {
			case key.Matches(msg, s.keyMap.ConfirmRename):
				action := s.confirmRenameSession()
				s.list.SetItems(s.sessionItems(sessionsModeNormal)...)
				return action
			case key.Matches(msg, s.keyMap.CancelRename):
				s.sessionsMode = sessionsModeNormal
				s.list.SetItems(s.sessionItems(sessionsModeNormal)...)
			default:
				item := s.list.SelectedItem()
				if item == nil {
					return nil
				}
				if sessionItem, ok := item.(*SessionItem); ok {
					s.list.ScrollToSelected()
					return sessionItem.HandleInput(msg)
				}
			}
		default:
			switch {
			case key.Matches(msg, s.keyMap.Close):
				return ActionClose{}
			case key.Matches(msg, s.keyMap.SwitchTab):
				return s.loadTab(!s.archived)
			case key.Matches(msg, s.keyMap.Help):
				s.help.ShowAll = !s.help.ShowAll
			case key.Matches(msg, s.keyMap.Archive):
				if item := s.selectedSessionItem(); item != nil {
					return s.setArchived(item.ID(), !s.archived)
				}
			case key.Matches(msg, s.keyMap.Rename):
				// Nothing to rename when the filter matches no session.
				if s.selectedSessionItem() == nil {
					break
				}
				s.sessionsMode = sessionsModeUpdating
				s.list.SetItems(s.sessionItems(sessionsModeUpdating)...)
			case key.Matches(msg, s.keyMap.Delete):
				if s.isCurrentSessionBusy() {
					return ActionCmd{util.ReportWarn("Agent is busy, please wait...")}
				}
				s.sessionsMode = sessionsModeDeleting
				s.list.SetItems(s.sessionItems(sessionsModeDeleting)...)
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
	// An inline rename or delete holds its own rows; leaving the mode
	// rebuilds them from the updated sessions.
	if s.sessionsMode != sessionsModeNormal {
		return
	}
	selected := ""
	if item := s.selectedSessionItem(); item != nil {
		selected = item.ID()
	}
	index := s.list.Selected()
	// SetItems keeps the query and the scroll, so an event elsewhere in the
	// list leaves the view where the user put it.
	s.list.SetItems(s.sessionItems(sessionsModeNormal)...)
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

func (s *Session) sessionItems(mode sessionsMode) []list.FilterableItem {
	return sessionItems(s.com.Styles, mode, s.currentSessionID, s.sessions...)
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
	if s.sessionsMode == sessionsModeNormal {
		f.TitleInfo = s.tabsView()
	}
	var cur *tea.Cursor
	var renaming *SessionItem
	messageHeight := 0
	switch s.sessionsMode {
	case sessionsModeDeleting:
		f.TitleStyle = t.Dialog.Sessions.DeletingTitle
		f.TitleGradientFromColor = t.Dialog.Sessions.DeletingTitleGradientFromColor
		f.TitleGradientToColor = t.Dialog.Sessions.DeletingTitleGradientToColor
		f.ViewStyle = t.Dialog.Sessions.DeletingView
		f.AddPart(t.Dialog.Sessions.DeletingMessage.Render("Delete this session?"))
	case sessionsModeUpdating:
		f.TitleStyle = t.Dialog.Sessions.RenamingingTitle
		f.TitleGradientFromColor = t.Dialog.Sessions.RenamingTitleGradientFromColor
		f.TitleGradientToColor = t.Dialog.Sessions.RenamingTitleGradientToColor
		f.ViewStyle = t.Dialog.Sessions.RenamingView
		message := t.Dialog.Sessions.RenamingingMessage.Render("Rename this session?")
		f.AddPart(message)
		renaming = s.selectedSessionItem()
		if renaming == nil {
			s.mouse.bounds = image.Rectangle{}
			return nil
		}
		cur = renaming.Cursor()
		messageHeight = lipgloss.Height(message)
	default:
		f.addInput()
		cur = s.Cursor()
	}
	msg := emptyNoMatches
	if len(s.sessions) == 0 {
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
		if renaming != nil {
			start, end := s.list.VisibleItemIndices()
			cur = renameCursorOffset(t, cur, messageHeight, start, end, s.list.Selected())
		}
	})

	view := f.Render()
	s.mouse.place(f, area, view, s.list.List)
	s.content = s.mouse.bounds
	f.placeScrollbar(area, view)

	DrawCenterCursor(scr, area, view, cur)
	if s.sessionsMode == sessionsModeNormal {
		s.mouse.paint(scr, t, s.list.List)
	}
	return cur
}

func (s *Session) selectedSessionItem() *SessionItem {
	if item := s.list.SelectedItem(); item != nil {
		return item.(*SessionItem)
	}
	return nil
}

func (s *Session) confirmDeleteSession() Action {
	sessionItem := s.selectedSessionItem()
	s.sessionsMode = sessionsModeNormal
	if sessionItem == nil {
		return nil
	}

	s.removeSession(sessionItem.ID())
	return ActionCmd{s.deleteSessionCmd(sessionItem.ID())}
}

func (s *Session) removeSession(id string) {
	var newSessions []session.Session
	for _, sess := range s.sessions {
		if sess.ID == id {
			continue
		}
		newSessions = append(newSessions, sess)
	}
	s.sessions = newSessions
}

func (s *Session) deleteSessionCmd(id string) tea.Cmd {
	return func() tea.Msg {
		err := s.com.Workspace.DeleteSession(context.TODO(), id)
		if err != nil {
			return util.NewErrorMsg(err)
		}
		return nil
	}
}

func (s *Session) confirmRenameSession() Action {
	sessionItem := s.selectedSessionItem()
	s.sessionsMode = sessionsModeNormal
	if sessionItem == nil {
		return nil
	}

	newTitle := strings.TrimSpace(sessionItem.InputValue())
	if newTitle == "" {
		return nil
	}
	session := sessionItem.Session
	session.Title = newTitle
	s.updateSession(session)
	return ActionCmd{s.renameSessionCmd(session.ID, newTitle)}
}

func (s *Session) updateSession(session session.Session) {
	for existingID, sess := range s.sessions {
		if sess.ID == session.ID {
			s.sessions[existingID] = session
			break
		}
	}
}

// renameSessionCmd saves only the new title. Saving the picker's copy of the
// whole session would overwrite usage and other fields that changed since
// the picker opened.
func (s *Session) renameSessionCmd(id, title string) tea.Cmd {
	return func() tea.Msg {
		err := s.com.Workspace.RenameSession(context.TODO(), id, title)
		if err != nil {
			return util.NewErrorMsg(err)
		}
		return nil
	}
}

func (s *Session) isCurrentSessionBusy() bool {
	sessionItem := s.selectedSessionItem()
	if sessionItem == nil {
		return false
	}

	if !s.com.Workspace.AgentIsReady() {
		return false
	}

	return s.com.Workspace.AgentIsSessionBusy(sessionItem.ID())
}

// ShortHelp implements [help.KeyMap].
func (s *Session) ShortHelp() []key.Binding {
	switch s.sessionsMode {
	case sessionsModeDeleting:
		return []key.Binding{s.keyMap.ConfirmDelete, s.keyMap.CancelDelete}
	case sessionsModeUpdating:
		return []key.Binding{s.keyMap.ConfirmRename, s.keyMap.CancelRename}
	default:
		return dialogHelp(s.keyMap.Select, s.keyMap.Close, s.keyMap.UpDown, s.archiveKey(), s.keyMap.Help)
	}
}

// FullHelp implements [help.KeyMap]. Each group is drawn as one line.
func (s *Session) FullHelp() [][]key.Binding {
	switch s.sessionsMode {
	case sessionsModeDeleting, sessionsModeUpdating:
		return [][]key.Binding{s.ShortHelp()}
	default:
		less := s.keyMap.Help
		less.SetHelp("ctrl+g", "less")
		return [][]key.Binding{
			dialogHelp(s.keyMap.Select, s.keyMap.Close, s.keyMap.UpDown, less),
			{s.keyMap.SwitchTab, s.archiveKey(), s.keyMap.Rename, s.keyMap.Delete},
		}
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

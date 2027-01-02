package dialog

import (
	"context"
	"image"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
)

// SessionsID is the identifier for the session selector dialog.
const SessionsID = "session"

// sessionInfoMaxPercent is the most of a row a timestamp may take before timestamps are hidden.
const sessionInfoMaxPercent = 35

const sessionDoubleClickThreshold = 400 * time.Millisecond

type sessionsMode uint8

// Possible modes a session item can be in
const (
	sessionsModeNormal sessionsMode = iota
	sessionsModeDeleting
	sessionsModeUpdating
)

// SessionMarks says what sessions are doing, by ID. A session in several gets
// the first that applies.
type SessionMarks struct {
	NeedsYou []string // waits for the user
	Running  []string
	Finished []string // ended its run since the user last saw it
}

// Session is a session selector dialog.
type Session struct {
	com      *common.Common
	help     help.Model
	list     *list.FilterableList
	input    textinput.Model
	sessions []session.Session
	marks    SessionMarks
	spinner  spinner.Model
	// ticked is set once the spinner has moved since the last SetMarks.
	ticked  bool
	loading bool

	sessionsMode        sessionsMode
	bodyArea            image.Rectangle
	scrolledToSelection bool
	lastClickTime       time.Time
	lastClickID         string

	keyMap struct {
		Select        key.Binding
		Next          key.Binding
		Previous      key.Binding
		UpDown        key.Binding
		Delete        key.Binding
		Rename        key.Binding
		ConfirmRename key.Binding
		CancelRename  key.Binding
		ConfirmDelete key.Binding
		CancelDelete  key.Binding
		Close         key.Binding
	}
}

var _ Dialog = (*Session)(nil)

// NewSessionsLoading creates a Session dialog that shows it is loading
// until [Session.Load] fills it.
func NewSessionsLoading(com *common.Common) *Session {
	s := new(Session)
	s.sessionsMode = sessionsModeNormal
	s.com = com
	s.loading = true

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

	s.spinner = spinner.New(spinner.WithSpinner(spinner.MiniDot))

	s.keyMap.Select = key.NewBinding(
		key.WithKeys("enter", "tab", "ctrl+y"),
		key.WithHelp("enter", "open"),
	)
	s.keyMap.Next = key.NewBinding(
		key.WithKeys("down", "ctrl+n"),
		key.WithHelp("↓", "next item"),
	)
	s.keyMap.Previous = key.NewBinding(
		key.WithKeys("up", "ctrl+p"),
		key.WithHelp("↑", "previous item"),
	)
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

	return s
}

// Load shows sessions, with the cursor on the selected one, and keeps any
// filter typed while they loaded. Those that need the user go first.
// Later marks leave the order alone, so that no row moves while the
// user picks one.
func (s *Session) Load(sessions []session.Session, selectedSessionID string, marks SessionMarks) tea.Cmd {
	s.loading = false
	waits, rest := []session.Session{}, []session.Session{}
	for _, sess := range sessions {
		if slices.Contains(marks.NeedsYou, sess.ID) {
			waits = append(waits, sess)
		} else {
			rest = append(rest, sess)
		}
	}
	sessions = append(waits, rest...)
	s.sessions = sessions
	s.setItems(s.sessionsMode)
	start := s.SetMarks(marks)
	// Draw scrolls the selected session into view from the top.
	s.list.ScrollToTop()
	s.scrolledToSelection = false
	if query := s.input.Value(); query != "" {
		s.list.SetFilter(query)
		s.list.SetSelected(0)
		return start
	}
	selected := 0
	for i, sess := range sessions {
		if sess.ID == selectedSessionID {
			selected = i
			break
		}
	}
	s.list.SetSelected(selected)
	return start
}

// setItems lists the sessions as they look in mode.
func (s *Session) setItems(mode sessionsMode) {
	items := sessionItems(s.com.Styles, mode, s.sessions...)
	s.list.SetItems(items...)
	s.markItems()
}

// SetMarks says what the listed sessions are doing now. It returns the
// command that starts the spinner, unless that runs already.
func (s *Session) SetMarks(marks SessionMarks) tea.Cmd {
	for _, id := range s.marks.Running {
		if !slices.Contains(marks.Running, id) {
			s.touch(id)
		}
	}
	s.marks = marks
	s.markItems()
	// A dialog on top takes the ticks, so this starts the spinner again.
	stopped := !s.ticked
	s.ticked = false
	if len(marks.Running) > 0 && stopped {
		return s.spinner.Tick
	}
	return nil
}

// touch dates a session whose run just ended, as it was listed before that.
func (s *Session) touch(id string) {
	now := time.Now().Unix()
	for i := range s.sessions {
		if s.sessions[i].ID == id {
			s.sessions[i].UpdatedAt = now
		}
	}
	for _, item := range s.list.Items() {
		if item, ok := item.(*SessionItem); ok && item.Session.ID == id {
			item.UpdatedAt = now
		}
	}
}

func (s *Session) markItems() {
	frame := s.spinner.View()
	for _, item := range s.list.Items() {
		item, ok := item.(*SessionItem)
		if !ok {
			continue
		}
		var mark sessionMark
		switch id := item.Session.ID; {
		case slices.Contains(s.marks.NeedsYou, id):
			mark = sessionMark{kind: sessionNeedsYou, glyph: styles.ToolPending}
		case slices.Contains(s.marks.Running, id):
			mark = sessionMark{kind: sessionRunning, glyph: frame}
		case slices.Contains(s.marks.Finished, id):
			mark = sessionMark{kind: sessionFinished, glyph: styles.ToolPending}
		}
		if item.mark != mark {
			item.mark = mark
			item.invalidate()
		}
	}
}

// ID implements Dialog.
func (s *Session) ID() string {
	return SessionsID
}

// HandleMsg implements Dialog.
func (s *Session) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		if len(s.marks.Running) == 0 {
			return nil
		}
		var cmd tea.Cmd
		if s.spinner, cmd = s.spinner.Update(msg); cmd == nil {
			return nil // another spinner's tick, or a stale one
		}
		s.ticked = true
		s.markItems()
		return ActionCmd{Cmd: cmd}
	case tea.KeyPressMsg:
		switch s.sessionsMode {
		case sessionsModeDeleting:
			switch {
			case key.Matches(msg, s.keyMap.ConfirmDelete):
				action := s.confirmDeleteSession()
				s.setItems(sessionsModeNormal)
				s.list.ScrollToSelected()
				return action
			case key.Matches(msg, s.keyMap.CancelDelete):
				s.sessionsMode = sessionsModeNormal
				s.setItems(sessionsModeNormal)
			}
		case sessionsModeUpdating:
			switch {
			case key.Matches(msg, s.keyMap.ConfirmRename):
				action := s.confirmRenameSession()
				s.setItems(sessionsModeNormal)
				return action
			case key.Matches(msg, s.keyMap.CancelRename):
				s.sessionsMode = sessionsModeNormal
				s.setItems(sessionsModeNormal)
			default:
				item := s.list.SelectedItem()
				if item == nil {
					return nil
				}
				if sessionItem, ok := item.(*SessionItem); ok {
					return ActionCmd{sessionItem.HandleInput(msg)}
				}
			}
		default:
			switch {
			case key.Matches(msg, s.keyMap.Close):
				return ActionClose{}
			case key.Matches(msg, s.keyMap.Rename):
				// Nothing to rename when the filter matches no session.
				if s.selectedSessionItem() == nil {
					break
				}
				s.sessionsMode = sessionsModeUpdating
				s.setItems(sessionsModeUpdating)
			case key.Matches(msg, s.keyMap.Delete):
				if s.selectedSessionItem() == nil {
					break
				}
				if s.isCurrentSessionBusy() {
					return ActionCmd{util.ReportWarn("Agent is busy, please wait...")}
				}
				s.sessionsMode = sessionsModeDeleting
				s.setItems(sessionsModeDeleting)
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
					s.list.SetFilter(value)
					s.list.ScrollToTop()
					s.list.SetSelected(0)
				}
				return ActionCmd{cmd}
			}
		}
	case common.CoalescedWheelMsg:
		if image.Pt(msg.Mouse.X, msg.Mouse.Y).In(s.sessionListArea()) {
			s.list.ScrollBy(int(msg.DeltaY))
		}
	case tea.MouseClickMsg:
		return s.handleMouseClick(msg)
	case tea.PasteMsg:
		// Pasting only lands in the rename input; outside rename mode the
		// paste is not this dialog's to handle.
		if s.sessionsMode != sessionsModeUpdating {
			break
		}
		item := s.list.SelectedItem()
		if item == nil {
			return nil
		}
		if sessionItem, ok := item.(*SessionItem); ok {
			return ActionCmd{sessionItem.HandleInput(msg)}
		}
	}
	return nil
}

func (s *Session) handleMouseClick(msg tea.MouseClickMsg) Action {
	if msg.Button != tea.MouseLeft || s.sessionsMode != sessionsModeNormal {
		s.resetMouseClick()
		return nil
	}
	area := s.sessionListArea()
	area.Max.X = min(area.Max.X, area.Min.X+s.list.Width())
	point := image.Pt(msg.X, msg.Y)
	if !point.In(area) {
		s.resetMouseClick()
		return nil
	}
	index, _ := s.list.ItemIndexAtPosition(point.X-area.Min.X, point.Y-area.Min.Y)
	if index < 0 {
		s.resetMouseClick()
		return nil
	}
	sessionItem := s.list.ItemAt(index).(*SessionItem)
	now := time.Now()
	if s.lastClickID == sessionItem.ID() && now.Sub(s.lastClickTime) <= sessionDoubleClickThreshold {
		s.resetMouseClick()
		return ActionSelectSession{sessionItem.Session}
	}
	s.lastClickTime = now
	s.lastClickID = sessionItem.ID()
	s.list.SetSelected(index)
	return nil
}

func (s *Session) resetMouseClick() {
	s.lastClickTime = time.Time{}
	s.lastClickID = ""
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
			s.bodyArea = image.Rectangle{}
			return nil
		}
		cur = renaming.Cursor()
		messageHeight = lipgloss.Height(message)
	default:
		f.addInput()
		cur = s.Cursor()
	}
	msg := emptyNoMatches
	switch {
	case s.loading:
		msg = "Loading sessions…"
	case len(s.sessions) == 0:
		msg = "No sessions yet."
	}
	f.addList(s.list, len(s.list.FilteredItems()) == 0, msg, func(listWidth int) {
		applyInfoColumnVisibility(s.list.FilteredItems(), listWidth, sessionInfoMaxPercent)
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
	s.bodyArea = f.listArea(area, view)
	DrawCenterCursor(scr, area, view, cur)
	return cur
}

func (s *Session) sessionListArea() image.Rectangle {
	return s.bodyArea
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

func (s *Session) renameSessionCmd(id, title string) tea.Cmd {
	return func() tea.Msg {
		_, err := s.com.Workspace.RenameSession(context.TODO(), id, title)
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
		return []key.Binding{
			s.keyMap.ConfirmDelete,
			s.keyMap.CancelDelete,
		}
	case sessionsModeUpdating:
		return []key.Binding{
			s.keyMap.ConfirmRename,
			s.keyMap.CancelRename,
		}
	default:
		return dialogHelp(s.keyMap.Select, s.keyMap.Close, s.keyMap.UpDown, s.keyMap.Rename, s.keyMap.Delete)
	}
}

// FullHelp implements [help.KeyMap].
func (s *Session) FullHelp() [][]key.Binding {
	m := [][]key.Binding{}
	slice := []key.Binding{
		s.keyMap.UpDown,
		s.keyMap.Rename,
		s.keyMap.Delete,
		s.keyMap.Select,
		s.keyMap.Close,
	}

	switch s.sessionsMode {
	case sessionsModeDeleting:
		slice = []key.Binding{
			s.keyMap.ConfirmDelete,
			s.keyMap.CancelDelete,
		}
	case sessionsModeUpdating:
		slice = []key.Binding{
			s.keyMap.ConfirmRename,
			s.keyMap.CancelRename,
		}
	}
	for i := 0; i < len(slice); i += 4 {
		end := min(i+4, len(slice))
		m = append(m, slice[i:end])
	}
	return m
}

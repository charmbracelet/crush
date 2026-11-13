package model

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

type sidebarTestWorkspace struct {
	*countingWorkspace
	cfg      *config.Config
	sessions []session.Session
	writeErr error
}

func (w *sidebarTestWorkspace) Config() *config.Config { return w.cfg }
func (w *sidebarTestWorkspace) WorkingDir() string     { return "/work/crush" }
func (w *sidebarTestWorkspace) ListSessions(context.Context) ([]session.Session, error) {
	return slices.DeleteFunc(slices.Clone(w.sessions), func(s session.Session) bool { return s.Archived }), nil
}

func (w *sidebarTestWorkspace) ListArchivedSessions(context.Context) ([]session.Session, error) {
	return slices.DeleteFunc(slices.Clone(w.sessions), func(s session.Session) bool { return !s.Archived }), nil
}

func (w *sidebarTestWorkspace) SetSessionArchived(_ context.Context, id string, archived bool) (session.Session, error) {
	for i := range w.sessions {
		if w.sessions[i].ID == id {
			w.sessions[i].Archived = archived
			return w.sessions[i], nil
		}
	}
	return session.Session{}, fmt.Errorf("session not found: %s", id)
}

func (w *sidebarTestWorkspace) CreateSession(_ context.Context, title string) (session.Session, error) {
	sess := session.Session{ID: "new-session", Title: title, UpdatedAt: time.Now().Unix()}
	w.sessions = append(w.sessions, sess)
	return sess, nil
}

func (w *sidebarTestWorkspace) GetSession(_ context.Context, id string) (session.Session, error) {
	for _, s := range w.sessions {
		if s.ID == id {
			return s, nil
		}
	}
	return session.Session{}, fmt.Errorf("session not found: %s", id)
}

func (w *sidebarTestWorkspace) DeleteSession(_ context.Context, id string) error {
	if w.writeErr != nil {
		return w.writeErr
	}
	w.sessions = slices.DeleteFunc(w.sessions, func(sess session.Session) bool { return sess.ID == id })
	return nil
}

func (w *sidebarTestWorkspace) RenameSession(_ context.Context, id, title string) error {
	if w.writeErr != nil {
		return w.writeErr
	}
	for i := range w.sessions {
		if w.sessions[i].ID == id {
			w.sessions[i].Title = title
			return nil
		}
	}
	return fmt.Errorf("session not found: %s", id)
}

func (w *sidebarTestWorkspace) ListSessionHistory(context.Context, string) ([]history.File, error) {
	return nil, nil
}

func (w *sidebarTestWorkspace) FileTrackerListReadFiles(context.Context, string) ([]string, error) {
	return nil, nil
}

func (w *sidebarTestWorkspace) ListMessages(_ context.Context, id string) ([]message.Message, error) {
	msg := message.Message{ID: "message-" + id, SessionID: id, Role: message.User}
	msg.AppendContent("Conversation for " + id)
	return []message.Message{msg}, nil
}

func newSessionSidebarTestUI(t *testing.T) *UI {
	t.Helper()
	m := newTestUI()
	m.com.Workspace = &sidebarTestWorkspace{
		countingWorkspace: &countingWorkspace{ready: true},
		cfg: &config.Config{
			Options:   &config.Options{TUI: &config.TUIOptions{}},
			Providers: csync.NewMap[string, config.ProviderConfig](),
		},
		sessions: []session.Session{
			{ID: "first", Title: "Simplify session switching", UpdatedAt: time.Now().Unix()},
			{ID: "second", Title: "Fix resize reflow", UpdatedAt: time.Now().Add(-2 * time.Minute).Unix()},
			{ID: "third", Title: "Investigate session storage", UpdatedAt: time.Now().Add(-time.Hour).Unix()},
		},
	}
	m.keyMap = DefaultKeyMap()
	m.dialog = dialog.NewOverlay()
	m.attachments = attachments.New(attachments.NewRenderer(m.com.Styles.Attachments), attachments.Keymap{})
	m.completions = completions.New(m.com.Styles.Completions.Normal, m.com.Styles.Completions.Focused, m.com.Styles.Completions.Match)
	m.header = newHeader(m.com)
	m.status = NewStatus(m.com, m)
	m.session = &session.Session{ID: "first", Title: "Simplify session switching"}
	m.width, m.height = 132, 36
	warmCaches(m, false)
	m.Update(m.fetchSessionList()())
	m.updateLayoutAndSize()
	return m
}

func TestSessionSidebarResizeAndRestore(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	m.textarea.SetValue("Keep this draft")
	m.Update(tea.MouseClickMsg{X: 31, Y: 6, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: 42, Y: 6, Button: tea.MouseLeft})
	m.Update(tea.MouseReleaseMsg{X: 42, Y: 6, Button: tea.MouseLeft})
	require.Equal(t, 43, m.layout.sessions.Dx())
	require.Equal(t, 44, m.layout.editor.Min.X)

	// A second gesture collapses, but remembers the width before the drag.
	m.Update(tea.MouseClickMsg{X: 42, Y: 6, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: 20, Y: 6, Button: tea.MouseLeft})
	require.Equal(t, 24, m.layout.sessions.Dx())
	m.Update(tea.MouseMotionMsg{X: 14, Y: 6, Button: tea.MouseLeft})
	require.True(t, m.layout.sessions.Empty())
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	require.Equal(t, 43, m.layout.sessions.Dx())
	require.Equal(t, uiFocusSessions, m.focus)
	require.Equal(t, "first", m.currentSessionID())
	require.Equal(t, "Keep this draft", m.textarea.Value())

	// Responsive collapse does not overwrite the saved width or preference.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	require.True(t, m.layout.sessions.Empty())
	require.Equal(t, uiFocusEditor, m.focus)
	// The picker opens once its list loads off-thread.
	_, load := m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	for _, msg := range runCmd(load) {
		m.Update(msg)
	}
	require.True(t, m.dialog.ContainsDialog(dialog.SessionsID))
	m.dialog.CloseDialog(dialog.SessionsID)
	m.Update(tea.WindowSizeMsg{Width: 132, Height: 36})
	require.Equal(t, 43, m.layout.sessions.Dx())
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	require.Equal(t, uiFocusSessions, m.focus)
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	require.True(t, m.layout.sessions.Empty())
	m.Update(tea.WindowSizeMsg{Width: 168, Height: 36})
	require.True(t, m.layout.sessions.Empty(), "explicit collapse survives a resize")
}

func TestSessionSidebarFocusShortcut(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	m.textarea.SetValue("Keep this draft")
	area := m.layout.sessions
	for range 2 {
		m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
		require.Equal(t, area, m.layout.sessions, "focusing search must not resize the chat")
		cursor := m.View().Cursor
		require.NotNil(t, cursor)
		require.True(t, image.Pt(cursor.X, cursor.Y).In(area))
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		cursor = m.View().Cursor
		require.NotNil(t, cursor)
		require.True(t, image.Pt(cursor.X, cursor.Y).In(m.layout.editor))
	}
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	require.True(t, m.layout.sessions.Empty())
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	require.Equal(t, area, m.layout.sessions)
	require.Equal(t, uiFocusSessions, m.focus)
	require.Equal(t, "Keep this draft", m.textarea.Value())
}

func TestSessionSidebarActiveAndCursorHighlights(t *testing.T) {
	t.Parallel()
	for _, theme := range []string{"charmtone-panther", "gruvbox-dark", "keanu"} {
		t.Run(theme, func(t *testing.T) {
			t.Parallel()
			m := newSessionSidebarTestUI(t)
			sty, err := styles.LoadTheme(theme)
			require.NoError(t, err)
			*m.com.Styles = sty
			rowBackground := func(title string) color.Color {
				t.Helper()
				screen := uv.NewScreenBuffer(m.width, m.height)
				m.drawBackdrop(screen, screen.Bounds())
				for y, line := range strings.Split(ansi.Strip(screen.Render()), "\n") {
					if strings.Contains(ansi.Cut(line, 0, m.layout.sessions.Max.X), title) {
						return screen.CellAt(0, y).Style.Bg
					}
				}
				t.Fatalf("sidebar row not found: %s", title)
				return nil
			}
			active := rowBackground("Simplify")
			plain := rowBackground("Fix resize")
			require.NotEqual(t, plain, active)
			m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
			_, pending := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
			cursor := rowBackground("Fix resize")
			require.Equal(t, color.RGBAModel.Convert(sty.Dialog.NeutralItem.GetBackground()), color.RGBAModel.Convert(cursor), "the cursor is neutral beside an open session")
			require.NotEqual(t, plain, cursor)
			require.NotEqual(t, active, cursor)
			for _, msg := range runCmd(pending) {
				m.Update(msg)
			}
			require.Equal(t, "first", m.currentSessionID(), "browsing must not activate a session")
			require.Equal(t, active, rowBackground("Simplify"))
			area := m.sessionListArea()
			lighter := color.RGBAModel.Convert(sty.HoverColor(plain))
			m.Update(tea.MouseMotionMsg{X: area.Min.X + 2, Y: area.Min.Y + 2})
			require.Equal(t, "second", m.selectedSidebarSessionID(), "hover leaves the keyboard cursor alone")
			require.Equal(t, cursor, rowBackground("Fix resize"), "the cursor keeps its highlight beside the hover")
			require.Equal(t, lighter, color.RGBAModel.Convert(rowBackground("Investigate")), "hover lightens the row under the pointer")
			m.Update(tea.MouseMotionMsg{X: area.Min.X + 2, Y: area.Min.Y + 1})
			require.Equal(t, color.RGBAModel.Convert(sty.HoverColor(cursor)), color.RGBAModel.Convert(rowBackground("Fix resize")), "hovering the keyboard cursor only lightens it, never paints the accent")
			m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
			require.Equal(t, "third", m.selectedSidebarSessionID())
			require.Equal(t, plain, rowBackground("Fix resize"), "keys hide the hover until the pointer moves")
			require.Equal(t, cursor, rowBackground("Investigate"))
			m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
			m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			require.Equal(t, plain, rowBackground("Fix resize"), "cursor highlight disappears outside the sidebar")
			m.Update(tea.MouseMotionMsg{X: area.Min.X + 2, Y: area.Min.Y + 1})
			require.Equal(t, lighter, color.RGBAModel.Convert(rowBackground("Fix resize")), "outside the sidebar the hover is never the accent")
			require.Equal(t, "first", m.currentSessionID())
			require.Equal(t, "second", m.selectedSidebarSessionID())
			require.Equal(t, uiFocusEditor, m.focus, "hover must not steal focus")
			m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
			require.Equal(t, "x", m.textarea.Value(), "typing stays in the composer after hovering")
			require.Empty(t, m.sessions.input.Value())
			m.Update(tea.MouseMotionMsg{X: m.layout.editor.Min.X, Y: m.layout.editor.Min.Y})
			require.Equal(t, plain, rowBackground("Fix resize"))

			m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
			require.Equal(t, "second", m.selectedSidebarSessionID(), "focusing search retains the cursor")
			_, pending = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			for _, msg := range runCmd(pending) {
				m.Update(msg)
			}
			require.Equal(t, active, rowBackground("Fix resize"), "active wins when cursor and viewed session coincide")
			require.Equal(t, plain, rowBackground("Simplify"))
			m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			m.Update(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
			require.Equal(t, plain, rowBackground("Fix resize"), "new conversation clears the old active highlight immediately")
			m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
			selected, ok := m.sessions.list.SelectedItem().(*sidebarSessionItem)
			require.True(t, ok)
			require.Equal(t, active, rowBackground(selected.session.Title[:10]), "without an open session the cursor takes the accent")
			m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			_, err = m.ensureSession()
			require.NoError(t, err)
			m.Update(pubsub.Event[session.Session]{Type: pubsub.CreatedEvent, Payload: *m.session})
			require.Equal(t, active, rowBackground("New Session"), "new entry is highlighted before its transcript finishes loading")
			renamed := *m.session
			renamed.Title = "Newly titled session"
			m.Update(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: renamed})
			require.Equal(t, active, rowBackground("Newly titled"))
			require.Equal(t, plain, rowBackground("Fix resize"))
		})
	}
}

func TestSessionSidebarMouseActivation(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	m.textarea.Focus()
	before := m.View()
	area := m.sessionListArea()
	m.Update(tea.MouseMotionMsg{X: 2, Y: area.Min.Y + 1})
	require.Equal(t, "first", m.currentSessionID())
	require.Equal(t, uiFocusEditor, m.focus)
	_, pending := m.Update(tea.MouseClickMsg{X: 2, Y: area.Min.Y + 2, Button: tea.MouseLeft})
	require.Equal(t, uiFocusEditor, m.focus, "click must not focus search while the conversation loads")
	require.False(t, m.sessions.input.Focused())
	require.Equal(t, before.Cursor, m.View().Cursor)
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Equal(t, "x", m.textarea.Value(), "keep the draft rather than sending it to the previous session")
	m.Update(tea.MouseMotionMsg{X: 2, Y: area.Min.Y})
	for _, msg := range runCmd(pending) {
		m.Update(msg)
	}
	require.Equal(t, "third", m.currentSessionID(), "hovering another row leaves the clicked load alone")
	require.Equal(t, "third", m.selectedSidebarSessionID())
	m.focusSessionSidebar()
	_, cmd := m.Update(tea.MouseClickMsg{X: 2, Y: area.Min.Y + 1, Button: tea.MouseLeft})
	require.Equal(t, uiFocusEditor, m.focus, "click leaves search immediately, not after the load")
	require.False(t, m.sessions.input.Focused())
	for _, msg := range runCmd(cmd) {
		m.Update(msg)
	}
	require.Equal(t, "second", m.currentSessionID(), "click activates the clicked row, not the hovered row")
	require.Equal(t, uiFocusEditor, m.focus)
	require.Equal(t, "x", m.textarea.Value())
}

func TestSessionSidebarOverflowIndicator(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	sessions := make([]session.Session, 40)
	for i := range sessions {
		sessions[i] = session.Session{ID: fmt.Sprintf("entry-%02d", i), Title: fmt.Sprintf("Saved session %02d", i)}
	}
	m.Update(sessionListLoadedMsg{generation: m.sessions.generation, sessions: sessions})
	area := m.sessionListArea()
	thumbRows := func() []int {
		t.Helper()
		screen := uv.NewScreenBuffer(m.width, m.height)
		m.drawSessionSidebar(screen)
		var rows []int
		for y := area.Min.Y; y < area.Max.Y; y++ {
			cell := screen.CellAt(area.Max.X, y)
			if cell.Content == styles.ScrollbarThumb {
				rows = append(rows, y)
			}
		}
		return rows
	}
	top := thumbRows()
	require.NotEmpty(t, top, "overflow must be visible even when the sidebar is unfocused")
	require.Equal(t, area.Min.Y, top[0])
	require.Less(t, len(top), area.Dy())
	m.sessions.list.ScrollBy(100)
	bottom := thumbRows()
	require.NotEmpty(t, bottom)
	require.Greater(t, bottom[0], top[0])
	require.Equal(t, area.Max.Y-1, bottom[len(bottom)-1])
	require.Contains(t, ansi.Strip(m.View().Content), "Saved session 39", "the final entry remains visible after drawing")
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	m.Update(tea.PasteMsg{Content: "Saved session 39"})
	require.Equal(t, 1, m.sessions.list.Len())
	require.Empty(t, thumbRows(), "filtering to a list that fits removes the scrollbar")
}

func TestSessionSidebarScrollbarClickAndDrag(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	sessions := append([]session.Session(nil), m.sessions.sessions...)
	for i := range 40 {
		sessions = append(sessions, session.Session{ID: fmt.Sprintf("entry-%02d", i), Title: fmt.Sprintf("Saved session %02d", i)})
	}
	m.Update(sessionListLoadedMsg{generation: m.sessions.generation, sessions: sessions})
	area := m.sessionListArea()
	x, top, bottom := area.Max.X, area.Min.Y, area.Max.Y-1
	divider := m.layout.sessions.Max.X - 1
	offset := m.sessions.list.Offset
	screen := func() uv.ScreenBuffer {
		buffer := uv.NewScreenBuffer(m.width, m.height)
		m.drawSessionSidebar(buffer)
		return buffer
	}
	dividerGlyph := screen().CellAt(divider, top).Content

	m.Update(tea.MouseMotionMsg{X: x, Y: top})
	gripped := screen()
	require.Equal(t, "▕", gripped.CellAt(x-1, top).Content, "hovering the thumb widens it into a grip")
	require.Equal(t, dividerGlyph, gripped.CellAt(divider, top).Content, "the grip leaves the divider alone")
	require.Equal(t, -1, m.sessionSidebarHoverRow(), "the scrollbar does not hover the row beside it")

	m.Update(tea.MouseClickMsg{X: x, Y: bottom, Button: tea.MouseLeft})
	require.Equal(t, m.sessions.list.Len()-area.Dy(), offset(), "track click jumps to its position")
	require.Equal(t, "first", m.currentSessionID(), "scrollbar clicks never open a session")
	m.Update(tea.MouseMotionMsg{X: x - 5, Y: top - 2, Button: tea.MouseLeft})
	require.Zero(t, offset(), "the drag keeps capture outside the bar")
	m.Update(tea.MouseReleaseMsg{X: x - 5, Y: top - 2, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: x, Y: bottom})
	require.Zero(t, offset(), "release ends capture")

	m.Update(tea.MouseMotionMsg{X: x, Y: top})
	m.Update(tea.MouseMotionMsg{X: divider, Y: top})
	require.True(t, m.sessions.hovered, "the divider beside a gripped thumb keeps its hover")
	m.Update(tea.MouseClickMsg{X: divider, Y: top, Button: tea.MouseLeft})
	require.True(t, m.sessions.dragging, "the divider beside a gripped thumb still resizes")
	require.False(t, m.sessions.scrollbar.Dragging())
}

func TestSessionSidebarPreservesBrowsingPosition(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	sessions := append([]session.Session(nil), m.sessions.sessions...)
	for i := range 40 {
		sessions = append(sessions, session.Session{ID: fmt.Sprintf("entry-%02d", i), Title: fmt.Sprintf("Saved session %02d", i)})
	}
	m.Update(sessionListLoadedMsg{generation: m.sessions.generation, sessions: sessions})
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	m.Update(tea.PasteMsg{Content: "Saved"})
	m.View()
	for range 35 {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	require.Equal(t, "entry-35", m.selectedSidebarSessionID())
	offset, _ := m.sessions.list.ScrollPosition()
	require.Positive(t, offset)

	for _, msg := range []tea.Msg{
		tea.KeyPressMsg{Code: tea.KeyEscape},
		tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl},
		tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl},
		tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl},
		tea.WindowSizeMsg{Width: 80, Height: 36},
		tea.WindowSizeMsg{Width: 132, Height: 36},
		tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl},
		tea.MouseClickMsg{X: 31, Y: 6, Button: tea.MouseLeft},
		tea.MouseMotionMsg{X: 14, Y: 6, Button: tea.MouseLeft},
		tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl},
	} {
		m.Update(msg)
		m.View()
		require.Equal(t, "entry-35", m.selectedSidebarSessionID())
		require.Equal(t, "Saved", m.sessions.input.Value())
		currentOffset, _ := m.sessions.list.ScrollPosition()
		require.Equal(t, offset, currentOffset, "hiding or leaving the sidebar must preserve scroll")
	}

	m.Update(sessionListLoadedMsg{generation: m.sessions.generation, sessions: sessions})
	m.View()
	require.Equal(t, "entry-35", m.selectedSidebarSessionID(), "refreshing must not reset to the active conversation")

	// Wheel the cursor out of view: unrelated events must keep the scroll,
	// while losing the cursor's session shows where it landed.
	area := m.sessionListArea()
	m.Update(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: area.Min.X + 2, Y: area.Min.Y + 2}, DeltaY: -20})
	m.View()
	require.False(t, m.sessions.list.SelectedItemInView())
	wheeledOffset, _ := m.sessions.list.ScrollPosition()
	renamed := sessions[5]
	renamed.Title = "Saved session 05 renamed"
	m.Update(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: renamed})
	afterUpdate, _ := m.sessions.list.ScrollPosition()
	require.Equal(t, wheeledOffset, afterUpdate, "an update elsewhere must not yank the sidebar scroll")
	require.Equal(t, "entry-35", m.selectedSidebarSessionID())

	m.Update(pubsub.Event[session.Session]{Type: pubsub.DeletedEvent, Payload: session.Session{ID: "entry-35"}})
	require.Equal(t, "entry-36", m.selectedSidebarSessionID(), "deleting the cursor row chooses its nearest successor")
	require.True(t, m.sessions.list.SelectedItemInView(), "losing the cursor's session shows where it landed")
	require.Equal(t, "first", m.currentSessionID(), "restoring a cursor never activates it")
}

func TestSessionSidebarSessionActions(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"cancel", "delete", "busy", "error", "rename"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			m := newSessionSidebarTestUI(t)
			ws, ok := m.com.Workspace.(*sidebarTestWorkspace)
			require.True(t, ok)
			m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
			m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
			_, pending := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			key := 'x'
			if outcome == "rename" {
				key = 'r'
			}
			m.Update(tea.KeyPressMsg{Code: key, Mod: tea.ModCtrl})
			m.Update(pending())
			require.Equal(t, "first", m.currentSessionID(), "opening an action cancels a pending activation")
			require.False(t, m.dialog.ContainsDialog(dialog.SessionsID))
			if outcome == "cancel" {
				m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
				require.False(t, m.dialog.HasDialogs(), "esc cancels deletion")
			} else {
				confirm := tea.KeyPressMsg{Code: tea.KeyEnter}
				switch outcome {
				case "busy":
					ws.writeErr = session.ErrSessionActive
				case "error":
					ws.writeErr = errors.New("storage unavailable")
				case "rename":
					m.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
					m.Update(tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
					m.Update(tea.PasteMsg{Content: "Renamed session"})
					ws.sessions[1].Cost = 7.25
				}
				_, cmd := m.Update(confirm)
				require.NotNil(t, cmd)
				m.Update(cmd())
				require.False(t, m.dialog.HasDialogs())
				if outcome == "delete" {
					// The workspace publishes the deletion.
					m.Update(pubsub.Event[session.Session]{Type: pubsub.DeletedEvent, Payload: session.Session{ID: "second"}})
				}
			}
			sess, err := ws.GetSession(t.Context(), "second")
			if outcome == "delete" {
				require.Error(t, err)
				require.NotContains(t, ansi.Strip(m.View().Content), "Fix resize reflow")
			} else {
				require.NoError(t, err)
				if outcome == "rename" {
					require.Equal(t, "Renamed session", sess.Title)
					require.Equal(t, 7.25, sess.Cost)
				} else {
					require.Equal(t, "Fix resize reflow", sess.Title)
				}
			}
			require.Equal(t, uiFocusSessions, m.focus)
			require.False(t, m.layout.sessions.Empty())
		})
	}
}

func TestSessionSidebarDividerHover(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	m.mouseEnabled = true
	require.Equal(t, tea.MouseModeAllMotion, m.View().MouseMode)
	divider := image.Pt(m.layout.sessions.Max.X-1, m.layout.sessions.Min.Y+2)
	cell := func() uv.Cell {
		t.Helper()
		screen := uv.NewScreenBuffer(m.width, m.height)
		uv.NewStyledString(m.View().Content).Draw(screen, screen.Bounds())
		return *screen.CellAt(divider.X, divider.Y)
	}
	neutral := cell().Style.Fg
	for _, focus := range []uiFocusState{uiFocusEditor, uiFocusSessions} {
		m.focus = focus
		idle := cell()
		require.Equal(t, neutral, idle.Style.Fg, "focus must not change the divider color")
		m.Update(tea.MouseMotionMsg{X: divider.X, Y: divider.Y})
		hovered := cell()
		require.Equal(t, idle.Content, hovered.Content)
		require.Equal(t, idle.Style.Bg, hovered.Style.Bg, "only the divider foreground changes")
		require.NotEqual(t, idle.Style.Fg, hovered.Style.Fg)
		m.Update(tea.MouseClickMsg{X: divider.X, Y: divider.Y, Button: tea.MouseLeft})
		m.Update(tea.MouseMotionMsg{X: 20, Y: divider.Y, Button: tea.MouseLeft})
		divider.X = m.layout.sessions.Max.X - 1
		require.Equal(t, hovered.Style.Fg, cell().Style.Fg, "dragging stays bright away from the clamped border")
		m.Update(tea.MouseReleaseMsg{X: 20, Y: divider.Y, Button: tea.MouseLeft})
		require.Equal(t, idle.Style.Fg, cell().Style.Fg)
		for _, position := range []image.Point{
			{X: divider.X - 1, Y: divider.Y},
			{X: divider.X + 1, Y: divider.Y},
			{X: divider.X, Y: m.layout.sessions.Min.Y - 1},
			{X: divider.X, Y: m.layout.sessions.Max.Y},
		} {
			m.Update(tea.MouseMotionMsg{X: position.X, Y: position.Y})
			require.Equal(t, idle.Style.Fg, cell().Style.Fg, "outside the drag target must not brighten")
		}
	}
}

func TestSessionSidebarHoverRedrawsCachedFrame(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	m.state = uiChat
	m.frames = newFrameCache(time.Minute, 8)
	m.updateLayoutAndSize()
	m.Update(tea.MouseMotionMsg{X: m.layout.main.Min.X + 5, Y: m.layout.main.Min.Y + 2})
	before := m.View().Content
	m.Update(tea.MouseMotionMsg{X: m.layout.main.Min.X + 6, Y: m.layout.main.Min.Y + 2})
	require.Equal(t, before, m.View().Content, "hovering the conversation reuses the memoized frame")
	area := m.sessionListArea()
	m.Update(tea.MouseMotionMsg{X: area.Min.X + 3, Y: area.Min.Y + 1})
	require.NotEqual(t, before, m.View().Content, "hovering a session row must not reuse the memoized frame")
}

func TestSessionSidebarNavigationRejectsStaleLoads(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	m.focusSessionSidebar()
	m.handleSessionSidebarKey(tea.KeyPressMsg{Code: tea.KeyDown})
	second := m.handleSessionSidebarKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.handleSessionSidebarKey(tea.KeyPressMsg{Code: tea.KeyDown})
	third := m.handleSessionSidebarKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.NotNil(t, second)
	require.NotNil(t, third)
	m.Update(third())
	m.Update(second())
	require.Equal(t, "third", m.currentSessionID())
	require.Contains(t, ansi.Strip(m.View().Content), "Conversation for third")
	require.NotContains(t, ansi.Strip(m.View().Content), "Conversation for second")

	// Returning to the current conversation must invalidate a pending load,
	// including one started outside the sidebar.
	m.focusSessionSidebar()
	m.handleSessionSidebarKey(tea.KeyPressMsg{Code: tea.KeyUp})
	second = m.handleSessionSidebarKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.handleSessionSidebarKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m.handleSessionSidebarKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(second())
	require.Equal(t, "third", m.currentSessionID())

	externalLoad := m.loadSession("second")
	area := m.sessionListArea()
	m.Update(tea.MouseClickMsg{X: area.Min.X + 2, Y: area.Min.Y + 2, Button: tea.MouseLeft})
	m.Update(externalLoad())
	require.Equal(t, "third", m.currentSessionID(), "choosing the open session must cancel an external load in flight")

	m.focusSessionSidebar()
	for _, r := range "Fix " {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m.Update(tea.PasteMsg{Content: "resize"})
	require.Equal(t, "Fix resize", m.sessions.input.Value(), "pasting must insert at the cursor rather than replacing existing text")
	require.Equal(t, "second", m.selectedSidebarSessionID())
	require.Equal(t, "third", m.currentSessionID(), "search must not activate its first match")
	m.Update(tea.PasteMsg{Content: " no matching session"})
	require.Contains(t, ansi.Strip(m.View().Content), "No sessions found")
	m.Update(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	require.False(t, m.dialog.HasDialogs(), "empty search must not delete another session")
}

func TestSessionSidebarPreservesSelectionAfterRefresh(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	m.focusSessionSidebar()
	m.sessions.input.SetValue("session")
	m.sessions.list.SetFilter("session")
	m.selectSidebarSession("third")
	m.Update(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: session.Session{
		ID: "third", Title: "Investigate session storage", UpdatedAt: time.Now().Add(time.Second).Unix(),
	}})
	require.Equal(t, "third", m.selectedSidebarSessionID())
	require.Equal(t, "session", m.sessions.input.Value())
	m.Update(pubsub.Event[session.Session]{Type: pubsub.CreatedEvent, Payload: session.Session{
		ID: "child", ParentSessionID: "third", Title: "Child session",
	}})
	require.NotContains(t, ansi.Strip(m.View().Content), "Child session")
}

func TestSessionSidebarFollowsArchiving(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	second := session.Session{ID: "second", Title: "Fix resize reflow", UpdatedAt: time.Now().Add(-2 * time.Minute).Unix()}
	require.Contains(t, ansi.Strip(m.View().Content), second.Title)

	second.Archived = true
	m.Update(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: second})
	require.NotContains(t, ansi.Strip(m.View().Content), second.Title, "archiving hides the session")
	m.Update(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: session.Session{ID: "old", Title: "Long archived", Archived: true}})
	require.NotContains(t, ansi.Strip(m.View().Content), "Long archived", "an archived session never joins the list")

	second.Archived = false
	m.Update(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: second})
	require.Contains(t, ansi.Strip(m.View().Content), second.Title, "restoring shows the session again")
}

func TestSessionSidebarPendingSelectionAndComposer(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	m.focusSessionSidebar()
	m.textarea.SetValue("Unsent draft")
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	_, pending := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(pending())
	require.Equal(t, "first", m.currentSessionID())
	require.Equal(t, uiFocusEditor, m.focus)
	require.Equal(t, "Unsent draft", m.textarea.Value())

	m.focusSessionSidebar()
	require.Equal(t, "second", m.selectedSidebarSessionID())
	_, chosen := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Equal(t, uiFocusSessions, m.focus, "do not edit the old session while loading")
	seq := m.sessionLoad.seq
	m.Update(chosen())
	require.Equal(t, seq, m.sessionLoad.seq, "focusing the editor must not abandon the load that landed, which still reads nested transcripts")
	require.Equal(t, "second", m.currentSessionID())
	require.Equal(t, uiFocusEditor, m.focus)
	require.Equal(t, "Unsent draft", m.textarea.Value())

	m.focusSessionSidebar()
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	_, pending = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.MouseClickMsg{X: m.layout.editor.Min.X + 5, Y: m.layout.editor.Min.Y + 1, Button: tea.MouseLeft})
	m.Update(pending())
	require.Equal(t, "second", m.currentSessionID())
	require.Equal(t, uiFocusEditor, m.focus)
}

func TestSessionSidebarLayoutAndThemes(t *testing.T) {
	t.Parallel()
	for _, theme := range []string{"charmtone-panther", "gruvbox-dark", "keanu"} {
		t.Run(theme, func(t *testing.T) {
			t.Parallel()
			m := newSessionSidebarTestUI(t)
			sty, err := styles.LoadTheme(theme)
			require.NoError(t, err)
			*m.com.Styles = sty
			m.rebuildSessionList("first")
			for _, width := range []int{111, 112, 151, 152, 168} {
				m.Update(tea.WindowSizeMsg{Width: width, Height: 36})
				if width < 112 {
					require.True(t, m.layout.sessions.Empty())
					continue
				}
				require.Equal(t, 32, m.layout.sessions.Dx())
				require.False(t, m.layout.sessions.Overlaps(m.layout.main))
				require.False(t, m.layout.sessions.Overlaps(m.layout.editor))
				require.False(t, m.layout.sessions.Overlaps(m.layout.status))
				if width < 152 {
					require.Equal(t, 33, m.layout.header.Min.X)
					require.Equal(t, m.layout.sessions.Min.Y, m.layout.header.Min.Y)
				} else {
					require.False(t, m.layout.sidebar.Empty())
				}
				screen := uv.NewScreenBuffer(width, 36)
				m.drawBackdrop(screen, screen.Bounds())
				y := m.sessionListArea().Min.Y
				for _, x := range []int{0, 29} {
					cell := screen.CellAt(x, y)
					require.Equal(t, " ", cell.Content)
					require.Equal(t, color.RGBAModel.Convert(sty.Dialog.SelectedItem.GetBackground()), color.RGBAModel.Convert(cell.Style.Bg))
				}
				require.Equal(t, "S", screen.CellAt(1, y).Content)
				require.Contains(t, ansi.Strip(screen.Render()), "Simplify ses…n switching")
				require.Contains(t, ansi.Strip(screen.Render()), "ctrl+s find session")
				require.NotContains(t, ansi.Cut(strings.Split(ansi.Strip(screen.Render()), "\n")[y], 0, 30), "·")
				cursor := m.drawBackdrop(screen, screen.Bounds())
				require.NotNil(t, cursor)
				require.True(t, image.Pt(cursor.X, cursor.Y).In(m.layout.editor))
			}
		})
	}
}

func TestSessionSidebarFullHeight(t *testing.T) {
	t.Parallel()
	for _, state := range []uiState{uiLanding, uiChat} {
		for _, width := range []int{111, 132, 168} {
			t.Run(fmt.Sprintf("%d/%d", state, width), func(t *testing.T) {
				t.Parallel()
				m := newSessionSidebarTestUI(t)
				m.state = state
				if state == uiLanding {
					m.session = nil
				}
				m.Update(tea.WindowSizeMsg{Width: width, Height: 36})
				if width < 112 {
					require.True(t, m.layout.sessions.Empty())
					return
				}
				require.False(t, m.layout.sessions.Overlaps(m.layout.header))
				require.False(t, m.layout.sessions.Overlaps(m.layout.main))
				require.False(t, m.layout.sessions.Overlaps(m.layout.editor))
				require.Equal(t, 1, m.layout.sessions.Min.Y)
				if !m.layout.header.Empty() {
					require.GreaterOrEqual(t, m.layout.header.Min.X, m.layout.sessions.Max.X)
				}
				fullHeight := m.layout.sessions.Dy()
				m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
				require.Equal(t, fullHeight, m.layout.sessions.Dy(), "expanding full help must not shrink the session sidebar")
				require.False(t, m.layout.sessions.Overlaps(m.layout.status))
				m.View()
			})
		}
	}
}

func TestSessionSidebarWrapsAtBothEnds(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	require.Equal(t, "first", m.selectedSidebarSessionID())
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	require.Equal(t, "third", m.selectedSidebarSessionID(), "up from the first session wraps to the last")
	m.Update(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	require.Equal(t, "first", m.selectedSidebarSessionID(), "down from the last session wraps to the first")
}

func TestSessionSidebarUnderlinesMatches(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	m.Update(tea.PasteMsg{Content: "reflow"})
	screen := uv.NewScreenBuffer(m.width, m.height)
	m.drawBackdrop(screen, screen.Bounds())
	var underlined strings.Builder
	for y := m.sessionListArea().Min.Y; y < m.sessionListArea().Max.Y; y++ {
		for x := m.sessionListArea().Min.X; x < m.sessionListArea().Max.X; x++ {
			if cell := screen.CellAt(x, y); cell != nil && cell.Style.Underline != uv.UnderlineNone {
				underlined.WriteString(cell.Content)
			}
		}
	}
	require.Equal(t, "reflow", underlined.String(), "the matched characters are underlined")
}

func TestSessionSidebarArchivedView(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	ws, ok := m.com.Workspace.(*sidebarTestWorkspace)
	require.True(t, ok)
	ws.sessions = append(ws.sessions, session.Session{
		ID: "old", Title: "Long archived", Archived: true, UpdatedAt: time.Now().Add(-90 * time.Minute).Unix(),
	})

	for _, msg := range runCmd(m.openDialog(dialog.ArchivedSessionsID)) {
		m.Update(msg)
	}
	require.True(t, m.dialog.ContainsDialog(dialog.SessionsID))
	view := ansi.Strip(m.View().Content)
	require.Contains(t, view, "Archived sessions")
	require.NotContains(t, view, "◉ Current", "the sidebar lists current sessions, so the picker has no tabs")

	_, cmd := m.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModAlt})
	for _, msg := range runCmd(cmd) {
		m.Update(msg)
	}
	require.True(t, m.dialog.ContainsDialog(dialog.SessionsID), "restoring keeps the archived view open")
	require.Equal(t, "old", m.selectedSidebarSessionID(), "the sidebar cursor moves to the restored session")
	require.Equal(t, "first", m.currentSessionID(), "restoring does not open the session")
	m.dialog.CloseDialog(dialog.SessionsID)
	require.Contains(t, ansi.Strip(m.View().Content), "Long archived")
}

func TestSessionSidebarNewSessionRefusesBusyAgent(t *testing.T) {
	t.Parallel()
	for _, via := range []string{"key", "click"} {
		t.Run(via, func(t *testing.T) {
			t.Parallel()
			m := newSessionSidebarTestUI(t)
			warmCaches(m, true)
			require.True(t, m.isAgentBusy())

			var cmd tea.Cmd
			if via == "key" {
				m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
				_, cmd = m.Update(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
			} else {
				_, cmd = m.Update(tea.MouseClickMsg{X: 2, Y: m.layout.sessions.Max.Y - 2, Button: tea.MouseLeft})
			}

			require.Equal(t, "first", m.currentSessionID(), "busy session must stay open")
			require.Equal(t, uiChat, m.state)
			require.NotEmpty(t, runCmd(cmd), "refusing new session while busy warns the user")
		})
	}
}

func TestSessionSidebarRefreshesOnReconnect(t *testing.T) {
	t.Parallel()
	m := newSessionSidebarTestUI(t)
	ws, ok := m.com.Workspace.(*sidebarTestWorkspace)
	require.True(t, ok)
	ws.sessions = append(ws.sessions, session.Session{
		ID: "missed", Title: "Missed offline", UpdatedAt: time.Now().Add(time.Minute).Unix(),
	})

	cmds := m.handleConnectionEvent(workspace.ConnectionEvent{State: workspace.ConnectionRecovered})
	require.True(t, m.sessions.loading, "recovery must schedule a session list refresh")
	for _, cmd := range cmds[1:] {
		for _, msg := range runCmd(cmd) {
			if loaded, ok := msg.(sessionListLoadedMsg); ok {
				m.Update(loaded)
			}
		}
	}
	require.Contains(t, ansi.Strip(m.View().Content), "Missed offline")
}

func TestSessionSidebarFocusUpdatesLayout(t *testing.T) {
	t.Parallel()

	// Leaving the sidebar with full help open must expand the status bar for
	// the taller editor key map.
	m := newSessionSidebarTestUI(t)
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	sidebarHelpHeight := m.layout.status.Dy()
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.Greater(t, m.layout.status.Dy(), sidebarHelpHeight, "leaving the sidebar must grow full help for the editor")

	// Focusing the sidebar while a collapsible inline editor is open must
	// shrink layout.editor to its collapsed height.
	m2 := newSessionSidebarTestUI(t)
	m2.Update(tea.WindowSizeMsg{Width: 132, Height: 24})
	m2.openBatchFormDialog(question.Request{
		ID:        "q1",
		SessionID: "first",
		Questions: []question.Question{
			{Type: question.TypeSingleChoice, Text: "Pick one", Choices: []question.Choice{{Label: "A"}, {Label: "B"}, {Label: "C"}, {Label: "D"}, {Label: "E"}}},
			{Type: question.TypeSingleChoice, Text: "Pick two", Choices: []question.Choice{{Label: "A"}, {Label: "B"}, {Label: "C"}, {Label: "D"}, {Label: "E"}}},
		},
	})
	expandedHeight := m2.layout.editor.Dy()
	m2.focusSessionSidebar()
	collapsed, ok := m2.collapsedInlineEditor()
	require.True(t, ok)
	require.Less(t, m2.layout.editor.Dy(), expandedHeight)
	require.Equal(t, collapsed.CollapsedHeight()+1, m2.layout.editor.Dy(), "focusing the sidebar must reconcile collapsed inline editor height")
}

func TestSessionSidebarFocusTransitions(t *testing.T) {
	t.Parallel()

	// Deleting the currently open session while the sidebar is focused must
	// blur the sidebar search input when focus moves to the editor.
	m := newSessionSidebarTestUI(t)
	m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	require.True(t, m.sessions.input.Focused())
	m.Update(pubsub.Event[session.Session]{Type: pubsub.DeletedEvent, Payload: session.Session{ID: "first"}})
	require.Equal(t, uiFocusEditor, m.focus)
	require.False(t, m.sessions.input.Focused(), "leaving via newSession must blur sidebar search")

	// Receiving a question form while browsing the sidebar must blur sidebar
	// search and cancel any pending sidebar activation.
	m2 := newSessionSidebarTestUI(t)
	m2.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	m2.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	_, pending := m2.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m2.openBatchFormDialog(question.Request{
		ID:        "q1",
		SessionID: "first",
		Questions: []question.Question{{Type: question.TypeFreeText, Text: "Continue?"}},
	})
	require.False(t, m2.sessions.input.Focused(), "opening an inline form must blur sidebar search")
	m2.Update(pending())
	require.Equal(t, "first", m2.currentSessionID(), "opening an inline form must cancel a pending sidebar load")

	// Selecting a session from a dialog (such as Archived sessions) while the
	// sidebar was focused must move focus to the editor once it loads.
	m3 := newSessionSidebarTestUI(t)
	m3.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	cmd := m3.handleDialogAction(dialog.ActionSelectSession{Session: session.Session{ID: "second"}})
	for _, msg := range runCmd(cmd) {
		m3.Update(msg)
	}
	require.Equal(t, "second", m3.currentSessionID())
	require.Equal(t, uiFocusEditor, m3.focus, "selecting a session from a dialog must leave sidebar focus")
	require.False(t, m3.sessions.input.Focused())
}

func TestCommandsToggleSidebarAccountsForSessionSidebar(t *testing.T) {
	t.Parallel()

	// At 132x36 the 32-column session sidebar leaves 100 columns for chat,
	// below the 120-column right-sidebar breakpoint.
	m := newSessionSidebarTestUI(t)
	m.Update(tea.WindowSizeMsg{Width: 132, Height: 36})
	require.False(t, m.canToggleSidebar())
	m.openCommandsDialog()
	screen := uv.NewScreenBuffer(132, 36)
	m.dialog.Draw(screen, screen.Bounds())
	require.NotContains(t, ansi.Strip(screen.Render()), "Toggle Sidebar", "commands must hide Toggle Sidebar when the session sidebar leaves chat too narrow")
	m.handleDialogAction(dialog.ActionToggleCompactMode{})
	require.False(t, m.forceCompactMode, "ActionToggleCompactMode must be ignored when canToggleSidebar is false")

	// At 168x36 chat has 136 columns, so Toggle Sidebar is available.
	m.Update(tea.WindowSizeMsg{Width: 168, Height: 36})
	require.True(t, m.canToggleSidebar())
	m.openCommandsDialog()
	screen = uv.NewScreenBuffer(168, 36)
	m.dialog.Draw(screen, screen.Bounds())
	require.Contains(t, ansi.Strip(screen.Render()), "Toggle Sidebar")
}

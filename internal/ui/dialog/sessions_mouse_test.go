package dialog

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

type sessionMouseWorkspace struct {
	workspace.Workspace
	sessions []session.Session
}

func (w *sessionMouseWorkspace) ListSessions(context.Context) ([]session.Session, error) {
	var result []session.Session
	for _, sess := range w.sessions {
		if !sess.Archived {
			result = append(result, sess)
		}
	}
	return result, nil
}

func (w *sessionMouseWorkspace) ListArchivedSessions(context.Context) ([]session.Session, error) {
	var result []session.Session
	for _, sess := range w.sessions {
		if sess.Archived {
			result = append(result, sess)
		}
	}
	return result, nil
}

func (w *sessionMouseWorkspace) SetSessionArchived(_ context.Context, id string, archived bool) (session.Session, error) {
	for i := range w.sessions {
		if w.sessions[i].ID == id {
			w.sessions[i].Archived = archived
			return w.sessions[i], nil
		}
	}
	return session.Session{}, errors.New("session not found")
}

func (w *sessionMouseWorkspace) AgentIsReady() bool {
	return false
}

func newSessionMouseDialog(t *testing.T, sessions []session.Session, selectedSessionID string) *Session {
	t.Helper()

	sty := styles.CharmtonePantera()
	ws := &sessionMouseWorkspace{sessions: sessions}
	current, err := ws.ListSessions(t.Context())
	require.NoError(t, err)
	return NewSessionsFromList(&common.Common{Workspace: ws, Styles: &sty}, current, selectedSessionID, false)
}

func TestSessionMouseWheelScrollsListUnderPointer(t *testing.T) {
	t.Parallel()

	sessions := make([]session.Session, 40)
	for i := range sessions {
		sessions[i] = session.Session{
			ID:    fmt.Sprintf("s%02d", i),
			Title: fmt.Sprintf("Session %02d", i),
		}
	}
	dialog := newSessionMouseDialog(t, sessions, "s00")

	scr := uv.NewScreenBuffer(80, 30)
	dialog.Draw(scr, image.Rect(0, 0, 80, 30))
	require.Zero(t, dialog.list.Offset())

	dialog.HandleMsg(common.CoalescedWheelMsg{
		Mouse:  tea.Mouse{X: 10, Y: 10},
		DeltaY: 3,
	})
	require.Equal(t, 3, dialog.list.Offset())
	require.Equal(t, "s00", dialog.selectedSessionItem().ID())

	// Rendering must preserve the offset chosen by the wheel event.
	dialog.Draw(scr, image.Rect(0, 0, 80, 30))
	require.Equal(t, 3, dialog.list.Offset())

	// Wheel movement outside the rendered list has no effect.
	dialog.HandleMsg(common.CoalescedWheelMsg{
		Mouse:  tea.Mouse{X: 0, Y: 0},
		DeltaY: 3,
	})
	require.Equal(t, 3, dialog.list.Offset())
}

func TestSessionMouseClickSelectsFirstVisibleEntryAfterScroll(t *testing.T) {
	t.Parallel()

	sessions := make([]session.Session, 40)
	for i := range sessions {
		sessions[i] = session.Session{
			ID:    fmt.Sprintf("s%02d", i),
			Title: fmt.Sprintf("Session %02d", i),
		}
	}
	dialog := newSessionMouseDialog(t, sessions, "s00")
	scr := uv.NewScreenBuffer(80, 30)
	dialog.Draw(scr, image.Rect(0, 0, 80, 30))
	listArea := dialog.mouse.bounds
	dialog.HandleMsg(common.CoalescedWheelMsg{
		Mouse:  tea.Mouse{X: listArea.Min.X, Y: listArea.Min.Y},
		DeltaY: 3,
	})
	require.Equal(t, 3, dialog.list.Offset())

	action := dialog.HandleMsg(tea.MouseClickMsg(tea.Mouse{
		X:      listArea.Min.X,
		Y:      listArea.Min.Y,
		Button: tea.MouseLeft,
	}))

	selected, ok := action.(ActionSelectSession)
	require.True(t, ok)
	require.Equal(t, "s03", selected.Session.ID)
}

func TestSessionMouseClickIgnoresUnsupportedClicks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		point  func(image.Rectangle) image.Point
		button tea.MouseButton
		mode   sessionsMode
	}{
		{
			name:   "outside list",
			point:  func(image.Rectangle) image.Point { return image.Pt(0, 0) },
			button: tea.MouseLeft,
			mode:   sessionsModeNormal,
		},
		{
			name:   "right button",
			point:  func(area image.Rectangle) image.Point { return image.Pt(area.Min.X, area.Min.Y+1) },
			button: tea.MouseRight,
			mode:   sessionsModeNormal,
		},
		{
			name:   "deleting mode",
			point:  func(area image.Rectangle) image.Point { return image.Pt(area.Min.X, area.Min.Y+1) },
			button: tea.MouseLeft,
			mode:   sessionsModeDeleting,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dialog := newSessionMouseDialog(t, []session.Session{
				{ID: "s1", Title: "First"},
				{ID: "s2", Title: "Second"},
			}, "s1")
			scr := uv.NewScreenBuffer(80, 30)
			dialog.Draw(scr, image.Rect(0, 0, 80, 30))
			dialog.sessionsMode = tt.mode
			point := tt.point(dialog.mouse.bounds)

			action := dialog.HandleMsg(tea.MouseClickMsg(tea.Mouse{
				X:      point.X,
				Y:      point.Y,
				Button: tt.button,
			}))

			require.Nil(t, action)
			require.Equal(t, "s1", dialog.selectedSessionItem().ID())
		})
	}
}

var _ workspace.Workspace = (*sessionMouseWorkspace)(nil)

func testSessions(n int) []session.Session {
	sessions := make([]session.Session, n)
	for i := range sessions {
		sessions[i] = session.Session{
			ID:    fmt.Sprintf("s%02d", i),
			Title: fmt.Sprintf("Session %02d", i),
		}
	}
	return sessions
}

func deleteSelectedSession(t *testing.T, dialog *Session) {
	t.Helper()
	dialog.HandleMsg(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	require.Equal(t, sessionsModeDeleting, dialog.sessionsMode)
	dialog.HandleMsg(tea.KeyPressMsg{Code: 'y'})
	require.Equal(t, sessionsModeNormal, dialog.sessionsMode)
}

func TestSessionOpensScrolledToSelected(t *testing.T) {
	t.Parallel()

	dialog := newSessionMouseDialog(t, testSessions(40), "s30")
	scr := uv.NewScreenBuffer(80, 30)
	dialog.Draw(scr, image.Rect(0, 0, 80, 30))

	require.True(t, dialog.list.SelectedItemInView())
	require.Equal(t, "s30", dialog.selectedSessionItem().ID())
}

func TestSessionDeleteKeepsListPosition(t *testing.T) {
	t.Parallel()

	dialog := newSessionMouseDialog(t, testSessions(40), "s20")
	scr := uv.NewScreenBuffer(80, 30)
	dialog.Draw(scr, image.Rect(0, 0, 80, 30))
	offset := dialog.list.Offset()
	require.Positive(t, offset, "expected the dialog to open scrolled down")

	deleteSelectedSession(t, dialog)

	require.Equal(t, offset, dialog.list.Offset(), "deleting must not scroll the list")
	require.Equal(t, "s21", dialog.selectedSessionItem().ID(), "selection must fall through to the next session")
}

func TestSessionDeleteAfterWheelScrollsSelectionBackIntoView(t *testing.T) {
	t.Parallel()

	dialog := newSessionMouseDialog(t, testSessions(40), "s00")
	scr := uv.NewScreenBuffer(80, 30)
	dialog.Draw(scr, image.Rect(0, 0, 80, 30))

	// Wheel the selection out of view without moving it.
	dialog.HandleMsg(common.CoalescedWheelMsg{
		Mouse:  tea.Mouse{X: 10, Y: 10},
		DeltaY: 15,
	})
	dialog.Draw(scr, image.Rect(0, 0, 80, 30))
	require.False(t, dialog.list.SelectedItemInView(), "wheel must not drag the selection along")

	deleteSelectedSession(t, dialog)

	require.True(t, dialog.list.SelectedItemInView(), "deleting off-screen must show what it landed on")
	require.Equal(t, "s01", dialog.selectedSessionItem().ID())
}

// TestSessionFitsShortTerminal verifies that when there is no room for any
// list rows the dialog skips the empty list body, which used to add a line
// plus its margin and push the help and bottom border off-screen.
func TestSessionFitsShortTerminal(t *testing.T) {
	t.Parallel()

	for _, h := range []int{7, 8, 9} {
		dialog := newSessionMouseDialog(t, testSessions(5), "")
		lines := drawFits(t, dialog, 40, h)
		require.Contains(t, strings.Join(lines, "\n"), "esc exit", "help visible at 40x%d", h)
	}
}

func TestSessionScrollbar(t *testing.T) {
	t.Parallel()
	sessions := testSessions(40)
	d := newSessionMouseDialog(t, sessions, "s00")
	area := image.Rect(5, 3, 85, 33)
	exerciseDialogScrollbar(t, d, area)
	// Hovering the scrollbar's left grip cell must not paint the session row
	// behind it as hovered while the scrollbar owns that cell.
	o := NewOverlay(d)
	idle, bar, thumb := drawScrollbarDialog(t, o, area)
	rowY := thumb.Min.Y
	if thumb.Dy() > 1 {
		rowY++
	}
	rowX := d.mouse.bounds.Min.X + 2
	idleStyle := idle.CellAt(rowX, rowY).Style
	require.Nil(t, o.Update(tea.MouseMotionMsg{X: bar.Min.X, Y: rowY}))
	require.Nil(t, o.Update(tea.MouseMotionMsg{X: bar.Min.X - 1, Y: rowY}))
	gripped, _, _ := drawScrollbarDialog(t, o, area)
	require.False(t, d.mouse.shown, "left grip hover must hide session row hover")
	require.Equal(t, idleStyle, gripped.CellAt(rowX, rowY).Style, "row beside the left grip must not paint as hovered")

	_, bar, _ = drawScrollbarDialog(t, d, area)
	bottom := image.Pt(bar.Min.X, bar.Max.Y-1)
	require.Nil(t, d.HandleMsg(clickAt(bottom)))
	require.Nil(t, d.HandleMsg(tea.MouseReleaseMsg{X: bottom.X, Y: bottom.Y, Button: tea.MouseLeft}))
	d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	_, _, thumb = drawScrollbarDialog(t, d, area)
	require.Equal(t, bar.Min.Y, thumb.Min.Y, "keyboard navigation resumes selection-follow")
	require.Equal(t, ActionSelectSession{Session: sessions[1]}, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}), "scrollbar gestures never select a session")

	// Hide the rename cursor while the renamed row is scrolled out of view.
	d.sessionsMode = sessionsModeUpdating
	d.list.SetItems(d.sessionItems(sessionsModeUpdating)...)
	d.list.SetSelected(0)
	_, bar, _ = drawScrollbarDialog(t, d, area)
	bottom = image.Pt(bar.Min.X, bar.Max.Y-1)
	require.Nil(t, d.HandleMsg(clickAt(bottom)))
	require.Nil(t, d.HandleMsg(tea.MouseReleaseMsg{X: bottom.X, Y: bottom.Y, Button: tea.MouseLeft}))
	scr := uv.NewScreenBuffer(area.Max.X, area.Max.Y)
	require.Nil(t, d.Draw(scr, area), "hide the rename cursor when its row is scrolled off-screen")
	d.HandleMsg(tea.KeyPressMsg{Code: 'x', Text: "x"})
	require.NotNil(t, d.Draw(scr, area), "typing restores the rename cursor on the first draw")
}

func TestSessionClickIgnoresUndrawnGeometry(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		msg  tea.Msg
	}{
		{"resize", tea.WindowSizeMsg{Width: 90, Height: 35}},
		{"blur", tea.BlurMsg{}},
		{"filter", tea.KeyPressMsg{Code: 'i', Text: "i"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sessions := []session.Session{{ID: "s1", Title: "First"}, {ID: "s2", Title: "Third"}}
			d := newSessionMouseDialog(t, sessions, "s1")
			point := paintedTextPoint(t, drawScreen(d, image.Rect(0, 0, 80, 30)), "Third")
			d.HandleMsg(test.msg)
			require.Nil(t, d.HandleMsg(clickAt(point)))
			require.Equal(t, ActionSelectSession{Session: sessions[0]}, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}), "old coordinates do not select after invalidation")
		})
	}
}

func TestSessionClickUsesPaintedRowsInSmallAreas(t *testing.T) {
	t.Parallel()
	for _, size := range []image.Point{{80, 8}, {24, 14}, {30, 18}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			t.Parallel()
			sessions := []session.Session{{ID: "s1", Title: "First"}, {ID: "s2", Title: "Second"}}
			d := newSessionMouseDialog(t, sessions, "s1")
			scr := drawScreen(d, image.Rectangle{Max: size})
			// Titles start in the filter prompt's column, even when the
			// list is clipped away.
			x := paintedTextPoint(t, scr, "> ").X
			for y, line := range strings.Split(ansi.Strip(scr.Render()), "\n") {
				click := clickAt(image.Pt(x, y))
				switch {
				case strings.Contains(line, "Second"):
					require.Equal(t, ActionSelectSession{Session: sessions[1]}, d.HandleMsg(click), "painted second row at y=%d", y)
				case strings.Contains(line, "First"):
					require.Equal(t, ActionSelectSession{Session: sessions[0]}, d.HandleMsg(click), "painted first row at y=%d", y)
				default:
					require.Nil(t, d.HandleMsg(click), "clipped or empty row at y=%d", y)
				}
			}
		})
	}
}

type countedSessionItem struct {
	*SessionItem
	filterCalls *int
	infoCalls   *int
}

func (s *countedSessionItem) Filter() string {
	*s.filterCalls++
	return s.SessionItem.Filter()
}

func (s *countedSessionItem) InfoText() string {
	*s.infoCalls++
	return s.SessionItem.InfoText()
}

// Pointer motion must cost the same however long the list is.
func TestSessionHoverDrawReusesMaterializedFilterAndInfo(t *testing.T) {
	t.Parallel()
	d := newSessionMouseDialog(t, []session.Session{
		{ID: "s1", Title: "Target first"}, {ID: "s2", Title: "Target second"},
	}, "s1")
	items := append([]list.FilterableItem{}, d.list.Items()...)
	filterCalls, infoCalls := 0, 0
	for index := range 100 {
		item := &SessionItem{Versioned: list.NewVersioned(), t: d.com.Styles, Session: session.Session{
			ID: fmt.Sprintf("extra-%d", index), Title: fmt.Sprintf("Target extra %03d", index),
		}}
		items = append(items, &countedSessionItem{SessionItem: item, filterCalls: &filterCalls, infoCalls: &infoCalls})
	}
	d.list.SetItems(items...)
	d.HandleMsg(tea.KeyPressMsg{Code: 'T', Text: "T"})
	require.Positive(t, filterCalls, "input performs the initial fuzzy matching")
	area := image.Rect(0, 0, 80, 30)
	scr := drawScreen(d, area)
	first := paintedTextPoint(t, scr, "Target first")
	second := paintedTextPoint(t, scr, "Target second")
	filterBefore, infoBefore := filterCalls, infoCalls
	require.Positive(t, infoBefore, "initial draw computes uniform info visibility")
	for range 10 {
		for _, point := range []image.Point{first, second} {
			require.Nil(t, d.HandleMsg(motionAt(point)))
			drawScreen(d, area)
		}
	}
	require.Equal(t, filterBefore, filterCalls, "motion and drawing never rerun filtering")
	require.Equal(t, infoBefore, infoCalls, "motion and drawing reuse info visibility")
	require.Equal(t, ActionSelectSession{Session: d.sessions[0]}, d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter}))
}

func TestSessionHoverLightensWithoutRecoloring(t *testing.T) {
	t.Parallel()
	d := newSessionMouseDialog(t, []session.Session{
		{ID: "s1", Title: "Target first"}, {ID: "s2", Title: "Target second"},
	}, "s1")
	d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	area := image.Rect(0, 0, 80, 30)
	scr := drawScreen(d, area)
	for _, title := range []string{"Target second", "Target first"} {
		point := paintedTextPoint(t, scr, title)
		before := *scr.CellAt(point.X, point.Y)
		require.Nil(t, d.HandleMsg(motionAt(point)))
		after := *drawScreen(d, area).CellAt(point.X, point.Y)
		require.Equal(t, before.Style.Fg, after.Style.Fg, "%s keeps its text color under the pointer", title)
		require.Equal(t, d.com.Styles.HoverColor(before.Style.Bg), after.Style.Bg, "%s lightens under the pointer", title)
		require.NotZero(t, after.Style.Attrs&uv.AttrBold, "%s turns bold under the pointer", title)
	}
}

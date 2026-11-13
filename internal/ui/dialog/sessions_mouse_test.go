package dialog

import (
	"context"
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/stretchr/testify/require"
)

type sessionMouseWorkspace struct {
	workspace.Workspace
	sessions []session.Session
}

func (w *sessionMouseWorkspace) ListSessions(context.Context) ([]session.Session, error) {
	return w.sessions, nil
}

func (w *sessionMouseWorkspace) AgentIsReady() bool {
	return false
}

func newSessionMouseDialog(t *testing.T, sessions []session.Session, selectedSessionID string) *Session {
	t.Helper()

	sty := styles.CharmtonePantera()
	dialog, err := NewSessions(&common.Common{
		Workspace: &sessionMouseWorkspace{sessions: sessions},
		Styles:    &sty,
	}, selectedSessionID)
	require.NoError(t, err)
	return dialog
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

func TestSessionMouseClickHighlightsEntry(t *testing.T) {
	t.Parallel()

	dialog := newSessionMouseDialog(t, []session.Session{
		{ID: "s1", Title: "First"},
		{ID: "s2", Title: "Second"},
		{ID: "s3", Title: "Third"},
	}, "s1")
	scr := uv.NewScreenBuffer(80, 30)
	dialog.Draw(scr, image.Rect(0, 0, 80, 30))
	listArea := dialog.sessionListArea()
	require.False(t, listArea.Empty())

	action := dialog.HandleMsg(tea.MouseClickMsg(tea.Mouse{
		X:      listArea.Min.X,
		Y:      listArea.Min.Y + 1,
		Button: tea.MouseLeft,
	}))

	require.Nil(t, action)
	require.Equal(t, "s2", dialog.selectedSessionItem().ID())
}

func TestSessionMouseDoubleClickOpensEntryLikeEnter(t *testing.T) {
	t.Parallel()

	dialog := newSessionMouseDialog(t, []session.Session{
		{ID: "s1", Title: "First"},
		{ID: "s2", Title: "Second"},
	}, "s1")
	scr := uv.NewScreenBuffer(80, 30)
	dialog.Draw(scr, image.Rect(0, 0, 80, 30))
	listArea := dialog.sessionListArea()
	click := tea.MouseClickMsg(tea.Mouse{
		X:      listArea.Min.X,
		Y:      listArea.Min.Y + 1,
		Button: tea.MouseLeft,
	})

	require.Nil(t, dialog.HandleMsg(click))
	enterAction := dialog.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	doubleClickAction := dialog.HandleMsg(click)

	require.Equal(t, enterAction, doubleClickAction)
	selected, ok := doubleClickAction.(ActionSelectSession)
	require.True(t, ok)
	require.Equal(t, "s2", selected.Session.ID)
}

func TestSessionMouseDoubleClickExpires(t *testing.T) {
	t.Parallel()

	dialog := newSessionMouseDialog(t, []session.Session{
		{ID: "s1", Title: "First"},
		{ID: "s2", Title: "Second"},
	}, "s1")
	scr := uv.NewScreenBuffer(80, 30)
	dialog.Draw(scr, image.Rect(0, 0, 80, 30))
	listArea := dialog.sessionListArea()
	click := tea.MouseClickMsg(tea.Mouse{
		X:      listArea.Min.X,
		Y:      listArea.Min.Y + 1,
		Button: tea.MouseLeft,
	})

	require.Nil(t, dialog.HandleMsg(click))
	dialog.lastClickTime = time.Now().Add(-sessionDoubleClickThreshold - time.Millisecond)
	require.Nil(t, dialog.HandleMsg(click))
	require.Equal(t, "s2", dialog.selectedSessionItem().ID())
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
	listArea := dialog.sessionListArea()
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

	require.Nil(t, action)
	require.Equal(t, "s03", dialog.selectedSessionItem().ID())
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
			point := tt.point(dialog.sessionListArea())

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
	for _, mode := range []sessionsMode{sessionsModeNormal, sessionsModeDeleting, sessionsModeUpdating} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			t.Parallel()
			sessions := testSessions(40)
			d := newSessionMouseDialog(t, sessions, "s00")
			d.sessionsMode = mode
			d.list.SetItems(sessionItems(d.com.Styles, mode, sessions...)...)
			area := image.Rect(5, 3, 85, 33)
			exerciseDialogScrollbar(t, d, area)
			require.Equal(t, "s00", d.selectedSessionItem().ID(), "scrollbar gestures do not select or open sessions")
			if mode == sessionsModeUpdating {
				_, bar, _ := drawScrollbarDialog(t, d, area)
				bottom := image.Pt(bar.Min.X, bar.Max.Y-1)
				require.Nil(t, d.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: bottom.X, Y: bottom.Y, Button: tea.MouseLeft})))
				require.Nil(t, d.HandleMsg(tea.MouseReleaseMsg{X: bottom.X, Y: bottom.Y, Button: tea.MouseLeft}))
				scr := uv.NewScreenBuffer(area.Max.X, area.Max.Y)
				require.Nil(t, d.Draw(scr, area), "hide the rename cursor when its row is scrolled off-screen")
				d.HandleMsg(tea.KeyPressMsg{Code: 'x', Text: "x"})
				require.NotNil(t, d.Draw(scr, area), "typing restores the rename cursor on the first draw")
			}
			d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
			d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
			_, bar, thumb := drawScrollbarDialog(t, d, area)
			require.Equal(t, bar.Min.Y, thumb.Min.Y, "keyboard navigation resumes selection-follow")
		})
	}
}

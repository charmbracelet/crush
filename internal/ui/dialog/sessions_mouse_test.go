package dialog

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"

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

func newSessionMouseDialog(t testing.TB, sessions []session.Session, selectedSessionID string) *Session {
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

	// Wheel movement outside the dialog has no effect.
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
	listArea := dialog.pointer.rows
	dialog.HandleMsg(common.CoalescedWheelMsg{
		Mouse:  tea.Mouse{X: listArea.Min.X, Y: listArea.Min.Y},
		DeltaY: 3,
	})
	require.Equal(t, 3, dialog.list.Offset())

	action := clickRelease(dialog, listArea.Min.X, listArea.Min.Y)

	selected, ok := action.(ActionSelectSession)
	require.True(t, ok, "a click opens the session under it")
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
			point:  func(area image.Rectangle) image.Point { return image.Pt(area.Min.X, area.Min.Y-1) },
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
			point := tt.point(dialog.pointer.rows)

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

// TestSessionsMarkTheOpenSession checks that the open session keeps the
// accent while the cursor moves off it, and that the cursor elsewhere then
// shows apart from it and from plain rows. With no open session listed,
// the cursor takes the accent, and while a row is asked about, only it
// stands out.
func TestSessionsMarkTheOpenSession(t *testing.T) {
	t.Parallel()
	area := image.Rect(0, 0, 80, 30)
	sty := styles.CharmtonePantera()
	accent := color.RGBAModel.Convert(sty.Dialog.SelectedItem.GetBackground())
	// bg is the background the dialog draws title's row on, inside the
	// row, or nil for none.
	bg := func(d *Session, title string) color.Color {
		scr := uv.NewScreenBuffer(area.Dx(), area.Dy())
		d.Draw(scr, area)
		rows := d.pointer.rows
		for y := rows.Min.Y; y < rows.Max.Y; y++ {
			var line strings.Builder
			for x := rows.Min.X; x < rows.Max.X; x++ {
				if c := scr.CellAt(x, y); c != nil {
					line.WriteString(c.Content)
				}
			}
			if strings.Contains(line.String(), title) {
				if c := scr.CellAt(rows.Min.X+1, y).Style.Bg; c != nil {
					return color.RGBAModel.Convert(c)
				}
				return nil
			}
		}
		t.Fatalf("no row shows %q", title)
		return nil
	}
	down := tea.KeyPressMsg{Code: tea.KeyDown}

	d := newSessionMouseDialog(t, testSessions(8), "s02")
	require.Equal(t, accent, bg(d, "Session 02"), "the open session, under the cursor, takes the accent")
	plain := bg(d, "Session 05")
	require.NotEqual(t, accent, plain)

	d.HandleMsg(down)
	require.Equal(t, "s03", d.selectedSessionItem().ID())
	require.Equal(t, accent, bg(d, "Session 02"), "the open session keeps the accent")
	cursor := bg(d, "Session 03")
	require.NotEqual(t, accent, cursor, "the cursor elsewhere is not taken for the open session")
	require.NotEqual(t, plain, cursor, "nor for a plain row")

	d.HandleMsg(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})
	require.Equal(t, sessionsModeDeleting, d.sessionsMode)
	require.NotEqual(t, accent, bg(d, "Session 02"), "asking about another row, the open one steps back")

	for _, open := range []string{"", "gone"} {
		d := newSessionMouseDialog(t, testSessions(8), open)
		d.HandleMsg(down)
		require.Equal(t, accent, bg(d, "Session 01"), "with no open session listed (%q), the cursor takes the accent", open)
	}
}

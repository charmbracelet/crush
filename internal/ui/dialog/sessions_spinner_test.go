package dialog

import (
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// The spinner moves while a session runs and stops with the last one. If a
// dialog on top took its ticks, the next check starts it again.
func TestSessionsSpinner(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	s := NewSessionsLoading(&common.Common{Styles: &sty})
	s.Load([]session.Session{{ID: "s1", Title: "First"}}, "s1", SessionMarks{})
	info := func() string { return s.list.Items()[0].(*SessionItem).mark.glyph }

	require.Nil(t, s.SetMarks(SessionMarks{}), "nothing runs")
	start := s.SetMarks(SessionMarks{Running: []string{"s1"}})
	require.NotNil(t, start)
	first := info()
	action, ok := s.HandleMsg(start()).(ActionCmd)
	require.True(t, ok)
	require.NotNil(t, action.Cmd, "the next frame")
	require.NotEqual(t, first, info())

	require.Nil(t, s.SetMarks(SessionMarks{Running: []string{"s1"}}), "it spins already")
	require.NotNil(t, s.SetMarks(SessionMarks{Running: []string{"s1"}}), "no tick since the last check")

	require.Nil(t, s.HandleMsg(spinner.New().Tick()), "the tick of another spinner")
	require.Nil(t, s.SetMarks(SessionMarks{}))
	require.Nil(t, s.HandleMsg(s.spinner.Tick()), "nothing runs any more")
}

// Sessions that wait for the user go first when the list opens, and keep
// their place when the marks change after that.
func TestSessionsThatNeedYouGoFirst(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	s := NewSessionsLoading(&common.Common{Styles: &sty})
	listed := []session.Session{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	s.Load(listed, "a", SessionMarks{NeedsYou: []string{"d", "b"}})
	require.Equal(t, []string{"b", "d", "a", "c"}, listedIDs(s))
	require.Equal(t, "a", s.selectedSessionItem().ID(), "the open session stays selected")
	require.Equal(t, "a", listed[0].ID, "the caller's list is left alone")

	s.SetMarks(SessionMarks{NeedsYou: []string{"c"}})
	require.Equal(t, []string{"b", "d", "a", "c"}, listedIDs(s))
}

func TestSessionItemGutter(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	render := func(mode sessionsMode, focused bool, change func(*SessionItem)) string {
		item := sessionItems(&sty, mode, session.Session{ID: "a", Title: "Title", UpdatedAt: time.Now().Unix()})[0].(*SessionItem)
		item.SetFocused(focused)
		change(item)
		out := item.Render(40)
		require.Equal(t, 40, lipgloss.Width(out))
		return out
	}
	idle := func(*SessionItem) {}
	waits := func(i *SessionItem) { i.mark = sessionMark{sessionNeedsYou, "●"} }
	runs := func(i *SessionItem) { i.mark = sessionMark{sessionRunning, "x"} }
	ended := func(i *SessionItem) { i.mark = sessionMark{sessionFinished, "●"} }

	require.Regexp(t, `^   Title\s+now  $`, ansi.Strip(render(sessionsModeNormal, false, idle)))
	require.Regexp(t, `^ x Title\s+now  $`, ansi.Strip(render(sessionsModeNormal, false, runs)))
	require.Regexp(t, `^ ● Title\s+needs you  $`, ansi.Strip(render(sessionsModeNormal, false, waits)))

	// The marks have their own color, except on the selected row, where many
	// themes would hide it.
	selected := sty.Dialog.SelectedItem.Padding(0)
	require.Contains(t, render(sessionsModeNormal, false, waits), sty.Dialog.Sessions.NeedsYou.Render(" ●"))
	require.Contains(t, render(sessionsModeNormal, false, runs), sty.Dialog.Spinner.Render(" x"))
	require.Contains(t, render(sessionsModeNormal, true, waits), selected.Render(" ●"))
	require.Contains(t, render(sessionsModeNormal, true, runs), selected.Render(" x"))
	require.Contains(t, render(sessionsModeNormal, true, waits), sty.Dialog.Sessions.InfoFocused.Render(" needs you "))
	// A finished session has a dot in the color of its title, and its time.
	require.Regexp(t, `^ ● Title\s+now  $`, ansi.Strip(render(sessionsModeNormal, false, ended)))
	require.Contains(t, render(sessionsModeNormal, false, ended), sty.Dialog.NormalItem.Padding(0).Render(" ●"))
	require.Contains(t, render(sessionsModeNormal, false, waits), sty.Dialog.Sessions.NeedsYou.Render(" needs you "))
	require.Contains(t, render(sessionsModeDeleting, false, waits), sty.Dialog.Sessions.DeletingItemBlurred.Padding(0).Render(" ●"))
	require.Contains(t, render(sessionsModeDeleting, true, waits), sty.Dialog.Sessions.DeletingItemFocused.Padding(0).Render(" ●"), "deleting colors the whole row")
	require.NotContains(t, render(sessionsModeDeleting, true, waits), sty.Dialog.Sessions.NeedsYou.Render(" needs you "))

	// Without room for the times, the words still tell the two dots apart.
	narrow := func(change func(*SessionItem)) func(*SessionItem) {
		return func(i *SessionItem) { change(i); i.hideInfo = true }
	}
	require.Regexp(t, `^ ● Title\s+needs you  $`, ansi.Strip(render(sessionsModeNormal, false, narrow(waits))))
	require.Regexp(t, `^ ● Title\s+$`, ansi.Strip(render(sessionsModeNormal, false, narrow(ended))))

	// Renaming keeps the title where it was, and the cursor on it.
	item := sessionItems(&sty, sessionsModeUpdating, session.Session{ID: "a", Title: "Title"})[0].(*SessionItem)
	item.SetFocused(true)
	require.Regexp(t, `^   Title`, ansi.Strip(item.Render(40)))
	require.Equal(t, sessionGutter+len("Title"), item.Cursor().X)
	item.updateTitleInput.SetValue(strings.Repeat("long ", 20))
	require.LessOrEqual(t, lipgloss.Width(item.Render(40)), 40)
}

// Waiting for the user says more than running, and running more than an end.
func TestSessionMarksPrecedence(t *testing.T) {
	t.Parallel()
	sty := styles.CharmtonePantera()
	s := NewSessionsLoading(&common.Common{Styles: &sty})
	ids := []string{"a", "b", "c"}
	start := s.Load([]session.Session{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}, "a", SessionMarks{NeedsYou: ids[:1], Running: ids[:2], Finished: ids})
	require.NotNil(t, start, "the spinner starts with the list")
	var kinds []sessionMarkKind
	for _, item := range s.list.Items() {
		kinds = append(kinds, item.(*SessionItem).mark.kind)
	}
	require.Equal(t, []sessionMarkKind{sessionNeedsYou, sessionRunning, sessionFinished, 0}, kinds)
}

func listedIDs(s *Session) []string {
	var ids []string
	for _, sess := range s.sessions {
		ids = append(ids, sess.ID)
	}
	return ids
}

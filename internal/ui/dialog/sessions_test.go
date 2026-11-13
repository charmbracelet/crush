package dialog

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/workspace"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

var ctrlR = tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}

// TestSessionItemCachesRender verifies a session row keeps its rendered
// line so repeated renders at the same width are reused.
func TestSessionItemCachesRender(t *testing.T) {
	t.Parallel()
	com := newPickerTestCommon()
	item := &SessionItem{pickerRow: newPickerRow(), Session: session.Session{ID: "a", Title: "alpha", UpdatedAt: time.Now().Unix()}, t: com.Styles}
	first := item.Render(40)
	require.True(t, item.cache.ok)
	require.Equal(t, first, item.Render(40))
	require.True(t, item.cache.ok, "a repeat render at the same width reuses the line")

	item.SetFocused(true)
	require.NotEqual(t, first, item.Render(40), "focus change must invalidate the cache")
}

// TestSessionItemRefreshesRelativeTime verifies the cached row follows its
// "ago" text: a session list left open must not freeze at "now".
func TestSessionItemRefreshesRelativeTime(t *testing.T) {
	t.Parallel()
	com := newPickerTestCommon()
	item := &SessionItem{pickerRow: newPickerRow(), Session: session.Session{ID: "a", Title: "alpha", UpdatedAt: time.Now().Unix()}, t: com.Styles}
	require.Contains(t, item.Render(60), "now")

	// The same session, a few minutes later.
	item.UpdatedAt = time.Now().Add(-3 * time.Minute).Unix()
	require.Contains(t, item.Render(60), " 3m ")
}

// TestSessionsHelpKeepsEsc verifies the sessions help line uses distinct
// labels for moving and opening, and never truncates esc away.
func TestSessionsHelpKeepsEsc(t *testing.T) {
	t.Parallel()
	for _, w := range []int{100, 40} {
		d := newSessionMouseDialog(t, []session.Session{{ID: "a", Title: "alpha"}}, "a")
		text := strings.Join(drawFits(t, d, w, 30), "\n")
		if w == 100 {
			require.Contains(t, text, "↑/↓ choose")
		}
		require.Contains(t, text, "enter open")
		require.Contains(t, text, "esc exit")
	}
}

// TestRenameIgnoredWithoutSelection verifies ctrl+r does nothing when the
// filter matches nothing, instead of entering rename mode and making the
// dialog vanish.
func TestRenameIgnoredWithoutSelection(t *testing.T) {
	t.Parallel()

	t.Run("sessions", func(t *testing.T) {
		t.Parallel()
		d := newSessionMouseDialog(t, []session.Session{{ID: "a", Title: "alpha"}}, "a")
		for _, r := range "zzzz" {
			d.HandleMsg(keyMsg(r))
		}
		d.HandleMsg(ctrlR)
		require.Equal(t, sessionsModeNormal, d.sessionsMode)
		drawFits(t, d, 100, 30)
	})

	t.Run("themes", func(t *testing.T) {
		t.Parallel()
		d := NewTheme(newPickerTestCommon())
		for _, r := range "zzzzqqq" {
			d.HandleMsg(keyMsg(r))
		}
		d.HandleMsg(ctrlR)
		require.Equal(t, themesModeNormal, d.mode)
		drawFits(t, d, 100, 30)
	})
}

// sessionStoreWorkspace keeps sessions the way the database does: a save
// writes the whole row and a rename writes only the title.
type sessionStoreWorkspace struct {
	workspace.Workspace
	opened []session.Session
	stored map[string]session.Session
}

func (w *sessionStoreWorkspace) SaveSession(_ context.Context, sess session.Session) (session.Session, error) {
	w.stored[sess.ID] = sess
	return sess, nil
}

func (w *sessionStoreWorkspace) RenameSession(_ context.Context, id, title string) error {
	sess := w.stored[id]
	sess.Title = title
	w.stored[id] = sess
	return nil
}

func TestSessionRenameKeepsFieldsChangedSinceThePickerOpened(t *testing.T) {
	t.Parallel()

	// The picker copied the session before the agent added cost and tokens.
	ws := &sessionStoreWorkspace{
		opened: []session.Session{{ID: "s1", Title: "Old"}},
		stored: map[string]session.Session{
			"s1": {ID: "s1", Title: "Old", Cost: 1.25, PromptTokens: 900},
		},
	}
	sty := styles.CharmtonePantera()
	picker := NewSessionsFromList(&common.Common{Workspace: ws, Styles: &sty}, ws.opened, "s1", false)

	picker.HandleMsg(ctrlR)
	picker.HandleMsg(tea.KeyPressMsg{Code: tea.KeyBackspace})
	picker.HandleMsg(tea.KeyPressMsg{Code: 'N', Text: "N"})
	action := picker.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	cmd, ok := action.(ActionCmd)
	require.True(t, ok, "confirming a rename must return a command")
	cmd.Cmd()

	require.Equal(t, session.Session{ID: "s1", Title: "OlN", Cost: 1.25, PromptTokens: 900}, ws.stored["s1"])
}

func TestSessionPickerKeys(t *testing.T) {
	t.Parallel()

	sessions := make([]session.Session, 30)
	for i := range sessions {
		sessions[i] = session.Session{ID: fmt.Sprintf("s%02d", i), Title: fmt.Sprintf("Session %02d", i)}
	}
	picker := newSessionMouseDialog(t, sessions, "s00")
	screen := uv.NewScreenBuffer(100, 28)
	picker.Draw(screen, screen.Bounds())
	page := picker.list.Height()
	require.Greater(t, page, 1)
	require.Less(t, page, len(sessions)-page, "the list must span more than two pages")
	selected := func() string { return picker.selectedSessionItem().ID() }

	picker.HandleMsg(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	require.Equal(t, "s01", selected())
	picker.HandleMsg(tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
	require.Equal(t, "s00", selected())
	picker.HandleMsg(tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
	require.Equal(t, "s29", selected(), "ctrl+k wraps like up")

	picker.HandleMsg(tea.KeyPressMsg{Code: tea.KeyPgUp})
	require.Equal(t, fmt.Sprintf("s%02d", 29-page), selected())
	picker.HandleMsg(tea.KeyPressMsg{Code: tea.KeyPgDown})
	picker.HandleMsg(tea.KeyPressMsg{Code: tea.KeyPgDown})
	require.Equal(t, "s29", selected(), "page down stops at the last session")

	require.Equal(t, ActionNewSession{}, picker.HandleMsg(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl}))
	require.Equal(t, "s29", selected(), "ctrl+n starts a session instead of moving")
}

func TestSessionPickerRowsShowCompactAgesAndKeepTitleEnds(t *testing.T) {
	t.Parallel()

	title := "Investigate flaky reconnects in the remote workspace client well before the release"
	picker := newSessionMouseDialog(t, []session.Session{{
		ID:        "s1",
		Title:     title,
		UpdatedAt: time.Now().Add(-15 * 24 * time.Hour).Unix(),
	}}, "")
	for _, r := range "release" {
		picker.HandleMsg(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	screen := uv.NewScreenBuffer(100, 28)
	picker.Draw(screen, screen.Bounds())
	var row string
	for _, line := range strings.Split(screen.Render(), "\n") {
		if strings.Contains(ansi.Strip(line), "Investigate") {
			row = line
		}
	}
	plain := ansi.Strip(row)
	require.NotContains(t, plain, title, "the title must be long enough to truncate")
	require.Contains(t, plain, "…", "the middle of the title is cut")
	require.Contains(t, plain, "before the release", "the end of the title stays")
	require.Contains(t, plain, " 2w ", "the age is compact")
	var underlined strings.Builder
	for _, part := range strings.Split(row, ansi.NewStyle().Underline(true).String())[1:] {
		underlined.WriteString(ansi.Strip(strings.SplitN(part, ansi.NewStyle().Underline(false).String(), 2)[0]))
	}
	require.Equal(t, "release", underlined.String(),
		"every underlined cell is a matched character, including those after the cut")
}

func TestSessionPickerFollowsSessionEvents(t *testing.T) {
	t.Parallel()

	picker := newSessionMouseDialog(t, []session.Session{
		{ID: "a", Title: "Alpha", UpdatedAt: 3},
		{ID: "b", Title: "Beta", UpdatedAt: 2},
	}, "")
	picker.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	rows := func() []string {
		var ids []string
		for _, item := range picker.list.FilteredItems() {
			ids = append(ids, item.(*SessionItem).ID())
		}
		return ids
	}
	apply := func(kind pubsub.EventType, sess session.Session) {
		picker.ApplySessionEvent(pubsub.Event[session.Session]{Type: kind, Payload: sess})
	}

	apply(pubsub.CreatedEvent, session.Session{ID: "c", Title: "Gamma", UpdatedAt: 5})
	apply(pubsub.CreatedEvent, session.Session{ID: "child", ParentSessionID: "c", UpdatedAt: 9})
	require.Equal(t, []string{"c", "a", "b"}, rows(), "new root sessions arrive in update order; children never do")
	require.Equal(t, "b", picker.selectedSessionItem().ID(), "the cursor stays on its session")

	apply(pubsub.UpdatedEvent, session.Session{ID: "b", Title: "Beta renamed", UpdatedAt: 6})
	require.Equal(t, []string{"b", "c", "a"}, rows())
	require.Equal(t, "Beta renamed", picker.selectedSessionItem().Title)

	apply(pubsub.UpdatedEvent, session.Session{ID: "a", Title: "Alpha", UpdatedAt: 3, Archived: true})
	apply(pubsub.DeletedEvent, session.Session{ID: "c"})
	require.Equal(t, []string{"b"}, rows(), "archived and deleted sessions leave the Current tab")
}

func TestSessionPickerEventsKeepTheScroll(t *testing.T) {
	t.Parallel()

	sessions := testSessions(40)
	picker := newSessionMouseDialog(t, sessions, "s20")
	area := image.Rect(0, 0, 80, 30)
	picker.Draw(uv.NewScreenBuffer(80, 30), area)
	offset := picker.list.Offset()
	require.Positive(t, offset, "expected the picker to open scrolled down")

	renamed := sessions[25]
	renamed.Title = "Renamed elsewhere"
	picker.ApplySessionEvent(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: renamed})
	require.Equal(t, offset, picker.list.Offset(), "an update elsewhere must not scroll the list")
	require.Equal(t, "s20", picker.selectedSessionItem().ID())

	// Wheel the cursor out of view, then lose its session to another
	// client: the cursor falls through to the next session and shows it.
	picker.HandleMsg(common.CoalescedWheelMsg{Mouse: tea.Mouse{X: 10, Y: 10}, DeltaY: 15})
	picker.Draw(uv.NewScreenBuffer(80, 30), area)
	require.False(t, picker.list.SelectedItemInView())
	picker.ApplySessionEvent(pubsub.Event[session.Session]{Type: pubsub.DeletedEvent, Payload: sessions[20]})
	require.Equal(t, "s21", picker.selectedSessionItem().ID())
	require.True(t, picker.list.SelectedItemInView(), "losing the cursor's session shows where it landed")
}

func TestSessionPickerDeletingOpenSessionRestoresCursorAccent(t *testing.T) {
	t.Parallel()

	picker := newSessionMouseDialog(t, []session.Session{
		{ID: "open", Title: "Open session", UpdatedAt: 2},
		{ID: "other", Title: "Other session", UpdatedAt: 1},
	}, "open")
	picker.ApplySessionEvent(pubsub.Event[session.Session]{
		Type:    pubsub.DeletedEvent,
		Payload: session.Session{ID: "open"},
	})

	screen := uv.NewScreenBuffer(80, 30)
	picker.Draw(screen, screen.Bounds())
	lines := strings.Split(ansi.Strip(screen.Render()), "\n")
	for y, line := range lines {
		if idx := strings.Index(line, "Other session"); idx >= 0 {
			bg := color.RGBAModel.Convert(screen.CellAt(ansi.StringWidth(line[:idx]), y).Style.Bg)
			accent := color.RGBAModel.Convert(picker.com.Styles.Dialog.SelectedItem.GetBackground())
			require.Equal(t, accent, bg, "without an open session the cursor must take the accent")
			return
		}
	}
	t.Fatal("remaining session not rendered")
}

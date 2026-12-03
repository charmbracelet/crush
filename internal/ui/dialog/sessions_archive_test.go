package dialog

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func runSessionAction(t *testing.T, browser *Session, action Action) {
	t.Helper()
	command, ok := action.(ActionCmd)
	require.True(t, ok)
	queue := []tea.Cmd{command.Cmd}
	for steps := 0; len(queue) > 0; steps++ {
		require.Less(t, steps, 16)
		cmd := queue[0]
		queue = queue[1:]
		require.NotNil(t, cmd)
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case pubsub.Event[session.Session]:
			// The UI hands session events to the open picker.
			browser.ApplySessionEvent(msg)
		default:
			if next, ok := browser.HandleMsg(msg).(ActionCmd); ok {
				queue = append(queue, next.Cmd)
			}
		}
	}
}

func TestSessionArchiveBrowser(t *testing.T) {
	t.Parallel()
	browser := newSessionMouseDialog(t, []session.Session{
		{ID: "current", Title: "Current conversation"},
		{ID: "old", Title: "Old conversation", Archived: true},
	}, "current")
	key := func(code rune, mod tea.KeyMod) tea.KeyPressMsg { return tea.KeyPressMsg(tea.Key{Code: code, Mod: mod}) }
	render := func() string {
		screen := uv.NewScreenBuffer(100, 28)
		browser.Draw(screen, screen.Bounds())
		return ansi.Strip(screen.Render())
	}
	// click clicks label where it is drawn on the first row containing row.
	click := func(label, row string) Action {
		t.Helper()
		for y, line := range strings.Split(render(), "\n") {
			if !strings.Contains(line, row) {
				continue
			}
			i := strings.Index(line, label)
			require.GreaterOrEqual(t, i, 0, "row lacks %q", label)
			return browser.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: ansi.StringWidth(line[:i]), Y: y, Button: tea.MouseLeft}))
		}
		require.FailNow(t, "no row", "%q", row)
		return nil
	}
	clickTab := func(label string) Action { return click(label, "Sessions") }
	require.Contains(t, render(), "Current conversation")
	require.Nil(t, clickTab("Current"), "clicking the open tab reloads nothing")
	load := clickTab("Archived")
	require.Nil(t, click("Current conversation", "Current conversation"), "rows ignore clicks while a tab loads")
	runSessionAction(t, browser, load)
	require.Contains(t, render(), "Old conversation")
	require.NotContains(t, render(), "Current conversation")
	selected, ok := browser.HandleMsg(key(tea.KeyEnter, 0)).(ActionSelectSession)
	require.True(t, ok)
	require.True(t, selected.Session.Archived, "opening must not restore")
	require.Equal(t, ActionRestoreSession{SessionID: "old"}, browser.HandleMsg(key('a', tea.ModAlt)),
		"the UI restores, so the sidebar can reveal the session")
	// The UI restores the session, and its event moves it off this tab.
	ws, ok := browser.com.Workspace.(*sessionMouseWorkspace)
	require.True(t, ok)
	restored, err := ws.SetSessionArchived(t.Context(), "old", false)
	require.NoError(t, err)
	browser.ApplySessionEvent(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: restored})
	require.NotContains(t, render(), "Old conversation")
	runSessionAction(t, browser, clickTab("Current"))
	require.Contains(t, render(), "Old conversation")
	runSessionAction(t, browser, browser.HandleMsg(key('a', tea.ModAlt)))
	require.NotContains(t, render(), "Current conversation")
	runSessionAction(t, browser, browser.HandleMsg(key(tea.KeyTab, tea.ModShift)))
	require.Contains(t, render(), "Current conversation")
}

func TestSessionHelpExpandsPerDialog(t *testing.T) {
	t.Parallel()
	sessions := []session.Session{
		{ID: "first", Title: "First conversation"},
		{ID: "second", Title: "Second conversation"},
	}
	browser := newSessionMouseDialog(t, sessions, "first")
	render := func(d *Session) string {
		screen := uv.NewScreenBuffer(100, 28)
		d.Draw(screen, screen.Bounds())
		return ansi.Strip(screen.Render())
	}
	toggle := tea.KeyPressMsg(tea.Key{Code: 'g', Mod: tea.ModCtrl})

	short := render(browser)
	require.Contains(t, short, "ctrl+g more")
	require.NotContains(t, short, "ctrl+r rename")

	require.Nil(t, browser.HandleMsg(toggle))
	full := render(browser)
	for _, hint := range []string{"ctrl+g less", "tab switch tab", "alt+a archive", "ctrl+r rename", "ctrl+x delete"} {
		require.Contains(t, full, hint)
	}
	// The taller help moves the list; clicks still land on the drawn rows.
	clicked := false
	for y, line := range strings.Split(full, "\n") {
		if x := strings.Index(line, "Second conversation"); x >= 0 {
			selected, ok := browser.HandleMsg(tea.MouseClickMsg(tea.Mouse{X: ansi.StringWidth(line[:x]), Y: y, Button: tea.MouseLeft})).(ActionSelectSession)
			require.True(t, ok)
			require.Equal(t, "second", selected.Session.ID)
			clicked = true
		}
	}
	require.True(t, clicked, "no drawn row to click")
	require.Contains(t, render(newSessionMouseDialog(t, sessions, "first")), "ctrl+g more", "another picker opens collapsed")

	require.Nil(t, browser.HandleMsg(toggle))
	require.NotContains(t, render(browser), "ctrl+r rename")
}

func TestSessionTabLoadCompletesUnderAnotherDialog(t *testing.T) {
	t.Parallel()
	browser := newSessionMouseDialog(t, []session.Session{
		{ID: "current", Title: "Current conversation"},
		{ID: "old", Title: "Old conversation", Archived: true},
	}, "current")
	overlay := NewOverlay(browser)

	action, ok := overlay.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyTab})).(ActionCmd)
	require.True(t, ok)

	// Another modal opens on top while the tab fetch is in flight.
	overlay.OpenDialog(NewQuit(browser.com, 0))
	overlay.Update(action.Cmd())
	overlay.CloseFrontDialog()

	selected, ok := overlay.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter})).(ActionSelectSession)
	require.True(t, ok, "sessions dialog must not stay stuck pending after an overlay closes")
	require.Equal(t, "old", selected.Session.ID)
}

func TestSessionArchivedOnlyView(t *testing.T) {
	t.Parallel()
	browser := newSessionMouseDialog(t, nil, "")
	browser = NewSessionsLoading(browser.com, "", true)
	browser.Load([]session.Session{{ID: "old", Title: "Old conversation", Archived: true}}, "")
	browser.ShowOnlyArchived()
	screen := uv.NewScreenBuffer(100, 28)
	browser.Draw(screen, screen.Bounds())
	view := ansi.Strip(screen.Render())
	require.Contains(t, view, "Archived sessions")
	require.Contains(t, view, "Old conversation")
	require.NotContains(t, view, "Current", "the sidebar lists current sessions, so the view has no tabs")
	require.Nil(t, browser.HandleMsg(tea.KeyPressMsg(tea.Key{Code: tea.KeyTab})), "tab does not switch to current sessions")
	require.Nil(t, browser.HandleMsg(tea.KeyPressMsg(tea.Key{Code: 'g', Mod: tea.ModCtrl})))
	browser.Draw(screen, screen.Bounds())
	view = ansi.Strip(screen.Render())
	require.Contains(t, view, "alt+a restore")
	require.NotContains(t, view, "tab switch", "full help offers no tab to switch to")
}

// A tab opened while the first list loads wins over that list arriving late.
func TestSessionTabLoadWinsOverFirstList(t *testing.T) {
	t.Parallel()
	browser := newSessionMouseDialog(t, []session.Session{
		{ID: "current", Title: "Current conversation"},
		{ID: "old", Title: "Old conversation", Archived: true},
	}, "current")
	browser = NewSessionsLoading(browser.com, "current", false)
	runSessionAction(t, browser, browser.HandleMsg(tea.KeyPressMsg(tea.Key{Code: tea.KeyTab})))
	browser.Load([]session.Session{{ID: "current", Title: "Current conversation"}}, "current")

	screen := uv.NewScreenBuffer(100, 28)
	browser.Draw(screen, screen.Bounds())
	view := ansi.Strip(screen.Render())
	require.Contains(t, view, "Old conversation")
	require.NotContains(t, view, "Current conversation")
}

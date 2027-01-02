package model

import (
	"context"
	"maps"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
)

// sessionActivityInterval is how often the open sessions dialog checks what
// its sessions are doing.
const sessionActivityInterval = time.Second

// sessionMarks adds what only this UI knows to list. The session on screen
// shows for itself that it waits for the user.
func (m *UI) sessionMarks(list workspace.SessionList) dialog.SessionMarks {
	needsYou := slices.Concat(m.sessionsNeedingYou(), list.NeedUser)
	return dialog.SessionMarks{
		NeedsYou: slices.DeleteFunc(needsYou, m.views),
		Running:  slices.Concat(list.Running, m.bang.busySessions()),
		Finished: slices.Collect(maps.Keys(m.finishedSessions)),
	}
}

// watchSessionActivity checks the sessions in picker again in a while. The
// answer starts the next wait, until picker closes.
func (m *UI) watchSessionActivity(picker *dialog.Session) tea.Cmd {
	ws := m.com.Workspace
	return tea.Tick(sessionActivityInterval, func(time.Time) tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		list, err := ws.ListSessionActivity(ctx)
		return sessionActivityMsg{picker: picker, list: list, err: err}
	})
}

// noteFinished remembers a run or shell command that ended, other than by
// the user's hand, while its session was off screen.
func (m *UI) noteFinished(sessionID string, cancelled bool) {
	if cancelled || sessionID == "" || sessionID == m.currentSessionID() {
		return
	}
	if m.finishedSessions == nil {
		m.finishedSessions = make(map[string]bool)
	}
	m.finishedSessions[sessionID] = true
}

// forgetFinished drops those of ids that are not listed: subagents' runs end
// too, and nobody can open those. ids were known before the list was read, so
// a session newer than the list keeps its dot.
func (m *UI) forgetFinished(ids []string, listed []session.Session) {
	for _, id := range ids {
		if !slices.ContainsFunc(listed, func(s session.Session) bool { return s.ID == id }) {
			delete(m.finishedSessions, id)
		}
	}
}

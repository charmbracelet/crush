package dialog

import (
	"context"
	"errors"
	"image"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// ArchivedSessionsID opens the same browser on its Archived tab.
const ArchivedSessionsID = "archived_sessions"

type sessionsLoadedMsg struct {
	owner    *Session
	archived bool
	sessions []session.Session
	err      error
}

func (s *Session) loadTab(archived bool) Action {
	s.pending = true
	return ActionCmd{func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return s.fetchTab(ctx, archived)
	}}
}

// setArchived archives or restores one session. The resulting session event
// moves it between the tabs, without reloading either.
func (s *Session) setArchived(id string, archived bool) Action {
	workspace := s.com.Workspace
	return ActionCmd{func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		saved, err := workspace.SetSessionArchived(ctx, id, archived)
		if errors.Is(err, session.ErrSessionActive) {
			return util.NewWarnMsg("Session is active; nothing was archived")
		}
		if err != nil {
			return util.NewErrorMsg(err)
		}
		return pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: saved}
	}}
}

func (s *Session) fetchTab(ctx context.Context, archived bool) sessionsLoadedMsg {
	load := s.com.Workspace.ListSessions
	if archived {
		load = s.com.Workspace.ListArchivedSessions
	}
	sessions, err := load(ctx)
	return sessionsLoadedMsg{owner: s, archived: archived, sessions: sessions, err: err}
}

func (s *Session) applySessionsLoaded(msg sessionsLoadedMsg) Action {
	if msg.owner != s {
		return nil
	}
	s.pending = false
	if msg.err != nil {
		return ActionCmd{util.ReportError(msg.err)}
	}
	s.loading = false
	s.archived = msg.archived
	s.sessions = msg.sessions
	s.input.SetValue("")
	s.list.SetFilter("")
	s.list.SetItems(s.sessionItems()...)
	s.list.SetSelected(0)
	s.list.ScrollToTop()
	s.scrolled = false
	s.mouse.bounds = image.Rectangle{}
	s.infoValid = false
	return nil
}

func (s *Session) tabsView() string {
	t := s.com.Styles
	current, archived := t.Radio.On, t.Radio.Off
	if s.archived {
		current, archived = archived, current
	}
	return current.Padding(0, 1).Render() + t.Radio.Label.Render("Current") + " " +
		archived.Padding(0, 1).Render() + t.Radio.Label.Render("Archived")
}

// clickTab opens the tab under a click at column x on the title's tabs,
// which [listMouse.place] measured as the title info.
func (s *Session) clickTab(x int) Action {
	t := s.com.Styles
	currentWidth := lipgloss.Width(t.Radio.On.Padding(0, 1).Render() + t.Radio.Label.Render("Current"))
	offset := x - s.mouse.radios.Min.X
	// The column between the tabs belongs to neither.
	if offset == currentWidth {
		return nil
	}
	archived := offset > currentWidth
	if archived == s.archived {
		return nil
	}
	return s.loadTab(archived)
}

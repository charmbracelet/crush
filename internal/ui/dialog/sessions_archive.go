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

func (s *Session) loadTab(archived bool, changeID string) Action {
	s.pending = true
	workspace := s.com.Workspace
	return ActionCmd{func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if changeID != "" {
			saved, err := workspace.SetSessionArchived(ctx, changeID, !archived)
			if err != nil {
				return sessionsLoadedMsg{owner: s, err: err}
			}
			loaded := s.fetchTab(ctx, archived)
			// Deliver the state change even if the dialog was closed meanwhile.
			return tea.Batch(
				func() tea.Msg { return pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: saved} },
				func() tea.Msg { return loaded },
			)()
		}
		return s.fetchTab(ctx, archived)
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
		if errors.Is(msg.err, session.ErrSessionActive) {
			return ActionCmd{util.ReportWarn("Session is active; nothing was archived")}
		}
		return ActionCmd{util.ReportError(msg.err)}
	}
	s.archived = msg.archived
	s.sessions = msg.sessions
	s.input.SetValue("")
	s.list.SetFilter("")
	s.list.SetItems(s.sessionItems(sessionsModeNormal)...)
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
	return s.loadTab(archived, "")
}

package model

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
)

type sessionsOpenedMsg struct {
	sessions []session.Session
	selected string
	archived bool
}

func (m *UI) openSessionBrowser(archived bool) tea.Cmd {
	selected := m.currentSessionID()
	workspace := m.com.Workspace
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		load := workspace.ListSessions
		if archived {
			load = workspace.ListArchivedSessions
		}
		sessions, err := load(ctx)
		if err != nil {
			return util.NewErrorMsg(err)
		}
		return sessionsOpenedMsg{sessions: sessions, selected: selected, archived: archived}
	}
}

func (m *UI) restoreSession(id string) tea.Cmd {
	workspace := m.com.Workspace
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		saved, err := workspace.SetSessionArchived(ctx, id, false)
		if err != nil {
			return util.NewErrorMsg(err)
		}
		return pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: saved}
	}
}

func (m *UI) archiveIdleSessions(action dialog.ActionArchiveIdle) tea.Cmd {
	workspace := m.com.Workspace
	selected := m.currentSessionID()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		count, err := workspace.ArchiveIdleSessions(ctx, action.Before)
		noun := "sessions"
		if count == 1 {
			noun = "session"
		}
		result := util.NewInfoMsg(fmt.Sprintf("Archived %d %s whose last activity was more than %s ago.", count, noun, action.Age))
		if err != nil {
			result = util.NewErrorMsg(fmt.Errorf("archiving incomplete (%d confirmed archived): %w", count, err))
		}
		var commands []tea.Cmd
		commands = append(commands, util.CmdHandler(result))
		if selected != "" {
			if saved, readErr := workspace.GetSession(ctx, selected); readErr == nil {
				commands = append(commands, util.CmdHandler(pubsub.Event[session.Session]{Type: pubsub.UpdatedEvent, Payload: saved}))
			}
		}
		return tea.Batch(commands...)()
	}
}

package model

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/workspace"
)

type sessionSidebarActivity struct {
	snapshot       map[string]session.Activity
	generation     uint64
	dirty          bool
	loading        bool
	pollScheduled  bool
	frameScheduled bool
}

type sessionActivityLoadedMsg struct {
	generation uint64
	snapshot   map[string]session.Activity
	err        error
}

type (
	sessionActivityPollMsg struct{}
	sessionShimmerMsg      time.Time
)

// Observe activity for every session, not just the conversation in view.
// Stream chunks do not trigger HTTP requests; lifecycle edges do.
func (m *UI) observeSessionActivity(msg tea.Msg) {
	switch msg := msg.(type) {
	case pubsub.Event[message.Message]:
		if msg.Type != pubsub.DeletedEvent && msg.Payload.Role == message.Assistant &&
			!msg.Payload.IsSummaryMessage && msg.Payload.Content().Text != "" {
			m.markSessionUnread(msg.Payload.SessionID)
		}
		if msg.Type != pubsub.CreatedEvent {
			return
		}
	case pubsub.Event[notify.RunComplete]:
		if msg.Payload.Text != "" && !msg.Payload.Cancelled && msg.Payload.Error == "" {
			m.markSessionUnread(msg.Payload.SessionID)
		}
	case pubsub.Event[session.Session]:
		if msg.Type == pubsub.DeletedEvent {
			delete(m.sessions.unread, msg.Payload.ID)
		}
		return
	case pubsub.Event[notify.Notification],
		pubsub.Event[permission.PermissionRequest], pubsub.Event[permission.PermissionNotification],
		pubsub.Event[question.Request], pubsub.Event[question.Notification], agentRunSubmittedMsg:
	case workspace.ConnectionEvent:
		if msg.State == workspace.ConnectionDegraded {
			m.sessions.activity.snapshot = nil
			m.applySidebarActivity()
		}
	default:
		return
	}
	m.sessions.activity.generation++
	m.sessions.activity.dirty = true
}

// Read state belongs to this client, not the workspace. Opening a conversation
// acknowledges its replies; moving the sidebar cursor does not.
func (m *UI) markSessionUnread(id string) {
	if id == "" || m.sessions.unread[id] ||
		(id == m.currentSessionID() && (!m.caps.ReportFocusEvents || m.notifyWindowFocused)) {
		return
	}
	if m.sessions.loaded && id != m.currentSessionID() &&
		!slices.ContainsFunc(m.sessions.sessions, func(s session.Session) bool { return s.ID == id }) {
		return
	}
	if m.sessions.unread == nil {
		m.sessions.unread = make(map[string]bool)
	}
	m.sessions.unread[id] = true
}

func (m *UI) pollSessionActivity() tea.Cmd {
	if m.sessions.activity.pollScheduled {
		return nil
	}
	m.sessions.activity.pollScheduled = true
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return sessionActivityPollMsg{} })
}

// sessionActivityVisible reports whether a list that shows session status,
// the sidebar or the sessions picker, is on screen.
func (m *UI) sessionActivityVisible() bool {
	return !m.layout.sessions.Empty() || m.dialog != nil && m.dialog.ContainsDialog(dialog.SessionsID)
}

// fetchSessionActivity lists session activity while a list shows it, and
// otherwise leaves it dirty, so polling stops until a list shows again.
func (m *UI) fetchSessionActivity() tea.Cmd {
	if m.sessions.activity.loading || m.com.Workspace == nil {
		return nil
	}
	if !m.sessionActivityVisible() {
		m.sessions.activity.dirty = true
		return nil
	}
	m.sessions.activity.loading = true
	m.sessions.activity.dirty = false
	generation, ws := m.sessions.activity.generation, m.com.Workspace
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		snapshot, err := ws.ListSessionActivity(ctx)
		return sessionActivityLoadedMsg{generation: generation, snapshot: snapshot, err: err}
	}
}

func (m *UI) applySessionActivity(msg sessionActivityLoadedMsg) tea.Cmd {
	m.sessions.activity.loading = false
	if msg.generation != m.sessions.activity.generation {
		return m.fetchSessionActivity()
	}
	m.sessions.activity.snapshot = msg.snapshot
	if msg.err != nil {
		// Missing or unreachable state is unknown, never a successful idle.
		m.sessions.activity.snapshot = nil
	}
	m.applySidebarActivity()
	return tea.Batch(m.pollSessionActivity(), m.tickSessionShimmer(time.Now()))
}

func (m *UI) applySidebarActivity() {
	if m.dialog != nil {
		if picker, ok := m.dialog.Dialog(dialog.SessionsID).(*dialog.Session); ok {
			picker.SetSessionStatus(m.sessions.activity.snapshot, m.sessions.unread)
		}
	}
	if m.sessions.list == nil {
		return
	}
	for _, entry := range m.sessions.list.Items() {
		if item, ok := entry.(*sidebarSessionItem); ok {
			item.setActivity(m.sessions.activity.snapshot[item.session.ID])
		}
	}
	m.invalidateFrames()
}

func (s *sidebarSessionItem) setActivity(activity session.Activity) {
	state := activity.State
	if s.activity != state || !s.startedAt.Equal(activity.StartedAt) {
		s.activity = state
		s.startedAt = activity.StartedAt
		s.frameTime = time.Now()
		s.Bump()
	}
}

func (m *UI) tickSessionShimmer(now time.Time) tea.Cmd {
	if m.sessions.activity.frameScheduled || !m.advanceSessionShimmer(now) {
		return nil
	}
	m.sessions.activity.frameScheduled = true
	return tea.Tick(60*time.Millisecond, func(now time.Time) tea.Msg { return sessionShimmerMsg(now) })
}

// Visit only visible rows of the sidebar and the picker. Filtering and list
// rebuilds retain the server's start time, so neither operation restarts or
// synchronizes the shimmer.
func (m *UI) advanceSessionShimmer(now time.Time) bool {
	working := false
	if picker, ok := m.dialog.Dialog(dialog.SessionsID).(*dialog.Session); ok {
		working = picker.AdvanceShimmer(now)
	}
	if !m.layout.sessions.Empty() && m.sessions.list != nil {
		first, _ := m.sessions.list.ScrollPosition()
		last := min(m.sessions.list.Len(), first+max(0, m.sessionListArea().Dy()))
		for i := first; i < last; i++ {
			if item, ok := m.sessions.list.ItemAt(i).(*sidebarSessionItem); ok && item.advance(now) {
				working = true
			}
		}
	}
	if working {
		m.invalidateFrames()
	}
	return working
}

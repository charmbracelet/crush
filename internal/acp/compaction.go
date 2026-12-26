package acp

import (
	"cmp"
	"fmt"

	acp "github.com/coder/acp-go-sdk"

	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
)

// compactionEnded marks a compaction the client was told the end of, as
// Crush may still write its summary message after.
const compactionEnded = -1

// compactionLocked tells a client that shows compactions how one of the
// session's goes: Crush writes its summary as a message. A replay tells
// it of each past compaction at once.
func (s *session) compactionLocked(m message.Message, replay bool) {
	if !s.compacts {
		return
	}
	id := acp.CompactionId(m.ID)
	summary := m.Content().Text
	if replay {
		if m.IsFinished() {
			s.sendLocked(acp.SessionUpdate{CompactionUpdate: compactionUpdate(m)})
		}
		return
	}
	sent, known := s.compactions[m.ID]
	if sent == compactionEnded {
		return
	}
	if !known {
		if m.IsFinished() && sent == 0 && len(summary) > 0 {
			// The client never saw it start: it ended before Crush heard.
			s.compactions[m.ID] = compactionEnded
			s.sendLocked(acp.SessionUpdate{CompactionUpdate: compactionUpdate(m)})
			return
		}
		s.sendLocked(acp.SessionUpdate{CompactionUpdate: &acp.SessionCompactionUpdate{
			CompactionId: id,
			Status:       acp.CompactionStatusInProgress,
		}})
	}
	if len(summary) > sent {
		s.sendLocked(acp.SessionUpdate{CompactionSummaryChunk: &acp.SessionUpdateCompactionSummaryChunk{
			CompactionId: id,
			Content:      acp.TextBlock(summary[sent:]),
		}})
		sent = len(summary)
	}
	s.compactions[m.ID] = sent
	if m.IsFinished() {
		s.compactions[m.ID] = compactionEnded
		s.sendLocked(acp.SessionUpdate{CompactionUpdate: &acp.SessionCompactionUpdate{
			CompactionId: id,
			Status:       compactionStatus(m),
			Error:        compactionError(m),
		}})
	}
}

// compactionGoneLocked ends a compaction whose summary was deleted, which
// is what cancelling one does.
func (s *session) compactionGoneLocked(messageID string) {
	if sent, ok := s.compactions[messageID]; !ok || sent == compactionEnded {
		return
	}
	s.compactions[messageID] = compactionEnded
	s.sendLocked(acp.SessionUpdate{CompactionUpdate: &acp.SessionCompactionUpdate{
		CompactionId: acp.CompactionId(messageID),
		Status:       acp.CompactionStatusCancelled,
	}})
}

// compactionUpdate is the whole of a compaction that has ended.
func compactionUpdate(m message.Message) *acp.SessionCompactionUpdate {
	return &acp.SessionCompactionUpdate{
		CompactionId: acp.CompactionId(m.ID),
		Status:       compactionStatus(m),
		Error:        compactionError(m),
		Summary:      acp.PatchSet([]acp.ContentBlock{acp.TextBlock(m.Content().Text)}),
	}
}

func compactionStatus(m message.Message) acp.CompactionStatus {
	if m.FinishReason() == message.FinishReasonError {
		return acp.CompactionStatusFailed
	}
	return acp.CompactionStatusCompleted
}

func compactionError(m message.Message) acp.Patch[string] {
	if m.FinishReason() != message.FinishReasonError {
		return acp.Patch[string]{}
	}
	f := m.FinishPart()
	return acp.PatchSet(cmp.Or(f.Details, f.Message, "the compaction failed"))
}

// notice tells the clients that show notices what Crush tells the user
// outside the thread: that a failed request is tried again, that a provider
// needs signing in to again, or how refreshing an AWS SSO sign-in goes.
func (a *agent) notice(w *workspace, n notify.Notification) {
	var title, description string
	severity := acp.NoticeSeverityInfo
	switch n.Type {
	case notify.TypeRetrying:
		severity = acp.NoticeSeverityWarning
		title = n.Progress
	case notify.TypeReAuthenticate:
		severity = acp.NoticeSeverityWarning
		title = fmt.Sprintf("Sign in to %s again", n.ProviderID)
		description = fmt.Sprintf("Crush can no longer use your sign-in to %s. Sign in again with `crush login %s`.", n.ProviderID, n.ProviderID)
	case notify.TypeAWSSSOAuth:
		title = "Refreshing your AWS SSO sign-in"
		description = n.AWSSOCommand
		if n.AWSSOURL != "" {
			description = "Confirm the sign-in at " + n.AWSSOURL
		}
	case notify.TypeAWSSSOAuthResult:
		title = "Refreshed your AWS SSO sign-in"
		if n.Message != "" {
			severity = acp.NoticeSeverityError
			title, description = "Failed to refresh your AWS SSO sign-in", n.Message
		}
	default:
		return
	}
	u := &acp.SessionUpdateNotice{Severity: severity, Title: title}
	if description != "" {
		u.Description = &description
	}
	for _, s := range a.sessionsOf(w) {
		if n.SessionID == "" || n.SessionID == s.id {
			s.notice(u)
		}
	}
}

// maxEarlyNotices bounds what plugins say before there is a session.
const maxEarlyNotices = 20

// pluginNotice is [agent.notice] for what the Lua plugins tell the user. They
// start with the project, so its first session gets what came before it.
func (a *agent) pluginNotice(w *workspace, n lua.Notify) {
	if n.Text == "" {
		return // A notice has to have a title.
	}
	u := &acp.SessionUpdateNotice{Severity: acp.NoticeSeverityInfo, Title: n.Text}
	switch n.Level {
	case lua.LevelWarn:
		u.Severity = acp.NoticeSeverityWarning
	case lua.LevelError:
		u.Severity = acp.NoticeSeverityError
	}
	a.mu.Lock()
	if w.early != nil {
		if len(w.early) < maxEarlyNotices {
			w.early = append(w.early, u)
		}
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	for _, s := range a.sessionsOf(w) {
		s.notice(u)
	}
}

// notice shows a notice in the session if the client shows any.
func (s *session) notice(u *acp.SessionUpdateNotice) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.notices {
		s.sendLocked(acp.SessionUpdate{Notice: u})
	}
}

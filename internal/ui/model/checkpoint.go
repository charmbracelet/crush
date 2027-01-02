package model

import (
	"context"
	"fmt"
	"log/slog"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
)

// compactSuggestionMsg carries proposed instructions, if any, to the dialog that was
// opened for them, which may be closed by now.
type compactSuggestionMsg struct {
	dialog *dialog.Arguments
	text   string
}

// openCompactDialog asks what a compaction should emphasize before running
// action, and fetches a suggestion for the answer. It offers a preview unless
// one is still waiting for the user's decision. The dialog is usable
// without one, so a failure is only logged.
func (m *UI) openCompactDialog(action dialog.ActionSummarize) tea.Cmd {
	d := dialog.NewCompactArguments(m.com, action, m.pendingPreview == nil)
	m.dialog.OpenDialog(d)
	if m.isAgentBusy() {
		// The compaction would be refused, so do not pay for a suggestion.
		return nil
	}
	return tea.Batch(d.AwaitSuggestion(), func() tea.Msg {
		text, err := m.com.Workspace.AgentSuggestCompactInstructions(context.Background(), action.SessionID)
		if err != nil {
			slog.Debug("No compact suggestion", "session_id", action.SessionID, "error", err)
		}
		return compactSuggestionMsg{dialog: d, text: text}
	})
}

// previewCheckpointMsg carries a checkpoint staged in sessionID back from the
// workspace so the model can hold it for the accept/discard commands, or why
// there is none.
type previewCheckpointMsg struct {
	sessionID string
	preview   compaction.Preview
	err       error
}

// previewCheckpoint has the workspace write a checkpoint of the session for
// the user to decide about.
func (m *UI) previewCheckpoint(sessionID, instructions string) tea.Msg {
	preview, err := m.com.Workspace.AgentSummarizePreview(context.Background(), sessionID, instructions)
	return previewCheckpointMsg{sessionID: sessionID, preview: preview, err: err}
}

// discardPreviewMsg clears sessionID's staged checkpoint once it has been
// accepted or thrown away, so the palette stops offering a decision that is
// already made.
type discardPreviewMsg struct{ sessionID string }

// showCheckpointPreview holds the staged checkpoint and asks about it in the
// foreground, where the question waits for an answer.
func (m *UI) showCheckpointPreview(msg previewCheckpointMsg) tea.Cmd {
	if msg.err != nil {
		if m.previewCanceled {
			// The compaction's own notice says so already.
			return nil
		}
		return util.ReportError(msg.err)
	}
	if msg.sessionID != m.currentSessionID() {
		return tea.Batch(
			m.dropCheckpoint(msg.sessionID, msg.preview.CheckpointID),
			util.ReportInfo("Checkpoint preview discarded because you left its session."),
		)
	}
	m.pendingPreview = &msg.preview
	var cmd tea.Cmd
	if m.pending.adopted && m.pending.sessionID == msg.sessionID {
		// The busy probe took the compaction for a turn. It is over, so do
		// not leave its spinner under the question until the next probe.
		cmd = m.endPendingTurn(msg.sessionID)
	}
	m.openCheckpointHandoff()
	m.markStagedCheckpoint()
	m.chat.ScrollToContent(msg.preview.CheckpointID)
	return tea.Batch(cmd, util.ReportInfo(fmt.Sprintf(
		"Checkpoint previewed: %d messages would be replaced, %d kept verbatim.",
		msg.preview.Replaced, msg.preview.Kept,
	)))
}

// markStagedCheckpoint makes the staged checkpoint's card say that it has not
// replaced anything yet. Reloading the feed after the decision clears it.
func (m *UI) markStagedCheckpoint() {
	if m.pendingPreview == nil {
		return
	}
	if item, ok := m.chat.MessageItem(m.pendingPreview.CheckpointID).(*chat.AssistantMessageItem); ok {
		item.SetStaged(true)
	}
}

// closeCheckpointPreview ends the decision and reloads the feed, which still
// shows the staged checkpoint as a row and may be scrolled past its end.
func (m *UI) closeCheckpointPreview(msg discardPreviewMsg) tea.Cmd {
	if msg.sessionID != m.currentSessionID() {
		return nil
	}
	m.pendingPreview = nil
	return m.loadSession(msg.sessionID)
}

// openCheckpointHandoff replaces the textarea with the inline prompt asking
// what to do with a previewed checkpoint. Dismissing it keeps the staged
// checkpoint, so the palette still offers keep and discard afterwards.
func (m *UI) openCheckpointHandoff() {
	if m.pendingPreview == nil || m.session == nil {
		return
	}
	// Captured at open time: acceptance has to use the counters computed when
	// this preview was written, so a later change to the staged preview cannot
	// make the adopted checkpoint disagree with the plan that produced it.
	preview := *m.pendingPreview
	inline := dialog.NewCheckpointHandoffInline(m.com)
	inline.OnKeep = func() tea.Cmd { return m.acceptCheckpoint(preview) }
	inline.OnDiscard = func() tea.Cmd { return m.discardCheckpoint(preview.CheckpointID) }
	inline.OnRedo = func(comments string) tea.Cmd { return m.redoCheckpoint(preview.CheckpointID, comments) }
	m.holdShownQuestion()
	m.activeInline = inline
	m.textarea.Blur()
	m.focus = uiFocusEditor
	m.activeInline.SetFocused(true)
	if m.status != nil {
		m.updateLayoutAndSize()
	}
}

// acceptCheckpoint adopts the staged checkpoint named by preview.
func (m *UI) acceptCheckpoint(preview compaction.Preview) tea.Cmd {
	if m.session == nil {
		return nil
	}
	sessionID := m.session.ID
	return m.afterStop(func() tea.Msg {
		if err := m.com.Workspace.AgentConfirmSummarize(context.Background(), sessionID, preview); err != nil {
			return util.NewErrorMsg(err)
		}
		return discardPreviewMsg{sessionID: sessionID}
	})
}

// abandonPendingPreview drops any staged checkpoint preview that the user left
// unanswered when leaving the session.
func (m *UI) abandonPendingPreview() tea.Cmd {
	if m.pendingPreview == nil {
		return nil
	}
	checkpointID := m.pendingPreview.CheckpointID
	m.pendingPreview = nil
	if _, ok := m.activeInline.(*dialog.CheckpointHandoffInline); ok {
		m.activeInline = nil
		m.textarea.Focus()
	}
	if m.session == nil || checkpointID == "" {
		return nil
	}
	return m.dropCheckpoint(m.session.ID, checkpointID)
}

// dropCheckpoint discards a staged checkpoint nobody will answer for.
func (m *UI) dropCheckpoint(sessionID, checkpointID string) tea.Cmd {
	return func() tea.Msg {
		_ = m.com.Workspace.AgentDiscardSummarize(context.Background(), sessionID, checkpointID)
		return nil
	}
}

// discardCheckpoint throws the staged checkpoint away and changes nothing.
func (m *UI) discardCheckpoint(checkpointID string) tea.Cmd {
	if m.session == nil {
		return nil
	}
	sessionID := m.session.ID
	return func() tea.Msg {
		if err := m.com.Workspace.AgentDiscardSummarize(context.Background(), sessionID, checkpointID); err != nil {
			return util.NewErrorMsg(err)
		}
		return discardPreviewMsg{sessionID: sessionID}
	}
}

// redoCheckpoint discards the staged checkpoint and writes another with the
// user's notes as the emphasis. The old one has to go first: previews are rows
// in the transcript, so answering twice without discarding would leave the
// session holding checkpoints nobody asked for, each rendering as a summary.
func (m *UI) redoCheckpoint(checkpointID, comments string) tea.Cmd {
	if m.session == nil {
		return nil
	}
	sessionID := m.session.ID
	m.pendingPreview = nil
	m.previewCanceled = false
	return m.afterStop(func() tea.Msg {
		if err := m.com.Workspace.AgentDiscardSummarize(context.Background(), sessionID, checkpointID); err != nil {
			return util.NewErrorMsg(err)
		}
		return m.previewCheckpoint(sessionID, comments)
	})
}

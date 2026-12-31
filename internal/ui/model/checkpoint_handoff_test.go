package model

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/dialog"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

// The preview methods the checkpoint handoff drives. Each records what it was
// called with, because the point of these tests is which workspace call each
// answer produces - not what the prompt looks like, which the dialog package
// covers.

func (w *testWorkspace) AgentSummarizePreview(_ context.Context, _, instructions string) (compaction.Preview, error) {
	w.previewCalls = append(w.previewCalls, instructions)
	return compaction.Preview{
		CheckpointID: "staged-" + instructions,
		Replaced:     10,
		Kept:         3,
	}, nil
}

func (w *testWorkspace) AgentConfirmSummarize(_ context.Context, _ string, preview compaction.Preview) error {
	w.confirmCalls = append(w.confirmCalls, preview.CheckpointID)
	return nil
}

func (w *testWorkspace) AgentDiscardSummarize(_ context.Context, sessionID, checkpointID string) error {
	w.discardSessions = append(w.discardSessions, sessionID)
	w.discardCalls = append(w.discardCalls, checkpointID)
	return nil
}

func newPreviewUI(t *testing.T) (*UI, *testWorkspace, compaction.Preview) {
	t.Helper()

	u, ws := newPlanUI(t, "sess-1")
	preview := compaction.Preview{CheckpointID: "staged-1", Replaced: 120, Kept: 24}
	u.pendingPreview = &preview
	u.state = uiChat
	u.focus = uiFocusEditor
	return u, ws, preview
}

// TestPreviewOpensTheHandoff: a staged checkpoint must ask, not announce. This
// is the wiring that replaced the expiring banner.
func TestPreviewOpensTheHandoff(t *testing.T) {
	t.Parallel()

	u, _, preview := newPreviewUI(t)

	u.openCheckpointHandoff()

	inline, ok := u.activeInline.(*dialog.CheckpointHandoffInline)
	require.True(t, ok, "a previewed checkpoint opens the handoff prompt")
	require.NotNil(t, inline)
	require.Equal(t, uiFocusEditor, u.focus)
	require.False(t, u.textarea.Focused(), "the editor yields to the question")
	require.NotNil(t, u.pendingPreview, "dismissing keeps the decision pending")
	require.Equal(t, preview.CheckpointID, u.pendingPreview.CheckpointID)
}

// TestHandoffWithoutAPreviewOpensNothing: the prompt only makes sense about a
// staged checkpoint. An empty call must not park the editor with no question to
// answer.
func TestHandoffWithoutAPreviewOpensNothing(t *testing.T) {
	t.Parallel()

	u, _ := newPlanUI(t, "sess-1")
	u.state = uiChat
	u.focus = uiFocusEditor
	u.textarea.Focus()

	u.openCheckpointHandoff()

	require.Nil(t, u.activeInline, "no question without a staged checkpoint")
	require.True(t, u.textarea.Focused(), "the editor keeps the textarea")
}

// TestHandoffKeepConfirmsTheStagedCheckpoint.
func TestHandoffKeepConfirmsTheStagedCheckpoint(t *testing.T) {
	t.Parallel()

	u, ws, preview := newPreviewUI(t)
	u.openCheckpointHandoff()
	inline := u.activeInline.(*dialog.CheckpointHandoffInline)

	done, cmd := inline.HandleKey(tea.KeyPressMsg{Code: 'k', Text: "k"})
	require.True(t, done)
	require.NotNil(t, cmd)
	cmd()

	require.Equal(t, []string{preview.CheckpointID}, ws.confirmCalls)
	require.Empty(t, ws.discardCalls)
}

// TestHandoffDiscardDropsTheStagedCheckpoint.
func TestHandoffDiscardDropsTheStagedCheckpoint(t *testing.T) {
	t.Parallel()

	u, ws, preview := newPreviewUI(t)
	u.openCheckpointHandoff()
	inline := u.activeInline.(*dialog.CheckpointHandoffInline)

	_, cmd := inline.HandleKey(tea.KeyPressMsg{Code: 'd', Text: "d"})
	require.NotNil(t, cmd)
	cmd()

	require.Equal(t, []string{preview.CheckpointID}, ws.discardCalls)
	require.Empty(t, ws.confirmCalls)
}

// TestHandoffRedoDiscardsBeforeRegenerating is the part that prevents a real
// leak: previews are transcript rows, so a second pass has to clear the first
// or the session accumulates checkpoints nobody answered, each rendering as a
// summary.
func TestHandoffRedoDiscardsBeforeRegenerating(t *testing.T) {
	t.Parallel()

	u, ws, preview := newPreviewUI(t)
	u.openCheckpointHandoff()
	inline := u.activeInline.(*dialog.CheckpointHandoffInline)

	inline.HandleKey(tea.KeyPressMsg{Code: 'r', Text: "r"})
	for _, r := range "keep the rationale" {
		inline.HandleKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	done, cmd := inline.HandleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, done)
	require.NotNil(t, cmd)
	cmd()

	require.Equal(t, []string{preview.CheckpointID}, ws.discardCalls,
		"the staged checkpoint is dropped before another is written")
	require.Equal(t, []string{"keep the rationale"}, ws.previewCalls,
		"the notes become the next pass's emphasis")
	require.Nil(t, u.pendingPreview,
		"the old decision is cleared so it cannot be answered twice")
}

// TestPreviewMessageOpensTheHandoff drives the real event, since the previous
// versions of these tests passed while the trigger was never wired.
func TestPreviewMessageOpensTheHandoff(t *testing.T) {
	t.Parallel()

	u, _, preview := newPreviewUI(t)
	u.activeInline = nil

	u.Update(previewCheckpointMsg{sessionID: "sess-1", preview: preview})

	_, ok := u.activeInline.(*dialog.CheckpointHandoffInline)
	require.True(t, ok, "the previewed checkpoint asks in the foreground")
	require.NotNil(t, u.pendingPreview)
	require.Equal(t, preview.CheckpointID, u.pendingPreview.CheckpointID)
}

// TestCanceledPreviewAsksNothing: without a checkpoint there is nothing to
// decide, and the user who canceled it needs no error about that.
func TestCanceledPreviewAsksNothing(t *testing.T) {
	t.Parallel()

	for _, canceled := range []bool{false, true} {
		u, _, _ := newPreviewUI(t)
		u.pendingPreview = nil
		u.agentReady = true
		if canceled {
			u.cancelAgent()
			u.cancelAgent()
		}

		_, cmd := u.Update(previewCheckpointMsg{sessionID: "sess-1", err: errors.New("no preview")})
		require.Nil(t, u.pendingPreview)
		require.Nil(t, u.activeInline)
		reported := false
		for _, msg := range runCmdSync(cmd) {
			info, ok := msg.(util.InfoMsg)
			reported = reported || ok && info.Type == util.InfoTypeError
		}
		require.Equal(t, !canceled, reported)
	}
}

// TestDiscardMessageClosesTheDecision, so accepting or discarding removes the
// staged preview from the palette's keep and discard rows as well, and
// triggers a session reload to update the chat feed and scroll to bottom.
func TestDiscardMessageClosesTheDecision(t *testing.T) {
	t.Parallel()

	u, _, _ := newPreviewUI(t)
	_, cmd := u.Update(discardPreviewMsg{sessionID: "sess-1"})

	require.Nil(t, u.pendingPreview)
	require.NotNil(t, cmd, "must reload session to restore feed and bottom scroll")
}

// A checkpoint finished after its session was left must not be offered in
// the session now open; it is discarded where it was staged.
func TestPreviewFromAnotherSessionIsDiscarded(t *testing.T) {
	t.Parallel()

	u, ws, preview := newPreviewUI(t)
	u.pendingPreview = nil

	_, cmd := u.Update(previewCheckpointMsg{sessionID: "left", preview: preview})
	require.Nil(t, u.pendingPreview)
	require.Nil(t, u.activeInline)
	runCmdSync(cmd)
	require.Equal(t, []string{"left"}, ws.discardSessions)
}

// Every way of switching sessions drops the staged checkpoint, not just the
// sessions dialog, and an answer from the session left behind is ignored.
func TestSwitchingSessionsAbandonsThePreview(t *testing.T) {
	t.Parallel()

	u, ws, _ := newPreviewUI(t)
	u.openCheckpointHandoff()

	_, cmd := u.Update(loadSessionMsg{session: &session.Session{ID: "sess-2"}})
	require.Nil(t, u.pendingPreview)
	require.Nil(t, u.activeInline)
	runCmdSync(cmd)
	require.Equal(t, []string{"sess-1"}, ws.discardSessions)

	staged := &compaction.Preview{CheckpointID: "staged-2"}
	u.pendingPreview = staged
	u.Update(discardPreviewMsg{sessionID: "sess-1"})
	require.Same(t, staged, u.pendingPreview)
}

// TestPreviewStartsAtTheTopOfTheCheckpoint verifies a long checkpoint opens at
// its scissors line, below the thinking, without a leftover spinner, and that its card is marked as a
// preview until the feed is reloaded after the decision.
func TestPreviewStartsAtTheTopOfTheCheckpoint(t *testing.T) {
	t.Parallel()

	u, _, preview := newPreviewUI(t)
	u.pendingPreview = nil
	text := strings.Repeat("a line of the summary\n\n", 80) + compaction.Info{ReplacedMessages: 120}.Render()
	msgs := []message.Message{
		{ID: "u1", SessionID: "sess-1", Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "hello"}}},
		{
			ID: preview.CheckpointID, SessionID: "sess-1", Role: message.Assistant, IsSummaryMessage: true,
			Parts: []message.ContentPart{
				message.ReasoningContent{Thinking: "first\n\nthen", StartedAt: 1, FinishedAt: 2},
				message.TextContent{Text: text},
				message.Finish{Reason: message.FinishReasonEndTurn, Time: 1},
			},
		},
	}
	u.setSessionMessages(msgs)
	u.width, u.height = 100, 40
	u.updateLayoutAndSize()
	u.chat.ScrollToBottom()
	u.adoptRunningTurn("sess-1")
	u.syncPendingItem()
	require.NotNil(t, u.chat.MessageItem(chat.PendingAssistantID))

	u.Update(previewCheckpointMsg{sessionID: "sess-1", preview: preview})

	require.Nil(t, u.chat.MessageItem(chat.PendingAssistantID))
	idx, line := u.chat.ScrollPosition()
	require.Equal(t, preview.CheckpointID, u.chat.MessageItemAt(idx).ID())
	require.False(t, u.chat.Follow())
	card := func() string { return ansi.Strip(u.chat.MessageItem(preview.CheckpointID).Render(80)) }
	require.Contains(t, strings.Split(card(), "\n")[line], "- >8 -")
	require.Contains(t, card(), "Would replace 120 earlier messages")

	u.setSessionMessages(msgs)
	require.Contains(t, card(), "Would replace 120", "a reload keeps the open decision")
	u.pendingPreview = nil
	u.setSessionMessages(msgs)
	require.Contains(t, card(), "Replaced 120 earlier messages")
}

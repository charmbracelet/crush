package model

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// interruptedPill counts the work that was cut off when Crush last closed.
func interruptedPill(count int, short bool, t *styles.Styles, frame lipgloss.Style) string {
	if count == 0 {
		return ""
	}
	label := fmt.Sprintf("%d Interrupted", count)
	if short {
		label = strconv.Itoa(count)
	}
	return frame.Render(t.Pills.InterruptedIcon.String() + " " + t.Pills.QueueLabel.Render(label))
}

// interruptedList says what the next message does with each item. Names line
// up, and shorten before the outcomes do.
func interruptedList(items []message.InterruptedWork, planMode bool, t *styles.Styles, width int) string {
	const indent, gap = 2, 1
	icons, outcomes := make([]string, len(items)), make([]string, len(items))
	outcomeWidth, nameWidth := 0, 0
	for i, item := range items {
		icons[i], outcomes[i] = t.Pills.StoppedIcon.String(), "stopped"
		switch {
		case resumes(item, planMode):
			icons[i], outcomes[i] = t.Pills.ResumeIcon.String(), "will resume"
		case item.Resumable:
			outcomes[i] = "stopped (plan mode)"
		}
		outcomeWidth = max(outcomeWidth, lipgloss.Width(outcomes[i]))
		nameWidth = max(nameWidth, lipgloss.Width(chat.RenderWorkLabel(t, singleLine(item.Label), item.IsJob())))
	}
	nameWidth = min(nameWidth, maxTaskDisplayLength, max(1, width-indent-gap-outcomeWidth))
	lines := make([]string, len(items))
	for i, item := range items {
		name := ansi.Truncate(chat.RenderWorkLabel(t, singleLine(item.Label), item.IsJob()), nameWidth, "…")
		name = lipgloss.NewStyle().Width(nameWidth + gap).Render(name)
		lines[i] = ansi.Truncate(icons[i]+" "+name+t.Pills.HelpText.Render(outcomes[i]), max(0, width), "…")
	}
	return lipgloss.JoinVertical(lipgloss.Left, lines...)
}

// resumes reports whether the next message resumes item. Plan mode only
// resumes read-only subagents.
func resumes(item message.InterruptedWork, planMode bool) bool {
	return item.Resumable && (item.ReadOnly || !planMode)
}

// interruptedMsg is interrupted work read again after a prompt left it.
type interruptedMsg struct {
	sessionID string
	gen       uint64
	items     []message.InterruptedWork
	err       error
}

func (m *UI) fetchInterrupted(sessionID string) tea.Cmd {
	ws, gen := m.com.Workspace, m.recoveryGen
	return func() tea.Msg {
		items, err := ws.AgentInterrupted(context.Background(), sessionID)
		return interruptedMsg{sessionID: sessionID, gen: gen, items: items, err: err}
	}
}

// applyInterrupted shows what was read, unless a later prompt took the work.
func (m *UI) applyInterrupted(msg interruptedMsg) {
	if msg.err != nil {
		slog.Error("Failed to look for interrupted work", "session_id", msg.sessionID, "error", msg.err)
		return
	}
	if msg.gen == m.recoveryGen && msg.sessionID == m.currentSessionID() {
		m.showInterrupted(msg.items)
	}
}

// loadInterrupted shows the work of the session just opened, as picked up if
// a prompt sent before leaving it is still on its way.
func (m *UI) loadInterrupted(items []message.InterruptedWork) {
	m.showInterrupted(items)
	m.pending.expected = nil
	if m.pending.recovery != nil && m.pending.sessionID == m.currentSessionID() {
		m.beginRecovery()
	}
}

func (m *UI) setInterrupted(items []message.InterruptedWork) {
	if len(items) == 0 && len(m.interrupted) == 0 {
		return
	}
	m.interrupted = items
	m.updateLayoutAndSize()
}

// showInterrupted shows items as cut off, in the pills and the transcript.
func (m *UI) showInterrupted(items []message.InterruptedWork) {
	m.setInterrupted(items)
	for _, item := range items {
		if !item.IsJob() {
			m.markDispatchInterrupted(item.Label)
		}
	}
}

// beginRecovery shows what the pending prompt should do with the interrupted
// work, until the stored one says.
func (m *UI) beginRecovery() message.Recovery {
	recovery := message.Recovery{Items: slices.Clone(m.interrupted)}
	for i, item := range recovery.Items {
		recovery.Items[i].Resumable = resumes(item, m.mode == uiInputModePlan)
	}
	m.pending.expected = m.interrupted
	m.applyRecovery(recovery)
	return recovery
}

// applyRecovery updates the pills and dispatch items after a prompt.
func (m *UI) applyRecovery(recovery message.Recovery) {
	m.recoveryGen++
	m.setInterrupted(nil)
	for _, item := range recovery.Items {
		switch {
		case item.IsJob():
		case item.Resumable:
			m.markDispatchRunning(item.Label)
		default:
			m.markDispatchInterrupted(item.Label)
		}
	}
}

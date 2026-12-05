package model

import "github.com/charmbracelet/crush/internal/message"

// turnStepFinish pairs an assistant message with the finish record it
// contributed to the turn. Steps are kept in arrival order; the final step
// carries the footer's summary and the per-step table's last row.
type turnStepFinish struct {
	messageID string
	finish    message.Finish
}

// resetTurnSteps starts a new turn, dropping the previous prompt's steps.
func (m *UI) resetTurnSteps() {
	m.turnSteps = nil
}

// recordTurnStep keeps the finish record of an assistant step. Updates to the
// same message replace its record in place so streaming retries do not
// duplicate rows. Summaries and unfinished messages are ignored.
func (m *UI) recordTurnStep(msg *message.Message) {
	if msg == nil || msg.Role != message.Assistant || msg.IsSummaryMessage {
		return
	}
	finish := msg.FinishPart()
	if finish == nil {
		return
	}
	for i := range m.turnSteps {
		if m.turnSteps[i].messageID == msg.ID {
			m.turnSteps[i].finish = *finish
			return
		}
	}
	m.turnSteps = append(m.turnSteps, turnStepFinish{
		messageID: msg.ID,
		finish:    *finish,
	})
}

// turnStepFinishes returns a copy of the turn's finish records for rendering.
func (m *UI) turnStepFinishes() []message.Finish {
	if len(m.turnSteps) == 0 {
		return nil
	}
	finishes := make([]message.Finish, len(m.turnSteps))
	for i, step := range m.turnSteps {
		finishes[i] = step.finish
	}
	return finishes
}

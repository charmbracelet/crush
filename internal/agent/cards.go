package agent

import (
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/message"
)

// pendingNotes returns and forgets the session's notes, for the prompt about
// to run, together with what plugins want the model to know about the cards
// they added to msgs.
func (a *sessionAgent) pendingNotes(sessionID string, msgs []message.Message) []string {
	notes := a.takeNotes(sessionID)
	for _, note := range cardNotes(msgs) {
		if !slices.Contains(notes, note) {
			notes = append(notes, note)
		}
	}
	return notes
}

// cardNotes returns what the model is still to hear about the cards in msgs.
// Prompts are stored with the notes they were sent with, so what it has heard
// is in one of the messages after the card.
func cardNotes(msgs []message.Message) []string {
	var notes []string
	for i, msg := range slices.Backward(msgs) {
		card, _ := msg.Card()
		if card.Tell == "" {
			continue
		}
		if slices.ContainsFunc(msgs[i+1:], func(later message.Message) bool {
			// notesPrompt starts a line for each note.
			return strings.Contains(later.Content().Context, "\n"+card.Tell+"\n")
		}) {
			// The cards before this one went with the same prompt or an
			// earlier one.
			break
		}
		notes = append(notes, card.Tell)
	}
	slices.Reverse(notes)
	return notes
}

// setCardsAside returns msgs without the cards, for a checkpoint, which only
// replaces what the model has seen. What it is still to hear about them stays
// for the next prompt, since a card before the checkpoint is not read again.
func (a *sessionAgent) setCardsAside(sessionID string, msgs []message.Message) []message.Message {
	known, _ := a.notes.Get(sessionID)
	for _, note := range cardNotes(msgs) {
		if !slices.Contains(known, note) {
			a.AddNote(sessionID, note)
		}
	}
	return slices.DeleteFunc(msgs, func(msg message.Message) bool { return msg.Role == message.Plugin })
}

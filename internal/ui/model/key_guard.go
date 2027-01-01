package model

import (
	"slices"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/attachments"
)

const (
	// keyGuardQuiet is how long the user must not type before a guarded
	// prompt takes keys.
	keyGuardQuiet = 425 * time.Millisecond
	// keyGuardMax ends the guard even if the user, or a held key, goes on.
	keyGuardMax = 1500 * time.Millisecond
)

// keyGuard keeps what the user was typing out of a prompt that took the
// keyboard on its own, such as a permission request.
type keyGuard struct {
	now func() time.Time // Nil means time.Now.

	prompt  any // What is guarded, if anything.
	since   time.Time
	lastKey time.Time
	// forced guards a prompt even though the user opened it.
	forced bool
}

func (g *keyGuard) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

// moved tells the guard which prompts waited for keys before and after an
// update, the front one last. byUser reports that a key or click caused it.
func (g *keyGuard) moved(before, after []any, byUser bool) {
	forced := g.forced
	g.forced = false
	front := lastOf(after)
	if front == lastOf(before) {
		return
	}
	g.prompt = nil
	// Answering a prompt with a double enter must not answer the one beneath.
	uncovered := slices.Contains(before, front)
	if front != nil && (!byUser || uncovered || forced) {
		g.prompt, g.since = front, g.clock()
		g.lastKey = g.since
	}
}

// absorb reports whether to ignore a key for front, the prompt it would go to.
func (g *keyGuard) absorb(front any) bool {
	now := g.clock()
	if front != nil && front == g.prompt && now.Sub(g.since) < keyGuardMax && now.Sub(g.lastKey) < keyGuardQuiet {
		g.lastKey = now
		return true
	}
	g.prompt = nil
	return false
}

func lastOf(prompts []any) any {
	if len(prompts) == 0 {
		return nil
	}
	return prompts[len(prompts)-1]
}

// terminalPrompt is an open terminal and who types in it.
type terminalPrompt struct {
	terminal    *activeTerminalSession
	agentDriven bool
}

// prompts returns everything in place of the textarea that waits for keys, the
// one that gets them last.
func (m *UI) prompts() []any {
	var prompts []any
	if m.activeTerminal != nil && m.focus == uiFocusTerminal {
		prompts = append(prompts, terminalPrompt{m.activeTerminal, m.activeTerminal.agentDriven})
	}
	if m.activeInline != nil && m.focus == uiFocusEditor {
		prompts = append(prompts, m.activeInline)
	}
	for _, d := range m.dialog.Dialogs() {
		prompts = append(prompts, d)
	}
	return prompts
}

// absorbKey reports whether a key was meant for what was there before a prompt
// took the keyboard. Quitting always works, except that in a terminal the same
// key goes to its command.
func (m *UI) absorbKey(msg tea.KeyPressMsg) bool {
	if key.Matches(msg, m.keyMap.Quit) && !m.terminalHasKeyboard() {
		return false
	}
	return m.keyGuard.absorb(lastOf(m.prompts()))
}

// Update handles a message, and guards a prompt that it gave the keyboard to.
func (m *UI) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	before := m.prompts()
	model, cmd := m.update(msg)
	byUser := false
	switch msg.(type) {
	case tea.KeyPressMsg, tea.MouseClickMsg, tea.MouseReleaseMsg,
		attachments.PreviewMsg, attachmentImageMsg: // These follow right after one.
		byUser = true
	}
	m.keyGuard.moved(before, m.prompts(), byUser)
	return model, cmd
}

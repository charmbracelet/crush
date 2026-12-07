package model

import (
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/ui/completions"
	"github.com/charmbracelet/crush/internal/ui/dialog"
)

// slashActionMsg carries a command's action from the slash paths into the
// same [UI.applyAction] switch the dialogs use, so a slash command behaves
// exactly like its palette row. It exists because the action switch used to
// only run when a dialog was open: a raw [dialog.Action] emitted as a command
// with no dialog on the stack was silently dropped.
type slashActionMsg struct {
	action dialog.Action
}

// ParseSlashHead splits "/name rest" into (name, rest, true). ok is false
// unless the text starts with '/' at offset 0 and names something, so a
// leading space, a mid-prompt slash, or a bare "/" never parse as a command.
// The name ends at the first whitespace; rest drops only that separator and
// preserves everything after it.
func ParseSlashHead(text string) (name, rest string, ok bool) {
	if !strings.HasPrefix(text, "/") {
		return "", "", false
	}
	body := text[1:]
	if body == "" || unicode.IsSpace(rune(body[0])) {
		return "", "", false
	}
	i := strings.IndexFunc(body, unicode.IsSpace)
	if i < 0 {
		return body, "", true
	}
	return body[:i], strings.TrimLeftFunc(body[i:], unicode.IsSpace), true
}

// slashTriggerAtOffsetZero reports whether a raw prompt begins a slash
// command, so a leading space keeps the slash literal. Callers pass the value
// before trimming.
func slashTriggerAtOffsetZero(value string) bool {
	if !strings.HasPrefix(value, "/") {
		return false
	}
	return len(value) == 1 || !unicode.IsSpace(rune(value[1]))
}

// systemCommandParams mirrors the palette's live state so both surfaces build
// the same enabled command list.
func (m *UI) systemCommandParams() dialog.SystemCommandParams {
	var sessionID string
	if m.session != nil {
		sessionID = m.session.ID
	}
	return dialog.NewSystemCommandParams(
		m.com,
		sessionID,
		m.session != nil,
		m.promptQueue.Shown() > 0,
		m.isTransparent,
		m.permModeCached(),
		m.width,
	)
}

// slashCatalog builds the catalog for the slash surfaces.
func (m *UI) slashCatalog() []dialog.Command {
	return dialog.BuildCatalog(m.systemCommandParams(), m.customCommands, m.mcpPrompts)
}

// lookupSlashCommand resolves a typed name or alias to an enabled command.
func (m *UI) lookupSlashCommand(name string) (dialog.Command, bool) {
	return dialog.LookupSlash(m.slashCatalog(), name)
}

// slashCommandByID resolves a selected completion row back to its command.
func (m *UI) slashCommandByID(id string) (dialog.Command, bool) {
	return dialog.CommandByID(m.slashCatalog(), id)
}

// commandCompletionValues maps the enabled slash commands into neutral
// completion values, sorted by name so the rows read predictably.
func (m *UI) commandCompletionValues() []completions.CommandCompletionValue {
	catalog := m.slashCatalog()
	out := make([]completions.CommandCompletionValue, 0, len(catalog))
	for _, cmd := range catalog {
		if cmd.Slash == nil {
			continue
		}
		out = append(out, completions.CommandCompletionValue{
			ID:               cmd.ID,
			Name:             cmd.Slash.Name,
			Title:            cmd.Title,
			Aliases:          cmd.Slash.Aliases,
			Description:      cmd.Description,
			AcceptsArguments: cmd.Slash.Arguments,
		})
	}
	slices.SortStableFunc(out, func(a, b completions.CommandCompletionValue) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// runSlashCommand dispatches a resolved command through the shared action
// switch. It never sends a prompt, so a slash command cannot be queued.
func (m *UI) runSlashCommand(cmd dialog.Command) tea.Cmd {
	action := cmd.Action
	return func() tea.Msg {
		return slashActionMsg{action: action}
	}
}

// openSlashCompletions opens the inline command popup for the slash the user
// just typed at prompt offset 0.
func (m *UI) openSlashCompletions() {
	m.completionsOpen = true
	m.completionsQuery = ""
	m.completionsStartIndex = 0

	items := m.commandCompletionValues()
	if len(items) == 0 {
		return
	}
	m.completionsPositionStart = m.completionsPosition()
	m.completions.OpenCommands(items)
}

// slashHasTrailingText reports whether a slash prompt carries text past its
// command name. For a no-argument command that means the user is writing a
// prompt, so the command is not invoked.
func slashHasTrailingText(value, name string) bool {
	if !strings.HasPrefix(value, "/") {
		return true
	}
	body := value[1:]
	if !strings.HasPrefix(body, name) {
		return true
	}
	tail := body[len(name):]
	return len(tail) > 0 && unicode.IsSpace(rune(tail[0]))
}

// applyCommandSelection runs a command picked from the inline command popup,
// clearing the editor exactly as a submission does.
func (m *UI) applyCommandSelection(msg completions.CommandSelectionMsg) tea.Cmd {
	m.closeCompletions()
	if msg.AcceptsArguments {
		// Phase 2 replaces the typed query with "/name " so the argument
		// can be typed; Phase 1 commands never take arguments.
		m.textarea.SetValue("/" + msg.Name + " ")
		m.textarea.MoveToEnd()
		return nil
	}

	prevHeight := m.textarea.Height()
	m.textarea.Reset()
	m.resetMentions()
	m.pastes.reset()
	var cmds []tea.Cmd
	if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
		cmds = append(cmds, cmd)
	}
	m.changeAttachments(func() bool { m.attachments.Reset(); return true })

	if cmd, found := m.slashCommandByID(msg.ID); found {
		m.randomizePlaceholders()
		m.historyReset()
		cmds = append(cmds, m.runSlashCommand(cmd))
	}
	return tea.Batch(cmds...)
}

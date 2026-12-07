package model

import (
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/commands"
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
// completion values, sorted by name so the rows read predictably. A name
// claimed by a higher-precedence command shadows the later rows, since submit
// resolves collisions the same way.
func (m *UI) commandCompletionValues() []completions.CommandCompletionValue {
	catalog := m.slashCatalog()
	out := make([]completions.CommandCompletionValue, 0, len(catalog))
	seen := make(map[string]bool, len(catalog))
	for _, cmd := range catalog {
		if cmd.Slash == nil {
			continue
		}
		if seen[strings.ToLower(cmd.Slash.Name)] {
			continue
		}
		seen[strings.ToLower(cmd.Slash.Name)] = true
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

// commandArguments returns the arguments a catalog command declares, from its
// action. Empty for commands that take none, including skills.
func commandArguments(cmd dialog.Command) []commands.Argument {
	switch action := cmd.Action.(type) {
	case dialog.ActionRunCustomCommand:
		return action.Arguments
	case dialog.ActionRunMCPPrompt:
		return action.Arguments
	default:
		return nil
	}
}

// mapSlashArguments maps a slash command's trailing text onto its declared
// arguments, positionally and whitespace-separated. Quoted strings are not
// honored (documented limitation); arguments past the declared ones are
// ignored, and any required argument the text did not cover is reported as
// missing so the arguments dialog can collect it.
func mapSlashArguments(args []commands.Argument, rest string) (values map[string]string, missing []commands.Argument) {
	values = make(map[string]string, len(args))
	fields := strings.Fields(rest)
	for i, arg := range args {
		if i < len(fields) {
			values[arg.ID] = fields[i]
			continue
		}
		if arg.Required {
			missing = append(missing, arg)
		}
	}
	return values, missing
}

// missingRequiredArguments reports the declared arguments whose values are
// absent, so a dialog can ask for them.
func missingRequiredArguments(args []commands.Argument, values map[string]string) []commands.Argument {
	var missing []commands.Argument
	for _, arg := range args {
		if !arg.Required {
			continue
		}
		if strings.TrimSpace(values[arg.ID]) == "" {
			missing = append(missing, arg)
		}
	}
	return missing
}

// slashCommandAction renders a command's action with the parsed values
// applied. When fill is true the values become a prefill for the arguments
// dialog, otherwise they are the final values.
func slashCommandAction(cmd dialog.Command, values map[string]string, fill bool) (dialog.Action, bool) {
	switch action := cmd.Action.(type) {
	case dialog.ActionRunCustomCommand:
		if fill {
			action.Prefill = values
			action.Args = nil
		} else {
			action.Args = values
		}
		return action, true
	case dialog.ActionRunMCPPrompt:
		if fill {
			action.Prefill = values
			action.Args = nil
		} else {
			action.Args = values
		}
		return action, true
	default:
		return nil, false
	}
}

// runSlashCommandWithArgs runs a command whose slash identity may declare
// arguments. Missing required values dispatch the arguments dialog prefilled
// with whatever the trailing text supplied.
func (m *UI) runSlashCommandWithArgs(cmd dialog.Command, rest string) (tea.Cmd, bool) {
	args := commandArguments(cmd)
	if len(args) == 0 {
		return m.runSlashCommand(cmd), true
	}

	values, _ := mapSlashArguments(args, rest)
	fill := len(missingRequiredArguments(args, values)) > 0
	action, ok := slashCommandAction(cmd, values, fill)
	if !ok {
		return nil, false
	}
	return func() tea.Msg {
		return slashActionMsg{action: action}
	}, true
}

// mergeArgumentValues joins a prefill with the values a dialog collected,
// preferring the collected ones.
func mergeArgumentValues(prefill, args map[string]string) map[string]string {
	if len(prefill) == 0 {
		return args
	}
	merged := make(map[string]string, len(prefill)+len(args))
	for key, value := range prefill {
		merged[key] = value
	}
	for key, value := range args {
		merged[key] = value
	}
	return merged
}

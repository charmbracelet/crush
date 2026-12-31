package dialog

import (
	"cmp"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/util"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// ArgumentsID is the identifier for the arguments dialog.
const ArgumentsID = "arguments"

// Dialog sizing for arguments.
const (
	maxInputWidth        = 120
	minInputWidth        = 30
	maxViewportHeight    = 20
	argumentsFieldHeight = 3 // label + input + spacing per field
	// argumentsSpareRows are rows kept free of the dialog on a short
	// screen, given up only to keep the focused field on screen.
	argumentsSpareRows = 2
	// argumentsMinWidth is the narrowest the dialog content gets when
	// the screen allows it, wide enough for the whole help line.
	argumentsMinWidth = 50
	// compactDialogWidth fits a suggestion of the length the model is asked
	// for, so the dialog keeps its size when one arrives.
	compactDialogWidth = 66
)

// Arguments represents a dialog for collecting command arguments.
type Arguments struct {
	com       *common.Common
	title     string
	arguments []commands.Argument
	inputs    []textinput.Model
	focused   int
	spinner   spinner.Model
	loading   bool

	description  string
	resultAction Action

	// hideLabels leaves out the labels, for a dialog whose description
	// already says what its only field is for.
	hideLabels bool
	// suggestion is a proposed value, shown as the placeholder.
	suggestion string
	// suggesting is set while a suggestion is on its way. The field works
	// meanwhile.
	suggesting bool

	help   help.Model
	keyMap struct {
		Confirm,
		Next,
		Previous,
		Accept,
		Preview,
		ScrollUp,
		ScrollDown,
		Close key.Binding
	}

	viewport viewport.Model
}

var _ Dialog = (*Arguments)(nil)

// NewArguments creates a new arguments dialog.
func NewArguments(com *common.Common, title, description string, arguments []commands.Argument, resultAction Action) *Arguments {
	a := &Arguments{
		com:          com,
		title:        title,
		description:  description,
		arguments:    arguments,
		resultAction: resultAction,
	}

	a.help = help.New()
	a.help.Styles = com.Styles.DialogHelpStyles()

	a.keyMap.Confirm = key.NewBinding(
		key.WithKeys("enter"),
		key.WithHelp("enter", "confirm"),
	)
	a.keyMap.Next = key.NewBinding(
		key.WithKeys("down", "tab"),
		key.WithHelp("↓/tab", "next"),
	)
	a.keyMap.Previous = key.NewBinding(
		key.WithKeys("up", "shift+tab"),
		key.WithHelp("↑/shift+tab", "previous"),
	)
	a.keyMap.Accept = key.NewBinding(
		key.WithKeys("tab"),
		key.WithHelp("tab", "use suggestion"),
	)
	a.keyMap.Preview = key.NewBinding(
		key.WithKeys("ctrl+r"),
		key.WithHelp("ctrl+r", "preview"),
		key.WithDisabled(),
	)
	a.keyMap.Close = CloseKey

	// Create input fields for each argument.
	a.inputs = make([]textinput.Model, len(arguments))
	for i, arg := range arguments {
		input := textinput.New()
		input.SetVirtualCursor(false)
		input.SetStyles(com.Styles.TextInput)
		input.Prompt = "> "
		// Use the description as a placeholder; without one, leave it
		// blank rather than repeat the label above the input.
		input.Placeholder = arg.Description

		if i == 0 {
			input.Focus()
		} else {
			input.Blur()
		}

		a.inputs[i] = input
	}
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = com.Styles.Dialog.Spinner
	a.spinner = s

	return a
}

// NewCompactArguments creates the dialog that asks what a compaction should
// emphasize before compacting. With canPreview, it also offers to write the
// checkpoint for reading first.
func NewCompactArguments(com *common.Common, action ActionSummarize, canPreview bool) *Arguments {
	description := com.Styles.Dialog.PromptMessage.UnsetPadding().Render("Optional: tell the checkpoint what to emphasize.")
	a := NewArguments(com, "Compact Session", description, compactArguments(), action)
	a.hideLabels = true
	a.keyMap.Confirm.SetHelp("enter", "compact")
	a.keyMap.Preview.SetEnabled(canPreview)
	return a
}

// awaitingSuggestion is the placeholder until a suggestion arrives.
const awaitingSuggestion = "Thinking of a suggestion…"

// AwaitSuggestion shows that a suggestion is on its way, until SetSuggestion.
func (a *Arguments) AwaitSuggestion() tea.Cmd {
	a.suggesting = true
	return a.spinner.Tick
}

// SetSuggestion offers a value for the first field, in place of its
// placeholder. An empty suggestion brings the placeholder back.
func (a *Arguments) SetSuggestion(suggestion string) {
	a.suggesting = false
	if suggestion == "" || len(a.inputs) == 0 {
		return
	}
	a.suggestion = suggestion
	a.inputs[0].Placeholder = suggestion
}

// inputView renders an input. While a suggestion is on its way, the empty first
// field spins in place of its prompt.
func (a *Arguments) inputView(i int) string {
	input := a.inputs[i]
	if i == 0 && a.suggesting && input.Value() == "" {
		input.Prompt = a.spinner.View()
		input.Placeholder = awaitingSuggestion
	}
	return common.TextInputView(input)
}

// canAccept reports whether the suggestion is on screen to be accepted.
func (a *Arguments) canAccept() bool {
	return a.suggestion != "" && a.focused == 0 && a.inputs[0].Value() == ""
}

// labelRows is the number of rows above each input.
func (a *Arguments) labelRows() int {
	if a.hideLabels {
		return 0
	}
	return 1
}

// fieldHeight is the number of rows each field takes.
func (a *Arguments) fieldHeight() int {
	return argumentsFieldHeight - 1 + a.labelRows()
}

// ID implements Dialog.
func (a *Arguments) ID() string {
	return ArgumentsID
}

// focusInput changes focus to a new input by index with wrap-around.
func (a *Arguments) focusInput(newIndex int) {
	a.inputs[a.focused].Blur()

	// Wrap around: Go's modulo can return negative, so add len first.
	n := len(a.inputs)
	a.focused = ((newIndex % n) + n) % n

	a.inputs[a.focused].Focus()

	// Ensure the newly focused field is visible in the viewport
	a.ensureFieldVisible(a.focused)
}

// isFieldVisible checks if a field at the given index is visible in the viewport.
func (a *Arguments) isFieldVisible(fieldIndex int) bool {
	fieldStart := fieldIndex * a.fieldHeight()
	fieldEnd := fieldStart + a.fieldHeight() - 1
	viewportTop := a.viewport.YOffset()
	viewportBottom := viewportTop + a.viewport.Height() - 1

	return fieldStart >= viewportTop && fieldEnd <= viewportBottom
}

// ensureFieldVisible scrolls the viewport to make the field visible.
func (a *Arguments) ensureFieldVisible(fieldIndex int) {
	if a.isFieldVisible(fieldIndex) {
		return
	}

	fieldStart := fieldIndex * a.fieldHeight()
	fieldEnd := fieldStart + a.fieldHeight() - 1
	viewportTop := a.viewport.YOffset()
	viewportHeight := a.viewport.Height()

	// If field is above viewport, scroll up to show it at top
	if fieldStart < viewportTop {
		a.viewport.SetYOffset(fieldStart)
		return
	}

	// If field is below viewport, scroll down to show it at bottom
	if fieldEnd > viewportTop+viewportHeight-1 {
		a.viewport.SetYOffset(fieldEnd - viewportHeight + 1)
	}
}

// keepInputVisible scrolls the viewport, height rows tall, just enough
// to show the focused field's input row, as after the screen shrinks.
func (a *Arguments) keepInputVisible(height int) {
	if height <= 0 {
		return
	}
	row := a.focused*a.fieldHeight() + a.labelRows()
	switch top := a.viewport.YOffset(); {
	case row < top:
		a.viewport.SetYOffset(row)
	case row >= top+height:
		a.viewport.SetYOffset(row - height + 1)
	}
}

// findVisibleFieldByOffset returns the field index closest to the given viewport offset.
func (a *Arguments) findVisibleFieldByOffset(fromTop bool) int {
	offset := a.viewport.YOffset()
	if !fromTop {
		offset += a.viewport.Height() - 1
	}

	fieldIndex := offset / a.fieldHeight()
	if fieldIndex >= len(a.inputs) {
		return len(a.inputs) - 1
	}
	return fieldIndex
}

// HandleMsg implements Dialog.
func (a *Arguments) HandleMsg(msg tea.Msg) Action {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		if a.loading || a.suggesting {
			var cmd tea.Cmd
			a.spinner, cmd = a.spinner.Update(msg)
			return ActionCmd{Cmd: cmd}
		}
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, a.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, a.keyMap.Confirm):
			// If we're on the last input or there's only one input, submit.
			if a.focused == len(a.inputs)-1 || len(a.inputs) == 1 {
				args := make(map[string]string)
				var warning tea.Cmd
				for i, arg := range a.arguments {
					args[arg.ID] = a.inputs[i].Value()
					if arg.Required && strings.TrimSpace(a.inputs[i].Value()) == "" {
						warning = util.ReportWarn("Required argument '" + arg.Title + "' is missing.")
						break
					}
				}
				if warning != nil {
					return ActionCmd{Cmd: warning}
				}

				switch action := a.resultAction.(type) {
				case ActionRunCustomCommand:
					action.Args = args
					return action
				case ActionRunMCPPrompt:
					action.Args = args
					return action
				case ActionSummarize:
					action.Args = args
					action.Instructions = args[CompactInstructionsArg]
					return action
				}
			}
			a.focusInput(a.focused + 1)
		case key.Matches(msg, a.keyMap.Preview):
			if action, ok := a.resultAction.(ActionSummarize); ok {
				return ActionPreviewSummarize{SessionID: action.SessionID, Instructions: a.inputs[0].Value()}
			}
		case a.canAccept() && key.Matches(msg, a.keyMap.Accept):
			a.inputs[0].SetValue(a.suggestion)
			a.inputs[0].CursorEnd()
		case key.Matches(msg, a.keyMap.Next):
			a.focusInput(a.focused + 1)
		case key.Matches(msg, a.keyMap.Previous):
			a.focusInput(a.focused - 1)
		default:
			var cmd tea.Cmd
			a.inputs[a.focused], cmd = a.inputs[a.focused].Update(msg)
			return ActionCmd{Cmd: cmd}
		}
	case common.CoalescedWheelMsg:
		a.viewport, _ = a.viewport.Update(tea.MouseWheelMsg(msg.Mouse))
		// If focused field scrolled out of view, focus the visible field
		if !a.isFieldVisible(a.focused) {
			a.focusInput(a.findVisibleFieldByOffset(msg.DeltaY > 0))
		}
	case tea.PasteMsg:
		var cmd tea.Cmd
		a.inputs[a.focused], cmd = a.inputs[a.focused].Update(msg)
		return ActionCmd{Cmd: cmd}
	}
	return nil
}

// Cursor returns the cursor position relative to the dialog.
// we pass the description height to offset the cursor correctly.
func (a *Arguments) Cursor(descriptionHeight int) *tea.Cursor {
	cursor := InputCursor(a.com.Styles, a.inputs[a.focused].Cursor())
	if cursor == nil {
		return nil
	}
	cursor.Y += descriptionHeight + a.focused*a.fieldHeight() - a.viewport.YOffset() + a.labelRows()
	return cursor
}

// Draw implements Dialog.
func (a *Arguments) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	s := a.com.Styles

	// Each field already ends in a blank row, so drop the content's
	// bottom padding to keep a single blank row above the help.
	dialogContentStyle := s.Dialog.Arguments.Content.PaddingBottom(0)
	possibleWidth := area.Dx() - s.Dialog.View.GetHorizontalFrameSize() - dialogContentStyle.GetHorizontalFrameSize()
	// Build fields with label and input.
	caser := cases.Title(language.English)

	// The input line is the prompt, the text and the cursor cell, and the
	// scrollbar sits beside the fields.
	const scrollbarWidth, cursorWidth = 1, 1

	// Anchor width to the longest field, capped at maxInputWidth, but keep
	// enough room for the help line so its hints are not cut off. Every
	// input then fills that width, so typing uses the whole dialog.
	minWidth := argumentsMinWidth
	if a.hideLabels {
		minWidth = compactDialogWidth
	}
	width := min(minWidth, possibleWidth-scrollbarWidth)
	labels := make([]string, len(a.arguments))
	for i, arg := range a.arguments {
		isFocused := i == a.focused

		// Try to pretty up the title for the label.
		title := strings.ReplaceAll(arg.Title, "_", " ")
		title = strings.ReplaceAll(title, "-", " ")
		titleParts := strings.Fields(title)
		for i, part := range titleParts {
			titleParts[i] = caser.String(strings.ToLower(part))
		}
		labelText := strings.Join(titleParts, " ")

		markRequiredStyle := s.Dialog.Arguments.InputRequiredMarkBlurred

		labelStyle := s.Dialog.Arguments.InputLabelBlurred
		if isFocused {
			labelStyle = s.Dialog.Arguments.InputLabelFocused
			markRequiredStyle = s.Dialog.Arguments.InputRequiredMarkFocused
		}
		labels[i] = labelStyle.Render(labelText)
		if arg.Required {
			labels[i] += markRequiredStyle.String()
		} else {
			// Required arguments are marked, so silence reads as "you must
			// fill this in" on every field that happens to be optional.
			labels[i] += " " + s.Dialog.Arguments.InputLabelBlurred.Render("optional")
		}

		promptWidth := lipgloss.Width(a.inputs[i].Prompt)
		roomWidth := possibleWidth - scrollbarWidth - promptWidth - cursorWidth
		inputWidth := max(lipgloss.Width(a.inputs[i].Placeholder), lipgloss.Width(labels[i]), minInputWidth)
		if a.hideLabels {
			// A suggestion replaces the placeholder while the dialog is
			// open, so the width must not follow it.
			inputWidth = minInputWidth
		}
		inputWidth = max(1, min(inputWidth, roomWidth, maxInputWidth))
		width = max(width, lipgloss.Width(labels[i]), promptWidth+inputWidth+cursorWidth)
	}

	fields := make([]string, len(a.arguments))
	for i := range a.arguments {
		inputWidth := max(1, width-lipgloss.Width(a.inputs[i].Prompt)-cursorWidth)
		if inputWidth != a.inputs[i].Width() {
			a.inputs[i].SetWidth(inputWidth)
			a.inputs[i].SetCursor(a.inputs[i].Position())
		}
		rows := []string{a.inputView(i), ""}
		if !a.hideLabels {
			rows = append([]string{labels[i]}, rows...)
		}
		fields[i] = lipgloss.JoinVertical(lipgloss.Left, rows...)
	}

	renderedFields := lipgloss.JoinVertical(lipgloss.Left, fields...)
	width = max(width, lipgloss.Width(renderedFields))
	height := lipgloss.Height(renderedFields)

	// Use standard header
	titleStyle := s.Dialog.Title

	titleText := cmp.Or(a.title, "Arguments")

	header := common.DialogTitle(s, titleText, width, s.Dialog.TitleGradFromColor, s.Dialog.TitleGradToColor)

	helpView := renderDialogHelp(s, &a.help, a, width)
	if a.loading {
		helpView = s.Dialog.HelpView.Width(width).Render(a.spinner.View() + "Generating prompt...")
	}

	// room is the rows the frame, header, help and two rows of spacing
	// leave for the description and the fields.
	room := area.Dy() - s.Dialog.View.GetVerticalFrameSize() - dialogContentStyle.GetVerticalFrameSize() -
		lipgloss.Height(header) - lipgloss.Height(helpView) - argumentsSpareRows

	// Add description if available. It wraps in full when there is
	// room; on short screens it gives way to the first field and ends
	// in an ellipsis so the cut is visible.
	// The focused field's label and input come first: once they would
	// not fit beside it, the description is left out.
	fieldRows := a.fieldHeight() - 1
	var description string
	if a.description != "" {
		descStyle := s.Dialog.Arguments.Description
		if room-fieldRows-descStyle.GetVerticalFrameSize() >= 1 {
			maxLines := room - a.fieldHeight() - descStyle.GetVerticalFrameSize()
			description = descStyle.Render(clampDialogLines(ansi.Wrap(a.description, width, ""), max(1, maxLines)))
		}
	}

	availableHeight := room - lipgloss.Height(description)
	viewportHeight := min(height, maxViewportHeight, availableHeight)
	if viewportHeight < fieldRows {
		// Too short for the spare rows as well: give them up so the
		// label and input still show, or just the input when only one
		// row is left.
		fullRoom := room + argumentsSpareRows
		if description != "" {
			fullRoom -= lipgloss.Height(description)
		}
		viewportHeight = min(height, fieldRows, fullRoom)
	}
	viewportHeight = max(0, viewportHeight)

	a.viewport.SetWidth(width) // -1 for scrollbar
	a.viewport.SetHeight(viewportHeight)
	a.viewport.SetContent(renderedFields)
	a.keepInputVisible(viewportHeight)

	content := joinScrollbar(s, a.viewport.View(), viewportHeight, a.viewport.TotalLineCount(), viewportHeight, a.viewport.YOffset())
	var contentParts []string
	if description != "" {
		contentParts = append(contentParts, description)
	}
	contentParts = append(contentParts, content)

	view := lipgloss.JoinVertical(
		lipgloss.Left,
		titleStyle.Render(header),
		dialogContentStyle.Render(lipgloss.JoinVertical(lipgloss.Left, contentParts...)),
		helpView,
	)

	dialog := s.Dialog.View.Render(view)

	descriptionHeight := 0
	if description != "" {
		descriptionHeight = lipgloss.Height(description)
	}
	cur := a.Cursor(descriptionHeight)
	if row := a.focused*a.fieldHeight() + a.labelRows() - a.viewport.YOffset(); row < 0 || row >= viewportHeight {
		// The input row is scrolled out of the viewport.
		cur = nil
	}

	DrawCenterCursor(scr, area, dialog, cur)
	return cur
}

// StartLoading implements [LoadingDialog].
func (a *Arguments) StartLoading() tea.Cmd {
	if a.loading {
		return nil
	}
	a.loading = true
	return a.spinner.Tick
}

// StopLoading implements [LoadingDialog].
func (a *Arguments) StopLoading() {
	a.loading = false
}

// ShortHelp implements help.KeyMap.
func (a *Arguments) ShortHelp() []key.Binding {
	if a.hideLabels {
		help := dialogHelp(a.keyMap.Confirm, a.keyMap.Close, a.keyMap.Preview)
		if a.canAccept() {
			help = append(help, a.keyMap.Accept)
		}
		return help
	}
	return dialogHelp(a.keyMap.Confirm, a.keyMap.Close, a.keyMap.Next)
}

// FullHelp implements help.KeyMap.
func (a *Arguments) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{a.keyMap.Confirm, a.keyMap.Next, a.keyMap.Previous},
		{a.keyMap.Close},
	}
}

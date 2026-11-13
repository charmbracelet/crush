package dialog

import (
	"cmp"
	"image"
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
)

// Arguments represents a dialog for collecting command arguments.
type Arguments struct {
	scrollbar
	com       *common.Common
	title     string
	arguments []commands.Argument
	inputs    []textinput.Model
	focused   int
	spinner   spinner.Model
	loading   bool

	description  string
	resultAction Action

	help   help.Model
	keyMap struct {
		Confirm,
		Next,
		Previous,
		ScrollUp,
		ScrollDown,
		Close key.Binding
	}

	viewport     viewport.Model
	inputTargets []image.Rectangle
	blurred      bool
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
	fieldStart := fieldIndex * argumentsFieldHeight
	fieldEnd := fieldStart + argumentsFieldHeight - 1
	viewportTop := a.viewport.YOffset()
	viewportBottom := viewportTop + a.viewport.Height() - 1

	return fieldStart >= viewportTop && fieldEnd <= viewportBottom
}

// ensureFieldVisible scrolls the viewport to make the field visible.
func (a *Arguments) ensureFieldVisible(fieldIndex int) {
	if a.isFieldVisible(fieldIndex) {
		return
	}

	fieldStart := fieldIndex * argumentsFieldHeight
	fieldEnd := fieldStart + argumentsFieldHeight - 1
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
	row := a.focused*argumentsFieldHeight + 1
	switch top := a.viewport.YOffset(); {
	case row < top:
		a.viewport.SetYOffset(row)
	case row >= top+height:
		a.viewport.SetYOffset(row - height + 1)
	}
}

// HandleMsg implements Dialog.
func (a *Arguments) HandleMsg(msg tea.Msg) Action {
	if offset, scroll, handled := a.handleMsg(msg); handled {
		if scroll {
			a.viewport.SetYOffset(offset)
			a.inputTargets = nil
		}
		return nil
	}
	switch msg := msg.(type) {
	case tea.BlurMsg:
		a.blurred = true
		a.inputTargets = nil
	case tea.FocusMsg:
		a.blurred = false
		a.inputTargets = nil
	case tea.WindowSizeMsg:
		a.inputTargets = nil
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			for i, target := range a.inputTargets {
				if image.Pt(msg.X, msg.Y).In(target) {
					a.focusInput(i)
					a.inputTargets = nil
					break
				}
			}
		}
	case spinner.TickMsg:
		if a.loading {
			var cmd tea.Cmd
			a.spinner, cmd = a.spinner.Update(msg)
			return ActionCmd{Cmd: cmd}
		}
	case tea.KeyPressMsg:
		a.inputTargets = nil
		a.ensureFieldVisible(a.focused)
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
				case ActionPreviewSummarize:
					action.Args = args
					action.Instructions = args[CompactInstructionsArg]
					return action
				}
			}
			a.focusInput(a.focused + 1)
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
		if msg.DeltaY == 0 || !a.wheelOver(msg) {
			return nil
		}
		a.viewport.SetYOffset(a.viewport.YOffset() + int(msg.DeltaY))
		a.scrolled = true
		a.inputTargets = nil
	case tea.PasteMsg:
		a.inputTargets = nil
		a.ensureFieldVisible(a.focused)
		var cmd tea.Cmd
		a.inputs[a.focused], cmd = a.inputs[a.focused].Update(msg)
		return ActionCmd{Cmd: cmd}
	}
	return nil
}

// Cursor returns the cursor position relative to the dialog.
// we pass the description height to offset the cursor correctly.
func (a *Arguments) Cursor(descriptionHeight int) *tea.Cursor {
	inputRow := a.focused*argumentsFieldHeight + 1 - a.viewport.YOffset()
	if inputRow < 0 || inputRow >= a.viewport.Height() {
		return nil
	}
	cursor := InputCursor(a.com.Styles, a.inputs[a.focused].Cursor())
	if cursor == nil {
		return nil
	}
	cursor.Y += descriptionHeight + a.focused*argumentsFieldHeight - a.viewport.YOffset() + 1
	return cursor
}

// Draw implements Dialog.
func (a *Arguments) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	s := a.com.Styles
	a.inputTargets = nil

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
	width := min(argumentsMinWidth, possibleWidth-scrollbarWidth)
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
		fields[i] = lipgloss.JoinVertical(lipgloss.Left, labels[i], a.inputs[i].View(), "")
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
	const fieldRows = argumentsFieldHeight - 1
	var description string
	if a.description != "" {
		descStyle := s.Dialog.Arguments.Description
		if room-fieldRows-descStyle.GetVerticalFrameSize() >= 1 {
			maxLines := room - argumentsFieldHeight - descStyle.GetVerticalFrameSize()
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
	// A scrollbar drag leaves the input where the user put it until the
	// next key brings it back.
	if !a.scrolled {
		a.keepInputVisible(viewportHeight)
	}

	content := a.join(s, a.viewport.View(), viewportHeight, a.viewport.TotalLineCount(), viewportHeight, a.viewport.YOffset())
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
	dialogWidth, dialogHeight := lipgloss.Size(dialog)
	bounds := common.CenterRect(area, min(dialogWidth, area.Dx()), min(dialogHeight, area.Dy()))
	frame := s.Dialog.View
	a.place(
		bounds.Min.X+frame.GetMarginLeft()+frame.GetBorderLeftSize()+frame.GetPaddingLeft()+dialogContentStyle.GetMarginLeft()+dialogContentStyle.GetBorderLeftSize()+dialogContentStyle.GetPaddingLeft()+lipgloss.Width(content)-1,
		bounds.Min.Y+frame.GetMarginTop()+frame.GetBorderTopSize()+frame.GetPaddingTop()+lipgloss.Height(titleStyle.Render(header))+dialogContentStyle.GetMarginTop()+dialogContentStyle.GetBorderTopSize()+dialogContentStyle.GetPaddingTop()+descriptionHeight,
	)
	// Only the input row is interactive, never its label or field spacing.
	inputX := bounds.Min.X + frame.GetMarginLeft() + frame.GetBorderLeftSize() + frame.GetPaddingLeft() + dialogContentStyle.GetMarginLeft() + dialogContentStyle.GetBorderLeftSize() + dialogContentStyle.GetPaddingLeft()
	inputY := a.position.Y
	visible := image.Rect(inputX, inputY, inputX+width, inputY+viewportHeight).Intersect(bounds).Intersect(area).Intersect(scr.Bounds())
	a.content = visible
	if !a.blurred {
		a.inputTargets = make([]image.Rectangle, len(a.inputs))
		for i, input := range a.inputs {
			row := inputY + i*argumentsFieldHeight + 1 - a.viewport.YOffset()
			a.inputTargets[i] = image.Rect(inputX, row, inputX+lipgloss.Width(input.View()), row+1).Intersect(visible)
		}
	}
	cur := a.Cursor(descriptionHeight)
	if row := a.focused*argumentsFieldHeight + 1 - a.viewport.YOffset(); row < 0 || row >= viewportHeight {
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
	return dialogHelp(a.keyMap.Confirm, a.keyMap.Close, a.keyMap.Next)
}

// FullHelp implements help.KeyMap.
func (a *Arguments) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{a.keyMap.Confirm, a.keyMap.Next, a.keyMap.Previous},
		{a.keyMap.Close},
	}
}

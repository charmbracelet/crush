package dialog

import (
	"image"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

// Indices of the handoff buttons, in render order.
const (
	choiceStartCoding = iota
	choiceCodeYOLO
	choiceRevisePlan
	choiceCount
)

// PlanHandoffInline is a small inline prompt rendered at the bottom of the
// editor area when the plan agent signals it is ready for execution.
// It replaces the textarea temporarily, asking the user to switch to code
// mode or request changes to the plan.
type PlanHandoffInline struct {
	com             *common.Common
	selectedChoice  int
	editing         bool
	focused         bool
	compositor      *lipgloss.Compositor
	hoverX          int
	hoverY          int
	editor          textarea.Model
	editorTextArea  image.Rectangle
	editorScroll    int             // feedback rows scrolled above editorTextArea
	buttonsArea     image.Rectangle // visible button rows from the last draw
	pressed         common.ButtonPress
	selectionAnchor planHandoffSelectionPoint
	selectionHead   planHandoffSelectionPoint
	selectionSet    bool
	selecting       bool

	heightChanged bool

	// OnConfirm receives whether the user chose coding with YOLO.
	// The returned tea.Cmd is queued by the UI to perform the switch and
	// start the coder agent.
	OnConfirm func(yolo bool) tea.Cmd
	// OnRequestChanges is called with the user's feedback when they submit it.
	OnRequestChanges func(string) tea.Cmd

	pendingCmd tea.Cmd // set during mouse confirmation; retrieved via PendingCmd

	keyLeftRight key.Binding
	keyEnter     key.Binding
	keyNewline   key.Binding
	keyCoding    key.Binding
	keyYolo      key.Binding
	keyNo        key.Binding
	keyClose     key.Binding
}

var (
	_ InlineEditor          = (*PlanHandoffInline)(nil)
	_ MouseClickableEditor  = (*PlanHandoffInline)(nil)
	_ ResizableInlineEditor = (*PlanHandoffInline)(nil)
)

const (
	planHandoffQuestion       = "Ready to start coding?"
	planHandoffFeedbackPrompt = "What should change?"

	// planHandoffIndent shifts the choice elements right so they sit
	// under the question icon rather than at the left edge.
	planHandoffIndent = 2
)

type planHandoffChoiceLayout struct {
	question string
	buttons  []common.ButtonOpts
	spacing  string
	height   int
}

type planHandoffSelectionPoint struct {
	offset int
	row    int
	col    int
}

// NewPlanHandoffInline creates an inline plan handoff prompt. Wire its
// callbacks before setting it as the active inline editor.
func NewPlanHandoffInline(com *common.Common) *PlanHandoffInline {
	editor := newQuestionTextarea(com.Styles, "Describe the changes...", 1000)
	editor.MinHeight = 3
	editor.MaxHeight = 8
	editor.SetHeight(3)

	return &PlanHandoffInline{
		com:            com,
		selectedChoice: choiceStartCoding,
		editor:         editor,
		keyLeftRight: key.NewBinding(
			key.WithKeys("left", "right", "h", "l"),
			key.WithHelp("←/→", "switch"),
		),
		keyEnter: key.NewBinding(
			key.WithKeys("enter"),
			key.WithHelp("enter", "confirm"),
		),
		keyNewline: key.NewBinding(
			key.WithKeys("shift+enter", "alt+enter", "ctrl+j"),
			key.WithHelp("ctrl+j", "newline"),
		),
		keyCoding: key.NewBinding(
			key.WithKeys("c", "C"),
			key.WithHelp("c", "start coding"),
		),
		keyYolo: key.NewBinding(
			key.WithKeys("y", "Y"),
			key.WithHelp("y", "yolo coding"),
		),
		keyNo: key.NewBinding(
			key.WithKeys("n", "N"),
			key.WithHelp("n", "revise plan"),
		),
		keyClose: CloseKey,
	}
}

// HandleKey processes a key press. Returns done=true when the user has
// made a choice. Returns a tea.Cmd to perform the mode switch when the
// user confirms.
func (p *PlanHandoffInline) HandleKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	if p.editing {
		p.clearSelection()
		switch {
		case key.Matches(msg, p.keyClose):
			p.editing = false
			p.editor.Blur()
			p.heightChanged = true
			return false, nil
		case key.Matches(msg, p.keyNewline):
			previousHeight := p.editor.Height()
			p.editor.InsertRune('\n')
			var cmd tea.Cmd
			p.editor, cmd = p.editor.Update(msg)
			p.heightChanged = p.heightChanged || previousHeight != p.editor.Height()
			return false, cmd
		case key.Matches(msg, p.keyEnter):
			feedback := strings.TrimSpace(p.editor.Value())
			if feedback == "" {
				return false, nil
			}
			if p.OnRequestChanges != nil {
				return true, p.OnRequestChanges(feedback)
			}
			return true, nil
		default:
			previousHeight := p.editor.Height()
			var cmd tea.Cmd
			p.editor, cmd = p.editor.Update(msg)
			p.heightChanged = p.heightChanged || previousHeight != p.editor.Height()
			return false, cmd
		}
	}

	switch {
	case key.Matches(msg, p.keyClose):
		return false, func() tea.Msg { return CollapseInlineMsg{} }
	case key.Matches(msg, p.keyNo):
		return false, p.startEditing()
	case key.Matches(msg, p.keyLeftRight):
		delta := 1
		if msg.String() == "left" || msg.String() == "h" {
			delta = choiceCount - 1
		}
		p.selectedChoice = (p.selectedChoice + delta) % choiceCount
		return false, nil
	case key.Matches(msg, p.keyEnter):
		if p.selectedChoice == choiceRevisePlan {
			return false, p.startEditing()
		}
		return true, p.runConfirm()
	case key.Matches(msg, p.keyCoding):
		p.selectedChoice = choiceStartCoding
		return true, p.runConfirm()
	case key.Matches(msg, p.keyYolo):
		p.selectedChoice = choiceCodeYOLO
		return true, p.runConfirm()
	}
	return false, nil
}

func (p *PlanHandoffInline) startEditing() tea.Cmd {
	p.editing = true
	p.selectedChoice = choiceRevisePlan
	p.heightChanged = true
	p.clearSelection()
	if p.focused {
		return p.editor.Focus()
	}
	return nil
}

func (p *PlanHandoffInline) runConfirm() tea.Cmd {
	if p.OnConfirm != nil {
		cmd := p.OnConfirm(p.selectedChoice == choiceCodeYOLO)
		p.pendingCmd = cmd
		return cmd
	}
	return nil
}

// PendingCmd returns a cmd queued during mouse confirmation.
// The UI checks this via the CmdOnDone interface after a mouse-click dismissal.
func (p *PlanHandoffInline) PendingCmd() tea.Cmd { return p.pendingCmd }

// Height returns the number of lines needed by the current handoff state.
func (p *PlanHandoffInline) Height(width int) int {
	if !p.editing {
		return p.choiceLayout(width).height
	}
	iconPrompt := questionIconPrompt(p.com.Styles, p.focused)
	return len(wrapLines(planHandoffFeedbackPrompt, width-planHandoffIndent-lipgloss.Width(iconPrompt))) +
		1 + p.editor.Height() + 1
}

func (p *PlanHandoffInline) choiceLayout(width int) planHandoffChoiceLayout {
	width = max(1, width)
	iconPrompt := questionIconPrompt(p.com.Styles, p.focused)
	iconWidth := lipgloss.Width(iconPrompt)
	question := iconPrompt + p.com.Styles.Editor.QuestionUnselected.Render(
		ansi.Wrap(planHandoffQuestion, max(1, width-planHandoffIndent-iconWidth), ""),
	)

	hoveredBtn := -1
	if p.focused {
		hoveredBtn = p.hitButton(p.hoverX, p.hoverY)
	}
	// When the chat has focus the handoff keeps its focused layout but
	// every button renders inactive: lighter than the blurred style so
	// the choices stay legible outside the pane.
	inactive := !p.focused
	selectedChoice := p.selectedChoice
	if !p.focused {
		selectedChoice = -1
	}
	buttons := []common.ButtonOpts{
		{
			Text:           "Start coding",
			Selected:       selectedChoice == choiceStartCoding,
			Hovered:        hoveredBtn == choiceStartCoding,
			Pressed:        p.pressed.Lit() == choiceStartCoding,
			Inactive:       inactive,
			Padding:        3,
			UnderlineIndex: 6,
		},
		{
			Text:           "Code with YOLO",
			Selected:       selectedChoice == choiceCodeYOLO,
			Hovered:        hoveredBtn == choiceCodeYOLO,
			Pressed:        p.pressed.Lit() == choiceCodeYOLO,
			Inactive:       inactive,
			Padding:        3,
			UnderlineIndex: 10,
		},
		{
			Text:           "Revise plan",
			Selected:       selectedChoice == choiceRevisePlan,
			Hovered:        hoveredBtn == choiceRevisePlan,
			Pressed:        p.pressed.Lit() == choiceRevisePlan,
			Inactive:       inactive,
			Padding:        3,
			UnderlineIndex: 10,
		},
	}

	spacing := " "
	if lipgloss.Width(common.ButtonGroup(p.com.Styles, buttons, spacing)) > width-planHandoffIndent {
		spacing = "\n"
	}
	buttonHeight := lipgloss.Height(common.ButtonGroup(p.com.Styles, buttons, spacing))
	return planHandoffChoiceLayout{
		question: question,
		buttons:  buttons,
		spacing:  spacing,
		height:   lipgloss.Height(question) + 1 + buttonHeight + 2,
	}
}

// Draw renders the inline prompt at the given screen area.
func (p *PlanHandoffInline) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	if p.editing {
		return p.drawEditor(scr, area)
	}
	// The layout finds the button under the pointer where the last frame
	// drew them, so it comes before this frame forgets that.
	layout := p.choiceLayout(area.Dx())
	p.compositor = nil
	p.buttonsArea = image.Rectangle{}
	if area.Dy() <= 0 || area.Dx() <= 0 {
		return nil
	}

	buttons := strings.Split(common.ButtonGroup(p.com.Styles, layout.buttons, layout.spacing), "\n")
	question := strings.Split(layout.question, "\n")

	// The buttons come first, then the question, then the blank row
	// between them. Stacked buttons that still don't fit show a
	// window around the selected one.
	buttonRows := min(len(buttons), area.Dy())
	questionRows := min(len(question), area.Dy()-buttonRows)
	blank := area.Dy()-buttonRows-questionRows > 0

	y := area.Min.Y
	blockX := area.Min.X + planHandoffIndent
	for _, ln := range question[:questionRows] {
		drawStyledText(scr, image.Rect(blockX, y, area.Max.X, y+1), ln)
		y++
	}
	if blank && questionRows > 0 {
		y++
	}

	first := 0
	if buttonRows < len(buttons) && layout.spacing == "\n" {
		first = min(max(0, p.selectedChoice-buttonRows+1), len(buttons)-buttonRows)
	}
	p.compositor = common.ButtonHitCompositor(p.com.Styles, layout.buttons, layout.spacing, blockX, y-first)
	p.buttonsArea = image.Rect(blockX, y, area.Max.X, y+buttonRows)
	for _, ln := range buttons[first : first+buttonRows] {
		drawStyledText(scr, image.Rect(blockX, y, area.Max.X, y+1), ln)
		y++
	}
	return nil
}

// hitButton returns the index of the visible button at x, y, or -1.
func (p *PlanHandoffInline) hitButton(x, y int) int {
	if !image.Pt(x, y).In(p.buttonsArea) {
		return -1
	}
	return common.HitButtonIndex(p.compositor, x, y)
}

// drawEditor draws the feedback prompt and textarea, fitted to area.
// The textarea keeps at least the cursor row, then the prompt, then
// the blank row between them; a textarea taller than its rows
// scrolls to keep the cursor in view.
func (p *PlanHandoffInline) drawEditor(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	p.editorTextArea = image.Rectangle{}
	p.editorScroll = 0
	if area.Dy() <= 0 || area.Dx() <= 0 {
		return nil
	}
	iconPrompt := questionIconPrompt(p.com.Styles, p.focused)
	iconWidth := lipgloss.Width(iconPrompt)
	blockX := area.Min.X + planHandoffIndent
	questionText := p.com.Styles.Editor.QuestionUnselected.Render(
		ansi.Wrap(planHandoffFeedbackPrompt, max(1, area.Dx()-planHandoffIndent-iconWidth), ""),
	)
	question := strings.Split(iconPrompt+questionText, "\n")

	promptPrefix := p.com.Styles.Editor.QuestionBody.Render("> ")
	prefixWidth := lipgloss.Width(promptPrefix)
	p.SetWidth(area.Dx())
	editorCursor := p.editor.Cursor()
	editorView := p.editor.View()
	if start, end, ok := p.visualSelectionRange(); ok {
		editorView = list.Highlight(
			editorView,
			image.Rect(0, 0, p.editor.Width(), p.editor.Height()),
			start.row,
			start.col,
			end.row,
			end.col,
			list.ToHighlighter(p.com.Styles.TextSelection),
		)
	}
	editorLines := hangIndent(promptPrefix, strings.Split(editorView, "\n"))

	editorRows := min(len(editorLines), area.Dy())
	questionRows := min(len(question), area.Dy()-editorRows)
	blank := area.Dy()-editorRows-questionRows > 0

	y := area.Min.Y
	for _, ln := range question[:questionRows] {
		drawStyledText(scr, image.Rect(blockX, y, area.Max.X, y+1), ln)
		y++
	}
	if blank && questionRows > 0 {
		y++
	}

	if editorCursor != nil && editorRows < len(editorLines) {
		p.editorScroll = min(max(0, editorCursor.Y-editorRows+1), len(editorLines)-editorRows)
	}
	p.editorTextArea = image.Rect(
		blockX+prefixWidth,
		y,
		min(area.Max.X, blockX+prefixWidth+p.editor.Width()),
		min(area.Max.Y, y+editorRows),
	)
	var cursor *tea.Cursor
	for row, text := range editorLines[p.editorScroll : p.editorScroll+editorRows] {
		drawStyledText(scr, image.Rect(blockX, y+row, area.Max.X, y+row+1), text)
		if editorCursor != nil && editorCursor.Y == p.editorScroll+row {
			current := *editorCursor
			current.X = min(current.X+planHandoffIndent+prefixWidth, area.Dx()-1)
			current.Y = y + row - area.Min.Y
			cursor = &current
		}
	}
	return cursor
}

// SetWidth updates the feedback textarea width and records any resulting
// dynamic-height change for layout reconciliation.
func (p *PlanHandoffInline) SetWidth(width int) {
	promptPrefix := p.com.Styles.Editor.QuestionBody.Render("> ")
	previousHeight := p.editor.Height()
	previousWidth := p.editor.Width()
	p.editor.SetWidth(max(1, width-planHandoffIndent-2-lipgloss.Width(promptPrefix)))
	if p.editor.Width() != previousWidth {
		p.clearSelection()
	}
	p.heightChanged = p.heightChanged || previousHeight != p.editor.Height()
}

// HeightChanged reports whether the current state changed its layout height.
func (p *PlanHandoffInline) HeightChanged() bool {
	changed := p.heightChanged
	p.heightChanged = false
	return changed
}

// SetFocused updates the focus state (affects icon styling).
func (p *PlanHandoffInline) SetFocused(focused bool) {
	p.focused = focused
	if focused && p.editing {
		p.editor.Focus()
	} else {
		p.editor.Blur()
		p.clearSelection()
	}
}

// ShortHelp returns key bindings for the status bar.
func (p *PlanHandoffInline) ShortHelp() []key.Binding {
	if p.editing {
		return []key.Binding{p.keyEnter, p.keyNewline, backKey}
	}
	return []key.Binding{p.keyLeftRight, p.keyEnter, p.keyCoding, p.keyYolo, p.keyNo}
}

// SetHover implements MouseClickableEditor.
func (p *PlanHandoffInline) SetHover(x, y int) { p.hoverX = x; p.hoverY = y }

// HandleMouseClick implements MouseClickableEditor: a press on a button
// acts once [PlanHandoffInline.HandleButtonRelease] releases it.
func (p *PlanHandoffInline) HandleMouseClick(x, y int) PressResult {
	if p.editing {
		return PressMissed
	}
	return pressButton(&p.pressed, p.hitButton(x, y))
}

// PointPress implements MouseClickableEditor.
func (p *PlanHandoffInline) PointPress(x, y int) bool {
	return p.pressed.Point(p.hitButton(x, y))
}

// HandleButtonRelease implements MouseClickableEditor. Releasing "Start
// coding" stores the confirm cmd via PendingCmd; releasing "Revise plan"
// opens the feedback editor.
func (p *PlanHandoffInline) HandleButtonRelease(x, y int) (bool, bool) {
	if p.editing {
		return false, false
	}
	switch idx := p.pressed.Release(tea.MouseLeft, p.hitButton(x, y)); idx {
	case choiceStartCoding, choiceCodeYOLO:
		p.selectedChoice = idx
		p.runConfirm()
		return true, true
	case choiceRevisePlan:
		p.startEditing()
		return false, true
	}
	return false, false
}

// HandleMouseDown begins text selection inside the request-changes editor.
func (p *PlanHandoffInline) HandleMouseDown(x, y int) bool {
	point, editor, ok := p.selectionPointAt(x, y, false)
	if !ok {
		return false
	}
	p.editor = editor
	p.selectionAnchor = point
	p.selectionHead = point
	p.selectionSet = true
	p.selecting = true
	return true
}

// HandleMouseDrag updates an active request-changes text selection.
func (p *PlanHandoffInline) HandleMouseDrag(x, y int) bool {
	if !p.selecting {
		return false
	}
	point, editor, ok := p.selectionPointAt(x, y, true)
	if !ok {
		return false
	}
	p.editor = editor
	p.selectionHead = point
	return true
}

// HandleMouseRelease finishes selection and copies non-empty text.
func (p *PlanHandoffInline) HandleMouseRelease(x, y int) (bool, tea.Cmd) {
	if !p.selecting {
		return false, nil
	}
	p.HandleMouseDrag(x, y)
	p.selecting = false
	selected := p.SelectedText()
	if selected == "" {
		return true, nil
	}
	return true, common.CopyToClipboard(selected, "Selected text copied to clipboard")
}

// SelectedText returns the current request-changes selection.
func (p *PlanHandoffInline) SelectedText() string {
	if !p.selectionSet || p.selectionAnchor.offset == p.selectionHead.offset {
		return ""
	}
	start, end := p.selectionAnchor.offset, p.selectionHead.offset
	if start > end {
		start, end = end, start
	}
	value := []rune(p.editor.Value())
	start = min(max(0, start), len(value))
	end = min(max(0, end), len(value))
	return string(value[start:end])
}

func (p *PlanHandoffInline) selectionPointAt(x, y int, clampToArea bool) (planHandoffSelectionPoint, textarea.Model, bool) {
	if !p.editing || p.editorTextArea.Empty() {
		return planHandoffSelectionPoint{}, p.editor, false
	}
	if clampToArea {
		x = min(max(x, p.editorTextArea.Min.X), p.editorTextArea.Max.X)
		y = min(max(y, p.editorTextArea.Min.Y), p.editorTextArea.Max.Y-1)
	} else if !image.Pt(x, y).In(p.editorTextArea) {
		return planHandoffSelectionPoint{}, p.editor, false
	}

	editor := p.editor
	cursor := editor.Cursor()
	if cursor == nil {
		return planHandoffSelectionPoint{}, p.editor, false
	}
	targetRow := y - p.editorTextArea.Min.Y + p.editorScroll
	for cursor.Y < targetRow {
		previousLine, previousInfo := editor.Line(), editor.LineInfo()
		editor.CursorDown()
		cursor = editor.Cursor()
		if editor.Line() == previousLine && editor.LineInfo() == previousInfo {
			break
		}
	}
	for cursor.Y > targetRow {
		previousLine, previousInfo := editor.Line(), editor.LineInfo()
		editor.CursorUp()
		cursor = editor.Cursor()
		if editor.Line() == previousLine && editor.LineInfo() == previousInfo {
			break
		}
	}

	lines := strings.Split(editor.Value(), "\n")
	lineIndex := editor.Line()
	if lineIndex < 0 || lineIndex >= len(lines) {
		return planHandoffSelectionPoint{}, p.editor, false
	}
	line := []rune(lines[lineIndex])
	info := editor.LineInfo()
	segmentStart := min(info.StartColumn, len(line))
	segmentEnd := min(info.StartColumn+info.Width, len(line))
	targetCol := max(0, x-p.editorTextArea.Min.X)
	column := segmentStart + runeIndexAtCell(line[segmentStart:segmentEnd], targetCol)
	editor.SetCursorColumn(column)
	cursor = editor.Cursor()

	offset := column
	for i := 0; i < lineIndex; i++ {
		offset += utf8.RuneCountInString(lines[i]) + 1
	}
	return planHandoffSelectionPoint{
		offset: offset,
		row:    cursor.Y,
		col:    cursor.X,
	}, editor, true
}

func (p *PlanHandoffInline) visualSelectionRange() (planHandoffSelectionPoint, planHandoffSelectionPoint, bool) {
	if !p.selectionSet || p.selectionAnchor.offset == p.selectionHead.offset {
		return planHandoffSelectionPoint{}, planHandoffSelectionPoint{}, false
	}
	if p.selectionAnchor.offset < p.selectionHead.offset {
		return p.selectionAnchor, p.selectionHead, true
	}
	return p.selectionHead, p.selectionAnchor, true
}

func (p *PlanHandoffInline) clearSelection() {
	p.selectionAnchor = planHandoffSelectionPoint{}
	p.selectionHead = planHandoffSelectionPoint{}
	p.selectionSet = false
	p.selecting = false
}

func runeIndexAtCell(runes []rune, cell int) int {
	graphemes := uniseg.NewGraphemes(string(runes))
	runeIndex := 0
	width := 0
	for graphemes.Next() {
		grapheme := graphemes.Str()
		nextWidth := width + graphemes.Width()
		if cell < nextWidth {
			return runeIndex
		}
		width = nextWidth
		runeIndex += utf8.RuneCountInString(grapheme)
	}
	return runeIndex
}

// HandlePaste forwards paste events to the feedback editor.
func (p *PlanHandoffInline) HandlePaste(msg tea.PasteMsg) tea.Cmd {
	if !p.editing {
		return nil
	}
	p.clearSelection()
	previousHeight := p.editor.Height()
	var cmd tea.Cmd
	p.editor, cmd = p.editor.Update(msg)
	p.heightChanged = p.heightChanged || previousHeight != p.editor.Height()
	return cmd
}

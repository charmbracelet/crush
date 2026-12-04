package dialog

import (
	"image"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// YesNo is an inline yes/no confirmation component. For open-ended
// responses, use FreeText instead. Notes can be added via alt+n.
type YesNo struct {
	questionEditor
	Request    question.Question
	selectedNo bool
	focused    bool
	buttons    buttonPointer
	buttonArea image.Rectangle

	keyLeftRight key.Binding
	keyEnter     key.Binding
	keyYes       key.Binding
	keyNo        key.Binding
	keyClose     key.Binding

	lastResponse question.Answer
	lastWidth    int
}

// NewYesNo creates a new inline yes/no question component.
func NewYesNo(sty *styles.Styles, req question.Question) *YesNo {
	return &YesNo{
		questionEditor: newQuestionEditor(sty),
		Request:        req,
		selectedNo:     true, // Default to "No" for safety.
		keyLeftRight:   key.NewBinding(key.WithKeys("left", "right", "h", "l"), key.WithHelp("←/→", "switch")),
		keyEnter:       key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "confirm")),
		keyYes:         key.NewBinding(key.WithKeys("y", "Y"), key.WithHelp("y", "yes")),
		keyNo:          key.NewBinding(key.WithKeys("n", "N"), key.WithHelp("n", "no")),
		keyClose:       CloseKey,
	}
}

// HandleKey processes a key press. done reports the user made a
// choice; handled reports the key was used.
func (d *YesNo) HandleKey(msg tea.KeyPressMsg) (done, handled bool, cmd tea.Cmd) {
	d.buttons.track(msg)
	// Note editor takes priority when active.
	if d.activeNoteKey != "" && d.noteEditor.Focused() {
		cmd, handled := d.handleNoteKey(msg, d.keyClose, d.closeNote)
		if handled {
			return false, true, cmd
		}
	}

	switch {
	case key.Matches(msg, d.keyLeftRight):
		d.selectedNo = !d.selectedNo
		return false, true, nil
	case key.Matches(msg, d.keyEnter):
		d.answer(d.respond(!d.selectedNo))
		return true, true, nil
	case key.Matches(msg, d.keyYes):
		d.answer(d.respond(true))
		return true, true, nil
	case key.Matches(msg, d.keyNo):
		d.answer(d.respond(false))
		return true, true, nil
	case key.Matches(msg, d.keyNote):
		return false, true, d.openNote(question.QuestionNoteKey)
	}
	return false, false, nil
}

func (d *YesNo) answer(resp question.Answer) {
	d.lastResponse = resp
}

// Response returns the last response. Used by QuestionForm to
// collect answers from child components.
// Response returns the current answer, reflecting live selection
// state so that tabbing away preserves the choice.
func (d *YesNo) Response() question.Answer { return d.respond(!d.selectedNo) }

// GetRequest returns the underlying question request.
func (d *YesNo) GetRequest() question.Question { return d.Request }

// ShortHelp returns key bindings for the status bar help display.
func (d *YesNo) ShortHelp() []key.Binding {
	if d.activeNoteKey != "" && d.noteEditor.Focused() {
		return []key.Binding{backKey, key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "save note"))}
	}
	return []key.Binding{d.keyLeftRight, d.keyEnter, d.keyYes, d.keyNo, d.keyNote}
}

func (d *YesNo) respond(yes bool) question.Answer {
	resp := question.Answer{
		QuestionID: d.Request.ID,
		Yes:        &yes,
	}
	resp.Notes = d.responseNotes()
	return resp
}

// Height returns the visual height at the default max width.
// Pure function — no render-time state.
func (d *YesNo) Height(width int) int {
	w := width
	if w <= 0 {
		w = d.lastWidth
	}
	if w <= 0 {
		w = choiceListMaxWidth
	}
	h := lipgloss.Height(questionHeader(d.Styles, d.focused, d.Request.Text, w)) // question
	h++                                                                          // blank
	if d.Request.Description != "" {
		h += lipgloss.Height(questionDescription(d.Styles, d.Request.Description, w))
		h++ // blank
	}
	h++ // buttons
	// Note height if present.
	if d.activeNoteKey != "" && d.noteEditor.Focused() {
		h++ // blank separator before note editor
		h += d.noteEditor.Height()
	} else if nh := d.savedNoteHeight(question.QuestionNoteKey, w); nh > 0 {
		h++     // blank separator
		h += nh // saved note text, wrapped
	}
	h++ // trailing blank for bottom padding
	return h
}

// yesNoFit is which parts of a yes/no question fit a given height.
type yesNoFit struct {
	questionRows int  // header rows drawn, from the top
	spaceAfterQ  bool // blank row below the question
	description  bool // description and the blank row below it
	spaceBefore  bool // blank row above the note
	noteRows     int  // note rows drawn, from the top
}

// fitYesNo decides what a yes/no question draws in height rows. The
// buttons and the question come first, then the note; the
// description goes first as rows run out, then the blank spacers
// one at a time, then the note and the question's trailing lines.
func fitYesNo(height, questionRows, descRows, noteRows int) yesNoFit {
	f := yesNoFit{
		questionRows: questionRows,
		spaceAfterQ:  true,
		description:  descRows > 0,
		spaceBefore:  noteRows > 0,
		noteRows:     noteRows,
	}
	rows := func() int {
		n := f.questionRows + 1 + f.noteRows
		if f.spaceAfterQ {
			n++
		}
		if f.description {
			n += descRows + 1
		}
		if f.spaceBefore {
			n++
		}
		return n
	}
	for _, drop := range []func(){
		func() { f.description = false },
		func() { f.spaceBefore = false },
		func() { f.spaceAfterQ = false },
	} {
		if rows() <= height {
			return f
		}
		drop()
	}
	f.noteRows = max(0, min(f.noteRows, height-1-f.questionRows))
	f.questionRows = max(0, min(f.questionRows, height-1))
	return f
}

// Draw renders the yes/no question directly to screen, fitting it to
// the area. Returns the cursor position when the note editor is
// active and visible, or nil.
func (d *YesNo) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	d.lastWidth = area.Dx()
	d.buttons.hits = nil
	d.buttonArea = image.Rectangle{}
	d.noteSelection.area = image.Rectangle{}
	if area.Dy() <= 0 || area.Dx() <= 0 {
		return nil
	}

	header := strings.Split(questionHeader(d.Styles, d.focused, d.Request.Text, area.Dx()), "\n")
	var desc []string
	if d.Request.Description != "" {
		desc = strings.Split(questionDescription(d.Styles, d.Request.Description, area.Dx()), "\n")
	}
	note, noteCur := d.standaloneNoteLines(area.Dx(), question.QuestionNoteKey)
	fit := fitYesNo(area.Dy(), len(header), len(desc), len(note))

	y := area.Min.Y
	drawRows := func(rows []string) {
		for _, ln := range rows {
			drawStyledText(scr, image.Rect(area.Min.X, y, area.Max.X, y+1), ln)
			y++
		}
	}

	drawRows(header[:fit.questionRows])
	if fit.spaceAfterQ {
		y++
	}
	if fit.description {
		drawRows(desc)
		y++
	}

	buttonOpts := []common.ButtonOpts{
		{Text: "Yes", Selected: !d.selectedNo, Padding: 3, UnderlineIndex: 0},
		{Text: "No", Selected: d.selectedNo, Padding: 3, UnderlineIndex: 0},
	}
	d.buttons.hits = common.ButtonHitCompositor(d.Styles, buttonOpts, " ", area.Min.X, y)
	d.buttonArea = image.Rect(area.Min.X, y, area.Max.X, y+1).Intersect(area)
	buttons := common.ButtonGroup(d.Styles, buttonOpts, " ")
	y += drawStyledText(scr, image.Rect(area.Min.X, y, area.Max.X, y+1), buttons)
	d.buttons.paint(scr, d.Styles, buttonOpts, d.buttonArea)

	// Draw note editor or saved note.
	if fit.spaceBefore {
		y++
	}
	noteTop := y - area.Min.Y
	if d.activeNoteKey != "" && d.noteEditor.Focused() {
		const notePrefixWidth = 2 // "> "
		d.noteSelection.place(image.Pt(area.Min.X+notePrefixWidth, y), d.noteEditor.Width(), d.noteEditor.Height(), image.Rect(area.Min.X, y, area.Max.X, y+fit.noteRows))
	}
	drawRows(note[:fit.noteRows])
	if noteCur == nil || noteCur.Y >= fit.noteRows {
		return nil
	}
	noteCur.Y += noteTop
	noteCur.X = min(noteCur.X, area.Dx()-1)
	return noteCur
}

// HeightChanged always returns false — Height is now pure.
func (d *YesNo) HeightChanged() bool { return false }

// SetFocused updates the icon style based on whether the editor
// area is focused.
func (d *YesNo) SetFocused(focused bool) {
	d.focused = focused
	if !focused {
		d.cancelSelection()
		d.closeNote()
	}
}

// HandleScrollbar releases text capture and hit geometry on blur or resize.
func (d *YesNo) HandleScrollbar(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.BlurMsg, tea.WindowSizeMsg:
		d.buttons.track(msg)
		d.cancelSelection()
		d.buttons.hits = nil
		d.buttonArea = image.Rectangle{}
	}
	return false
}

// SetHover updates the hover position for button highlighting.
func (d *YesNo) SetHover(x, y int) { d.buttons.hover(x, y) }

// HandlePaste forwards paste events to the note editor textarea.
func (d *YesNo) HandlePaste(msg tea.PasteMsg) tea.Cmd {
	d.buttons.track(msg)
	return d.handlePaste(msg)
}

// HandleMouseClick implements [questionResponder]. Its buttons act on
// release; see [YesNo.pressButton].
func (d *YesNo) HandleMouseClick(x, y int) (bool, bool) { return false, false }

// pressButton starts a press on Yes or No and reports whether it landed on
// one.
func (d *YesNo) pressButton(x, y int) bool {
	return image.Pt(x, y).In(d.buttonArea) && d.buttons.press(x, y)
}

// releaseButton answers with the button a press was released over.
func (d *YesNo) releaseButton(x, y int) (bool, bool) {
	index := d.buttons.release(x, y)
	if !image.Pt(x, y).In(d.buttonArea) {
		return false, false
	}
	switch index {
	case 0: // Yes
		d.closeNote()
		d.selectedNo = false
		d.answer(d.respond(true))
		return true, true
	case 1: // No
		d.closeNote()
		d.selectedNo = true
		d.answer(d.respond(false))
		return true, true
	}
	return false, false
}

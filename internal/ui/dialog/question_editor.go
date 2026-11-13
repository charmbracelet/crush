package dialog

import (
	"image"
	"maps"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// newQuestionTextarea creates a configured textarea for question
// input. All question textareas share the same base configuration;
// only placeholder and char limit vary.
func newQuestionTextarea(sty *styles.Styles, placeholder string, charLimit int) textarea.Model {
	ta := textarea.New()
	ta.SetStyles(questionTextareaStyles(sty))
	ta.Placeholder = placeholder
	ta.ShowLineNumbers = false
	ta.CharLimit = charLimit
	ta.MaxWidth = choiceListMaxWidth
	ta.SetVirtualCursor(false)
	ta.DynamicHeight = true
	ta.MinHeight = 1
	ta.MaxHeight = 3
	ta.SetHeight(1)
	ta.SetPromptFunc(0, func(textarea.PromptInfo) string { return "" })
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithDisabled())
	ta.Blur()
	return ta
}

// questionTextareaStyles returns the styles of a question textarea.
func questionTextareaStyles(sty *styles.Styles) textarea.Styles {
	taStyles := sty.Editor.Textarea
	taStyles.Cursor.Color = sty.Editor.QuestionCursorBar.GetForeground()
	return taStyles
}

// questionEditor owns the fill-in textarea, note editor, and notes
// map shared across all question component types. Components embed
// this struct and call its methods instead of reimplementing editor
// logic.
type questionEditor struct {
	Styles *styles.Styles

	fillIn        textarea.Model
	noteEditor    textarea.Model
	activeNoteKey string // non-empty when a note editor is open
	notes         map[string]string
	fillSelection questionSelection
	noteSelection questionSelection

	keyNote key.Binding
	navUp   key.Binding
	navDown key.Binding
}

// newQuestionEditor creates a questionEditor with configured
// fill-in and note textareas.
func newQuestionEditor(sty *styles.Styles) questionEditor {
	return questionEditor{
		Styles:     sty,
		fillIn:     newQuestionTextarea(sty, "Something else?", 500),
		noteEditor: newQuestionTextarea(sty, "Add a note...", 300),
		notes:      make(map[string]string),
		keyNote:    key.NewBinding(key.WithKeys("alt+n"), key.WithHelp("alt+n", "note")),
		navUp:      key.NewBinding(key.WithKeys("up"), key.WithHelp("↑", "up")),
		navDown:    key.NewBinding(key.WithKeys("down"), key.WithHelp("↓", "down")),
	}
}

// openNote opens the note editor for the given key, pre-populating
// it with any existing note text.
func (e *questionEditor) openNote(noteKey string) tea.Cmd {
	if e.activeNoteKey != "" {
		e.closeNote()
	}
	e.fillIn.Blur()
	e.activeNoteKey = noteKey
	if existing, ok := e.notes[noteKey]; ok {
		e.noteEditor.SetValue(existing)
	} else {
		e.noteEditor.Reset()
	}
	return e.noteEditor.Focus()
}

// closeNote saves the current note text and closes the editor.
func (e *questionEditor) closeNote() {
	if e.activeNoteKey == "" {
		return
	}
	e.commitDraft(e.notes)
	e.activeNoteKey = ""
	e.noteEditor.Blur()
	e.noteSelection.cancel(&e.noteEditor)
}

// questionSelection translates screen coordinates into a Bubbles textarea.
// Keep the unclipped origin when the first textarea row scrolls out of view.
type questionSelection struct {
	origin image.Point
	area   image.Rectangle
	active bool
}

func (s *questionSelection) place(origin image.Point, width, height int, viewport image.Rectangle) {
	s.origin = origin
	s.area = image.Rectangle{Min: origin, Max: origin.Add(image.Pt(max(0, width), max(0, height)))}.Intersect(viewport)
}

func (s *questionSelection) begin(editor *textarea.Model, x, y int) bool {
	if !image.Pt(x, y).In(s.area) {
		return false
	}
	editor.Focus()
	editor.BeginSelection(x-s.origin.X, y-s.origin.Y)
	s.active = true
	return true
}

func (s *questionSelection) drag(editor *textarea.Model, x, y int) bool {
	if !s.active {
		return false
	}
	editor.ExtendSelection(x-s.origin.X, y-s.origin.Y)
	return true
}

func (s *questionSelection) release(editor *textarea.Model, x, y int) bool {
	if !s.drag(editor, x, y) {
		return false
	}
	editor.EndSelection()
	s.active = false
	return true
}

func (s *questionSelection) cancel(editor *textarea.Model) {
	editor.EndSelection()
	s.active = false
	s.area = image.Rectangle{}
}

// HandleMouseDown starts selection in the visible fill-in or note textarea.
func (e *questionEditor) HandleMouseDown(x, y int) bool {
	return e.noteSelection.begin(&e.noteEditor, x, y) || e.fillSelection.begin(&e.fillIn, x, y)
}

// HandleMouseDrag extends the current textarea selection.
func (e *questionEditor) HandleMouseDrag(x, y int) bool {
	return e.noteSelection.drag(&e.noteEditor, x, y) || e.fillSelection.drag(&e.fillIn, x, y)
}

// HandleMouseRelease keeps selected text available for copy or replacement.
func (e *questionEditor) HandleMouseRelease(x, y int) (bool, tea.Cmd) {
	return e.noteSelection.release(&e.noteEditor, x, y) || e.fillSelection.release(&e.fillIn, x, y), nil
}

func (e *questionEditor) cancelSelection() {
	e.noteSelection.cancel(&e.noteEditor)
	e.fillSelection.cancel(&e.fillIn)
}

// commitDraft stores the open note's draft in notes, or removes its note
// when the draft is blank.
func (e *questionEditor) commitDraft(notes map[string]string) {
	if value := strings.TrimSpace(e.noteEditor.Value()); value != "" {
		notes[e.activeNoteKey] = value
	} else {
		delete(notes, e.activeNoteKey)
	}
}

// responseNotes includes the active draft without changing editor state.
func (e *questionEditor) responseNotes() map[string]string {
	notes := make(map[string]string, len(e.notes)+1)
	maps.Copy(notes, e.notes)
	if e.activeNoteKey != "" {
		e.commitDraft(notes)
	}
	if len(notes) == 0 {
		return nil
	}
	return notes
}

// handleNoteKey processes keys when the note editor is focused.
// Returns (cmd, handled). When handled is true the caller should
// not process the key further. onClose is called for the close
// key so the caller can control what happens after closing.
func (e *questionEditor) handleNoteKey(msg tea.KeyPressMsg, closeKey key.Binding, onClose func()) (tea.Cmd, bool) {
	switch {
	case key.Matches(msg, closeKey):
		onClose()
		return nil, true
	case key.Matches(msg, e.navUp), key.Matches(msg, e.navDown):
		onClose()
		return nil, false
	default:
		if key.Matches(msg, key.NewBinding(key.WithKeys("enter"))) {
			onClose()
			return nil, true
		}
		var cmd tea.Cmd
		e.noteEditor, cmd = e.noteEditor.Update(msg)
		return cmd, true
	}
}

// Editing reports whether a textarea (the fill-in or an open note
// editor) is actively being edited. QuestionForm uses it to
// suspend its tab-navigation bindings so characters like [ and ]
// reach the input instead of switching tabs.
func (e *questionEditor) Editing() bool {
	return e.fillIn.Focused() || (e.activeNoteKey != "" && e.noteEditor.Focused())
}

// handlePaste forwards a paste message to the currently focused
// textarea (note editor or fill-in). Returns nil if no textarea
// is focused.
func (e *questionEditor) handlePaste(msg tea.PasteMsg) tea.Cmd {
	if e.activeNoteKey != "" && e.noteEditor.Focused() {
		var cmd tea.Cmd
		e.noteEditor, cmd = e.noteEditor.Update(msg)
		return cmd
	}
	if e.fillIn.Focused() {
		var cmd tea.Cmd
		e.fillIn, cmd = e.fillIn.Update(msg)
		return cmd
	}
	return nil
}

// drawFillIn appends fill-in rows to lines. When focused, renders
// the live textarea; otherwise shows saved text or placeholder.
// styleFilled controls whether non-empty fill-in text gets the
// selected (pink) style. Pass true for single-choice where the
// fill-in IS the answer; false for multi-choice where it's supplementary.
func (e *questionEditor) drawFillIn(lines *[]contentLine, innerWidth int, bar, fillPrefix string, isActive bool, styleFilled bool) {
	bodyStyle := e.Styles.Editor.QuestionBody
	prefixWidth := lipgloss.Width(fillPrefix)
	e.fillIn.SetWidth(innerWidth - 2 - prefixWidth)

	if isActive && e.fillIn.Focused() {
		for j, tl := range hangIndent(fillPrefix, strings.Split(e.fillIn.View(), "\n")) {
			// The prompt leads only the first row, but the bar runs the
			// whole height: a typed answer that spans lines is one item,
			// and a gutter that stops partway reads as several.
			*lines = append(*lines, contentLine{text: bar + tl, fillInRow: j == 0, cursorItem: true, choiceIdx: -1, textarea: true})
		}
		return
	}

	val := strings.TrimSpace(e.fillIn.Value())
	if val != "" {
		style := e.Styles.Editor.QuestionUnselected
		if styleFilled {
			style = e.Styles.Editor.QuestionSelected
		}
		// Wrap the saved answer under its prompt so a long one stays
		// readable instead of being clipped at the edge.
		for _, ln := range wrapHanging(val, innerWidth-lipgloss.Width(bar), fillPrefix, style) {
			*lines = append(*lines, contentLine{text: bar + ln, cursorItem: isActive, choiceIdx: -1})
		}
		return
	}
	*lines = append(*lines, contentLine{text: bar + fillPrefix + bodyStyle.Render("Something else?"), cursorItem: isActive, choiceIdx: -1})
}

// drawNote appends note rows to lines for the given key. When the
// note editor is active, renders the live textarea; otherwise shows
// saved note text or nothing.
func (e *questionEditor) drawNote(lines *[]contentLine, innerWidth int, bar, noteKey string, isActive bool) {
	noteStyle := e.Styles.Editor.QuestionNote
	isEditing := e.activeNoteKey == noteKey && e.noteEditor.Focused()
	const notePrefix = "> "

	if isEditing && e.noteEditor.Focused() {
		prefixWidth := lipgloss.Width(notePrefix)
		e.noteEditor.SetWidth(innerWidth - 2 - prefixWidth)
		for j, tl := range hangIndent(notePrefix, strings.Split(e.noteEditor.View(), "\n")) {
			// As with the fill-in: prompt on the first row, bar on all
			// of them.
			*lines = append(*lines, contentLine{text: bar + tl, noteRow: j == 0, noteKey: noteKey, cursorItem: true, choiceIdx: -1, textarea: true})
		}
		return
	}

	if saved, ok := e.notes[noteKey]; ok && saved != "" {
		for _, ln := range wrapHanging(saved, innerWidth-lipgloss.Width(bar), notePrefix, noteStyle) {
			*lines = append(*lines, contentLine{text: bar + ln, noteKey: noteKey, cursorItem: isActive, choiceIdx: -1})
		}
	}
}

// savedNoteHeight returns the rows a saved note occupies when drawn
// as a standalone note at width.
func (e *questionEditor) savedNoteHeight(noteKey string, width int) int {
	saved, ok := e.notes[noteKey]
	if !ok || saved == "" {
		return 0
	}
	const notePrefix = "> "
	return len(wrapLines(saved, width-lipgloss.Width(notePrefix)))
}

// fillInCursor returns the hardware cursor position for the fill-in
// textarea when it's focused. Coordinates are relative to the content area.
func (e *questionEditor) fillInCursor(screenRow, prefixWidth int) *tea.Cursor {
	if !e.fillIn.Focused() {
		return nil
	}
	tc := e.fillIn.Cursor()
	if tc == nil {
		return nil
	}
	tc.X += 2 + prefixWidth
	tc.Y += screenRow
	return tc
}

// noteCursor returns the hardware cursor position for the note
// editor when it's focused.
func (e *questionEditor) noteCursor(screenRow, prefixWidth int) *tea.Cursor {
	if !e.noteEditor.Focused() {
		return nil
	}
	tc := e.noteEditor.Cursor()
	if tc == nil {
		return nil
	}
	tc.X += 2 + prefixWidth
	tc.Y += screenRow
	return tc
}

// standaloneNoteLines renders the note editor or saved note for
// noteKey as rows at width, without the blank row that separates it
// from the content above. cur is the editor cursor relative to the
// first row, or nil when no editor is focused.
func (e *questionEditor) standaloneNoteLines(width int, noteKey string) (lines []string, cur *tea.Cursor) {
	const notePrefix = "> "
	if e.activeNoteKey != "" && e.noteEditor.Focused() {
		prefixWidth := lipgloss.Width(notePrefix)
		e.noteEditor.SetWidth(width - 2 - prefixWidth)
		if tc := e.noteEditor.Cursor(); tc != nil {
			tc.X += prefixWidth
			cur = tc
		}
		return hangIndent(notePrefix, strings.Split(e.noteEditor.View(), "\n")), cur
	}
	if saved, ok := e.notes[noteKey]; ok && saved != "" {
		return wrapHanging(saved, width, notePrefix, e.Styles.Editor.QuestionNote), nil
	}
	return nil, nil
}

// drawStandaloneNote draws a note editor or saved note directly
// onto the screen (not via line list). Used by YesNo which doesn't
// use the line-list model. Returns the cursor or nil.
func (e *questionEditor) drawStandaloneNote(scr uv.Screen, area uv.Rectangle, y int, noteKey string) (*tea.Cursor, int) {
	const notePrefix = "> "

	if e.activeNoteKey != "" && e.noteEditor.Focused() {
		y++
		prefixWidth := lipgloss.Width(notePrefix)
		e.noteEditor.SetWidth(area.Dx() - 2 - prefixWidth)
		noteView := e.noteEditor.View()
		var cur *tea.Cursor
		for j, text := range hangIndent(notePrefix, strings.Split(noteView, "\n")) {
			lines := drawStyledText(scr, image.Rect(area.Min.X, y, area.Max.X, y+1), text)
			if j == 0 {
				if tc := e.noteEditor.Cursor(); tc != nil {
					tc.X += prefixWidth
					tc.Y += y - area.Min.Y
					cur = tc
				}
			}
			y += lines
		}
		return cur, y
	}

	if saved, ok := e.notes[noteKey]; ok && saved != "" {
		y++
		noteStyle := e.Styles.Editor.QuestionNote
		for _, ln := range wrapHanging(saved, area.Dx(), notePrefix, noteStyle) {
			drawStyledText(scr, image.Rect(area.Min.X, y, area.Max.X, y+1), ln)
			y++
		}
	}

	return nil, y
}

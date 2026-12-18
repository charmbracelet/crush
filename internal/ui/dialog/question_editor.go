package dialog

import (
	"image"
	"maps"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	k "github.com/charmbracelet/crush/internal/keybinds"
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

// Keys of the question dialogs. The question_note keys apply while a
// textarea (a note or a free-text answer) is being typed in.
var (
	questionUpKey      = k.Keybind("question.up", "up", "k")
	questionDownKey    = k.Keybind("question.down", "down", "j")
	questionSelectKey  = k.Keybind("question.select", "enter")
	questionCloseKey   = k.Keybind("question.close", "esc", "alt+esc")
	questionYesKey     = k.Keybind("question.yes", "y", "Y")
	questionNoKey      = k.Keybind("question.no", "n", "N")
	questionSwitchKey  = k.Keybind("question.switch", "left", "right", "h", "l")
	questionToggleKey  = k.Keybind("question.toggle", " ", "space")
	questionNoteKey    = k.Keybind("question.note", "alt+n")
	questionPrevTabKey = k.Keybind("question.prev_tab", "[", "ctrl+left")
	questionNextTabKey = k.Keybind("question.next_tab", "]", "ctrl+right")

	questionNoteSelectKey   = k.Keybind("question_note.select", "enter")
	questionNoteNewlineKey  = k.Keybind("question_note.newline", "ctrl+j", "shift+enter", "alt+enter")
	questionNoteExitUpKey   = k.Keybind("question_note.exit_up", "up")
	questionNoteExitDownKey = k.Keybind("question_note.exit_down", "down")
	questionNoteCloseKey    = k.Keybind("question_note.close", "esc", "alt+esc")
)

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
		keyNote:    questionNoteKey.Binding("note"),
		navUp:      questionNoteExitUpKey.Binding("up"),
		navDown:    questionNoteExitDownKey.Binding("down"),
	}
}

// openNote opens the note editor for the given key, pre-populating
// it with any existing note text.
func (e *questionEditor) openNote(noteKey string) tea.Cmd {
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
		if questionNoteSelectKey.Matches(msg) {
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

	if isActive && e.fillIn.Focused() {
		e.fillIn.SetWidth(innerWidth - 2 - prefixWidth)
		for j, tl := range hangIndent(fillPrefix, strings.Split(e.fillIn.View(), "\n")) {
			// The prompt leads only the first row, but the bar runs the
			// whole height: a typed answer that spans lines is one item,
			// and a gutter that stops partway reads as several.
			*lines = append(*lines, contentLine{text: bar + tl, fillInRow: j == 0, cursorItem: true, choiceIdx: -1})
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
			*lines = append(*lines, contentLine{text: bar + tl, noteRow: j == 0, cursorItem: true, choiceIdx: -1})
		}
		return
	}

	if saved, ok := e.notes[noteKey]; ok && saved != "" {
		for _, ln := range wrapHanging(saved, innerWidth-lipgloss.Width(bar), notePrefix, noteStyle) {
			*lines = append(*lines, contentLine{text: bar + ln, cursorItem: isActive, choiceIdx: -1})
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
// textarea when it's focused. areaMinX is the left edge of the
// content area; prefixWidth is the visual width of the "> " prompt.
func (e *questionEditor) fillInCursor(screenRow, areaMinX, prefixWidth int) *tea.Cursor {
	if !e.fillIn.Focused() {
		return nil
	}
	tc := e.fillIn.Cursor()
	if tc == nil {
		return nil
	}
	tc.X += areaMinX + 1 + prefixWidth
	tc.Y += screenRow
	return tc
}

// noteCursor returns the hardware cursor position for the note
// editor when it's focused.
func (e *questionEditor) noteCursor(screenRow, areaMinX, prefixWidth int) *tea.Cursor {
	if !e.noteEditor.Focused() {
		return nil
	}
	tc := e.noteEditor.Cursor()
	if tc == nil {
		return nil
	}
	tc.X += areaMinX + 1 + prefixWidth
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

package dialog

import (
	"image"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
)

// FreeText is an open-ended text input component for questions
// that need a narrative answer rather than a selection.
type FreeText struct {
	scrollbar
	Styles  *styles.Styles
	Request question.Question
	focused bool

	editor       textarea.Model
	selection    questionSelection
	scrollOffset int // lines scrolled past the top of the textarea viewport
	keyEnter     key.Binding
	keyNewline   key.Binding
	keyClose     key.Binding
	keyEdit      key.Binding

	lastResponse question.Answer
	lastWidth    int
}

// freeTextMinEditorHeight and freeTextMaxEditorHeight bound the
// answer textarea. It starts at the minimum and, when the form has
// taller sibling tabs, grows at draw time to fill the shared form
// height, capped at the maximum.
const (
	freeTextMinEditorHeight = 3
	freeTextMaxEditorHeight = 6
)

// NewFreeText creates a new free-text question component.
func NewFreeText(sty *styles.Styles, req question.Question) *FreeText {
	ta := newQuestionTextarea(sty, "Type your answer...", 1000)
	ta.DynamicHeight = false
	ta.MinHeight = freeTextMinEditorHeight
	ta.MaxHeight = freeTextMaxEditorHeight
	ta.SetHeight(freeTextMinEditorHeight)

	return &FreeText{
		Styles:   sty,
		Request:  req,
		editor:   ta,
		keyEnter: key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "submit")),
		// Hint ctrl+j like the main editor and plan feedback: it works
		// in every terminal, where shift+enter needs extended key reports.
		keyNewline: key.NewBinding(key.WithKeys("shift+enter", "alt+enter", "ctrl+j"), key.WithHelp("ctrl+j", "newline")),
		keyClose:   CloseKey,
		keyEdit:    key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "edit")),
	}
}

// HandleKey processes a key press. done reports the user submitted
// an answer; handled reports the key was used.
//
// The editor has two states. While editing, keys go to the textarea
// and esc returns to selection, keeping the typed text. While not
// editing, enter activates the editor, esc is left unused so it
// cancels the batch, and form-level keys such as [ and ] stay
// available.
func (d *FreeText) HandleKey(msg tea.KeyPressMsg) (done, handled bool, cmd tea.Cmd) {
	d.handleMsg(msg)
	if !d.editor.Focused() {
		if key.Matches(msg, d.keyEnter) {
			return false, true, d.editor.Focus()
		}
		return false, false, nil
	}
	switch {
	case key.Matches(msg, d.keyClose):
		d.editor.Blur()
		return false, true, nil
	case key.Matches(msg, d.keyEnter):
		val := strings.TrimSpace(d.editor.Value())
		if val != "" {
			d.answer(question.Answer{
				QuestionID: d.Request.ID,
				FillInText: val,
			})
			return true, true, nil
		}
		return false, true, nil
	case key.Matches(msg, d.keyNewline):
		d.editor.InsertRune('\n')
		return false, true, nil
	default:
		d.editor, cmd = d.editor.Update(msg)
		return false, true, cmd
	}
}

func (d *FreeText) answer(resp question.Answer) {
	d.lastResponse = resp
}

// Editing reports whether the answer editor is actively being
// edited. QuestionForm uses it to suspend its tab-navigation
// bindings so characters like [ and ] reach the editor.
func (d *FreeText) Editing() bool { return d.editor.Focused() }

// Response returns the current answer, including any unsaved
// editor content so that tabbing away preserves typed text.
func (d *FreeText) Response() question.Answer {
	if val := strings.TrimSpace(d.editor.Value()); val != "" {
		return question.Answer{QuestionID: d.Request.ID, FillInText: val}
	}
	return d.lastResponse
}

// GetRequest returns the underlying question request.
func (d *FreeText) GetRequest() question.Question { return d.Request }

// ShortHelp returns key bindings for the status bar.
func (d *FreeText) ShortHelp() []key.Binding {
	if !d.editor.Focused() {
		return []key.Binding{d.keyEdit}
	}
	return []key.Binding{d.keyEnter, d.keyNewline, backKey}
}

// Height returns the visual height at the default max width.
func (d *FreeText) Height(width int) int {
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
	h += freeTextMinEditorHeight // textarea (minimum; grows to fill at draw time)
	h++                          // trailing blank for bottom padding
	return h
}

// Draw renders the free-text question directly to screen.
// Returns the cursor position, or nil.
//
// The question header, description, and textarea share a single
// scroll buffer so the title scrolls away as the answer grows,
// matching the choice and confirm components. This keeps the
// textarea from being permanently squeezed by fixed header rows.
func (d *FreeText) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	d.lastWidth = area.Dx()
	viewport := area.Dy()

	barActive := d.Styles.Editor.QuestionCursorBar.Render("┃ ")
	const barInactive = "  "
	bar := barInactive
	if d.focused {
		bar = barActive
	}
	prefixWidth := lipgloss.Width(bar)
	// ftLine is a single buffer row. cursorX >= 0 marks the row
	// carrying the textarea cursor and its column (incl. prefix).
	type ftLine struct {
		text    string
		cursorX int
	}

	// build renders the full content (header, description, textarea)
	// into a flat line buffer at the given content width. Returns
	// the buffer and the row index of the cursor (-1 if none).
	build := func(contentWidth int) ([]ftLine, int) {
		var lines []ftLine
		cursorRow := -1

		header := questionHeader(d.Styles, d.focused, d.Request.Text, contentWidth)
		for _, l := range strings.Split(header, "\n") {
			lines = append(lines, ftLine{text: l, cursorX: -1})
		}
		lines = append(lines, ftLine{cursorX: -1}) // blank

		if d.Request.Description != "" {
			desc := questionDescription(d.Styles, d.Request.Description, contentWidth)
			for _, l := range strings.Split(desc, "\n") {
				lines = append(lines, ftLine{text: l, cursorX: -1})
			}
			lines = append(lines, ftLine{cursorX: -1}) // blank
		}

		// Grow the textarea to fill the form height, bounded by the
		// min and max editor heights.
		headerLines := len(lines)
		d.selection.origin = image.Pt(area.Min.X+prefixWidth, area.Min.Y+headerLines)
		fill := viewport - headerLines - 1 // -1 for trailing padding
		available := min(freeTextMaxEditorHeight, max(freeTextMinEditorHeight, fill))
		d.editor.SetHeight(available)
		d.editor.SetWidth(contentWidth - 2 - prefixWidth)
		tc := d.editor.Cursor()
		for j, ln := range strings.Split(d.editor.View(), "\n") {
			text := bar + ln
			cursorX := -1
			if tc != nil && tc.Y == j {
				cursorRow = len(lines)
				cursorX = tc.X + prefixWidth
			}
			lines = append(lines, ftLine{text: text, cursorX: cursorX})
		}
		lines = append(lines, ftLine{cursorX: -1}) // trailing bottom padding, matches Height()
		return lines, cursorRow
	}

	// Build at full width; reserve a scrollbar column and rebuild
	// only if the content overflows the viewport.
	contentWidth := area.Dx()
	lines, cursorRow := build(contentWidth)
	overflow := viewport > 0 && len(lines) > viewport
	if overflow {
		contentWidth--
		lines, cursorRow = build(contentWidth)
	}

	// Clamp scroll, then keep the cursor row visible unless the
	// user is wheel-scrolling.
	maxScroll := max(0, len(lines)-viewport)
	d.scrollOffset = min(max(0, d.scrollOffset), maxScroll)
	if !d.scrolled && cursorRow >= 0 {
		if cursorRow < d.scrollOffset {
			d.scrollOffset = cursorRow
		} else if cursorRow >= d.scrollOffset+viewport {
			d.scrollOffset = cursorRow - viewport + 1
		}
		d.scrollOffset = min(max(0, d.scrollOffset), maxScroll)
	}
	d.selection.origin.Y -= d.scrollOffset
	d.selection.place(d.selection.origin, d.editor.Width(), d.editor.Height(), image.Rect(area.Min.X, area.Min.Y, area.Min.X+contentWidth, area.Max.Y))

	// Blit the visible window and place the cursor. The cursor is
	// returned relative to the area's top-left, matching the
	// InlineEditor contract.
	var cur *tea.Cursor
	baseCursor := d.editor.Cursor()
	for screenRow := range viewport {
		idx := d.scrollOffset + screenRow
		if idx >= len(lines) {
			break
		}
		ln := lines[idx]
		y := area.Min.Y + screenRow
		drawStyledText(scr, image.Rect(area.Min.X, y, area.Min.X+contentWidth, y+1), ln.text)
		if ln.cursorX >= 0 && ln.cursorX < contentWidth && baseCursor != nil {
			c := *baseCursor
			c.X = ln.cursorX
			c.Y = screenRow
			cur = &c
		}
	}

	d.draw(d.Styles, scr, area, len(lines), d.scrollOffset)

	return cur
}

// HandleScrollbar moves the viewport without changing the answer or focus.
func (d *FreeText) HandleScrollbar(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.BlurMsg, tea.WindowSizeMsg:
		d.selection.cancel(&d.editor)
	}
	offset, scroll, handled := d.handleMsg(msg)
	if scroll {
		d.scrollOffset = offset
	}
	if handled {
		d.selection.cancel(&d.editor)
	}
	return handled
}

// HandleMouseDown positions the cursor and starts text selection.
func (d *FreeText) HandleMouseDown(x, y int) bool {
	if !d.selection.begin(&d.editor, x, y) {
		return false
	}
	d.scrolled = false
	return true
}

// HandleMouseDrag extends the selection in the answer textarea.
func (d *FreeText) HandleMouseDrag(x, y int) bool {
	return d.selection.drag(&d.editor, x, y)
}

// HandleMouseRelease retains the selection for copy or replacement.
func (d *FreeText) HandleMouseRelease(x, y int) (bool, tea.Cmd) {
	return d.selection.release(&d.editor, x, y), nil
}

// HeightChanged reports whether the textarea height changed.
func (d *FreeText) HeightChanged() bool { return false }

// SetFocused updates focus state.
func (d *FreeText) SetFocused(focused bool) {
	d.focused = focused
	if focused {
		d.editor.Focus()
	} else {
		d.selection.cancel(&d.editor)
		d.editor.Blur()
	}
}

// SetHover is a no-op for free text questions.
func (d *FreeText) SetHover(x, y int) {}

// HandleMouseClick is a no-op for free text questions.
func (d *FreeText) HandleMouseClick(x, y int) (bool, bool) { return false, false }

// HandleWheel scrolls the textarea viewport.
func (d *FreeText) HandleWheel(deltaX, deltaY float64) {
	if deltaY != 0 {
		d.selection.cancel(&d.editor)
		d.scrollOffset += int(deltaY)
		d.scrolled = true
	}
}

// HandlePaste forwards paste events to the editor textarea.
func (d *FreeText) HandlePaste(msg tea.PasteMsg) tea.Cmd {
	d.handleMsg(msg)
	var cmd tea.Cmd
	d.editor, cmd = d.editor.Update(msg)
	return cmd
}

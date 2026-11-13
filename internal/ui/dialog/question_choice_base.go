package dialog

import (
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// choiceListMaxWidth is the maximum content width for choice
// question components.
const choiceListMaxWidth = 120

// questionIconPrompt returns the themed question icon based on
// focus state. Shared by all question component types.
func questionIconPrompt(sty *styles.Styles, focused bool) string {
	if focused {
		return sty.Editor.PromptQuestionIconFocused.Render()
	}
	return sty.Editor.PromptQuestionIconBlurred.Render()
}

// choiceList is the shared base for single-choice and multi-choice
// question components. It embeds questionEditor for fill-in, notes,
// and editor handling. Concrete types embed it and only implement
// selection semantics.
// fillInTop is the first content-line index of the fill-in row,
// computed during buildLines. -1 when no fill-in rows exist.
// Used by clampBounds to keep the fill-in visible during wheel
// scrolling without scanning lines on every event.
type choiceList struct {
	questionEditor
	scrollbar
	Request question.Question

	cursorIdx        int
	scrollOffset     int // lines scrolled past the top of the viewport
	focused          bool
	lastWidth        int
	choiceCompositor *lipgloss.Compositor
	suppressScroll   bool // skip scroll clamping after mouse click
	wheelActive      bool // wheel-scroll mode: skip cursor snap until next keyboard nav
	hoverX, hoverY   int  // current mouse position for hover highlight
	hoveredChoice    int  // choice index under mouse, or -1
	mouseActive      bool // true when last interaction was mouse (hover mode)

	// Cached layout for wheel-scroll bounds checking.
	lastLines    []contentLine // last rendered lines from drawContent
	lastViewport int           // last viewport height from drawContent
	contentArea  image.Rectangle
	fillInTop    int // first fill-in row index, or -1
	fillInBottom int // last fill-in row index, or -1
	headerRows   int // rows of the question header in the last build
	regionSkip   int // rows before the scroll region (header and its spacer)

	keyUp    key.Binding
	keyDown  key.Binding
	keyClose key.Binding
}

// numberKeyIndex returns the zero-based choice index for a number
// key press (1-9), or -1 if the key is not a valid shortcut for
// the current choices.
func (c *choiceList) numberKeyIndex(msg tea.KeyPressMsg) int {
	if len(msg.Text) != 1 {
		return -1
	}
	n, err := strconv.Atoi(msg.Text)
	if err != nil || n < 1 || n > len(c.Request.Choices) {
		return -1
	}
	return n - 1
}

// clickedItem moves the cursor to the choice or fill-in at x, y, and gives
// the fill-in focus only when it is the one clicked. A choice's hit area
// covers its open note, so a click there keeps that note open; any other
// note closes. ok is false when the click hits neither.
func (c *choiceList) clickedItem(x, y int) (idx int, ok bool) {
	if c.choiceCompositor == nil {
		return 0, false
	}
	hit := c.choiceCompositor.Hit(x, y)
	if hit.Empty() {
		return 0, false
	}
	if _, err := fmt.Sscanf(hit.ID(), "choice_%d", &idx); err != nil {
		return 0, false
	}
	if idx < 0 {
		return 0, false
	}
	if idx > len(c.Request.Choices) {
		return 0, false
	}
	if idx == len(c.Request.Choices) {
		c.closeNote()
		c.fillIn.Focus()
	} else {
		if c.activeNoteKey != c.Request.Choices[idx].ID {
			c.closeNote()
		}
		c.fillIn.Blur()
	}
	c.cursorIdx = idx
	c.mouseActive = false
	c.suppressScroll = true
	return idx, true
}

// newChoiceList creates a choiceList with a configured fill-in
// textarea and navigation bindings.
func newChoiceList(sty *styles.Styles, req question.Question) choiceList {
	return choiceList{
		questionEditor: newQuestionEditor(sty),
		Request:        req,
		hoveredChoice:  -1,
		hoverX:         -1,
		hoverY:         -1,
		fillInTop:      -1,
		fillInBottom:   -1,
		keyUp:          key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑", "up")),
		keyDown:        key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓", "down")),
		keyClose:       CloseKey,
	}
}

func (c *choiceList) itemCount() int {
	return len(c.Request.Choices) + 1 // +1 for fill-in
}

func (c *choiceList) isFillIn() bool {
	return c.cursorIdx == len(c.Request.Choices)
}

// moveUp moves the cursor up, wrapping around. Closes any active
// note editor since the note context changes with the cursor.
func (c *choiceList) moveUp() {
	c.wheelActive = false
	if c.mouseActive {
		// Adopt the hovered item as the anchor so the first arrow
		// press moves one step above it (hoveredChoice-1). When no
		// choice is hovered, hoveredChoice is -1, so anchor at 0 and
		// wrap to the last item.
		c.cursorIdx = max(c.hoveredChoice, 0)
	}
	c.mouseActive = false
	c.fillIn.Blur()
	if c.activeNoteKey != "" {
		c.closeNote()
	}
	c.cursorIdx--
	if c.cursorIdx < 0 {
		c.cursorIdx = c.itemCount() - 1
	}
}

// moveDown moves the cursor down, wrapping around. Closes any
// active note editor since the note context changes with the cursor.
func (c *choiceList) moveDown() {
	c.wheelActive = false
	if c.mouseActive {
		// Adopt the hovered item as the anchor so the first arrow
		// press moves one step below it (hoveredChoice+1). When no
		// choice is hovered, hoveredChoice is -1, which advances to 0.
		c.cursorIdx = c.hoveredChoice
	}
	c.mouseActive = false
	c.fillIn.Blur()
	if c.activeNoteKey != "" {
		c.closeNote()
	}
	c.cursorIdx++
	if c.cursorIdx >= c.itemCount() {
		c.cursorIdx = 0
	}
}

// adoptHover moves the cursor onto the hovered item and leaves
// hover mode. Call it before a non-directional keyboard action that
// operates on the current cursor (select, toggle, note) so the key
// acts on the item under the mouse rather than a stale cursor.
// Arrow keys handle the hover handoff themselves via moveUp/moveDown.
func (c *choiceList) adoptHover() {
	if c.mouseActive && c.hoveredChoice >= 0 {
		c.cursorIdx = c.hoveredChoice
	}
	c.mouseActive = false
}

// handleFillInKey processes keys when the fill-in textarea is
// focused. Returns (cmd, handled). When handled is true the
// caller should not process the key further.
func (c *choiceList) handleFillInKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	switch {
	case key.Matches(msg, c.keyClose):
		c.fillIn.Blur()
		return nil, true
	case key.Matches(msg, c.navUp):
		// Arrows move relative to the fill-in the user is editing,
		// not a choice the mouse happens to hover, so drop hover mode
		// before navigating.
		c.mouseActive = false
		c.moveUp()
		if c.isFillIn() {
			c.fillIn.Focus()
			return c.fillIn.Focus(), true
		}
		return nil, true
	case key.Matches(msg, c.navDown):
		c.mouseActive = false
		c.moveDown()
		if c.isFillIn() {
			c.fillIn.Focus()
			return c.fillIn.Focus(), true
		}
		return nil, true
	default:
		// Typing is keyboard input, so leave hover mode: the fill-in
		// regains its gutter bar and any hovered choice releases it.
		c.wheelActive = false
		c.mouseActive = false
		var cmd tea.Cmd
		c.fillIn, cmd = c.fillIn.Update(msg)
		return cmd, true
	}
}

// handleNavKey processes up/down navigation keys when the
// fill-in is NOT focused. Returns true if the key was consumed.
func (c *choiceList) handleNavKey(msg tea.KeyPressMsg) bool {
	switch {
	case key.Matches(msg, c.keyUp):
		c.moveUp()
		if c.isFillIn() {
			c.fillIn.Focus()
		}
		return true
	case key.Matches(msg, c.keyDown):
		c.moveDown()
		if c.isFillIn() {
			c.fillIn.Focus()
		}
		return true
	}
	return false
}

// noteKey returns the map key for the currently focused item's
// note. Choices use their ID; the question itself uses [question.QuestionNoteKey].
func (c *choiceList) noteKey() string {
	if c.isFillIn() || c.cursorIdx >= len(c.Request.Choices) {
		return question.QuestionNoteKey
	}
	return c.Request.Choices[c.cursorIdx].ID
}

// contentLine is one visual row of the choice list. text is the
// pre-rendered, pre-styled string for the row. fillInRow marks the
// first row of the focused fill-in textarea, where the hardware
// cursor is placed. noteRow marks the first row of the focused
// note editor.
type contentLine struct {
	text       string
	fillInRow  bool
	noteRow    bool
	noteKey    string
	cursorItem bool // belongs to the currently selected item
	choiceIdx  int  // zero-based choice index, or -1 if not a choice row
}

// newContentLine creates a contentLine with choiceIdx initialized
// to -1 so non-choice rows don't accidentally match choice_0.
func newContentLine(text string) contentLine {
	return contentLine{text: text, choiceIdx: -1}
}

// questionGutter is the indent of everything under a question's
// header (descriptions, choices, editors), matching the choice bar.
const questionGutter = "  "

// questionHeader renders the question icon and text, wrapping the
// text with a hanging indent so continuation lines sit under the
// first word rather than back at the left edge.
func questionHeader(sty *styles.Styles, focused bool, text string, width int) string {
	icon := questionIconPrompt(sty, focused)
	return strings.Join(wrapHanging(text, width, icon, sty.Editor.QuestionUnselected), "\n")
}

// questionDescription renders a question's markdown description at
// width, indented to the gutter so it lines up with the choices and
// editors below it.
func questionDescription(sty *styles.Styles, desc string, width int) string {
	inner := max(1, width-len(questionGutter))
	r := common.MarkdownRenderer(sty, inner)
	mu := common.LockMarkdownRenderer(r)
	mu.Lock()
	out, err := r.Render(desc)
	mu.Unlock()
	if err != nil {
		out = ansi.Wrap(desc, inner, "")
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	for i, l := range lines {
		lines[i] = questionGutter + l
	}
	return strings.Join(lines, "\n")
}

// drawStyledText blits an ANSI-styled string into area and returns
// the number of visual lines it occupies.
func drawStyledText(scr uv.Screen, area uv.Rectangle, text string) int {
	if text == "" {
		return 0
	}
	uv.NewStyledString(text).Draw(scr, area)
	return blockHeight(text)
}

// buildLines renders the entire choice list into a flat slice of
// rows. This is the single source of truth: height is len(lines),
// scrolling is index math over the slice, and drawing blits a
// window of it. itemFn renders a choice's label row(s) as a string.
//
// The final row is always a blank line, giving the list one line of
// bottom padding as real content rather than a phantom offset.
func (c *choiceList) buildLines(innerWidth int, fillInPrefix string, itemFn choiceItemRenderer) []contentLine {
	bodyStyle := c.Styles.Editor.QuestionBody
	barActive := c.Styles.Editor.QuestionCursorBar.Render("┃ ")
	const barInactive = "  "

	var lines []contentLine
	// push appends one row per line of text, flush against the gutter:
	// the question header, its description, and the blank separators.
	push := func(text string) {
		for ln := range strings.SplitSeq(text, "\n") {
			lines = append(lines, newContentLine(ln))
		}
	}

	// Question header + blank separator.
	push(questionHeader(c.Styles, c.focused, c.Request.Text, innerWidth))
	c.headerRows = len(lines)
	push("")

	// Optional markdown description + blank separator.
	if c.Request.Description != "" {
		push(questionDescription(c.Styles, c.Request.Description, innerWidth))
		push("")
	}

	// Choices: label row(s), optional wrapped description, note, blank.
	for i, ch := range c.Request.Choices {
		active := i == c.cursorIdx && !c.mouseActive
		hovered := i == c.hoveredChoice && c.mouseActive
		bar := barInactive
		if active || hovered {
			bar = barActive
		}
		// Hang a rendered block in this choice's gutter, one row per
		// line. The bar goes on every row, so a block that wraps keeps
		// an unbroken gutter rather than marking only its first line.
		hang := func(block string) {
			for ln := range strings.SplitSeq(block, "\n") {
				lines = append(lines, contentLine{text: bar + ln, cursorItem: active, choiceIdx: i})
			}
		}
		hang(itemFn(i, ch, active, innerWidth))
		if ch.Description != "" {
			hang(bodyStyle.Render(ansi.Wrap(ch.Description, innerWidth-lipgloss.Width(bar), "")))
		}

		// Inline note editor or saved note for this choice.
		c.drawNote(&lines, innerWidth, bar, ch.ID, active)

		// Blank separator — tag with current choice index so it's
		// part of the clickable/hoverable zone.
		lines = append(lines, contentLine{text: "", choiceIdx: i})
	}

	// Fill-in: bar and prompt mirror a choice row. The prompt style
	// is supplied by the component via fillInPrefix (pink when the
	// fill-in is the selected item). The bar follows the active/hover
	// state, like choices, rather than staying lit whenever the
	// fill-in merely holds text.
	fillInIdx := len(c.Request.Choices)
	fillActive := c.isFillIn() && !c.mouseActive
	fillHovered := c.mouseActive && c.hoveredChoice == fillInIdx
	fillBar := barInactive
	if fillActive || fillHovered {
		fillBar = barActive
	}
	linesBeforeFillIn := len(lines)
	c.drawFillIn(&lines, innerWidth, fillBar, fillInPrefix, c.isFillIn(), false)
	c.drawNote(&lines, innerWidth, fillBar, question.QuestionNoteKey, c.isFillIn())

	// Record fill-in row range for wheel-scroll bounds checking.
	c.fillInTop = -1
	c.fillInBottom = -1
	for i := linesBeforeFillIn; i < len(lines); i++ {
		if c.fillInTop < 0 {
			c.fillInTop = i
		}
		c.fillInBottom = i
	}

	// Tag fill-in rows with the fill-in item index so clicks can
	// navigate to it.
	for i := linesBeforeFillIn; i < len(lines); i++ {
		lines[i].choiceIdx = fillInIdx
	}

	// Trailing blank line for bottom padding.
	push("")

	return lines
}

// choiceItemRenderer renders a choice's label content as a string.
// The bar prefix is applied by buildLines so that continuation
// lines also receive it. innerWidth is the available content
// width for this particular render pass (may differ between
// overflow-test and final render).
type choiceItemRenderer func(index int, choice question.Choice, active bool, innerWidth int) string

// height returns the total visual height at the given width. It is
// len(buildLines), the single source of truth for layout, and a
// pure function of the width passed in so it always agrees with
// the width drawContent will use this frame. itemFn must be the
// renderer the component draws with so wrapped labels are counted
// at their real height.
func (c *choiceList) height(width int, itemFn choiceItemRenderer) int {
	if width <= 0 {
		width = c.lastWidth
	}
	innerWidth := min(width-4, choiceListMaxWidth)
	return len(c.buildLines(innerWidth, "> ", itemFn))
}

func (c *choiceList) heightChanged() bool {
	return false // height is deterministic
}

func (c *choiceList) setFocused(focused bool) {
	c.focused = focused
	if !focused {
		c.cancelSelection()
		c.closeNote()
		c.fillIn.Blur()
		c.mouseActive = false
		c.hoveredChoice = -1
	} else if c.isFillIn() && c.activeNoteKey == "" {
		c.fillIn.Focus()
	}
}

// HandleScrollbar scrolls without changing the selected answer or editor focus.
func (c *choiceList) HandleScrollbar(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.BlurMsg, tea.WindowSizeMsg:
		c.cancelSelection()
		c.choiceCompositor = nil
		c.contentArea = image.Rectangle{}
		c.mouseActive = false
		c.hoveredChoice = -1
		c.hoverX, c.hoverY = -1, -1
	}
	offset, scroll, handled := c.handleMsg(msg)
	if scroll {
		c.scrollOffset = offset
		c.choiceCompositor = nil
		c.contentArea = image.Rectangle{}
	}
	if handled {
		c.cancelSelection()
		c.mouseActive = false
		c.hoveredChoice = -1
	}
	return handled
}

// setHover updates the hover position and resolves which choice
// is under the cursor using the compositor. Hover feedback stays
// live even while a textarea (fill-in or note) is focused so the
// user can still see what the mouse is pointing at; the effects
// that would disrupt editing are suppressed elsewhere (keyboard
// nav ignores hover while editing, and the committed selection is
// not re-styled).
func (c *choiceList) setHover(x, y int) {
	if x == c.hoverX && y == c.hoverY {
		return
	}
	c.hoverX = x
	c.hoverY = y
	c.mouseActive = true
	c.hoveredChoice = -1
	if c.choiceCompositor == nil {
		return
	}
	hit := c.choiceCompositor.Hit(x, y)
	if !hit.Empty() {
		var idx int
		if _, err := fmt.Sscanf(hit.ID(), "choice_%d", &idx); err == nil {
			c.hoveredChoice = idx
		}
	}
}

// iconPrompt returns the themed question icon based on focus.
func (c *choiceList) iconPrompt() string {
	return questionIconPrompt(c.Styles, c.focused)
}

// drawContent renders the choice list with scroll support. It
// builds the full line list, clamps the scroll offset to keep the
// cursor visible, then blits the visible window. Returns the
// hardware cursor position, or nil.
func (c *choiceList) drawContent(scr uv.Screen, area uv.Rectangle, fillInPrefix string, itemFn choiceItemRenderer) *tea.Cursor {
	c.lastWidth = area.Dx()
	viewport := area.Dy()

	// Build lines at the wide width first (matching height(),
	// which the form uses to size our viewport). Only reserve a
	// scrollbar column and rebuild narrow if the wide layout
	// actually overflows. Testing narrow first would over-report
	// overflow by one line at boundary widths, causing the
	// scrollbar to flicker during horizontal resize.
	contentWidth := area.Dx()
	innerNarrow := min(contentWidth-1-4, choiceListMaxWidth)
	innerWide := min(contentWidth-4, choiceListMaxWidth)

	lines := c.buildLines(innerWide, fillInPrefix, itemFn)
	overflow := viewport > 0 && len(lines) > viewport
	if overflow && innerNarrow != innerWide {
		lines = c.buildLines(innerNarrow, fillInPrefix, itemFn)
	}

	if overflow {
		contentWidth = max(0, contentWidth-1)
	}

	// The question header is pinned above a scroll region holding the
	// rest, so scrolling never leaves a fragment of the question. When
	// rows run short the spacer below the header goes first, then the
	// header's trailing lines; the region always keeps a row for the
	// cursor item.
	headerRows := min(c.headerRows, len(lines))
	skip := min(headerRows+1, len(lines))
	pinned, spacer := headerRows, skip-headerRows
	if overflow {
		if viewport-headerRows-spacer < 2 {
			spacer = 0
		}
		pinned = min(headerRows, max(0, viewport-spacer-1))
	}
	region := lines[skip:]
	regionTop := min(viewport, pinned+spacer)
	regionViewport := viewport - regionTop
	regionArea := image.Rect(area.Min.X, area.Min.Y+regionTop, area.Max.X, area.Max.Y)

	c.regionSkip = skip
	c.lastLines = region
	c.lastViewport = regionViewport
	c.contentArea = image.Rect(regionArea.Min.X, regionArea.Min.Y, regionArea.Min.X+contentWidth, regionArea.Max.Y)
	c.clampScroll(region, regionViewport)
	c.fillSelection.area = image.Rectangle{}
	c.noteSelection.area = image.Rectangle{}
	for i, line := range region {
		y := regionArea.Min.Y + i - c.scrollOffset
		if skip+i == c.fillInTop {
			height := 1
			if c.fillIn.Focused() {
				height = c.fillIn.Height()
			}
			c.fillSelection.place(image.Pt(area.Min.X+4, y), c.fillIn.Width(), height, c.contentArea)
		}
		if line.noteRow {
			c.noteSelection.place(image.Pt(area.Min.X+4, y), c.noteEditor.Width(), c.noteEditor.Height(), regionArea)
		}
	}

	for row := range min(pinned, viewport) {
		if ln := lines[row]; ln.text != "" {
			y := area.Min.Y + row
			uv.NewStyledString(ln.text).Draw(scr, image.Rect(area.Min.X, y, area.Min.X+contentWidth, y+1))
		}
	}

	// Blit the visible window.
	var cur *tea.Cursor
	for regionRow := range regionViewport {
		idx := c.scrollOffset + regionRow
		if idx >= len(region) {
			break
		}
		ln := region[idx]
		screenRow := regionTop + regionRow
		y := area.Min.Y + screenRow
		if ln.text != "" {
			uv.NewStyledString(ln.text).Draw(scr, image.Rect(area.Min.X, y, area.Min.X+contentWidth, y+1))
		}
		if ln.fillInRow {
			fillPrefix := c.Styles.Editor.QuestionBody.Render("> ")
			if tc := c.fillInCursor(screenRow, lipgloss.Width(fillPrefix)); tc != nil {
				cur = tc
			}
		}
		if ln.noteRow {
			const notePrefix = "> "
			if tc := c.noteCursor(screenRow, lipgloss.Width(notePrefix)); tc != nil {
				cur = tc
			}
		}
	}

	// Clamp cursor to the scroll region to prevent overflow.
	if cur != nil {
		if regionViewport <= 0 || area.Dx() <= 0 {
			cur = nil
		} else {
			cur.Y = min(max(cur.Y, regionTop), viewport-1)
			cur.X = min(max(cur.X, 0), area.Dx()-1)
		}
	}

	// Scrollbar, beside the scroll region.
	var barArea image.Rectangle
	if overflow && regionViewport > 0 {
		barArea = image.Rect(area.Min.X, regionArea.Min.Y, area.Max.X, regionArea.Min.Y+regionViewport)
	}
	c.draw(c.Styles, scr, barArea, len(region), c.scrollOffset)

	// Build hit layers for choice rows.
	c.buildChoiceCompositor(region, regionArea, contentWidth)

	return cur
}

// buildChoiceCompositor creates hit layers for each visible choice
// row so that mouse clicks can select choices directly. Each choice
// gets a single layer spanning all its visible rows.
func (c *choiceList) buildChoiceCompositor(lines []contentLine, area uv.Rectangle, contentWidth int) {
	// Collect the screen-row range for each choice index.
	type rowRange struct{ min, max int }
	ranges := make(map[int]*rowRange)
	for screenRow := range area.Dy() {
		idx := c.scrollOffset + screenRow
		if idx >= len(lines) {
			break
		}
		ln := lines[idx]
		if ln.choiceIdx < 0 {
			continue
		}
		r, ok := ranges[ln.choiceIdx]
		if !ok {
			r = &rowRange{min: screenRow, max: screenRow}
			ranges[ln.choiceIdx] = r
		} else {
			if screenRow < r.min {
				r.min = screenRow
			}
			if screenRow > r.max {
				r.max = screenRow
			}
		}
	}

	contentWidth = max(0, contentWidth)
	var layers []*lipgloss.Layer
	for choiceIdx, r := range ranges {
		height := r.max - r.min + 1
		hitStr := strings.Repeat(strings.Repeat(" ", contentWidth)+"\n", height-1) + strings.Repeat(" ", contentWidth)
		y := area.Min.Y + r.min
		layers = append(layers, lipgloss.NewLayer(hitStr).X(area.Min.X).Y(y).ID(fmt.Sprintf("choice_%d", choiceIdx)))
	}
	if len(layers) > 0 {
		c.choiceCompositor = lipgloss.NewCompositor(layers...)
	} else {
		c.choiceCompositor = nil
	}
}

// clampScroll keeps the cursor item visible using a sliding
// window: the cursor moves freely within the visible region and
// only pushes the window when it reaches an edge. Going down pushes
// the bottom; going up pushes the top until the start (header and
// HandleWheel scrolls the choice list vertically. Satisfies
// WheelScrollableEditor so the form can delegate wheel events.
func (c *choiceList) HandleWheel(deltaX, deltaY float64) {
	if deltaY == 0 {
		return
	}
	c.cancelSelection()
	c.mouseActive = false
	c.hoveredChoice = -1
	c.choiceCompositor = nil
	c.contentArea = image.Rectangle{}
	c.scrollOffset += int(deltaY)
	c.wheelActive = true
	c.clampToBounds(c.lastLines, c.lastViewport)
}

// HandleMouseDown focuses the fill-in without selecting a different answer.
func (c *choiceList) HandleMouseDown(x, y int) bool {
	if image.Pt(x, y).In(c.contentArea) {
		row := y - c.contentArea.Min.Y + c.scrollOffset
		if row >= 0 && row < len(c.lastLines) {
			noteKey := c.lastLines[row].noteKey
			if noteKey != "" && noteKey != c.activeNoteKey {
				for i, choice := range c.Request.Choices {
					if choice.ID == noteKey {
						c.cursorIdx = i
					}
				}
				if noteKey == question.QuestionNoteKey {
					c.cursorIdx = len(c.Request.Choices)
				}
				c.mouseActive = false
				c.openNote(noteKey)
				return true
			}
		}
	}
	if image.Pt(x, y).In(c.fillSelection.area) {
		c.closeNote()
		c.cursorIdx = len(c.Request.Choices)
		c.mouseActive = false
		c.wheelActive = false
		c.scrolled = false
	}
	return c.questionEditor.HandleMouseDown(x, y)
}

// clampToBounds enforces scroll bounds [0, max] and keeps the
// fill-in at least partially visible when active. It does NOT
// snap to the cursor, making it safe for wheel-driven scrolling.
func (c *choiceList) clampToBounds(lines []contentLine, viewport int) {
	limit := max(0, len(lines)-viewport)
	c.scrollOffset = min(max(0, c.scrollOffset), limit)
	// When fill-in is active, ensure at least one fill-in line
	// remains visible in the viewport.
	if c.isFillIn() && c.fillInTop >= c.regionSkip {
		fillInTop := c.fillInTop - c.regionSkip
		fillInBottom := c.fillInBottom - c.regionSkip
		if fillInBottom < fillInTop {
			fillInBottom = fillInTop
		}
		// If scrolled past the fill-in entirely, pull back so
		// the last fill-in line is at the bottom of the viewport.
		if c.scrollOffset > fillInBottom {
			c.scrollOffset = max(0, fillInBottom-viewport+1)
		}
		// If scrolled above the fill-in start while fill-in is
		// taller than the viewport, pin to fill-in start.
		if c.scrollOffset+viewport <= fillInTop && fillInBottom-fillInTop+1 >= viewport {
			c.scrollOffset = fillInTop
		}
	}
}

// clampScroll keeps the cursor item visible using a sliding
// window: the cursor moves freely within the visible region and
// only pushes the window when it reaches an edge. Going down pushes
// the bottom; going up pushes the top until the start (header and
// description) comes back into view.
func (c *choiceList) clampScroll(lines []contentLine, viewport int) {
	if c.scrolled {
		c.scrollOffset = min(max(0, c.scrollOffset), max(0, len(lines)-viewport))
		return
	}
	if c.suppressScroll {
		// Skip the snap to the cursor, but not the bounds: the click
		// that suppressed it may have shrunk the content (a blurred
		// fill-in collapses to one row).
		c.suppressScroll = false
		c.clampToBounds(lines, viewport)
		return
	}
	// After wheel scroll, only enforce bounds instead of snapping
	// to cursor. Wheel mode persists until the next keyboard nav.
	if c.wheelActive {
		c.clampToBounds(lines, viewport)
		return
	}
	limit := max(0, len(lines)-viewport)
	if limit == 0 {
		c.scrollOffset = 0
		return
	}

	// Row range of the cursor item.
	cursorTop, cursorBottom := -1, -1
	for i, ln := range lines {
		if ln.cursorItem {
			if cursorTop < 0 {
				cursorTop = i
			}
			cursorBottom = i
		}
	}
	// When fill-in is focused, narrow the cursor target to the
	// specific textarea cursor line so typing auto-scrolls.
	if c.isFillIn() && c.fillIn.Focused() && cursorTop >= 0 {
		if tc := c.fillIn.Cursor(); tc != nil {
			targetLine := cursorTop + tc.Y
			if targetLine >= cursorTop && targetLine <= cursorBottom {
				cursorTop = targetLine
				cursorBottom = targetLine
			}
		}
	}
	if cursorTop < 0 {
		c.scrollOffset = min(max(0, c.scrollOffset), limit)
		return
	}

	// On the first selectable item, prefer the top so the
	// description (nothing selectable sits above it) comes into view.
	if c.cursorIdx == 0 {
		c.scrollOffset = 0
	}

	// Keep one line below the cursor visible (trailing pad on the
	// last item, a separator otherwise) so the selection is never
	// flush against the bottom edge. The pad is the first thing to
	// go: it never scrolls away description rows that would
	// otherwise still show.
	below := min(cursorBottom+1, len(lines)-1)
	introRows := slices.IndexFunc(lines, func(ln contentLine) bool { return ln.choiceIdx >= 0 })
	withoutPad := max(c.scrollOffset, cursorBottom-viewport+1)
	if below-viewport+1 > withoutPad && withoutPad < introRows {
		below = cursorBottom
	}
	// Push the window down if the cursor's bottom fell below it.
	if below >= c.scrollOffset+viewport {
		c.scrollOffset = below - viewport + 1
	}
	// Push the window up if the cursor's top rose above it.
	if cursorTop < c.scrollOffset {
		c.scrollOffset = cursorTop
	}

	c.scrollOffset = min(max(0, c.scrollOffset), limit)
}

// handleFillInFocused processes keys when the fill-in textarea is
// focused. onClose is called for the close key, onDone for the
// done key. Returns (done, cmd, handled). When handled is false
// the caller should process the key itself.
func (c *choiceList) handleFillInFocused(
	msg tea.KeyPressMsg,
	doneKey key.Binding,
	onClose func() (bool, tea.Cmd),
	onDone func() (bool, tea.Cmd),
) (bool, tea.Cmd, bool) {
	if !c.isFillIn() || !c.fillIn.Focused() {
		return false, nil, false
	}
	if key.Matches(msg, c.keyClose) {
		done, cmd := onClose()
		return done, cmd, true
	}
	if key.Matches(msg, doneKey) {
		done, cmd := onDone()
		return done, cmd, true
	}
	cmd, handled := c.handleFillInKey(msg)
	return false, cmd, handled
}

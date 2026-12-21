package dialog

import (
	"fmt"
	"image"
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

// ConfirmComponent is the confirmation tab shown at the end of a
// multi-question batch. It displays an answer summary and lets the
// user confirm or go back to editing. Implements questionResponder
// so QuestionForm treats it like any other tab.
type ConfirmComponent struct {
	Styles           *styles.Styles
	Title            string
	Description      string
	QuestionLabels   []string
	QuestionRequests []question.Question
	Answers          []*question.Answer
	confirmYes       bool

	keyLeft  key.Binding
	keyRight key.Binding
	keyYes   key.Binding
	keyNo    key.Binding
	keyEnter key.Binding
	keyClose key.Binding
	keyUp    key.Binding
	keyDown  key.Binding

	focused      bool
	lastWidth    int
	scrollOffset int
	scrolled     bool // the user moved the summary scroll
	scrollable   bool // last draw overflowed its area
	scrollbar    viewBar
	regionRows   int // rows of the summary in the last draw
	compositor   *lipgloss.Compositor
	buttonArea   image.Rectangle
	hoverX       int
	hoverY       int
	pressed      common.ButtonPress

	// OnConfirm is called when the user confirms.
	OnConfirm func()
	// OnReject is called when the user says "not yet".
	OnReject func()
}

// NewConfirmComponent creates a new confirmation component.
func NewConfirmComponent(sty *styles.Styles, title, description string, labels []string, requests []question.Question, answers []*question.Answer) *ConfirmComponent {
	if title == "" || title == "Confirm" {
		title = "Ready to go?"
	}
	return &ConfirmComponent{
		Styles:           sty,
		Title:            title,
		Description:      description,
		QuestionLabels:   labels,
		QuestionRequests: requests,
		Answers:          answers,
		confirmYes:       true,
		keyLeft:          key.NewBinding(key.WithKeys("left"), key.WithHelp("←/→", "switch")),
		keyRight:         key.NewBinding(key.WithKeys("right"), key.WithHelp("←/→", "switch")),
		keyYes:           key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "yes")),
		keyNo:            key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "no")),
		keyEnter:         key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "confirm")),
		keyClose:         backKey, // esc returns to the questions
		keyUp:            key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑", "scroll")),
		keyDown:          key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓", "scroll")),
	}
}

// HandleKey processes input on the confirm tab. done reports the
// user confirmed submission; handled reports the key was used. Tab/shift+tab are NOT handled
// here; QuestionForm intercepts them for tab navigation.
func (c *ConfirmComponent) HandleKey(msg tea.KeyPressMsg) (done, handled bool, cmd tea.Cmd) {
	switch {
	case key.Matches(msg, c.keyUp):
		c.scrollBy(-1)
		return false, true, nil
	case key.Matches(msg, c.keyDown):
		c.scrollBy(1)
		return false, true, nil
	case key.Matches(msg, c.keyLeft), key.Matches(msg, c.keyRight):
		c.confirmYes = !c.confirmYes
		return false, true, nil
	case key.Matches(msg, c.keyYes):
		c.confirmYes = true
		return false, true, nil
	case key.Matches(msg, c.keyNo):
		c.confirmYes = false
		return false, true, nil
	case key.Matches(msg, c.keyEnter):
		if c.confirmYes {
			if c.OnConfirm != nil {
				c.OnConfirm()
			}
			return true, true, nil
		}
		if c.OnReject != nil {
			c.OnReject()
		}
		return false, true, nil
	case key.Matches(msg, c.keyClose):
		if c.OnReject != nil {
			c.OnReject()
		}
		return false, true, nil
	}
	return false, false, nil
}

// scrollBy moves the summary scroll by delta rows. Draw clamps it.
func (c *ConfirmComponent) scrollBy(delta int) {
	c.scrolled = true
	c.scrollOffset = max(0, c.scrollOffset+delta)
}

// scrollBar implements [barScroller].
func (c *ConfirmComponent) scrollBar() (*viewBar, int, int) {
	return &c.scrollbar, c.scrollOffset, c.regionRows
}

// scrollTo implements [barScroller].
func (c *ConfirmComponent) scrollTo(top int) {
	c.scrolled = true
	c.scrollOffset = top
}

// Response returns an empty response. The confirm tab doesn't
// produce a question answer; it controls form submission.
func (c *ConfirmComponent) Response() question.Answer {
	return question.Answer{}
}

// ShortHelp returns key bindings for the status bar.
func (c *ConfirmComponent) ShortHelp() []key.Binding {
	bindings := []key.Binding{c.keyLeft, c.keyYes, c.keyNo, c.keyEnter, c.keyClose}
	if c.scrollable {
		bindings = append([]key.Binding{c.keyUp}, bindings...)
	}
	return bindings
}

// unansweredCount returns how many questions have no meaningful answer.
func (c *ConfirmComponent) unansweredCount() int {
	n := 0
	for _, ans := range c.Answers {
		if ans == nil || (len(ans.SelectedIDs) == 0 && ans.FillInText == "" && ans.Yes == nil) {
			n++
		}
	}
	return n
}

// Height returns the visual height of the confirm content.
func (c *ConfirmComponent) Height(width int) int {
	w := width
	if w <= 0 {
		w = c.lastWidth
	}
	if w <= 0 {
		w = choiceListMaxWidth
	}
	h := lipgloss.Height(questionHeader(c.Styles, c.focused, c.Title, w)) // title
	h++                                                                   // blank
	if c.Description != "" {
		h += lipgloss.Height(questionDescription(c.Styles, c.Description, w))
		h++ // blank
	}
	h += len(c.summaryLines(w)) // wrapped answer bullets
	h++                         // blank
	if c.unansweredCount() > 0 {
		h++ // warning line
		h++ // blank after warning
	}
	h++ // buttons
	h++ // bottom margin
	return h
}

// confirmFit is how many rows each part of the confirm tab gets.
type confirmFit struct {
	title       int  // title rows, from the top
	titleSpace  bool // blank row below the title
	region      int  // rows of the scrolling summary
	footerSpace bool // blank row above the warning and buttons
	warning     bool // unanswered warning line
	warnSpace   bool // blank row between the warning and the buttons
	buttons     bool // button row
}

// fitConfirm shares height rows between the confirm tab's parts. The
// buttons come first, then the title, the warning and the summary, and
// the blank spacers only get what is left, so a short area spends its
// rows on answers rather than on padding.
func fitConfirm(height, titleRows, regionRows int, hasWarning bool) confirmFit {
	budget := max(0, height)
	take := func(n int) int {
		n = max(0, min(n, budget))
		budget -= n
		return n
	}
	var f confirmFit
	f.buttons = take(1) == 1
	f.title = take(titleRows)
	if hasWarning {
		f.warning = take(1) == 1
	}
	f.region = take(regionRows)
	if f.warning {
		f.warnSpace = take(1) == 1
	}
	if f.title > 0 {
		f.titleSpace = take(1) == 1
	}
	f.footerSpace = take(1) == 1
	return f
}

// Draw renders the confirmation content. The title stays at the top
// and the warning and buttons at the bottom; only the description and
// answer summary between them scroll when the area is short.
func (c *ConfirmComponent) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	c.lastWidth = area.Dx()
	c.compositor = nil
	c.buttonArea = image.Rectangle{}
	c.scrollbar.area, c.scrollbar.view = image.Rectangle{}, image.Rectangle{}
	viewport := area.Dy()
	if viewport <= 0 || area.Dx() <= 0 {
		c.scrollable = false
		return nil
	}
	overflow := c.Height(area.Dx()) > viewport

	title := strings.Split(questionHeader(c.Styles, c.focused, c.Title, area.Dx()), "\n")

	// Description and answer summary bullets. Measure overflow at
	// full width first, matching Height(), then rewrap narrower for
	// the scrollbar.
	regionWidth := area.Dx()
	if overflow {
		regionWidth--
	}
	var region []string
	if c.Description != "" {
		region = append(region, strings.Split(questionDescription(c.Styles, c.Description, regionWidth), "\n")...)
		region = append(region, "") // blank
	}
	bulletsTop := len(region)
	region = append(region, c.summaryLines(regionWidth)...)

	var warn string
	if missed := c.unansweredCount(); missed > 0 {
		word := "question"
		if missed > 1 {
			word = "questions"
		}
		warn = c.Styles.Tool.WarnTag.Render("WARN") + " " +
			c.Styles.Tool.WarnMessage.Render(fmt.Sprintf("%d %s unanswered", missed, word))
	}

	fit := fitConfirm(viewport, len(title), len(region), warn != "")
	regionScrolls := fit.region < len(region)
	c.scrollable = regionScrolls
	if regionScrolls && !c.scrolled {
		// Until the user scrolls, a summary that does not fit opens on
		// the answers, and rows the answers leave over go back to the
		// spacers; the description is a scroll up away.
		fit = fitConfirm(viewport, len(title), len(region)-bulletsTop, warn != "")
		c.scrollOffset = bulletsTop
	}
	c.scrollOffset = min(max(0, c.scrollOffset), max(0, len(region)-fit.region))
	c.regionRows = len(region)

	y := area.Min.Y
	drawRow := func(text string, width int) {
		if text != "" {
			drawStyledText(scr, image.Rect(area.Min.X, y, area.Min.X+width, y+1), text)
		}
		y++
	}
	for _, ln := range title[:fit.title] {
		drawRow(ln, area.Dx())
	}
	if fit.titleSpace {
		y++
	}
	regionTop := y
	c.scrollbar.view = image.Rect(area.Min.X, regionTop, area.Max.X, regionTop+fit.region)
	for row := range fit.region {
		drawRow(region[c.scrollOffset+row], area.Dx())
	}
	if regionScrolls && fit.region > 0 {
		sb := c.scrollbar.View(c.Styles, fit.region, len(region), c.scrollOffset)
		if sb != "" {
			x := area.Max.X - 1
			c.scrollbar.area = image.Rect(x, regionTop, x+1, regionTop+fit.region)
			uv.NewStyledString(sb).Draw(scr, c.scrollbar.area)
			c.scrollbar.paintGrip(scr, c.Styles)
		}
	}
	if fit.footerSpace {
		y++
	}
	if fit.warning {
		drawRow(warn, area.Dx())
	}
	if fit.warnSpace {
		y++
	}
	if fit.buttons {
		confirmButtonOpts := []common.ButtonOpts{
			{Text: "Yup!", Selected: c.confirmYes, Padding: 3, UnderlineIndex: 0},
			{Text: "Not yet", Selected: !c.confirmYes, Padding: 3, UnderlineIndex: 0},
		}
		// Build compositor for button hit detection.
		c.compositor = common.ButtonHitCompositor(c.Styles, confirmButtonOpts, " ", area.Min.X, y)
		c.buttonArea = image.Rect(area.Min.X, y, area.Max.X, y+1).Intersect(area)
		hoveredBtn := common.HitButtonIndex(c.compositor, c.hoverX, c.hoverY)
		confirmButtonOpts[0].Hovered = hoveredBtn == 0
		confirmButtonOpts[1].Hovered = hoveredBtn == 1
		confirmButtonOpts[0].Pressed = c.pressed.Lit() == 0
		confirmButtonOpts[1].Pressed = c.pressed.Lit() == 1
		drawRow(common.ButtonGroup(c.Styles, confirmButtonOpts, " "), area.Dx())
	}

	return nil
}

// HeightChanged always returns false.
func (c *ConfirmComponent) HeightChanged() bool { return false }

// SetFocused updates focus state.
func (c *ConfirmComponent) SetFocused(focused bool) { c.focused = focused }

// Editing reports false: the confirm tab has no text input.
func (c *ConfirmComponent) Editing() bool { return false }

// SetHover updates the hover position for button highlighting.
func (c *ConfirmComponent) SetHover(x, y int) { c.hoverX = x; c.hoverY = y }

// HandleMouseClick takes a press on a button, which acts once it is
// released there.
func (c *ConfirmComponent) HandleMouseClick(x, y int) PressResult {
	return pressButton(&c.pressed, c.buttonAt(x, y))
}

// PointPress follows the pointer moving to x, y while a press is held,
// and reports whether that changes the button drawn pressed.
func (c *ConfirmComponent) PointPress(x, y int) bool {
	return c.pressed.Point(c.buttonAt(x, y))
}

// HandleButtonRelease acts on the button a press on it is released over.
// Returns done=true for Yup!, done=false for Not yet (goes back to
// editing).
func (c *ConfirmComponent) HandleButtonRelease(x, y int) (bool, bool) {
	switch c.pressed.Release(tea.MouseLeft, c.buttonAt(x, y)) {
	case 0: // Yup!
		c.confirmYes = true
		if c.OnConfirm != nil {
			c.OnConfirm()
		}
		return true, true
	case 1: // Not yet
		c.confirmYes = false
		if c.OnReject != nil {
			c.OnReject()
		}
		return false, true
	}
	return false, false
}

// buttonAt returns the index of the button drawn at x, y, or -1.
func (c *ConfirmComponent) buttonAt(x, y int) int {
	if !image.Pt(x, y).In(c.buttonArea) {
		return -1
	}
	return common.HitButtonIndex(c.compositor, x, y)
}

// UpdateAnswers replaces the answer slice. Called by QuestionForm
// when tabbing away from a question so the summary stays current.
func (c *ConfirmComponent) UpdateAnswers(answers []*question.Answer) {
	c.Answers = answers
}

// summaryLines renders one bullet per question, wrapped at width
// with a hanging indent so every answer can be read before the user
// confirms it.
func (c *ConfirmComponent) summaryLines(width int) []string {
	const bullet = "• "
	style := c.Styles.Editor.QuestionUnselected
	var out []string
	for i, label := range c.QuestionLabels {
		text := label + ": " + c.answerSummary(i)
		for _, ln := range hangIndent(bullet, wrapLines(text, width-ansi.StringWidth(bullet))) {
			out = append(out, style.Render(ln))
		}
	}
	return out
}

// answerSummary returns a human-readable summary of an answer.
// Choice IDs are resolved to display labels when possible.
func (c *ConfirmComponent) answerSummary(idx int) string {
	if idx >= len(c.Answers) || c.Answers[idx] == nil {
		return "(not answered)"
	}
	resp := c.Answers[idx]
	var parts []string
	if len(resp.SelectedIDs) > 0 {
		labels := make([]string, 0, len(resp.SelectedIDs))
		for _, id := range resp.SelectedIDs {
			labels = append(labels, c.choiceLabel(idx, id))
		}
		parts = append(parts, strings.Join(labels, ", "))
	}
	if resp.FillInText != "" {
		parts = append(parts, resp.FillInText)
	}
	if len(parts) > 0 {
		return strings.Join(parts, "; ")
	}
	if resp.Yes != nil {
		if *resp.Yes {
			return "Yes"
		}
		return "No"
	}
	return "(not answered)"
}

// choiceLabel resolves a choice ID to its display label.
func (c *ConfirmComponent) choiceLabel(qIdx int, choiceID string) string {
	if qIdx < len(c.QuestionRequests) {
		for _, ch := range c.QuestionRequests[qIdx].Choices {
			if ch.ID == choiceID {
				return ch.Label
			}
		}
	}
	return choiceID
}

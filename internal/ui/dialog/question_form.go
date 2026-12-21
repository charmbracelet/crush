package dialog

import (
	"fmt"
	"image"
	"slices"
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

// questionResponder is a question tab inside a QuestionForm. It is an
// [InlineEditor] whose HandleKey also reports whether it used the key,
// so the form can give an unused esc its batch-wide meaning (cancel)
// while esc inside a focused text field or note stays with the
// question.
type questionResponder interface {
	// HandleKey processes a key press. done reports that the question
	// was answered; handled reports that the key was used.
	HandleKey(msg tea.KeyPressMsg) (done, handled bool, cmd tea.Cmd)
	ShortHelp() []key.Binding
	Height(width int) int
	Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor
	HeightChanged() bool
	SetFocused(focused bool)
	Response() question.Answer
	SetHover(x, y int)
	HandleMouseClick(x, y int) PressResult
	// Editing reports whether a text input is actively being
	// edited. While it is, form-level keys like [ and ] reach
	// the input instead of switching tabs.
	Editing() bool
}

// QuestionForm presents multiple questions as a tabbed form.
// Tab/shift+tab switches between questions; each question keeps
// its own internal keybindings. For multi-question batches, a
// Confirm tab is appended automatically.
type QuestionForm struct {
	Styles       *styles.Styles
	BatchID      string
	questions    []questionResponder // includes ConfirmComponent as last item for batches
	labels       []string            // includes "Confirm" for batches
	requestIDs   []string
	answers      []*question.Answer // nil until answered; only covers real questions
	activeIdx    int
	focused      bool
	hasConfirm   bool              // whether a confirm tab exists
	showTabs     bool              // whether to render tab chrome
	numQuestions int               // real question count (excludes confirm tab)
	confirmComp  *ConfirmComponent // nil when no confirm tab

	keyPrevTab key.Binding
	keyNextTab key.Binding
	keyClose   key.Binding

	// Compositor for tab hit detection. Built during Draw() from
	// tab layers positioned at their screen coordinates.
	compositor *lipgloss.Compositor

	// Hover position for highlighting interactive elements.
	hoverX, hoverY int

	// OnAnswer is called when the form is submitted. The UI sets
	// this to wire up workspace submission.
	OnAnswer func(responses []question.Answer)

	// OnCancel is called when the user presses escape to cancel
	// the entire question batch. The UI sets this to wire up
	// workspace cancellation.
	OnCancel func()
}

var (
	_ CollapsibleInlineEditor = (*QuestionForm)(nil)
	_ MouseClickableEditor    = (*QuestionForm)(nil)
	_ MouseSelectableEditor   = (*QuestionForm)(nil)
)

// barScroller is a question whose content scrolls beside a scrollbar.
type barScroller interface {
	// scrollBar returns the bar, and the top and the total rows of what
	// it scrolls.
	scrollBar() (bar *viewBar, top, total int)
	// scrollTo shows the content from row top, until a key brings back
	// what the question keeps in view.
	scrollTo(top int)
}

// NewQuestionForm creates a tabbed multi-question form from a
// batch request. Each question is wrapped in its existing
// component type (YesNo, SingleChoice, MultiChoice, FreeText).
// A Confirm tab is appended for multi-question batches.
func NewQuestionForm(sty *styles.Styles, batch question.Request) *QuestionForm {
	comps := make([]questionResponder, len(batch.Questions))
	labels := make([]string, len(batch.Questions))
	// The confirm summary has room to wrap, so it names each question
	// in full rather than by its shortened tab label.
	summaryLabels := make([]string, len(batch.Questions))
	ids := make([]string, len(batch.Questions))
	for i, req := range batch.Questions {
		switch req.Type {
		case question.TypeYesNo:
			comps[i] = NewYesNo(sty, req)
		case question.TypeSingleChoice:
			comps[i] = NewSingleChoice(sty, req)
		case question.TypeMultiChoice:
			comps[i] = NewMultiChoice(sty, req)
		case question.TypeFreeText:
			comps[i] = NewFreeText(sty, req)
		}
		if req.Label != "" {
			labels[i] = req.Label
			summaryLabels[i] = req.Label
		} else {
			labels[i] = shortLabel(req.Text)
			summaryLabels[i] = strings.Join(strings.Fields(req.Text), " ")
		}
		ids[i] = req.ID
	}

	numQuestions := len(comps)
	// Confirm tab only for multi-question batches.
	hasConfirm := numQuestions > 1
	answers := make([]*question.Answer, numQuestions)

	var confirmComp *ConfirmComponent
	allLabels := labels
	if hasConfirm {
		confirmTitle := batch.ConfirmTitle
		if confirmTitle == "" {
			confirmTitle = "Confirm"
		}
		confirmComp = NewConfirmComponent(
			sty,
			confirmTitle,
			batch.ConfirmDescription,
			summaryLabels,
			batch.Questions,
			answers,
		)
		allLabels = make([]string, len(labels)+1)
		copy(allLabels, labels)
		allLabels[len(labels)] = "Confirm"
	}
	showTabs := numQuestions > 1

	f := &QuestionForm{
		Styles:       sty,
		BatchID:      batch.ID,
		questions:    comps,
		labels:       allLabels,
		requestIDs:   ids,
		answers:      answers,
		hasConfirm:   hasConfirm,
		showTabs:     showTabs,
		numQuestions: numQuestions,
		confirmComp:  confirmComp,
		keyPrevTab: key.NewBinding(
			key.WithKeys("[", "ctrl+left"),
			key.WithHelp("[", "prev tab"),
		),
		keyNextTab: key.NewBinding(
			key.WithKeys("]", "ctrl+right"),
			key.WithHelp("]", "next tab"),
		),
		keyClose: CloseKey,
	}

	// Wire confirm callbacks.
	if confirmComp != nil {
		confirmComp.OnConfirm = f.submit
		confirmComp.OnReject = func() {
			if idx := f.firstUnanswered(); idx >= 0 {
				f.switchTab(idx)
			} else if numQuestions > 0 {
				f.switchTab(numQuestions - 1)
			}
		}
	}

	if len(comps) > 0 {
		comps[0].SetFocused(true)
	}
	return f
}

// tabLabelMaxWidth caps the width of a tab header derived from the
// question text.
const tabLabelMaxWidth = 24

// shortLabel shortens a question to fit a tab header, cutting by
// width with an ellipsis so a clipped label reads as clipped.
func shortLabel(q string) string {
	return ansi.Truncate(strings.Join(strings.Fields(q), " "), tabLabelMaxWidth, "…")
}

// activeEditing reports whether the active tab is currently
// editing a text input.
func (f *QuestionForm) activeEditing() bool {
	if f.isConfirmTab() || f.activeIdx < 0 || f.activeIdx >= f.numQuestions {
		return false
	}
	return f.questions[f.activeIdx].Editing()
}

// isConfirmTab reports whether the active tab is the confirm tab.
func (f *QuestionForm) isConfirmTab() bool {
	return f.hasConfirm && f.activeIdx == f.numQuestions
}

// isAnswered reports whether a question has a meaningful answer.
func (f *QuestionForm) isAnswered(idx int) bool {
	if idx >= len(f.answers) || f.answers[idx] == nil {
		return false
	}
	resp := f.answers[idx]
	return len(resp.SelectedIDs) > 0 || resp.FillInText != "" || resp.Yes != nil
}

// firstUnanswered returns the index of the first unanswered
// question, or -1 if all are answered.
func (f *QuestionForm) firstUnanswered() int {
	for i, ans := range f.answers {
		if ans == nil {
			return i
		}
		if len(ans.SelectedIDs) == 0 && ans.FillInText == "" && ans.Yes == nil {
			return i
		}
	}
	return -1
}

// HandleKey routes keys to the active tab. Returns true when the
// entire batch is submitted.
func (f *QuestionForm) HandleKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	// Tab navigation works on all tabs including confirm, but is
	// suspended while a text input is being edited so its
	// characters reach the input.
	if !f.activeEditing() {
		switch {
		case key.Matches(msg, f.keyNextTab):
			f.switchTab(f.activeIdx + 1)
			return false, nil
		case key.Matches(msg, f.keyPrevTab):
			f.switchTab(f.activeIdx - 1)
			return false, nil
		}
	}

	// Confirm tab delegates to ConfirmComponent.
	if f.isConfirmTab() {
		done, _, cmd := f.confirmComp.HandleKey(msg)
		return done, cmd
	}

	// Route to active question. Esc inside a focused text field belongs
	// to the question (it closes the field); an esc it leaves unused
	// cancels the batch.
	if f.activeIdx < f.numQuestions {
		done, handled, cmd := f.questions[f.activeIdx].HandleKey(msg)
		if !handled && key.Matches(msg, f.keyClose) {
			f.cancel()
			return true, nil
		}
		if done {
			resp := f.questions[f.activeIdx].Response()
			f.answers[f.activeIdx] = &resp
			f.syncConfirmAnswers()
			if f.activeIdx < len(f.labels)-1 {
				f.switchTab(f.activeIdx + 1)
			} else if !f.hasConfirm {
				f.submit()
				return true, cmd
			}
			return false, cmd
		}
		return false, cmd
	}
	return false, nil
}

// HandleWheel implements [common.WheelScrollable]: it scrolls what the
// active question shows as far as the wheel turned, while the pointer is
// over it or its scrollbar.
func (f *QuestionForm) HandleWheel(msg common.CoalescedWheelMsg) {
	s, ok := f.activeBar()
	if !ok || msg.DeltaY == 0 {
		return
	}
	if bar, top, _ := s.scrollBar(); bar.wheelOver(msg.Mouse.X, msg.Mouse.Y) {
		s.scrollTo(top + int(msg.DeltaY))
	}
}

// switchTab moves focus to the given tab index, wrapping around.
// Snapshots the current question's response before leaving.
func (f *QuestionForm) switchTab(idx int) {
	totalTabs := len(f.labels)
	if totalTabs == 0 {
		return
	}
	// Snapshot and unfocus current.
	if !f.isConfirmTab() && f.activeIdx < f.numQuestions {
		resp := f.questions[f.activeIdx].Response()
		f.answers[f.activeIdx] = &resp
		f.questions[f.activeIdx].SetFocused(false)
	} else if f.isConfirmTab() {
		f.confirmComp.SetFocused(false)
	}
	// Wrap.
	if idx < 0 {
		idx = totalTabs - 1
	} else if idx >= totalTabs {
		idx = 0
	}
	f.activeIdx = idx
	// Focus new.
	if f.isConfirmTab() {
		f.syncConfirmAnswers()
		f.confirmComp.SetFocused(f.focused)
	} else if f.activeIdx < f.numQuestions {
		f.questions[f.activeIdx].SetFocused(f.focused)
	}
}

// syncConfirmAnswers pushes the latest answers to the confirm
// component so its summary stays current.
func (f *QuestionForm) syncConfirmAnswers() {
	if f.confirmComp != nil {
		f.confirmComp.UpdateAnswers(f.answers)
	}
}

// submit collects stored responses and calls OnAnswer.
func (f *QuestionForm) submit() {
	responses := make([]question.Answer, f.numQuestions)
	for i, ans := range f.answers {
		if ans != nil {
			responses[i] = *ans
		} else {
			responses[i] = question.Answer{
				QuestionID: f.requestIDs[i],
			}
		}
	}
	if f.OnAnswer != nil {
		f.OnAnswer(responses)
	}
}

// cancel calls OnCancel to signal that the user dismissed the
// question batch without answering.
func (f *QuestionForm) cancel() {
	if f.OnCancel != nil {
		f.OnCancel()
	}
}

// ShortHelp returns key bindings for the status bar.
func (f *QuestionForm) ShortHelp() []key.Binding {
	if f.isConfirmTab() {
		return f.confirmComp.ShortHelp()
	}
	var bindings []key.Binding
	// Tab navigation is unbound while editing a text input, so
	// don't advertise it then.
	if !f.activeEditing() {
		bindings = append(bindings, f.keyPrevTab, f.keyNextTab)
	}
	if f.activeIdx < f.numQuestions {
		bindings = append(bindings, f.questions[f.activeIdx].ShortHelp()...)
	}
	// A question only lists esc while it keeps esc for a text field;
	// otherwise esc cancels the batch.
	if !slices.ContainsFunc(bindings, func(b key.Binding) bool { return b.Help().Key == cancelKey.Help().Key }) {
		bindings = append(bindings, cancelKey)
	}
	return bindings
}

// Height returns the total height using the max tab height so
// switching tabs doesn't cause layout jumps.
func (f *QuestionForm) Height(width int) int {
	h := 0
	if f.showTabs {
		h = 4 // bordered tab row (top + label + bottom) + blank line
	}
	maxQ := 0
	for _, q := range f.questions {
		if qh := q.Height(width); qh > maxQ {
			maxQ = qh
		}
	}
	if f.confirmComp != nil {
		if ch := f.confirmComp.Height(width); ch > maxQ {
			maxQ = ch
		}
	}
	h += maxQ
	return h
}

// CollapsedHeight returns the height of the collapsed summary
// line shown when the editor area is not focused.
func (f *QuestionForm) CollapsedHeight() int { return 1 }

// ShouldCollapse reports whether the form should use its compact summary
// while the chat has focus.
func (f *QuestionForm) ShouldCollapse(width, terminalHeight int) bool {
	return terminalHeight > 0 && f.Height(width) > terminalHeight*2/5
}

// CollapsedHelp returns the help description for restoring the form.
func (f *QuestionForm) CollapsedHelp() string { return "answer questions" }

// DrawCollapsed renders a compact one-line summary of the form
// when the user has tabbed away to the chat. For multi-question
// batches it shows the active question text and answered count;
// for single questions it shows just the question text.
func (f *QuestionForm) DrawCollapsed(scr uv.Screen, area uv.Rectangle) {
	icon := f.Styles.Editor.PromptQuestionIconBlurred.Render()
	iconWidth := lipgloss.Width(icon)
	textStyle := f.Styles.Messages.AssistantInfoModel
	countStyle := f.Styles.Messages.AssistantInfoProvider
	lineStyle := f.Styles.Section.Line

	var plainText string
	var confirmRendered string
	if f.numQuestions > 1 {
		answered := 0
		for i := 0; i < f.numQuestions; i++ {
			if f.isAnswered(i) {
				answered++
			}
		}
		if f.isConfirmTab() && f.confirmComp != nil {
			plainText = f.confirmComp.Title
			confirmRendered = f.Styles.Editor.QuestionUnselected.Render(f.confirmComp.Title)
		} else if f.activeIdx < len(f.questions) {
			plainText = f.getQuestionText(f.activeIdx)
		}
		count := fmt.Sprintf("(%d/%d answered)", answered, f.numQuestions)
		plainLabel := plainText + " " + count
		textWidth := iconWidth + 1 + lipgloss.Width(plainLabel)
		remaining := area.Dx() - textWidth - 1

		var rendered string
		if confirmRendered != "" {
			rendered = fmt.Sprintf("%s%s %s", icon, confirmRendered, countStyle.Render(count))
		} else {
			rendered = fmt.Sprintf("%s%s %s", icon, textStyle.Render(plainText), countStyle.Render(count))
		}
		if remaining > 0 {
			rendered = rendered + " " + lineStyle.Render(strings.Repeat(styles.SectionSeparator, remaining))
		}
		drawStyledText(scr, area, rendered)
	} else if f.numQuestions == 1 {
		plainText = f.getQuestionText(0)
		textWidth := iconWidth + 1 + lipgloss.Width(plainText)
		remaining := area.Dx() - textWidth - 1
		rendered := fmt.Sprintf("%s%s", icon, textStyle.Render(plainText))
		if remaining > 0 {
			rendered = rendered + " " + lineStyle.Render(strings.Repeat(styles.SectionSeparator, remaining))
		}
		drawStyledText(scr, area, rendered)
	}
}

// getQuestionText returns the question text for the given index.
func (f *QuestionForm) getQuestionText(idx int) string {
	type hasRequest interface {
		GetRequest() question.Question
	}
	if idx < len(f.questions) {
		if hr, ok := f.questions[idx].(hasRequest); ok {
			return hr.GetRequest().Text
		}
	}
	if idx < len(f.labels) {
		return f.labels[idx]
	}
	return ""
}

// Draw renders the tab bar and the active tab content. When
// showTabs is false (single question), renders content directly
// without tab chrome.
func (f *QuestionForm) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	contentY := area.Min.Y

	chrome := f.tabChrome(area.Dy())
	switch chrome {
	case tabChromeCompact, tabChromeCompactTight:
		f.drawCompactTabs(scr, area)
		contentY = area.Min.Y + 1
		if chrome == tabChromeCompact {
			contentY++
		}
	case tabChromeNone:
		f.compositor = nil
	}

	if chrome == tabChromeBordered {
		const tabPadX = 1
		tabHeight := 3

		// Compute display labels.
		labels := make([]string, len(f.labels))
		copy(labels, f.labels)

		// Truncate if tabs exceed width. Distribute the available
		// space fairly: short labels keep their natural width and
		// the deficit is shared proportionally among longer ones,
		// with remainder cells distributed left-to-right so the
		// layout resizes smoothly pixel-by-pixel.
		tabWidths := make([]int, len(labels))
		naturalWidths := make([]int, len(labels))
		totalWidth := 0
		for i, l := range labels {
			w := ansi.StringWidth(l) + tabPadX*2 + 2
			tabWidths[i] = w
			naturalWidths[i] = w
			totalWidth += w
		}
		avail := area.Dx()
		if totalWidth > avail && len(labels) > 0 {
			const minLabelW = 1
			minTabW := minLabelW + tabPadX*2 + 2
			n := len(labels)

			// Check if there's enough room to show all tabs with
			// at least a useful label. If each tab can't fit at
			// least 5 cells of label, switch to single-tab mode
			// with a "N of M" counter.
			usefulMinTabW := 5 + tabPadX*2 + 2
			if avail/n < usefulMinTabW {
				// Single-tab mode: show only the active tab
				// label plus a counter.
				counter := fmt.Sprintf("%d/%d", f.activeIdx+1, n)
				activeLabel := labels[f.activeIdx]
				combined := activeLabel + " · " + counter
				maxLabel := avail - tabPadX*2 - 2
				if maxLabel < 3 {
					maxLabel = 3
				}
				if ansi.StringWidth(combined) > maxLabel {
					// Truncate the label part to fit.
					counterPart := " · " + counter
					labelBudget := maxLabel - ansi.StringWidth(counterPart)
					if labelBudget < 1 {
						labelBudget = 1
					}
					combined = ansi.Truncate(activeLabel, labelBudget, "…") + counterPart
				}
				for i := range labels {
					if i == f.activeIdx {
						labels[i] = combined
					} else {
						labels[i] = ""
					}
				}
				// Recalculate widths for single visible tab.
				totalWidth = 0
				for i := range labels {
					if labels[i] == "" {
						tabWidths[i] = 0
					} else {
						w := ansi.StringWidth(labels[i]) + tabPadX*2 + 2
						tabWidths[i] = w
						totalWidth += w
					}
				}
			} else {
				// Normal truncation: distribute space fairly.
				capped := make([]bool, n)
				for {
					freeCount := 0
					freeTotal := 0
					for i := range n {
						if capped[i] {
							continue
						}
						freeCount++
						freeTotal += naturalWidths[i]
					}
					if freeCount == 0 {
						break
					}
					budget := avail
					for i := range n {
						if capped[i] {
							budget -= tabWidths[i]
						}
					}
					share := budget / freeCount
					changed := false
					for i := range n {
						if !capped[i] && naturalWidths[i] <= share {
							capped[i] = true
							tabWidths[i] = naturalWidths[i]
							changed = true
						}
					}
					if !changed {
						for i := range n {
							if !capped[i] {
								tabWidths[i] = max(share, minTabW)
							}
						}
						remainder := budget - share*freeCount
						for i := range n {
							if remainder <= 0 {
								break
							}
							if !capped[i] && tabWidths[i] < naturalWidths[i] {
								tabWidths[i]++
								remainder--
							}
						}
						break
					}
				}

				// Apply truncation based on final widths.
				for i, l := range labels {
					labelAvail := max(tabWidths[i]-tabPadX*2-2, minLabelW)
					if ansi.StringWidth(l) > labelAvail {
						labels[i] = ansi.Truncate(l, labelAvail, "…")
					}
				}
			}
		}

		// Build tab layers for click hit detection.
		var layers []*lipgloss.Layer
		x := area.Min.X

		// Determine hovered tab via simple bounds check.
		hoveredTab := -1
		if f.hoverY >= area.Min.Y && f.hoverY < area.Min.Y+tabHeight {
			tx := area.Min.X
			for i := range labels {
				tw := tabWidths[i]
				if f.hoverX >= tx && f.hoverX < tx+tw {
					hoveredTab = i
					break
				}
				tx += tw
			}
		}

		firstVisible := -1
		for i := range labels {
			if tabWidths[i] > 0 {
				firstVisible = i
				break
			}
		}

		for i, label := range labels {
			// Skip hidden tabs (single-tab mode).
			if tabWidths[i] == 0 {
				continue
			}
			isActive := i == f.activeIdx
			isHovered := i == hoveredTab
			labelWidth := ansi.StringWidth(label)
			tabWidth := tabWidths[i]

			tabArea := image.Rect(x, area.Min.Y, x+tabWidth, area.Min.Y+tabHeight)

			border := f.Styles.Tab.InactiveBorder
			textStyle := f.Styles.Tab.InactiveStyle
			if !f.focused {
				border = f.Styles.Tab.InactiveBorderBlurred
			}
			if isActive {
				border = f.Styles.Tab.ActiveBorder
				textStyle = f.Styles.Tab.ActiveStyle
				if !f.focused {
					border = f.Styles.Tab.ActiveBorderBlurred
				}
			} else if i < f.numQuestions && f.isAnswered(i) {
				textStyle = f.Styles.Tab.ActiveStyle
			}
			if i == firstVisible {
				if isActive {
					border.BottomLeft = uv.Side{Content: "┘", Style: border.BottomLeft.Style}
				} else {
					border.BottomLeft = uv.Side{Content: "┴", Style: border.BottomLeft.Style}
				}
			}

			border.Draw(scr, tabArea)

			innerWidth := tabWidth - 2
			xOff := (innerWidth - labelWidth) / 2
			innerArea := image.Rect(
				tabArea.Min.X+1+xOff, tabArea.Min.Y+1,
				tabArea.Max.X-1, tabArea.Max.Y-1,
			)
			uv.NewStyledString(textStyle.Styled(label)).Draw(scr, innerArea)
			if isHovered {
				common.PaintHover(scr, f.Styles, tabArea)
			}

			// Create an invisible hit layer for this tab.
			hitStr := strings.Repeat(strings.Repeat(" ", tabWidth)+"\n", tabHeight-1) + strings.Repeat(" ", tabWidth)
			layers = append(layers, lipgloss.NewLayer(hitStr).X(x).Y(area.Min.Y).ID(fmt.Sprintf("tab_%d", i)))

			x += tabWidth
		}

		f.compositor = lipgloss.NewCompositor(layers...)

		lineY := area.Min.Y + tabHeight - 1
		lineSide := f.Styles.Tab.InactiveBorder.Bottom
		if !f.focused {
			lineSide = f.Styles.Tab.InactiveBorderBlurred.Bottom
		}
		for lx := x; lx < area.Max.X; lx++ {
			c := uv.NewCell(scr.WidthMethod(), lineSide.Content)
			if c != nil {
				c.Style = lineSide.Style
			}
			scr.SetCell(lx, lineY, c)
		}

		contentY = area.Min.Y + tabHeight + 1
	}

	contentArea := image.Rect(area.Min.X, contentY, area.Max.X, area.Max.Y)
	if contentArea.Dy() <= 0 || contentArea.Dx() <= 0 {
		return nil
	}

	var cur *tea.Cursor
	if f.isConfirmTab() {
		cur = f.confirmComp.Draw(scr, contentArea)
	} else if f.activeIdx < f.numQuestions {
		cur = f.questions[f.activeIdx].Draw(scr, contentArea)
	}
	if cur == nil {
		return nil
	}
	// Question cursors are relative to the content area; the form's
	// is relative to its own area, and only shown inside the content.
	if cur.X < 0 || cur.X >= contentArea.Dx() || cur.Y < 0 || cur.Y >= contentArea.Dy() {
		return nil
	}
	cur.Y += contentY - area.Min.Y
	return cur
}

// tabChromeKind is how much tab bar a form draws above its content.
type tabChromeKind int

const (
	// tabChromeNone draws no tab bar: a single question, or no room.
	tabChromeNone tabChromeKind = iota
	// tabChromeCompactTight draws the one-row label with no blank
	// row below it.
	tabChromeCompactTight
	// tabChromeCompact draws the one-row label and a blank row.
	tabChromeCompact
	// tabChromeBordered draws the bordered tabs and a blank row.
	tabChromeBordered
)

// formContentMinHeight is the content height a tabbed form keeps
// before its tab bar may take any more rows.
const formContentMinHeight = 3

// tabChrome picks the tab bar that fits above the content at the given
// height. Content keeps formContentMinHeight rows first; the bordered
// tabs fold into a one-row label, then that label loses its blank row.
// A tab border is never drawn in part.
func (f *QuestionForm) tabChrome(height int) tabChromeKind {
	switch {
	case !f.showTabs || height < 2:
		return tabChromeNone
	case height >= 4+formContentMinHeight:
		return tabChromeBordered
	case height >= 2+formContentMinHeight:
		return tabChromeCompact
	default:
		return tabChromeCompactTight
	}
}

// drawCompactTabs draws the active tab as a one-row "label · n/m" line
// followed by a rule, for forms too short for the bordered tabs.
func (f *QuestionForm) drawCompactTabs(scr uv.Screen, area uv.Rectangle) {
	f.compositor = nil
	if len(f.labels) == 0 || area.Dx() <= 0 {
		return
	}
	counter := fmt.Sprintf(" · %d/%d", f.activeIdx+1, len(f.labels))
	label := f.labels[f.activeIdx]
	labelBudget := max(1, area.Dx()-ansi.StringWidth(counter))
	combined := ansi.Truncate(ansi.Truncate(label, labelBudget, "…")+counter, area.Dx(), "…")

	textStyle := f.Styles.Tab.ActiveStyle
	lineSide := f.Styles.Tab.InactiveBorder.Bottom
	if !f.focused {
		lineSide = f.Styles.Tab.InactiveBorderBlurred.Bottom
	}
	row := image.Rect(area.Min.X, area.Min.Y, area.Max.X, area.Min.Y+1)
	uv.NewStyledString(textStyle.Styled(combined)).Draw(scr, row)
	for lx := area.Min.X + ansi.StringWidth(combined) + 1; lx < area.Max.X; lx++ {
		c := uv.NewCell(scr.WidthMethod(), lineSide.Content)
		if c != nil {
			c.Style = lineSide.Style
		}
		scr.SetCell(lx, area.Min.Y, c)
	}
}

// HeightChanged reports whether any component's height changed.
func (f *QuestionForm) HeightChanged() bool {
	for _, q := range f.questions {
		if q.HeightChanged() {
			return true
		}
	}
	if f.confirmComp != nil && f.confirmComp.HeightChanged() {
		return true
	}
	return false
}

// SetFocused updates focus state for the active tab.
func (f *QuestionForm) SetFocused(focused bool) {
	f.focused = focused
	if f.isConfirmTab() {
		f.confirmComp.SetFocused(focused)
	} else if f.activeIdx < f.numQuestions {
		f.questions[f.activeIdx].SetFocused(focused)
	}
}

// activeBar returns the active question's scrollbar, if it has one.
func (f *QuestionForm) activeBar() (barScroller, bool) {
	if f.isConfirmTab() {
		return f.confirmComp, f.confirmComp != nil
	}
	if f.activeIdx >= len(f.questions) {
		return nil, false
	}
	s, ok := f.questions[f.activeIdx].(barScroller)
	return s, ok
}

// pointBar follows a press, drag or release of the pointer on the active
// question's scrollbar, and reports whether the bar took it.
func (f *QuestionForm) pointBar(msg tea.Msg) bool {
	s, ok := f.activeBar()
	if !ok {
		return false
	}
	bar, top, total := s.scrollBar()
	top, ok = bar.update(msg, top, total)
	if ok {
		s.scrollTo(top)
	}
	return ok
}

// HandleMouseDown implements [MouseSelectableEditor]: a press on the
// scrollbar starts dragging it.
func (f *QuestionForm) HandleMouseDown(x, y int) bool {
	return f.pointBar(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
}

// HandleMouseDrag implements [MouseSelectableEditor].
func (f *QuestionForm) HandleMouseDrag(x, y int) bool {
	return f.pointBar(tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseLeft})
}

// HandleMouseRelease implements [MouseSelectableEditor].
func (f *QuestionForm) HandleMouseRelease(x, y int) (bool, tea.Cmd) {
	return f.pointBar(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}), nil
}

// SetHover implements MouseClickableEditor. Stores the hover
// position and propagates it to the active component.
func (f *QuestionForm) SetHover(x, y int) {
	f.hoverX = x
	f.hoverY = y
	if s, ok := f.activeBar(); ok {
		bar, _, _ := s.scrollBar()
		bar.hover(x, y)
	}
	if f.isConfirmTab() && f.confirmComp != nil {
		f.confirmComp.SetHover(x, y)
	} else if f.activeIdx < len(f.questions) {
		f.questions[f.activeIdx].SetHover(x, y)
	}
}

// HandlePaste implements PasteableEditor. Forwards paste events
// to the active question component if it supports pasting.
func (f *QuestionForm) HandlePaste(msg tea.PasteMsg) tea.Cmd {
	if f.isConfirmTab() {
		return nil
	}
	if f.activeIdx < f.numQuestions {
		if p, ok := f.questions[f.activeIdx].(PasteableEditor); ok {
			return p.HandlePaste(msg)
		}
	}
	return nil
}

// HandleMouseClick implements MouseClickableEditor. It checks if
// the click landed on a tab and switches to it, or delegates to
// the active component for content-area clicks.
func (f *QuestionForm) HandleMouseClick(x, y int) PressResult {
	// Check tabs first.
	if f.showTabs && f.compositor != nil {
		hit := f.compositor.Hit(x, y)
		if !hit.Empty() {
			var idx int
			if _, err := fmt.Sscanf(hit.ID(), "tab_%d", &idx); err == nil {
				if idx >= 0 && idx < len(f.labels) && idx != f.activeIdx {
					f.switchTab(idx)
				}
				return PressActed
			}
		}
	}

	// Delegate to active component. A press on a button or a choice
	// only arms it, so the question keeps its answer until the release.
	if f.isConfirmTab() && f.confirmComp != nil {
		return f.confirmComp.HandleMouseClick(x, y)
	}
	if f.activeIdx < len(f.questions) {
		pressed := f.questions[f.activeIdx].HandleMouseClick(x, y)
		if pressed == PressActed {
			f.answered(false)
		}
		return pressed
	}
	return PressMissed
}

// pressHolder is a question with buttons or choices, which hold a press
// on them and act on its release.
type pressHolder interface {
	PointPress(x, y int) bool
	HandleButtonRelease(x, y int) (done, handled bool)
}

// PointPress implements [MouseClickableEditor]: the active question's
// button or choice a press on it began on shows pressed while the pointer
// is still on it.
func (f *QuestionForm) PointPress(x, y int) bool {
	if f.isConfirmTab() && f.confirmComp != nil {
		return f.confirmComp.PointPress(x, y)
	}
	if f.activeIdx < len(f.questions) {
		if b, ok := f.questions[f.activeIdx].(pressHolder); ok {
			return b.PointPress(x, y)
		}
	}
	return false
}

// HandleButtonRelease implements [MouseClickableEditor]: the active
// question's button a press on it is released over acts.
func (f *QuestionForm) HandleButtonRelease(x, y int) (bool, bool) {
	if f.isConfirmTab() && f.confirmComp != nil {
		return f.confirmComp.HandleButtonRelease(x, y)
	}
	if f.activeIdx < len(f.questions) {
		if b, ok := f.questions[f.activeIdx].(pressHolder); ok {
			if done, handled := b.HandleButtonRelease(x, y); handled {
				return f.answered(done), true
			}
		}
	}
	return false, false
}

// answered keeps the active question's response as its answer after a
// click, and once done moves on to the next tab or submits the form. It
// reports whether the form is done.
func (f *QuestionForm) answered(done bool) bool {
	resp := f.questions[f.activeIdx].Response()
	f.answers[f.activeIdx] = &resp
	f.syncConfirmAnswers()
	if !done {
		return false
	}
	if f.activeIdx < len(f.labels)-1 {
		f.switchTab(f.activeIdx + 1)
		return false
	}
	if !f.hasConfirm {
		f.submit()
		return true
	}
	return false
}

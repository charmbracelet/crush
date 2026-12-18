package dialog

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ui/common"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// providerInlineMaxWidth caps the card so rows stay easy to scan.
const providerInlineMaxWidth = 72

// ProviderInlineIndent shifts the card right so it lines up with the text on
// the landing page. First-run steps that follow the card use it too.
const ProviderInlineIndent = 1

// providerListRows is how many rows of the provider list the card shows when
// nothing is popular, such as a list without a curated selection. With
// popular providers, it shows all of them and the row that unlocks the rest.
// Past that, the list grows as the selection moves down, until it fills the
// space it is given, and then it scrolls.
const providerListRows = 10

// ProviderChoice is one row of the provider card.
type ProviderChoice struct {
	// ID is the provider ID.
	ID string
	// Name is the row's label.
	Name string
	// Detail is a short hint on how to authenticate.
	Detail string
	// NeedsKey marks a provider that only needs an API key. The card asks for
	// it in place instead of handing off to a sign-in dialog.
	NeedsKey bool
	// KeyURL is where to create a key, shown on the key step.
	KeyURL string
	// Ready marks a provider that already has a credential, such as a key
	// in the environment. Choosing it needs nothing more.
	Ready bool
	// Popular marks a provider listed before the full list is unlocked.
	Popular bool
}

// providerRowKind is what a row of the provider list is.
type providerRowKind uint8

const (
	// providerRowChoice is a provider.
	providerRowChoice providerRowKind = iota
	// providerRowUnlock opens the rest of the list below the popular
	// providers.
	providerRowUnlock
	// providerRowDivider separates the popular providers from the rest. It
	// cannot be selected.
	providerRowDivider
)

// providerRow is one row of the provider list as shown.
type providerRow struct {
	kind   providerRowKind
	choice ProviderChoice
}

// providerInlineStep is what the card is currently asking.
type providerInlineStep uint8

const (
	// providerStepList asks which provider to use.
	providerStepList providerInlineStep = iota
	// providerStepKey asks for the chosen provider's API key.
	providerStepKey
)

// ProviderInline is the inline card shown in place of the editor when a
// message is sent and no provider is set up. Like the question form it takes
// over the editor area while it needs an answer, so there is never a text
// input competing with it.
//
// It lists the popular providers first, with a row that unlocks every other
// one below them, A-Z. Typing filters the whole list. For providers that only
// need an API key, the card asks for the key without leaving it.
type ProviderInline struct {
	com      *common.Common
	title    string
	choices  []ProviderChoice
	step     providerInlineStep
	focused  bool
	unlocked bool

	// selected is the highlighted row and top the first row in view, both
	// indexes into rows().
	selected int
	top      int
	// grownRows is how many list rows the card asks for once the list is
	// unlocked and the selection has moved down. It only grows, so going
	// back up does not make the screen jump.
	grownRows int
	// fitRows is how many list rows fit the area the card was last drawn
	// in, or 0 before the first draw.
	fitRows int
	// filter narrows the list to the providers whose name matches.
	filter textinput.Model
	// searched reports whether anything was ever typed in the filter, and
	// noMatch whether the filter currently matches no provider.
	searched bool
	noMatch  bool

	// Key entry state.
	keyFor    ProviderChoice
	input     textinput.Model
	verifying bool
	rejected  bool

	// lastHeight backs HeightChanged.
	lastHeight int

	// SavePath is where a key entered in the card is saved, shown on the
	// key step. Empty leaves the line out.
	SavePath string

	// OnChoose, when set, runs whenever a row is chosen, before the card
	// asks for a key or calls OnSelect. It is meant for observers such as
	// telemetry and must not change the card.
	OnChoose func(ProviderChoice)
	// OnSelect runs when a row that is not key-only is chosen. The UI starts
	// that provider's sign-in or opens the full model list.
	OnSelect func(ProviderChoice) tea.Cmd
	// OnSubmitKey runs when a key is submitted. The UI verifies and saves it
	// off the Update loop, then reports back through [ProviderInline.KeyResult].
	OnSubmitKey func(choice ProviderChoice, apiKey string) tea.Cmd
	// OnCancel runs when the user backs out of the card. It returns the
	// held message to the editor.
	OnCancel func() tea.Cmd
	// OnExpand, OnNoMatch and OnKeyBack, when set, run when the full list
	// opens, when the filter stops matching any provider (with the length
	// of the filter, never its text) and when the user backs out of the key
	// step. Like OnChoose, they are for observers and must not change the
	// card.
	OnExpand  func()
	OnNoMatch func(queryLength int)
	OnKeyBack func(ProviderChoice)

	keyUpDown key.Binding
	keyEnter  key.Binding
	keySave   key.Binding
	keyBack   key.Binding
	keyClose  key.Binding
	keyClear  key.Binding
}

var (
	_ InlineEditor    = (*ProviderInline)(nil)
	_ PasteableEditor = (*ProviderInline)(nil)
	_ StyleRefresher  = (*ProviderInline)(nil)
)

// NewProviderInline creates the card with the given title and providers. The
// popular ones come first in the order given, then the rest in the order
// given. Wire its callbacks before making it the active inline editor.
func NewProviderInline(com *common.Common, title string, choices []ProviderChoice) *ProviderInline {
	input := textinput.New()
	input.SetVirtualCursor(false)
	input.EchoMode = textinput.EchoPassword
	input.Placeholder = "Paste your API key…"
	input.SetStyles(com.Styles.TextInput)

	filter := textinput.New()
	filter.SetVirtualCursor(false)
	filter.Placeholder = "Find a provider…"
	filter.Prompt = "> "
	filter.SetStyles(com.Styles.TextInput)
	// The list is the first step, so typing filters it from the start.
	filter.Focus()

	var popular, rest []ProviderChoice
	for _, ch := range choices {
		if ch.Popular {
			popular = append(popular, ch)
		} else {
			rest = append(rest, ch)
		}
	}

	c := &ProviderInline{
		com:     com,
		title:   title,
		choices: append(popular, rest...),
		input:   input,
		filter:  filter,
		// Letters go to the filter, so only the arrows and their control
		// key twins move the selection.
		keyUpDown: key.NewBinding(
			key.WithKeys("up", "down", "ctrl+p", "ctrl+n"),
			key.WithHelp("↑↓", "choose"),
		),
		keyEnter: key.NewBinding(
			key.WithKeys("enter", "ctrl+y"),
			key.WithHelp("enter", "continue"),
		),
		keySave: key.NewBinding(
			key.WithKeys("enter", "ctrl+y"),
			key.WithHelp("enter", "save and send"),
		),
		keyBack: key.NewBinding(
			key.WithKeys("esc", "alt+esc"),
			key.WithHelp("esc", "back"),
		),
		keyClose: key.NewBinding(
			key.WithKeys("esc", "alt+esc"),
			key.WithHelp("esc", "keep editing"),
		),
		keyClear: key.NewBinding(
			key.WithKeys("esc", "alt+esc"),
			key.WithHelp("esc", "clear"),
		),
	}
	c.lastHeight = c.height()
	return c
}

// SetCancelHelp sets what the help says esc does on the list, such as
// "skip for now" when no message is waiting.
func (c *ProviderInline) SetCancelHelp(desc string) {
	c.keyClose.SetHelp("esc", desc)
}

// popularCount is how many providers are listed before the list is
// unlocked.
func (c *ProviderInline) popularCount() int {
	n := 0
	for n < len(c.choices) && c.choices[n].Popular {
		n++
	}
	return n
}

// rows returns the list as shown: the providers matching the filter, or the
// popular ones followed by the row that unlocks the rest, or once unlocked,
// by a divider and the rest.
func (c *ProviderInline) rows() []providerRow {
	if q := strings.ToLower(strings.TrimSpace(c.filter.Value())); q != "" {
		var rows []providerRow
		for _, ch := range c.choices {
			if strings.Contains(strings.ToLower(ch.Name), q) || strings.Contains(strings.ToLower(ch.ID), q) {
				rows = append(rows, providerRow{choice: ch})
			}
		}
		return rows
	}

	popular := c.popularCount()
	rows := make([]providerRow, 0, len(c.choices)+1)
	for _, ch := range c.choices[:popular] {
		rows = append(rows, providerRow{choice: ch})
	}
	rest := c.choices[popular:]
	switch {
	case len(rest) == 0:
	case popular == 0:
		// Nothing is popular, so there is nothing to unlock either.
	case !c.unlocked:
		return append(rows, providerRow{
			kind:   providerRowUnlock,
			choice: ProviderChoice{Name: fmt.Sprintf("Show all %d providers…", len(rest))},
		})
	default:
		rows = append(rows, providerRow{kind: providerRowDivider, choice: ProviderChoice{Name: "More providers, A–Z"}})
	}
	for _, ch := range rest {
		rows = append(rows, providerRow{choice: ch})
	}
	return rows
}

// Selected returns the highlighted provider. It reports false when the
// highlighted row is not a provider, such as the row that unlocks the rest.
func (c *ProviderInline) Selected() (ProviderChoice, bool) {
	rows := c.rows()
	if c.selected < 0 || c.selected >= len(rows) || rows[c.selected].kind != providerRowChoice {
		return ProviderChoice{}, false
	}
	return rows[c.selected].choice, true
}

// AskingForKey reports whether the card is on its key-entry step.
func (c *ProviderInline) AskingForKey() bool { return c.step == providerStepKey }

// Expanded reports whether the full list was opened.
func (c *ProviderInline) Expanded() bool { return c.unlocked }

// Searched reports whether anything was ever typed in the filter.
func (c *ProviderInline) Searched() bool { return c.searched }

// Filtering reports whether the filter holds a search right now.
func (c *ProviderInline) Filtering() bool { return c.filter.Value() != "" }

// SelectedPosition is the highlighted provider's place among the providers
// shown, from 1, or 0 when the highlighted row is not a provider.
func (c *ProviderInline) SelectedPosition() int {
	if _, ok := c.Selected(); !ok {
		return 0
	}
	return countChoices(c.rows()[:c.selected]) + 1
}

// HandleKey implements [InlineEditor]. The card never reports itself done:
// the UI removes it once a provider is set up or the user backs out.
func (c *ProviderInline) HandleKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	if c.step == providerStepKey {
		return c.handleKeyEntry(msg)
	}

	switch {
	case key.Matches(msg, c.keyClose):
		if c.filter.Value() != "" {
			c.setFilter("")
			return false, nil
		}
		if c.OnCancel != nil {
			return true, c.OnCancel()
		}
		return true, nil
	case key.Matches(msg, c.keyEnter):
		if c.onUnlockRow() {
			c.unlock()
			return false, nil
		}
		choice, ok := c.Selected()
		if !ok {
			return false, nil
		}
		if c.OnChoose != nil {
			c.OnChoose(choice)
		}
		if choice.NeedsKey {
			c.beginKeyEntry(choice)
			return false, textinput.Blink
		}
		if c.OnSelect != nil {
			return false, c.OnSelect(choice)
		}
		return false, nil
	case key.Matches(msg, c.keyUpDown):
		switch msg.String() {
		case "up", "ctrl+p":
			c.move(-1)
		default:
			if c.onUnlockRow() {
				// Going down past the popular providers opens the rest.
				c.unlock()
				return false, nil
			}
			c.move(1)
		}
		return false, nil
	}

	before := c.filter.Value()
	var cmd tea.Cmd
	c.filter, cmd = c.filter.Update(msg)
	if c.filter.Value() != before {
		c.filterChanged()
	}
	return false, cmd
}

// setFilter replaces the filter and puts the selection back at the top.
func (c *ProviderInline) setFilter(value string) {
	c.filter.SetValue(value)
	c.filter.CursorEnd()
	c.filterChanged()
}

// filterChanged puts the selection back at the top and notes whether the
// filter now matches nothing, reporting it once each time it starts to.
func (c *ProviderInline) filterChanged() {
	c.selected, c.top = 0, 0
	q := strings.TrimSpace(c.filter.Value())
	if q != "" {
		c.searched = true
	}
	noMatch := q != "" && len(c.rows()) == 0
	if noMatch && !c.noMatch && c.OnNoMatch != nil {
		c.OnNoMatch(utf8.RuneCountInString(q))
	}
	c.noMatch = noMatch
}

// onUnlockRow reports whether the row that unlocks the rest is highlighted.
func (c *ProviderInline) onUnlockRow() bool {
	rows := c.rows()
	return c.selected >= 0 && c.selected < len(rows) && rows[c.selected].kind == providerRowUnlock
}

// unlock shows every provider and highlights the first one past the popular
// providers. The popular ones stay above it.
func (c *ProviderInline) unlock() {
	if !c.unlocked && c.OnExpand != nil {
		c.OnExpand()
	}
	c.unlocked = true
	// The divider takes the unlock row's place, so the first of the rest
	// comes right after it.
	c.selected = c.popularCount() + 1
	c.grow()
	c.scrollToSelected()
}

// grow makes room for the selection and the row after it, so the list
// lengthens as the selection moves into the rest of it.
func (c *ProviderInline) grow() {
	if !c.unlocked || c.filter.Value() != "" {
		return
	}
	// The selection, the row after it, and the line saying how many more
	// there are.
	grown := max(c.grownRows, min(c.selected+3, len(c.rows())))
	if grown > c.grownRows {
		// The card is about to get taller, so the rows that fit the last
		// draw no longer apply. Scrolling waits for the next draw instead
		// of moving the top rows out of a view that is growing anyway.
		c.fitRows = 0
	}
	c.grownRows = grown
}

// baseRows is how many list rows the card shows before it grows.
func (c *ProviderInline) baseRows() int {
	popular := c.popularCount()
	switch {
	case popular == 0:
		return min(max(len(c.choices), 1), providerListRows)
	case popular < len(c.choices):
		return popular + 1 // The unlock row, and later the divider.
	}
	return popular
}

// listRows is how many list rows the card asks for.
func (c *ProviderInline) listRows() int {
	return max(c.baseRows(), c.grownRows)
}

// listSlots is how many lines the list has: what the card asks for, or
// fewer when the area it was drawn in is smaller.
func (c *ProviderInline) listSlots() int {
	if c.fitRows > 0 {
		return min(c.fitRows, c.listRows())
	}
	return c.listRows()
}

// shownRows is how many rows are shown from top on. When more rows follow,
// the last line says how many instead, so the card always ends with a blank
// line before whatever is under it.
func (c *ProviderInline) shownRows(top, total int) int {
	slots := c.listSlots()
	if total-top <= slots {
		return slots
	}
	return max(1, slots-1)
}

func (c *ProviderInline) handleKeyEntry(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	if c.verifying {
		// Nothing to change while the key is being checked.
		return false, nil
	}
	switch {
	case key.Matches(msg, c.keyBack):
		// Back to the list as it was left, filter included.
		if c.OnKeyBack != nil {
			c.OnKeyBack(c.keyFor)
		}
		c.step = providerStepList
		c.rejected = false
		c.input.SetValue("")
		c.input.Blur()
		if c.focused {
			c.filter.Focus()
		}
		return false, nil
	case key.Matches(msg, c.keySave):
		apiKey := strings.TrimSpace(c.input.Value())
		if apiKey == "" || c.OnSubmitKey == nil {
			return false, nil
		}
		c.verifying = true
		c.rejected = false
		c.input.Blur()
		return false, c.OnSubmitKey(c.keyFor, apiKey)
	}

	c.rejected = false
	var cmd tea.Cmd
	c.input, cmd = c.input.Update(msg)
	return false, cmd
}

// HandlePaste implements [PasteableEditor]. A paste goes to the key on the
// key step and to the filter on the list.
func (c *ProviderInline) HandlePaste(msg tea.PasteMsg) tea.Cmd {
	if c.step == providerStepList {
		var cmd tea.Cmd
		c.filter, cmd = c.filter.Update(msg)
		c.filterChanged()
		return cmd
	}
	if c.verifying {
		return nil
	}
	c.rejected = false
	var cmd tea.Cmd
	c.input, cmd = c.input.Update(msg)
	return cmd
}

// KeyResult reports the outcome of checking a submitted key. A rejected key
// puts the card back to asking so the user can try again; an accepted one
// leaves it as is, since the UI is about to replace it.
func (c *ProviderInline) KeyResult(accepted bool) {
	if accepted {
		return
	}
	c.verifying = false
	c.rejected = true
	c.input.SetValue("")
	c.input.Focus()
}

func (c *ProviderInline) beginKeyEntry(choice ProviderChoice) {
	c.step = providerStepKey
	c.keyFor = choice
	c.verifying = false
	c.rejected = false
	c.input.SetValue("")
	c.input.Focus()
	c.filter.Blur()
}

// move moves the selection by one row, skipping the divider. It stops at
// either end of the list rather than wrapping, since the list is long and
// the popular providers belong at the top.
func (c *ProviderInline) move(delta int) {
	rows := c.rows()
	next := c.selected + delta
	if next >= 0 && next < len(rows) && rows[next].kind == providerRowDivider {
		next += delta
	}
	if next < 0 || next >= len(rows) {
		return
	}
	c.selected = next
	if delta > 0 {
		c.grow()
	}
	c.scrollToSelected()
}

// scrollToSelected moves the view just enough to show the selection, and no
// further down than the list needs.
func (c *ProviderInline) scrollToSelected() {
	rows := c.rows()
	c.top = min(c.top, max(0, len(rows)-c.listSlots()))
	if c.selected < c.top {
		c.top = c.selected
	}
	for c.top < c.selected && c.selected >= c.top+c.shownRows(c.top, len(rows)) {
		c.top++
	}
	// Bring the divider into view with the first row under it, so it is
	// clear where the rest begins.
	if c.top > 0 && c.top == c.selected && c.top-1 < len(rows) && rows[c.top-1].kind == providerRowDivider {
		c.top--
	}
}

// SetFocused implements [InlineEditor].
func (c *ProviderInline) SetFocused(focused bool) {
	c.focused = focused
	input := &c.filter
	if c.step == providerStepKey {
		if c.verifying {
			return
		}
		input = &c.input
	}
	if focused {
		input.Focus()
	} else {
		input.Blur()
	}
}

// RefreshStyles implements [StyleRefresher].
func (c *ProviderInline) RefreshStyles() {
	c.input.SetStyles(c.com.Styles.TextInput)
	c.filter.SetStyles(c.com.Styles.TextInput)
}

// keyStepHeight is what the key step itself needs: the question, a blank
// line, the input, a status line, a blank line, and where to get the key and
// where it is saved.
const keyStepHeight = 7

// providerListChrome is the card's lines around the list rows: the question,
// a blank line, the filter, the line saying how many rows are above, and the
// one saying how many are below.
const providerListChrome = 5

// height is the number of lines the card takes. It changes only when the
// list grows: filtering it and moving on to the key step keep the height, so
// nothing on screen jumps.
func (c *ProviderInline) height() int {
	return max(providerListChrome+c.listRows(), keyStepHeight)
}

// Height implements [InlineEditor].
func (c *ProviderInline) Height(int) int { return c.height() }

// HeightChanged implements [InlineEditor].
func (c *ProviderInline) HeightChanged() bool {
	h := c.height()
	changed := h != c.lastHeight
	c.lastHeight = h
	return changed
}

// ShortHelp implements [InlineEditor].
func (c *ProviderInline) ShortHelp() []key.Binding {
	if c.step == providerStepKey {
		if c.verifying {
			return nil
		}
		return []key.Binding{c.keySave, c.keyBack}
	}
	if c.filter.Value() != "" {
		return []key.Binding{c.keyUpDown, c.keyEnter, c.keyClear}
	}
	return []key.Binding{c.keyUpDown, c.keyEnter, c.keyClose}
}

// Draw implements [InlineEditor].
func (c *ProviderInline) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	width := max(1, min(providerInlineMaxWidth, area.Dx()-ProviderInlineIndent))
	// The UI may give the card less room than it asks for; show fewer rows
	// then, and keep the selection in view.
	c.fitRows = max(1, area.Dy()-providerListChrome)
	if c.step == providerStepList {
		c.scrollToSelected()
	}
	view := c.render(width)

	origin := uv.Rect(area.Min.X+ProviderInlineIndent, area.Min.Y, width, area.Dy())
	uv.NewStyledString(view).Draw(scr, origin)

	if c.verifying || !c.focused {
		return nil
	}
	cur := c.filter.Cursor()
	if c.step == providerStepKey {
		cur = c.input.Cursor()
	}
	if cur == nil {
		return nil
	}
	// The UI wants the cursor relative to the editor area's top-left. On
	// both steps the input sits on the third row.
	cur.X += ProviderInlineIndent
	cur.Y = 2
	return cur
}

// The card borrows the question tool's styling: a heading, then rows with a
// bar in the gutter on the selected one.

// gutter returns the bar column in front of a row.
func (c *ProviderInline) gutter(active bool) string {
	if active {
		return c.com.Styles.Editor.QuestionCursorBar.Render("┃ ")
	}
	return "  "
}

// header returns the question that opens every step.
func (c *ProviderInline) header(question string, width int) string {
	text := ansi.Truncate(question, max(1, width), "…")
	return c.com.Styles.Editor.QuestionUnselected.Render(text)
}

// render builds the card for the given content width.
func (c *ProviderInline) render(width int) string {
	if c.step == providerStepKey {
		return c.renderKeyEntry(width)
	}

	t := c.com.Styles
	muted := t.Editor.QuestionBody

	// The name column fits every provider, so it does not shift as the
	// filter narrows the list, but leaves room for the details.
	nameWidth := 1
	for _, ch := range c.choices {
		nameWidth = max(nameWidth, lipgloss.Width(ch.Name))
	}
	nameWidth = min(nameWidth, max(1, width/2))

	c.filter.SetWidth(max(1, width-lipgloss.Width(c.filter.Prompt)-1))
	lines := make([]string, 0, c.height())
	lines = append(lines, c.header(c.title, width), "", c.filter.View())

	rows := c.rows()
	end := min(len(rows), c.top+c.shownRows(c.top, len(rows)))
	above := countChoices(rows[:c.top])
	below := countChoices(rows[end:])

	if above > 0 {
		lines = append(lines, c.gutter(false)+muted.Render(fmt.Sprintf("%d more above", above)))
	} else {
		lines = append(lines, "")
	}
	if len(rows) == 0 {
		// Say what was looked for, and where a provider the catalog
		// doesn't have goes.
		empty := fmt.Sprintf("No providers match %q.", c.filter.Value())
		lines = append(lines,
			c.gutter(false)+t.Editor.QuestionUnselected.Render(ansi.Truncate(empty, max(1, width-2), "…")),
			c.gutter(false)+muted.Render(ansi.Truncate("Custom providers go in crushrc.", max(1, width-2), "…")),
		)
	}
	for i := c.top; i < end; i++ {
		row := rows[i]
		if row.kind == providerRowDivider {
			label := ansi.Truncate(row.choice.Name, max(1, width-2), "…")
			lines = append(lines, c.gutter(false)+muted.Render(label))
			continue
		}
		if row.kind == providerRowUnlock {
			// A call to action rather than a provider: one grey line.
			style := muted
			if i == c.selected {
				style = t.Editor.QuestionSelected
			}
			label := ansi.Truncate(row.choice.Name, max(1, width-2), "…")
			lines = append(lines, c.gutter(i == c.selected)+style.Render(label))
			continue
		}
		lines = append(lines, c.renderRow(row.choice, i == c.selected, nameWidth, width))
	}
	if below > 0 {
		more := fmt.Sprintf("%d more", below)
		if c.filter.Value() == "" {
			more += ", type to filter"
		}
		lines = append(lines, c.gutter(false)+muted.Render(more))
	}
	for len(lines) < c.height() {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

// countChoices counts the providers among rows.
func countChoices(rows []providerRow) int {
	n := 0
	for _, r := range rows {
		if r.kind == providerRowChoice {
			n++
		}
	}
	return n
}

func (c *ProviderInline) renderRow(ch ProviderChoice, selected bool, nameWidth, width int) string {
	t := c.com.Styles
	gutter := c.gutter(selected)

	nameStyle := t.Editor.QuestionUnselected
	if selected {
		nameStyle = t.Editor.QuestionSelected
	}
	label := ansi.Truncate(ch.Name, nameWidth, "…")
	name := nameStyle.Render(label) + strings.Repeat(" ", max(0, nameWidth-lipgloss.Width(label)))

	detail := ""
	if ch.Detail != "" {
		avail := max(0, width-lipgloss.Width(gutter)-nameWidth-2)
		detailStyle := t.Editor.QuestionBody
		if ch.Ready {
			// A credential is already there: say so in the accent color,
			// since this row is the one-keystroke way in.
			detailStyle = t.Initialize.Accent
		}
		detail = "  " + detailStyle.Render(ansi.Truncate(ch.Detail, avail, "…"))
	}
	return gutter + name + detail
}

func (c *ProviderInline) renderKeyEntry(width int) string {
	t := c.com.Styles

	// The input has just its own prompt: a bar in front of it would read as
	// "|>".
	c.input.Prompt = "> "
	c.input.SetWidth(max(1, width-lipgloss.Width(c.input.Prompt)-1))
	input := c.input.View()

	var status string
	switch {
	case c.verifying:
		status = c.gutter(false) + t.Editor.QuestionBody.Render("Checking your key…")
	case c.rejected:
		status = c.gutter(false) + t.Dialog.TitleError.Render("That key didn't work. Paste it again?")
	}

	rows := []string{c.header(c.keyFor.Name+" API key", width), "", input, status}

	// Where to get a key and where it goes, so pasting one is not a leap
	// of faith.
	var notes []string
	if c.keyFor.KeyURL != "" {
		notes = append(notes, t.Editor.QuestionBody.Render("Get one at ")+t.Initialize.Accent.Render(c.keyFor.KeyURL))
	}
	if c.SavePath != "" {
		notes = append(notes, t.Editor.QuestionBody.Render("Saved to "+c.SavePath))
	}
	if len(notes) > 0 {
		rows = append(rows, "")
		for _, n := range notes {
			rows = append(rows, c.gutter(false)+ansi.Truncate(n, max(1, width-2), "…"))
		}
	}
	// Pad to the list's height, with the question staying put at the top.
	for len(rows) < c.height() {
		rows = append(rows, "")
	}
	return strings.Join(rows, "\n")
}

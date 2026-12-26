package dialog

import (
	"cmp"
	"image"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"
)

const (
	// fewChoices is how many items a list can have and still do without a
	// filter.
	fewChoices = 7

	// maxChoiceRows is how many rows of a list show at most, and
	// maxFieldRows how many in a form. The first makes a dialog as tall as
	// the other pickers.
	maxChoiceRows = 14
	maxFieldRows  = 5
)

// chooseWidget is a list to pick from, with a filter if it is long.
type chooseWidget struct {
	noMouse
	com      *common.Common
	all      []list.FilterableItem
	list     promptList
	filter   textinput.Model
	multiple bool
	// alone is set in a dialog of its own, where picking an item answers.
	alone bool
	// widest is the most cells a label and its detail take side by side,
	// and widestDetail a detail.
	widest, widestDetail int
	maxRows              int

	// What the items were last drawn for.
	tokens *styles.Tokens
	below  bool // details go below the labels
	height int  // of the list

	listTop   int // the rows above the list
	lastClick time.Time
	lastItem  list.Item

	keyMap struct{ Up, Down, PageUp, PageDown, First, Last, Toggle key.Binding }
}

func newChooseWidget(com *common.Common, ask lua.Choose, alone bool) (*chooseWidget, int) {
	w := &chooseWidget{
		com:      com,
		list:     promptList{list.NewList()},
		filter:   newPluginInput(cmp.Or(ask.Placeholder, "Type to filter")),
		multiple: ask.Multiple,
		alone:    alone,
		maxRows:  maxFieldRows,
	}
	if alone {
		w.maxRows = maxChoiceRows
	}
	w.all = make([]list.FilterableItem, len(ask.Items))
	for i, choice := range ask.Items {
		label, detail := lipgloss.Width(choice.Label), lipgloss.Width(choice.Detail)
		w.widest = max(w.widest, label+detail)
		w.widestDetail = max(w.widestDetail, detail)
		w.all[i] = &promptItem{pickerRow: newPickerRow(), choice: choice, w: w, index: i}
	}
	for _, i := range ask.Selected {
		if ask.Multiple && i >= 0 && i < len(w.all) {
			w.all[i].(*promptItem).checked = true
		}
	}
	w.show(w.all)
	if len(ask.Selected) > 0 && !ask.Multiple {
		w.list.SetSelected(ask.Selected[0])
	}
	w.list.RegisterRenderCallback(list.FocusedRenderCallback(w.list.List))

	w.keyMap.Up = key.NewBinding(key.WithKeys("up", "ctrl+p"))
	w.keyMap.Down = key.NewBinding(key.WithKeys("down", "ctrl+n"))
	w.keyMap.PageUp = key.NewBinding(key.WithKeys("pgup"))
	w.keyMap.PageDown = key.NewBinding(key.WithKeys("pgdown"))
	w.keyMap.First = key.NewBinding(key.WithKeys("home", "g"))
	w.keyMap.Last = key.NewBinding(key.WithKeys("end", "G"))
	w.keyMap.Toggle = key.NewBinding(key.WithKeys("space"), key.WithHelp("space", "toggle"))
	w.keyMap.Toggle.SetEnabled(w.multiple)
	width := 60
	if w.filters() {
		width = defaultDialogMaxWidth
	} else {
		w.keyMap.Up.SetKeys("up", "ctrl+p", "k")
		w.keyMap.Down.SetKeys("down", "ctrl+n", "j")
	}
	// Enough for the details to go beside the labels, where they get half
	// of a row at most.
	return w, max(width, w.widest+w.markWidth()+6, 2*(w.widestDetail+3)+w.markWidth())
}

// filters reports whether there is a filter above the list.
func (w *chooseWidget) filters() bool { return len(w.all) > fewChoices }

// marked reports whether rows show if they are picked. In a list of its own
// that is the highlighted one, unless there can be several.
func (w *chooseWidget) marked() bool { return w.multiple || !w.alone }

func (w *chooseWidget) markWidth() int {
	if w.marked() {
		return 2
	}
	return 0
}

// show makes items the ones to pick from, starting with the first.
func (w *chooseWidget) show(items []list.FilterableItem) {
	shown := make([]list.Item, len(items))
	for i, item := range items {
		shown[i] = item
	}
	w.list.SetItems(shown...)
	w.list.ScrollToTop()
	w.list.SetSelected(0)
}

// applyFilter shows the items that match what is typed, best first. It runs
// when that changes and not for every frame, as there may be thousands.
func (w *chooseWidget) applyFilter() {
	query := strings.TrimSpace(w.filter.Value())
	if query == "" {
		for _, item := range w.all {
			item.(*promptItem).SetMatch(fuzzy.Match{})
		}
		w.show(w.all)
		return
	}
	matches := fuzzy.FindFrom(query, list.FilterableItemsSource(w.all))
	items := make([]list.FilterableItem, len(matches))
	for i, match := range matches {
		items[i] = w.all[match.Index]
		items[i].(*promptItem).SetMatch(match)
	}
	w.show(items)
}

func (w *chooseWidget) focus(on bool) {
	if on {
		w.list.Focus()
		w.filter.Focus()
	} else {
		w.list.Blur()
		w.filter.Blur()
	}
}

func (w *chooseWidget) handle(msg tea.Msg) (cmd tea.Cmd, used, done bool) {
	if msg, ok := msg.(tea.KeyPressMsg); ok {
		// In a form, going beyond either end leaves the list.
		first, last := w.list.Selected() <= 0, w.list.Selected() == w.list.Len()-1
		switch {
		case key.Matches(msg, w.keyMap.Up):
			w.move(w.list.Selected()-1, w.alone)
			return nil, w.alone || !first, false
		case key.Matches(msg, w.keyMap.Down):
			w.move(w.list.Selected()+1, w.alone)
			return nil, w.alone || !last, false
		case key.Matches(msg, w.keyMap.PageUp):
			w.move(w.list.Selected()-w.pageSize(), false)
			return nil, true, false
		case key.Matches(msg, w.keyMap.PageDown):
			w.move(w.list.Selected()+w.pageSize(), false)
			return nil, true, false
		case key.Matches(msg, w.keyMap.Toggle):
			w.toggle()
			return nil, true, false
		case !w.filters() && key.Matches(msg, w.keyMap.First):
			w.move(0, false)
			return nil, true, false
		case !w.filters() && key.Matches(msg, w.keyMap.Last):
			w.move(w.list.Len()-1, false)
			return nil, true, false
		}
	}
	if !w.filters() {
		return nil, false, false
	}
	before := w.filter.Value()
	w.filter, cmd = w.filter.Update(msg)
	if w.filter.Value() != before {
		w.applyFilter()
	}
	return cmd, true, false
}

// move selects the item at an index. Beyond either end that is the item at
// the other end, or else the last one before it.
func (w *chooseWidget) move(to int, around bool) {
	n := w.list.Len()
	if n == 0 {
		return
	}
	if around {
		to = (to + n) % n
	}
	w.list.SetSelected(max(0, min(to, n-1)))
	w.list.ScrollToSelected()
	// The list is content with one row of the item in sight.
	if hidden := w.list.rowsBefore(w.list.Selected()+1) - w.list.Offset() - w.list.Height(); hidden > 0 {
		w.list.ScrollBy(hidden)
	}
}

func (w *chooseWidget) pageSize() int {
	first, last := w.list.VisibleItemIndices()
	return max(1, last-first)
}

func (w *chooseWidget) toggle() {
	if item, ok := w.list.SelectedItem().(*promptItem); ok {
		item.checked = !item.checked
		item.invalidate()
	}
}

func (w *chooseWidget) value() (any, bool) {
	picked := []int{}
	if !w.multiple {
		if item, ok := w.list.SelectedItem().(*promptItem); ok {
			picked = append(picked, item.index)
		}
		return picked, len(picked) == 0
	}
	for i, item := range w.all {
		if item.(*promptItem).checked {
			picked = append(picked, i)
		}
	}
	return picked, len(picked) == 0
}

// lay decides where the details go in rows of the given width, and has the
// items drawn again if that or the theme changed.
func (w *chooseWidget) lay(width int) {
	row := width - w.markWidth() - 2
	below := w.widest+4 > row || w.widestDetail+2 > row/2
	tokens := w.com.Styles.Tokens
	if below == w.below && tokens == w.tokens {
		return
	}
	w.below, w.tokens = below, tokens
	refreshItems(w.all)
}

func (w *chooseWidget) size(width int) (least, most int) {
	w.lay(width)
	// All items count, so that filtering does not change the dialog's size.
	rows := 0
	for _, item := range w.all[:min(len(w.all), w.maxRows)] {
		rows += item.(*promptItem).rows()
	}
	rows = min(rows, w.maxRows)
	least = min(rows, 3)
	if w.filters() {
		return least + 2, rows + 2
	}
	return least, rows
}

func (w *chooseWidget) render(width, rows int) (string, *tea.Cursor) {
	t := w.com.Styles
	w.lay(width)
	var above []string
	var cursor *tea.Cursor
	if w.filters() {
		var input string
		input, cursor = renderPluginInput(w.com, &w.filter, width)
		above = append(above, input)
		if rows > 3 {
			above = append(above, "")
		}
	}
	w.listTop = len(above)
	height, total, listWidth := sizeStyledList(lipgloss.NewStyle(), w.list, width, max(1, rows-len(above)))
	if height != w.height {
		// Keep the selected item in sight, also when it was chosen before
		// the list had a size.
		w.height = height
		w.move(w.list.Selected(), false)
	}
	body := w.list.Render()
	if w.list.Len() == 0 {
		body = dialogEmptyState(t, emptyNoMatches, listWidth)
	}
	body = lipgloss.NewStyle().Height(height).Render(body)
	body = joinScrollbar(t, body, height, total, height, w.list.Offset())
	return strings.Join(append(above, body), "\n"), cursor
}

func (w *chooseWidget) keys() []key.Binding {
	return []key.Binding{upDownKey("choose"), w.keyMap.Toggle}
}

// click selects the item under the pointer. In a list of its own a second
// click picks it, as in the session dialog.
func (w *chooseWidget) click(x, y int) bool {
	i, _ := w.list.ItemIndexAtPosition(x, y-w.listTop)
	if i < 0 || !image.Pt(x, y-w.listTop).In(image.Rect(0, 0, w.list.Width(), w.list.Height())) {
		return false
	}
	w.list.SetSelected(i)
	if w.multiple {
		w.toggle()
		return false
	}
	item, now := w.list.SelectedItem(), time.Now()
	again := item == w.lastItem && now.Sub(w.lastClick) <= sessionDoubleClickThreshold
	w.lastItem, w.lastClick = item, now
	return again
}

func (w *chooseWidget) wheel(rows int) bool {
	if w.list.TotalHeight() <= w.list.Height() {
		return false
	}
	w.list.ScrollBy(rows)
	return true
}

// promptList is a list that knows how tall its items are without drawing
// them, so that one with thousands opens at once.
type promptList struct{ *list.List }

// TotalHeight returns how many rows all items take.
func (l promptList) TotalHeight() int { return l.rowsBefore(l.Len()) }

// Offset returns how many rows are scrolled out of sight at the top.
func (l promptList) Offset() int {
	i, row := l.ScrollPosition()
	return l.rowsBefore(i) + row
}

// rowsBefore returns how many rows the first n items take.
func (l promptList) rowsBefore(n int) int {
	rows := 0
	for i := range n {
		rows += l.ItemAt(i).(*promptItem).rows()
	}
	return rows
}

// promptItem is one item of a chooseWidget.
type promptItem struct {
	pickerRow
	choice  lua.Choice
	w       *chooseWidget
	index   int
	checked bool
}

var (
	_ list.FilterableItem = (*promptItem)(nil)
	_ list.MatchSettable  = (*promptItem)(nil)
)

// Filter implements [list.FilterableItem].
func (c *promptItem) Filter() string {
	if c.choice.Detail == "" {
		return c.choice.Label
	}
	return c.choice.Label + " " + c.choice.Detail
}

// rows is how many rows the item takes.
func (c *promptItem) rows() int {
	if c.w.below && c.choice.Detail != "" {
		return 2
	}
	return 1
}

// Render implements [list.Item].
func (c *promptItem) Render(width int) string {
	t := c.w.com.Styles
	row := defaultListItemStyles(t)
	detail := c.choice.Detail
	if c.w.below {
		detail = ""
	}
	width -= c.w.markWidth()
	lines := []string{c.render(row, c.choice.Label, detail, width)}
	if c.rows() == 2 {
		style := t.Dialog.SecondaryText
		if c.focused {
			style = row.ItemFocused
		}
		inner := max(0, width-style.GetHorizontalFrameSize())
		text := ansi.Truncate(c.choice.Detail, inner, "…")
		lines = append(lines, style.Render(text+strings.Repeat(" ", max(0, inner-lipgloss.Width(text)))))
	}
	if c.w.marked() {
		lines[0] = c.mark() + lines[0]
		if len(lines) == 2 {
			blank := lipgloss.NewStyle()
			if c.focused {
				blank = row.ItemFocused.UnsetPadding()
			}
			lines[1] = blank.Render("  ") + lines[1]
		}
	}
	return strings.Join(lines, "\n")
}

// mark returns the sign in front of the item that says whether it is picked.
func (c *promptItem) mark() string {
	t := c.w.com.Styles
	picked := c.checked
	if !c.w.multiple {
		picked = c.w.list.SelectedItem() == list.Item(c)
	}
	switch {
	case c.focused && picked:
		return t.Dialog.SelectedItem.PaddingRight(0).Render(styles.RadioOn)
	case c.focused:
		return t.Dialog.SelectedItem.PaddingRight(0).Render(styles.RadioOff)
	case picked:
		return " " + t.Editor.QuestionCheckOn.Render()
	}
	return " " + t.Editor.QuestionCheckOff.Render()
}

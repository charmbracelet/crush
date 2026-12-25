package completions

import (
	"cmp"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/pathrank"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/ordered"
	"github.com/sahilm/fuzzy"
)

const (
	minHeight = 1
	maxHeight = 10
	minWidth  = 10
	maxWidth  = 100
)

// SelectionMsg is sent when a completion is selected.
type SelectionMsg[T any] struct {
	Value    T
	KeepOpen bool // If true, insert without closing.
}

// ClosedMsg is sent when the completions are closed.
type ClosedMsg struct{}

// CompletionItemsLoadedMsg is sent when files have been loaded for completions.
type CompletionItemsLoadedMsg struct {
	Files     []FileCompletionValue
	Resources []ResourceCompletionValue
}

// Completions represents the completions popup component.
type Completions struct {
	// Popup dimensions
	width    int
	height   int
	maxWidth int

	// State
	open    bool
	query   string
	loading bool

	// Key bindings
	keyMap KeyMap

	// List component
	list *list.FilterableList

	// bar is the scrollbar beside the items when they do not all show, and
	// pressed the item a held press began on.
	bar     common.ScrollBar
	pressed common.ButtonPress

	// hoverRow is the row of the item under the pointer, counted from the
	// first one shown, or -1.
	hoverRow int

	// Styling
	normalStyle  lipgloss.Style
	focusedStyle lipgloss.Style
	matchStyle   lipgloss.Style

	// sources are where the items come from: first the project's files and
	// MCP resources, then the Lua plugins. allItems is what they have.
	sources  []source
	allItems []list.FilterableItem
	filtered []list.FilterableItem
}

type source struct {
	items []list.FilterableItem
	// searched means that the source looked for query by itself, so for
	// that query its items are shown as they are.
	searched bool
	query    string
}

// New creates a new completions component.
func New(normalStyle, focusedStyle, matchStyle lipgloss.Style) *Completions {
	l := list.NewFilterableList()
	l.SetGap(0)
	l.SetReverse(true)

	return &Completions{
		maxWidth:     maxWidth,
		keyMap:       DefaultKeyMap(),
		list:         l,
		normalStyle:  normalStyle,
		focusedStyle: focusedStyle,
		matchStyle:   matchStyle,
		hoverRow:     -1,
	}
}

// SetStyles updates the styles used when rendering completion items.
// Existing items are not restyled; subsequent SetItems calls pick up the
// new styles.
func (c *Completions) SetStyles(normalStyle, focusedStyle, matchStyle lipgloss.Style) {
	c.normalStyle = normalStyle
	c.focusedStyle = focusedStyle
	c.matchStyle = matchStyle
	// Items loaded already copied the old styles.
	for _, item := range c.allItems {
		if ci, ok := item.(*CompletionItem); ok {
			ci.setStyles(normalStyle, focusedStyle, matchStyle)
		}
	}
}

// IsOpen returns whether the completions popup is open.
func (c *Completions) IsOpen() bool {
	return c.open
}

// Query returns the current filter query.
func (c *Completions) Query() string {
	return c.query
}

// Size returns the visible size of the popup, its scrollbar included.
func (c *Completions) Size() (width, height int) {
	width, height = c.width, c.rows()
	if c.scrolls() {
		width++
	}
	return width, height + c.listTop()
}

// listTop is the row of the popup that the items begin at, below what says
// that more are on their way.
func (c *Completions) listTop() int {
	if c.loading {
		return 1
	}
	return 0
}

// rows is how many items the popup shows.
func (c *Completions) rows() int {
	return min(len(c.filtered), c.height)
}

// scrolls reports whether the items do not all show, which puts a
// scrollbar beside them.
func (c *Completions) scrolls() bool {
	return len(c.filtered) > c.height
}

// SetMaxWidth keeps the popup from getting wider than the screen.
func (c *Completions) SetMaxWidth(width int) {
	if width = ordered.Clamp(width, int(minWidth), int(maxWidth)); width != c.maxWidth {
		c.maxWidth = width
		c.keepSelection(c.updateSize)
	}
}

// KeyMap returns the key bindings.
func (c *Completions) KeyMap() KeyMap {
	return c.keyMap
}

// Open opens the completions with the files projectFiles lists and the MCP
// resources mcpResources lists. Files that hostFiles names, the host
// application's open files, are listed first. All three are called off the UI
// goroutine.
func (c *Completions) Open(projectFiles, hostFiles func() []string, mcpResources func() map[string][]*mcp.Resource) tea.Cmd {
	c.OpenEmpty()
	return func() tea.Msg {
		var msg CompletionItemsLoadedMsg
		var wg sync.WaitGroup
		wg.Go(func() {
			msg.Files = loadFiles(projectFiles(), hostFiles())
		})
		wg.Go(func() {
			msg.Resources = loadMCPResources(mcpResources())
		})
		wg.Wait()
		return msg
	}
}

// OpenEmpty opens the completions without items, for those that plugins offer.
func (c *Completions) OpenEmpty() {
	c.open = true
	c.query = ""
	c.loading = false
	c.sources, c.allItems = nil, nil
	c.applyNamePriorityFilter("")
	c.list.Focus()
	c.updateSize()
}

// SetItems sets the files and MCP resources and rebuilds the merged list.
func (c *Completions) SetItems(files []FileCompletionValue, resources []ResourceCompletionValue) {
	items := make([]list.FilterableItem, 0, len(files)+len(resources))

	// Add files first.
	for _, file := range files {
		item := NewCompletionItem(
			file.Path,
			file,
			c.normalStyle,
			c.focusedStyle,
			c.matchStyle,
		)
		items = append(items, item)
	}

	// Add MCP resources.
	for _, resource := range resources {
		item := NewCompletionItem(
			resource.MCPName+"/"+cmp.Or(resource.Title, resource.URI),
			resource,
			c.normalStyle,
			c.focusedStyle,
			c.matchStyle,
		)
		items = append(items, item)
	}

	c.open = true
	c.list.Focus()
	c.setSource(0, source{items: items})
}

// SetPluginItems sets what the Lua plugin with the given index, from 0,
// offers for query. searched means that it looked for query by itself, so
// that the items are not filtered by it.
func (c *Completions) SetPluginItems(plugin int, offers []lua.Completion, query string, searched bool) {
	items := make([]list.FilterableItem, len(offers))
	for i, offer := range offers {
		items[i] = newPluginItem(offer, c.normalStyle, c.focusedStyle, c.matchStyle)
	}
	c.setSource(1+plugin, source{items: items, query: query, searched: searched})
}

// SetLoading says whether more items are on their way.
func (c *Completions) SetLoading(loading bool) { c.loading = loading }

func (c *Completions) setSource(i int, s source) {
	if missing := i + 1 - len(c.sources); missing > 0 {
		c.sources = append(c.sources, make([]source, missing)...)
	}
	c.sources[i] = s
	c.allItems = nil
	for _, s := range c.sources {
		c.allItems = append(c.allItems, s.items...)
	}
	c.keepSelection(func() {
		c.applyNamePriorityFilter(c.query)
		c.updateSize()
	})
}

// keepSelection keeps what the user has selected while change alters the
// list, so items that come in late don't slip under enter.
func (c *Completions) keepSelection(change func()) {
	var selected *CompletionItem
	if c.list.Selected() > 0 {
		selected, _ = c.list.SelectedItem().(*CompletionItem)
	}
	change()
	if selected == nil {
		return
	}
	i := slices.IndexFunc(c.filtered, func(item list.FilterableItem) bool {
		return item.(*CompletionItem).value == selected.value
	})
	if i >= 0 {
		c.list.SetSelected(i)
		c.list.ScrollToSelected()
	}
}

// Close closes the completions popup.
func (c *Completions) Close() {
	c.open = false
	c.bar = common.ScrollBar{}
	c.pressed = common.ButtonPress{}
	c.hoverRow = -1
}

// Filter filters the completions with the given query.
func (c *Completions) Filter(query string) {
	if !c.open {
		return
	}

	if query == c.query {
		return
	}

	c.query = query
	c.applyNamePriorityFilter(query)

	c.updateSize()
}

func (c *Completions) applyNamePriorityFilter(query string) {
	// What a source has found itself comes after what is filtered here.
	items, found := c.allItems, []list.FilterableItem(nil)
	if slices.ContainsFunc(c.sources, func(s source) bool { return s.searched && s.query == query }) {
		items = nil
		for _, s := range c.sources {
			if s.searched && s.query == query {
				found = append(found, s.items...)
			} else {
				items = append(items, s.items...)
			}
		}
	}
	if query == "" {
		items, found = nil, c.allItems
	}

	// Match against every item once and set the list items once, with the
	// final order. The list's own filter is bypassed: the popup renders the
	// list directly, so nothing re-filters it.
	matches := pathrank.Rank(query, list.FilterableItemsSource(items))
	filtered := make([]list.FilterableItem, 0, len(matches)+len(found))
	for _, match := range matches {
		item := items[match.Index]
		if ms, ok := item.(list.MatchSettable); ok {
			ms.SetMatch(match)
		}
		filtered = append(filtered, item)
	}
	for _, item := range found {
		if ms, ok := item.(list.MatchSettable); ok {
			ms.SetMatch(fuzzy.Match{})
		}
		filtered = append(filtered, item)
	}
	c.filtered = filtered
	c.list.SetItems(c.filtered...)
}

func (c *Completions) updateSize() {
	// The rows move, so the pointer rests on none until it moves again.
	c.hoverRow = -1
	// The height decides which items are visible, and those the width.
	c.height = ordered.Clamp(len(c.filtered), int(minHeight), int(maxHeight))
	c.list.SetSize(c.maxWidth, c.height)
	c.list.SelectFirst()
	c.list.ScrollToSelected()
	start, end := c.list.VisibleItemIndices()
	width := 0
	for i := start; i <= end; i++ {
		item := c.list.ItemAt(i)
		if item == nil {
			continue
		}
		s := item.(interface{ Text() string }).Text()
		width = max(width, ansi.StringWidth(s))
	}
	c.width = ordered.Clamp(width+2, int(minWidth), c.maxWidth)
	c.list.SetSize(c.width, c.height)
}

// HasItems returns whether there are visible items.
func (c *Completions) HasItems() bool {
	return len(c.filtered) > 0
}

// Visible returns whether there is anything to show.
func (c *Completions) Visible() bool {
	return c.open && (c.HasItems() || c.loading)
}

// Takes returns whether the popup acts on a key, and not the editor. What it
// doesn't show can't be picked, so enter then sends the prompt.
func (c *Completions) Takes(msg tea.KeyPressMsg) bool {
	return c.Visible() && key.Matches(msg, c.keyMap.Cancel) ||
		c.open && c.HasItems() && key.Matches(msg, c.keyMap.Up, c.keyMap.Down, c.keyMap.UpInsert, c.keyMap.DownInsert, c.keyMap.Select)
}

// Update handles key events for the completions.
func (c *Completions) Update(msg tea.KeyPressMsg) (tea.Msg, bool) {
	if !c.Takes(msg) {
		return nil, false
	}
	// The keys move the selection, so the row the pointer lit goes out
	// until the pointer moves again.
	c.hoverRow = -1

	switch {
	case key.Matches(msg, c.keyMap.Up):
		c.selectPrev()
		return nil, true

	case key.Matches(msg, c.keyMap.Down):
		c.selectNext()
		return nil, true

	case key.Matches(msg, c.keyMap.UpInsert):
		c.selectPrev()
		return c.selectCurrent(true), true

	case key.Matches(msg, c.keyMap.DownInsert):
		c.selectNext()
		return c.selectCurrent(true), true

	case key.Matches(msg, c.keyMap.Select):
		return c.selectCurrent(false), true

	case key.Matches(msg, c.keyMap.Cancel):
		c.Close()
		return ClosedMsg{}, true
	}

	return nil, false
}

// selectPrev selects the previous item with circular navigation.
func (c *Completions) selectPrev() {
	items := c.filtered
	if len(items) == 0 {
		return
	}
	if !c.list.SelectPrev() {
		c.list.WrapToEnd()
	}
	c.list.ScrollToSelected()
}

// selectNext selects the next item with circular navigation.
func (c *Completions) selectNext() {
	items := c.filtered
	if len(items) == 0 {
		return
	}
	if !c.list.SelectNext() {
		c.list.WrapToStart()
	}
	c.list.ScrollToSelected()
}

// selectCurrent returns a command with the currently selected item.
func (c *Completions) selectCurrent(keepOpen bool) tea.Msg {
	items := c.filtered
	if len(items) == 0 {
		return nil
	}

	selected := c.list.Selected()
	if selected < 0 || selected >= len(items) {
		return nil
	}

	item, ok := items[selected].(*CompletionItem)
	if !ok {
		return nil
	}

	if !keepOpen {
		c.open = false
	}

	switch item := item.Value().(type) {
	case ResourceCompletionValue:
		return SelectionMsg[ResourceCompletionValue]{
			Value:    item,
			KeepOpen: keepOpen,
		}
	case FileCompletionValue:
		return SelectionMsg[FileCompletionValue]{
			Value:    item,
			KeepOpen: keepOpen,
		}
	case lua.Completion:
		return SelectionMsg[lua.Completion]{
			Value:    item,
			KeepOpen: keepOpen,
		}
	default:
		return nil
	}
}

// Render renders the completions popup.
func (c *Completions) Render() string {
	if !c.open {
		return ""
	}

	var parts []string
	if c.loading {
		parts = append(parts, c.normalStyle.Faint(true).Padding(0, 1).Width(c.width).Render("Loading…"))
	}
	if c.HasItems() {
		parts = append(parts, c.list.List.Render())
	}
	return strings.Join(parts, "\n")
}

// Scrollbar draws the scrollbar beside the items on the popup's background,
// or "" when they all show. Call it after Render, which settles the scroll.
func (c *Completions) Scrollbar(s *styles.Styles) string {
	if !c.open || !c.scrolls() {
		return ""
	}
	above := strings.Repeat(c.normalStyle.UnsetPadding().Render(" ")+"\n", c.listTop())
	return above + c.bar.ViewOn(s, c.normalStyle.GetBackground(), c.height, len(c.filtered), c.top())
}

// Press handles a press of the left button at x, y of the popup: on the
// scrollbar it grabs the thumb, and on an item it holds the press, which
// picks the item once released over it.
func (c *Completions) Press(x, y int) {
	y -= c.listTop()
	if c.onBar(x, y) {
		c.scrollTo(c.bar.Press(y, c.top(), len(c.filtered), c.height))
		return
	}
	c.pressed.Press(c.itemAt(x, y))
}

// Drag follows the pointer dragged to row y of the popup, scrolling the
// items as the thumb moves, and reports whether a press on the popup holds
// the pointer.
func (c *Completions) Drag(y int) bool {
	if !c.bar.Dragging() {
		return c.pressed.Held()
	}
	c.bar.Place(c.top(), len(c.filtered), c.height)
	c.scrollTo(c.bar.Drag(y - c.listTop()))
	return true
}

// PressingItem reports whether a press is held on an item, which picks it
// once released over it.
func (c *Completions) PressingItem() bool { return c.pressed.Held() }

// Release ends a press on a release of button at x, y of the popup: it ends
// a drag of the thumb, or picks the item the press began on if it is
// released over it, returning what enter returns. It reports whether a
// press on the popup held the pointer.
func (c *Completions) Release(button tea.MouseButton, x, y int) (tea.Msg, bool) {
	y -= c.listTop()
	if c.bar.Release(button, c.onBar(x, y)) {
		return nil, true
	}
	held := c.pressed.Held()
	if i := c.pressed.Release(button, c.itemAt(x, y)); i >= 0 {
		c.list.SetSelected(i)
		return c.selectCurrent(false), true
	}
	return nil, held
}

// Hover follows the pointer moving to x, y of the popup with no button
// down: the scrollbar lights while it is on it, and so does the item under
// it, as [Completions.HoverRect] tells. The selection, which enter picks,
// stays with the keys. It reports whether that changed how the popup is
// drawn.
func (c *Completions) Hover(x, y int) bool {
	y -= c.listTop()
	onBar := c.onBar(x, y)
	changed := c.bar.Hover(onBar)
	row := -1
	if !onBar && c.itemAt(x, y) >= 0 {
		row = y
	}
	if row != c.hoverRow {
		c.hoverRow = row
		changed = true
	}
	return changed
}

// HoverRect returns the row of the item under the pointer in popup
// coordinates, for the caller to paint lit, or an empty rectangle.
func (c *Completions) HoverRect() image.Rectangle {
	if !c.open || c.hoverRow < 0 || c.hoverRow >= c.rows() {
		return image.Rectangle{}
	}
	return image.Rect(0, c.hoverRow, c.width, c.hoverRow+1).Add(image.Pt(0, c.listTop()))
}

// Point follows the pointer moving to x, y of the popup while a press is
// held on an item, and reports whether that changes the item drawn pressed.
func (c *Completions) Point(x, y int) bool {
	return c.pressed.Point(c.itemAt(x, y-c.listTop()))
}

// PressRect returns the row of the item a held press began on while the
// pointer is still over it, in popup coordinates, for the caller to paint
// pressed, or an empty rectangle.
func (c *Completions) PressRect() image.Rectangle {
	i := c.pressed.Lit()
	if !c.open || i < 0 {
		return image.Rectangle{}
	}
	first, _ := c.list.ScrollPosition()
	y := first + c.rows() - 1 - i
	if y < 0 || y >= c.rows() {
		return image.Rectangle{}
	}
	return image.Rect(0, y, c.width, y+1).Add(image.Pt(0, c.listTop()))
}

// Scroll scrolls the items by lines, down when positive. The selection
// stays where the keys left it, even out of view, so enter picks what was
// last selected.
func (c *Completions) Scroll(lines int) {
	if !c.open || !c.scrolls() {
		return
	}
	c.scrollTo(c.top() + lines)
}

// top is the row of the items, counted from the top of the popup's content,
// shown in its first row. The list is reversed, its first item at the
// bottom, and it scrolls by whole items, one row each.
func (c *Completions) top() int {
	first, _ := c.list.ScrollPosition()
	return max(len(c.filtered)-c.height-first, 0)
}

// scrollTo shows the items from row top, kept within the content.
func (c *Completions) scrollTo(top int) {
	top = min(max(top, 0), len(c.filtered)-c.height)
	c.list.ScrollToIndex(len(c.filtered) - c.height - top)
}

// onBar reports whether x, y of the popup is on its scrollbar, its grip
// included.
func (c *Completions) onBar(x, y int) bool {
	return c.open && c.scrolls() && y >= 0 && y < c.height && c.bar.Reaches(x-c.width, y)
}

// PaintGrip widens the popup's lit scrollbar thumb, drawn with its top row
// at at on scr, into its grip.
func (c *Completions) PaintGrip(scr uv.Screen, s *styles.Styles, at image.Point) {
	c.bar.PaintGrip(scr, s, at.Add(image.Pt(0, c.listTop())))
}

// itemAt returns the index of the item at x, y of the popup, or -1.
func (c *Completions) itemAt(x, y int) int {
	rows := c.rows()
	if !c.open || x < 0 || x >= c.width || y < 0 || y >= rows {
		return -1
	}
	first, _ := c.list.ScrollPosition()
	if i := first + rows - 1 - y; i < len(c.filtered) {
		return i
	}
	return -1
}

// loadFiles returns the items for files, with the open ones that are listed
// first, in the order given.
func loadFiles(files, open []string) []FileCompletionValue {
	for i, file := range files {
		files[i] = strings.TrimSuffix(file, "/")
	}
	listed := make(map[string]bool, len(files))
	for _, file := range files {
		listed[file] = true
	}
	result := make([]FileCompletionValue, 0, len(files))
	added := make(map[string]bool, len(open))
	for _, path := range open {
		rel := relativePath(path)
		if listed[rel] && !added[rel] {
			added[rel] = true
			result = append(result, FileCompletionValue{Path: rel})
		}
	}
	for _, file := range files {
		if !added[file] {
			result = append(result, FileCompletionValue{Path: file})
		}
	}
	return result
}

// relativePath returns path relative to the working directory, with slashes,
// or "" when it is outside of it.
func relativePath(path string) string {
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(filepath.Clean(path))
	}
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(wd, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	return filepath.ToSlash(rel)
}

func loadMCPResources(all map[string][]*mcp.Resource) []ResourceCompletionValue {
	var resources []ResourceCompletionValue
	for mcpName, mcpResources := range all {
		for _, r := range mcpResources {
			resources = append(resources, ResourceCompletionValue{
				MCPName:  mcpName,
				URI:      r.URI,
				Title:    r.Name,
				MIMEType: r.MIMEType,
			})
		}
	}
	return resources
}

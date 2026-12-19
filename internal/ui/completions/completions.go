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
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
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

	tierExactName = iota
	tierPrefixName
	tierPathSegment
	tierFallback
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
	width  int
	height int

	// State
	open  bool
	query string

	// Key bindings
	keyMap KeyMap

	// List component
	list *list.FilterableList

	// bar is the scrollbar beside the items when they do not all show, and
	// pressed the item a held press began on.
	bar     common.ScrollBar
	pressed common.ButtonPress

	// hoverRow is the row of the item under the pointer, counted from the
	// top of the popup, or -1.
	hoverRow int

	// Styling
	normalStyle  lipgloss.Style
	focusedStyle lipgloss.Style
	matchStyle   lipgloss.Style

	allItems []list.FilterableItem
	filtered []list.FilterableItem
}

type namePriorityRule struct {
	tier  int
	match func(pathLower, baseLower, stemLower, queryLower string) bool
}

var namePriorityRules = []namePriorityRule{
	{
		tier: tierExactName,
		match: func(_ string, baseLower, stemLower, queryLower string) bool {
			return baseLower == queryLower || stemLower == queryLower
		},
	},
	{
		tier: tierPrefixName,
		match: func(_ string, baseLower, _ string, queryLower string) bool {
			return strings.HasPrefix(baseLower, queryLower)
		},
	},
	{
		tier: tierPathSegment,
		match: func(pathLower, _ string, _ string, queryLower string) bool {
			return hasPathSegment(pathLower, queryLower)
		},
	},
}

// New creates a new completions component.
func New(normalStyle, focusedStyle, matchStyle lipgloss.Style) *Completions {
	l := list.NewFilterableList()
	l.SetGap(0)
	l.SetReverse(true)

	return &Completions{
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
	width = c.width
	if c.scrolls() {
		width++
	}
	return width, c.rows()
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

// KeyMap returns the key bindings.
func (c *Completions) KeyMap() KeyMap {
	return c.keyMap
}

// Open opens the completions with file items from the filesystem and the MCP
// resources mcpResources lists. Files that hostFiles names, the host
// application's open files, are listed first. Both are called off the UI
// goroutine.
func (c *Completions) Open(depth, limit int, hostFiles func() []string, mcpResources func() map[string][]*mcp.Resource) tea.Cmd {
	return func() tea.Msg {
		var msg CompletionItemsLoadedMsg
		var wg sync.WaitGroup
		wg.Go(func() {
			msg.Files = loadFiles(depth, limit, hostFiles())
		})
		wg.Go(func() {
			msg.Resources = loadMCPResources(mcpResources())
		})
		wg.Wait()
		return msg
	}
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
	c.query = ""
	c.allItems = items
	c.filtered = append([]list.FilterableItem(nil), items...)
	c.list.SetItems(c.filtered...)
	c.list.SetFilter("")
	c.list.Focus()

	c.width = maxWidth
	c.height = ordered.Clamp(len(items), int(minHeight), int(maxHeight))
	c.list.SetSize(c.width, c.height)
	c.list.SelectFirst()
	c.list.ScrollToSelected()

	c.updateSize()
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
	if query == "" {
		c.filtered = append([]list.FilterableItem(nil), c.allItems...)
		c.list.SetItems(c.filtered...)
		return
	}

	// Match against every item once and set the list items once, with the
	// final order. The list's own filter isn't used, because it ranks by
	// fuzzy score alone.
	matches := fuzzy.FindFrom(query, list.FilterableItemsSource(c.allItems))

	// Rank each match once up front rather than inside the comparator.
	type rankedItem struct {
		item list.FilterableItem
		tier int
	}
	queryLower := strings.ToLower(strings.TrimSpace(query))
	ranked := make([]rankedItem, len(matches))
	for i, match := range matches {
		item := c.allItems[match.Index]
		if ms, ok := item.(list.MatchSettable); ok {
			ms.SetMatch(match)
		}
		ranked[i] = rankedItem{item: item, tier: namePriorityTier(item.Filter(), queryLower)}
	}
	// Stable, so fuzzy score order is kept within a tier.
	slices.SortStableFunc(ranked, func(a, b rankedItem) int {
		return a.tier - b.tier
	})

	filtered := make([]list.FilterableItem, len(ranked))
	for i, r := range ranked {
		filtered[i] = r.item
	}
	c.filtered = filtered
	c.list.SetItems(c.filtered...)
}

func namePriorityTier(path, queryLower string) int {
	if queryLower == "" {
		return tierFallback
	}

	pathLower := strings.ToLower(path)
	baseLower := strings.ToLower(filepath.Base(strings.ReplaceAll(path, `\`, `/`)))
	stemLower := strings.TrimSuffix(baseLower, filepath.Ext(baseLower))
	for _, rule := range namePriorityRules {
		if rule.match(pathLower, baseLower, stemLower, queryLower) {
			return rule.tier
		}
	}
	return tierFallback
}

// hasPathSegment reports whether queryLower is one of the '/' or '\'
// separated segments of pathLower. Empty segments never match.
func hasPathSegment(pathLower, queryLower string) bool {
	if queryLower == "" {
		return false
	}
	for rest := pathLower; ; {
		i := strings.IndexAny(rest, `/\`)
		seg := rest
		if i >= 0 {
			seg = rest[:i]
		}
		if seg == queryLower {
			return true
		}
		if i < 0 {
			return false
		}
		rest = rest[i+1:]
	}
}

func (c *Completions) updateSize() {
	// The rows move, so the pointer rests on none until it moves again.
	c.hoverRow = -1
	items := c.filtered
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
	c.width = ordered.Clamp(width+2, int(minWidth), int(maxWidth))
	c.height = ordered.Clamp(len(items), int(minHeight), int(maxHeight))
	c.list.SetSize(c.width, c.height)
	c.list.SelectFirst()
	c.list.ScrollToSelected()
}

// HasItems returns whether there are visible items.
func (c *Completions) HasItems() bool {
	return len(c.filtered) > 0
}

// Update handles key events for the completions.
func (c *Completions) Update(msg tea.KeyPressMsg) (tea.Msg, bool) {
	if !c.open {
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
	default:
		return nil
	}
}

// Render renders the completions popup.
func (c *Completions) Render() string {
	if !c.open {
		return ""
	}

	items := c.filtered
	if len(items) == 0 {
		return ""
	}

	return c.list.Render()
}

// Scrollbar draws the scrollbar beside the items on the popup's background,
// or "" when they all show. Call it after Render, which settles the scroll.
func (c *Completions) Scrollbar(s *styles.Styles) string {
	if !c.open || !c.scrolls() {
		return ""
	}
	return c.bar.ViewOn(s, c.normalStyle.GetBackground(), c.height, len(c.filtered), c.top())
}

// Press handles a press of the left button at x, y of the popup: on the
// scrollbar it grabs the thumb, and on an item it holds the press, which
// picks the item once released over it.
func (c *Completions) Press(x, y int) {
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
	c.scrollTo(c.bar.Drag(y))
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
	return image.Rect(0, c.hoverRow, c.width, c.hoverRow+1)
}

// Point follows the pointer moving to x, y of the popup while a press is
// held on an item, and reports whether that changes the item drawn pressed.
func (c *Completions) Point(x, y int) bool {
	return c.pressed.Point(c.itemAt(x, y))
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
	return image.Rect(0, y, c.width, y+1)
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
	c.bar.PaintGrip(scr, s, at)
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

// loadFiles lists the files under the working directory, with the open ones
// that are listed first, in the order given.
func loadFiles(depth, limit int, open []string) []FileCompletionValue {
	files, _, _ := fsext.ListDirectory(".", nil, depth, limit)
	slices.Sort(files)
	for i, file := range files {
		files[i] = filepath.ToSlash(filepath.Clean(file))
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

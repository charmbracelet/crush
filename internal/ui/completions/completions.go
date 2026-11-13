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
	"github.com/charmbracelet/crush/internal/ui/list"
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
	width       int
	height      int
	widthLimit  int
	heightLimit int

	// State
	open  bool
	query string

	// Key bindings
	keyMap KeyMap

	// List component
	list *list.FilterableList

	// Styling
	normalStyle  lipgloss.Style
	focusedStyle lipgloss.Style
	matchStyle   lipgloss.Style

	allItems []list.FilterableItem
	filtered []list.FilterableItem

	// Hit coordinates refer to the last rendered popup, not list order.
	renderedLines int

	// hoverAt is the pointer in popup coordinates, and hoverShown whether
	// the row under it is painted. Keys hide it until the pointer moves.
	hoverAt    image.Point
	hoverShown bool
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
		widthLimit:   maxWidth,
		heightLimit:  maxHeight,
		normalStyle:  normalStyle,
		focusedStyle: focusedStyle,
		matchStyle:   matchStyle,
	}
}

// SetStyles updates the styles used when rendering completion items.
// Existing items are not restyled; subsequent SetItems calls pick up the
// new styles.
func (c *Completions) SetStyles(normalStyle, focusedStyle, matchStyle lipgloss.Style) {
	c.renderedLines = 0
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

// Size returns the visible size of the popup.
func (c *Completions) Size() (width, height int) {
	return min(c.width, c.widthLimit), min(c.height, c.heightLimit, len(c.filtered))
}

// SetSize constrains the popup viewport to its drawable width and height.
// Call it before Size and Render with the available screen area. Increasing
// the limits restores the preferred size without refiltering the candidates.
func (c *Completions) SetSize(width, height int) {
	width, height = max(0, width), max(0, height)
	if c.widthLimit == width && c.heightLimit == height {
		return
	}
	c.widthLimit, c.heightLimit = width, height
	c.list.SetSize(c.Size())
	c.renderedLines = 0
}

// KeyMap returns the key bindings.
func (c *Completions) KeyMap() KeyMap {
	return c.keyMap
}

// Open opens the completions with file items from the filesystem. Files that
// hostFiles names, the host application's open files, are listed first. It
// is called off the UI goroutine.
func (c *Completions) Open(depth, limit int, hostFiles func() []string) tea.Cmd {
	return func() tea.Msg {
		var msg CompletionItemsLoadedMsg
		var wg sync.WaitGroup
		wg.Go(func() {
			msg.Files = loadFiles(depth, limit, hostFiles())
		})
		wg.Go(func() {
			msg.Resources = loadMCPResources()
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
	c.hoverShown = false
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
	c.renderedLines = 0
	c.hoverShown = false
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
	c.hoverShown = false
	c.applyNamePriorityFilter(query)

	c.updateSize()
}

func (c *Completions) applyNamePriorityFilter(query string) {
	if query == "" {
		c.filtered = append([]list.FilterableItem(nil), c.allItems...)
		c.list.SetItems(c.filtered...)
		// Clears the last query's highlights.
		c.list.SetFilter("")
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
	c.renderedLines = 0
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
	c.list.SetSize(c.Size())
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
	c.renderedLines = 0
	c.hoverShown = false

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
	c.renderedLines = 0
	if !c.open {
		return ""
	}

	items := c.filtered
	if len(items) == 0 {
		return ""
	}

	width, height := c.Size()
	if width == 0 || height == 0 {
		return ""
	}
	rendered := c.list.Render()
	if rendered != "" {
		c.renderedLines = strings.Count(rendered, "\n") + 1
	}
	return rendered
}

// HandleHover follows the pointer at popup-local coordinates. Hover only
// paints the row under it and never moves the keyboard selection. It
// reports whether the hovered row changed.
func (c *Completions) HandleHover(x, y int) bool {
	before := c.hoveredIndex()
	c.hoverAt, c.hoverShown = image.Pt(x, y), true
	return c.hoveredIndex() != before
}

// HideHover hides the hovered row, as a held button or a lost window focus
// does, and reports whether one was shown.
func (c *Completions) HideHover() bool {
	shown := c.hoveredIndex() >= 0
	c.hoverShown = false
	return shown
}

// HoverRect returns the rows of the hovered item in popup coordinates, or
// an empty rectangle.
func (c *Completions) HoverRect() image.Rectangle {
	index := c.hoveredIndex()
	if index < 0 {
		return image.Rectangle{}
	}
	top, bottom := -1, -1
	for y := range c.renderedLines {
		if c.itemAtPosition(0, y) == index {
			if top < 0 {
				top = y
			}
			bottom = y + 1
		}
	}
	if top < 0 {
		return image.Rectangle{}
	}
	width, _ := c.Size()
	return image.Rect(0, top, width, bottom)
}

func (c *Completions) hoveredIndex() int {
	if !c.hoverShown {
		return -1
	}
	return c.itemAtPosition(c.hoverAt.X, c.hoverAt.Y)
}

func (c *Completions) HandleClick(button tea.MouseButton, x, y int) (tea.Msg, bool) {
	if button != tea.MouseLeft {
		return nil, false
	}
	index := c.itemAtPosition(x, y)
	if index < 0 {
		return nil, false
	}
	c.list.SetSelected(index)
	return c.selectCurrent(false), true
}

// HandleWheel scrolls the viewport by signed screen lines (positive is down).
// It does not change the selected candidate, accept it, or change focus.
func (c *Completions) HandleWheel(lines int) {
	if !c.open || lines == 0 {
		return
	}
	c.list.ScrollBy(lines)
	c.renderedLines = 0
}

func (c *Completions) itemAtPosition(x, y int) int {
	width, _ := c.Size()
	if !c.open || x < 0 || x >= width || y < 0 || y >= c.renderedLines {
		return -1
	}
	// List.Render reverses individual output lines; its hit tester does not.
	// Reverse by the actual rendered height, not the item count or viewport.
	index, _ := c.list.ItemIndexAtPosition(x, c.renderedLines-1-y)
	return index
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

func loadMCPResources() []ResourceCompletionValue {
	var resources []ResourceCompletionValue
	for mcpName, mcpResources := range mcp.Resources() {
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

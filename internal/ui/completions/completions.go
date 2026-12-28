package completions

import (
	"cmp"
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
		maxWidth:     maxWidth,
		keyMap:       DefaultKeyMap(),
		list:         l,
		normalStyle:  normalStyle,
		focusedStyle: focusedStyle,
		matchStyle:   matchStyle,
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

// Size returns the visible size of the popup.
func (c *Completions) Size() (width, height int) {
	height = min(len(c.filtered), c.height)
	if c.loading {
		height++
	}
	return c.width, height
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
	matches := rank(query, list.FilterableItemsSource(items))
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

// Match returns the paths that match query, in the order the popup lists
// them. As there, the slash that marks a folder is not matched.
func Match(query string, paths []string) []string {
	matches := rank(query, pathSource(paths))
	matched := make([]string, len(matches))
	for i, match := range matches {
		matched[i] = paths[match.Index]
	}
	return matched
}

// pathSource implements [fuzzy.Source] for paths.
type pathSource []string

func (p pathSource) String(i int) string { return strings.TrimSuffix(p[i], "/") }
func (p pathSource) Len() int            { return len(p) }

// rank returns the matches of query in items, best first.
func rank(query string, items fuzzy.Source) []fuzzy.Match {
	matches := fuzzy.FindFrom(query, items)

	// Rank each match once up front rather than inside the comparator.
	type rankedMatch struct {
		match fuzzy.Match
		tier  int
	}
	queryLower := strings.ToLower(strings.TrimSpace(query))
	ranked := make([]rankedMatch, len(matches))
	for i, match := range matches {
		ranked[i] = rankedMatch{match: match, tier: namePriorityTier(match.Str, queryLower)}
	}
	// Stable, so fuzzy score order is kept within a tier.
	slices.SortStableFunc(ranked, func(a, b rankedMatch) int {
		return a.tier - b.tier
	})
	for i, r := range ranked {
		matches[i] = r.match
	}
	return matches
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

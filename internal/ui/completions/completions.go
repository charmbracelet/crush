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
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/ordered"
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

// Mode selects which kind of completion the popup is serving.
type Mode uint

const (
	// ModeMention serves @mentions: files, MCP resources, agents, skills.
	ModeMention Mode = iota
	// ModeCommand serves typed slash commands.
	ModeCommand
)

// CommandCompletionValue is one command row's value in command mode.
type CommandCompletionValue struct {
	ID          string
	Name        string
	Title       string
	Aliases     []string
	Description string
	// AcceptsArguments is true when the command takes a trailing argument
	// string. Phase 1 commands never set it.
	AcceptsArguments bool
}

// CommandSelectionMsg is sent when a command row is selected in command mode.
type CommandSelectionMsg struct {
	ID               string
	Name             string
	AcceptsArguments bool
}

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
	Agents    []AgentCompletionValue
	Skills    []SkillCompletionValue
}

// Completions represents the completions popup component.
type Completions struct {
	// Popup dimensions
	width  int
	height int

	// State
	open  bool
	query string
	// mode selects mention vs command completion. It defaults to
	// ModeMention so existing behavior is unchanged.
	mode Mode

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

// Mode returns the completion mode the popup is currently serving.
func (c *Completions) Mode() Mode {
	return c.mode
}

// Size returns the visible size of the popup.
func (c *Completions) Size() (width, height int) {
	visible := len(c.filtered)
	return c.width, min(visible, c.height)
}

// KeyMap returns the key bindings.
func (c *Completions) KeyMap() KeyMap {
	return c.keyMap
}

// Open opens the completions with file items from the filesystem. Files that
// hostFiles names, the host application's open files, are listed first. It
// is called off the UI goroutine.
func (c *Completions) Open(depth, limit int, hostFiles func() []string, loadMentions func() ([]AgentCompletionValue, []SkillCompletionValue)) tea.Cmd {
	c.mode = ModeMention
	return func() tea.Msg {
		var msg CompletionItemsLoadedMsg
		var wg sync.WaitGroup
		wg.Go(func() {
			msg.Files = loadFiles(depth, limit, hostFiles())
		})
		wg.Go(func() {
			msg.Resources = loadMCPResources()
		})
		if loadMentions != nil {
			wg.Go(func() {
				msg.Agents, msg.Skills = loadMentions()
			})
		}
		wg.Wait()
		return msg
	}
}

// OpenCommands opens the popup in command mode, listing one "/name" row per
// command and selecting the first. Unlike the mention path it needs no
// loading: the catalog is already in memory.
func (c *Completions) OpenCommands(items []CommandCompletionValue) {
	rows := make([]list.FilterableItem, 0, len(items))
	for _, value := range items {
		rows = append(rows, NewCompletionItem("/"+value.Name, value, c.normalStyle, c.focusedStyle, c.matchStyle))
	}

	c.mode = ModeCommand
	c.open = true
	c.query = ""
	c.allItems = rows
	c.filtered = append([]list.FilterableItem(nil), rows...)
	c.list.SetItems(c.filtered...)
	c.list.SetFilter("")
	c.list.Focus()

	c.width = maxWidth
	c.height = ordered.Clamp(len(rows), int(minHeight), int(maxHeight))
	c.list.SetSize(c.width, c.height)
	c.list.SelectFirst()
	c.list.ScrollToSelected()

	c.updateSize()
}

// SetItems sets the files and MCP resources and rebuilds the merged list.
func (c *Completions) SetItems(files []FileCompletionValue, resources []ResourceCompletionValue) {
	c.SetItemsWithMentions(files, resources, nil, nil)
}

// SetItemsWithMentions sets files, MCP resources, agents, and skills and
// rebuilds the merged list.
func (c *Completions) SetItemsWithMentions(files []FileCompletionValue, resources []ResourceCompletionValue, agents []AgentCompletionValue, skills []SkillCompletionValue) {
	items := make([]list.FilterableItem, 0, len(files)+len(resources)+len(agents)+len(skills))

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

	// Add agents and skills as @mentions.
	for _, agent := range agents {
		item := NewCompletionItem(
			"@"+agent.Name,
			agent,
			c.normalStyle,
			c.focusedStyle,
			c.matchStyle,
		)
		items = append(items, item)
	}
	for _, skill := range skills {
		item := NewCompletionItem(
			"@"+skill.Name,
			skill,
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

// Close closes the completions popup and resets to mention mode, so a later
// Open never inherits stale command rows.
func (c *Completions) Close() {
	c.open = false
	c.mode = ModeMention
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
	if c.mode == ModeCommand {
		c.applyCommandFilter(query)
	} else {
		c.applyNamePriorityFilter(query)
	}

	c.updateSize()
}

// commandHaystack is the text a command row matches against.
func commandHaystack(v CommandCompletionValue) string {
	return strings.ToLower(v.Name + " " + strings.Join(v.Aliases, " ") + " " + v.Title + " " + v.Description)
}

// commandTier orders a row for the current query.
func commandTier(item list.FilterableItem, queryLower string) int {
	if queryLower == "" {
		return tierExactName
	}
	completion, ok := item.(*CompletionItem)
	if !ok {
		return tierFallback
	}
	value, ok := completion.Value().(CommandCompletionValue)
	if !ok {
		return tierFallback
	}
	if strings.EqualFold(value.Name, queryLower) {
		return tierExactName
	}
	for _, alias := range value.Aliases {
		if strings.EqualFold(alias, queryLower) {
			return tierExactName
		}
	}
	if strings.HasPrefix(strings.ToLower(value.Name), queryLower) {
		return tierPrefixName
	}
	for _, alias := range value.Aliases {
		if strings.HasPrefix(strings.ToLower(alias), queryLower) {
			return tierPathSegment
		}
	}
	return tierFallback
}

// applyCommandFilter filters command rows on their own name, aliases, title,
// and description. It deliberately does not set fuzzy matches on the items:
// the list's match highlighting indexes the item's filter text, which is not
// the "/name" row text, so a fuzzy match would paint the wrong glyphs.
func (c *Completions) applyCommandFilter(query string) {
	queryLower := strings.ToLower(strings.TrimSpace(query))
	filtered := make([]list.FilterableItem, 0, len(c.allItems))
	for _, item := range c.allItems {
		completion, ok := item.(*CompletionItem)
		if !ok {
			continue
		}
		value, ok := completion.Value().(CommandCompletionValue)
		if !ok {
			continue
		}
		if queryLower == "" || strings.Contains(commandHaystack(value), queryLower) {
			filtered = append(filtered, item)
		}
	}
	slices.SortStableFunc(filtered, func(a, b list.FilterableItem) int {
		return commandTier(a, queryLower) - commandTier(b, queryLower)
	})
	c.filtered = filtered
	c.list.SetItems(filtered...)
}

func (c *Completions) applyNamePriorityFilter(query string) {
	if query == "" {
		c.filtered = append([]list.FilterableItem(nil), c.allItems...)
		c.list.SetItems(c.filtered...)
		return
	}

	c.list.SetItems(c.allItems...)
	c.list.SetFilter(query)
	raw := c.list.FilteredItems()
	filtered := make([]list.FilterableItem, 0, len(raw))
	for _, item := range raw {
		filterable, ok := item.(list.FilterableItem)
		if !ok {
			continue
		}
		filtered = append(filtered, filterable)
	}

	queryLower := strings.ToLower(strings.TrimSpace(query))
	slices.SortStableFunc(filtered, func(a, b list.FilterableItem) int {
		return namePriorityTier(a.Filter(), queryLower) - namePriorityTier(b.Filter(), queryLower)
	})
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

func hasPathSegment(pathLower, queryLower string) bool {
	return slices.Contains(strings.FieldsFunc(pathLower, func(r rune) bool {
		return r == '/' || r == '\\'
	}), queryLower)
}

func (c *Completions) updateSize() {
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

	switch {
	case key.Matches(msg, c.keyMap.Up):
		c.selectPrev()
		return nil, true

	case key.Matches(msg, c.keyMap.Down):
		c.selectNext()
		return nil, true

	case key.Matches(msg, c.keyMap.UpInsert):
		// In command mode the popup never consumes ctrl+p: the app's
		// palette binding must own it.
		if c.mode == ModeCommand {
			return nil, false
		}
		c.selectPrev()
		return c.selectCurrent(true), true

	case key.Matches(msg, c.keyMap.DownInsert):
		if c.mode == ModeCommand {
			return nil, false
		}
		c.selectNext()
		return c.selectCurrent(true), true

	case key.Matches(msg, c.keyMap.Select):
		// Nothing matched: let the key through so typing an unknown
		// command can still be submitted as a prompt.
		if c.mode == ModeCommand && !c.HasItems() {
			return nil, false
		}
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

	if c.mode == ModeCommand {
		value, ok := item.Value().(CommandCompletionValue)
		if !ok {
			return nil
		}
		return CommandSelectionMsg{
			ID:               value.ID,
			Name:             value.Name,
			AcceptsArguments: value.AcceptsArguments,
		}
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
	case AgentCompletionValue:
		return SelectionMsg[AgentCompletionValue]{
			Value:    item,
			KeepOpen: keepOpen,
		}
	case SkillCompletionValue:
		return SelectionMsg[SkillCompletionValue]{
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

	return c.list.List.Render()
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

package chat

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// Exploration tool names. The read/search tools exist in this build; the
// fetch variants are grouped for forward compatibility with upstream tools.
const (
	explorationFetchToolName     = "fetch"
	explorationWebFetchToolName  = "webfetch"
	explorationWebSearchToolName = "websearch"
)

// IsExplorationTool reports whether name is an exploration tool whose calls
// should collapse into a single group row.
func IsExplorationTool(name string) bool {
	switch name {
	case tools.ReadToolName, tools.GlobToolName, tools.GrepToolName,
		explorationFetchToolName, explorationWebFetchToolName,
		explorationWebSearchToolName:
		return true
	}
	return false
}

// ExplorationGroupItem collapses a run of exploration tool calls (reads,
// globs, greps, fetches, searches) into one expandable row.
type ExplorationGroupItem struct {
	*list.Versioned
	*highlightableMessageItem
	*cachedMessageItem
	*focusableMessageItem

	id       string
	children []ToolMessageItem
	expanded bool
	sty      *styles.Styles
}

var (
	_ MessageItem         = (*ExplorationGroupItem)(nil)
	_ Expandable          = (*ExplorationGroupItem)(nil)
	_ Animatable          = (*ExplorationGroupItem)(nil)
	_ NestedToolContainer = (*ExplorationGroupItem)(nil)
	_ list.MouseClickable = (*ExplorationGroupItem)(nil)
	_ KeyEventHandler     = (*ExplorationGroupItem)(nil)
)

// NewExplorationGroupItem creates a group around the first exploration tool.
func NewExplorationGroupItem(sty *styles.Styles, first ToolMessageItem) *ExplorationGroupItem {
	v := list.NewVersioned()
	setToolCompact(first, true)
	return &ExplorationGroupItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		cachedMessageItem:        &cachedMessageItem{},
		focusableMessageItem:     newFocusableMessageItem(v),
		id:                       "explore-group-" + first.ID(),
		children:                 []ToolMessageItem{first},
		sty:                      sty,
	}
}

// setToolCompact toggles a child's compact one-line rendering.
func setToolCompact(tool ToolMessageItem, compact bool) {
	if c, ok := tool.(Compactable); ok {
		c.SetCompact(compact)
	}
}

// ID implements MessageItem.
func (g *ExplorationGroupItem) ID() string {
	return g.id
}

// Children returns the grouped tool items.
func (g *ExplorationGroupItem) Children() []ToolMessageItem {
	return g.children
}

// Len returns how many tool items the group holds.
func (g *ExplorationGroupItem) Len() int {
	return len(g.children)
}

// ToggleExpanded implements Expandable.
func (g *ExplorationGroupItem) ToggleExpanded() bool {
	g.expanded = !g.expanded
	g.clearCache()
	g.Bump()
	return g.expanded
}

// NestedTools implements NestedToolContainer.
func (g *ExplorationGroupItem) NestedTools() []ToolMessageItem {
	return g.children
}

// SetNestedTools implements NestedToolContainer.
func (g *ExplorationGroupItem) SetNestedTools(items []ToolMessageItem) {
	for _, child := range g.children {
		setToolCompact(child, false)
	}
	for _, child := range items {
		setToolCompact(child, true)
	}
	g.children = items
	g.clearCache()
	g.Bump()
}

// AddNestedTool implements NestedToolContainer.
func (g *ExplorationGroupItem) AddNestedTool(tool ToolMessageItem) {
	setToolCompact(tool, true)
	g.children = append(g.children, tool)
	g.clearCache()
	g.Bump()
}

// RemoveTool removes the child with the given tool-call ID. It reports whether
// a child was removed. The removed tool returns to its full rendering so it
// can stand on its own if it is reinserted elsewhere.
func (g *ExplorationGroupItem) RemoveTool(id string) bool {
	for i, child := range g.children {
		if child.ToolCall().ID != id {
			continue
		}
		setToolCompact(child, false)
		g.children = append(g.children[:i], g.children[i+1:]...)
		g.clearCache()
		g.Bump()
		return true
	}
	return false
}

// Spinning implements Animatable. A group spins while any child is running.
func (g *ExplorationGroupItem) Spinning() bool {
	for _, child := range g.children {
		if s, ok := child.(interface{ Spinning() bool }); ok && s.Spinning() {
			return true
		}
	}
	return false
}

// Advance implements Animatable.
func (g *ExplorationGroupItem) Advance() bool {
	changed := false
	for _, child := range g.children {
		if s, ok := child.(Animatable); ok && s.Spinning() && s.Advance() {
			changed = true
		}
	}
	if changed {
		g.Bump()
	}
	return changed
}

// restyleAnim implements animRestyler. Children are embedded in this item's
// output, so their spinner colours have to be rebuilt with it.
func (g *ExplorationGroupItem) restyleAnim() {
	for _, child := range g.children {
		if ar, ok := child.(animRestyler); ok {
			ar.restyleAnim()
		}
	}
}

// childSettled reports whether a child tool has finished running.
func childSettled(t ToolMessageItem) bool {
	if s, ok := t.(interface{ Spinning() bool }); ok {
		return !s.Spinning()
	}
	switch t.Status() {
	case ToolStatusRunning, ToolStatusAwaitingPermission:
		return false
	}
	return true
}

// completed reports whether every child has finished.
func (g *ExplorationGroupItem) completed() bool {
	for _, child := range g.children {
		if !childSettled(child) {
			return false
		}
	}
	return true
}

// counts renders the per-category call counts, e.g. "3 reads, 2 searches".
func (g *ExplorationGroupItem) counts() string {
	var reads, searches, fetches int
	for _, child := range g.children {
		switch child.ToolCall().Name {
		case tools.ReadToolName:
			reads++
		case tools.GlobToolName, tools.GrepToolName:
			searches++
		case explorationFetchToolName, explorationWebFetchToolName,
			explorationWebSearchToolName:
			fetches++
		}
	}
	var parts []string
	if reads > 0 {
		parts = append(parts, pluralCount(reads, "read", "reads"))
	}
	if searches > 0 {
		parts = append(parts, pluralCount(searches, "search", "searches"))
	}
	if fetches > 0 {
		parts = append(parts, pluralCount(fetches, "fetch", "fetches"))
	}
	return strings.Join(parts, ", ")
}

// pluralCount returns "1 read" or "3 reads".
func pluralCount(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// header renders the group's single-line summary.
func (g *ExplorationGroupItem) header(width int) string {
	glyph := g.sty.Tool.IconPending.Render("✱")
	verb := "Exploring"
	if g.completed() {
		glyph = g.sty.Tool.IconSuccess.Render("→")
		verb = "Explored"
	}
	label := g.sty.Tool.ParamMain.Render(verb + ": " + g.counts())
	header := glyph + " " + label
	if width > 0 {
		header = ansi.Truncate(header, width, "…")
	}
	return header
}

// RawRender implements MessageItem.
func (g *ExplorationGroupItem) RawRender(width int) string {
	innerWidth := max(0, width-MessageLeftPaddingTotal)
	content, height, ok := g.getCachedRender(innerWidth)
	if !ok || g.Spinning() {
		content = g.renderRaw(width, innerWidth)
		height = lipgloss.Height(content)
		g.setCachedRender(content, innerWidth, height)
	}
	return g.renderHighlighted(content, innerWidth, height)
}

// renderRaw builds the summary line plus the expanded children. Children
// render at the outer width (their own RawRender removes the body padding) so
// they line up with the group's gutter.
func (g *ExplorationGroupItem) renderRaw(width, innerWidth int) string {
	header := g.header(innerWidth)
	if !g.expanded || len(g.children) == 0 {
		return header
	}
	lines := make([]string, 0, len(g.children)+1)
	lines = append(lines, header)
	for _, child := range g.children {
		lines = append(lines, child.RawRender(width))
	}
	return strings.Join(lines, "\n")
}

// Render implements MessageItem.
func (g *ExplorationGroupItem) Render(width int) string {
	useCache := !g.Spinning() && !g.isHighlighted()
	var key uint64
	if g.expanded {
		key = 1
	}
	if g.focused {
		key += 2
	}
	if useCache {
		if cached, ok := g.getCachedPrefixedRender(width, key); ok {
			return cached
		}
	}
	var prefix string
	if g.focused {
		prefix = g.sty.Messages.ToolCallFocused.Render()
	} else {
		prefix = g.sty.Messages.ToolCallBlurred.Render()
	}
	lines := strings.Split(g.RawRender(width), "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	out := strings.Join(lines, "\n")
	if useCache {
		g.setCachedPrefixedRender(out, width, key)
	}
	return out
}

// HandleMouseClick implements MouseClickable.
func (g *ExplorationGroupItem) HandleMouseClick(btn ansi.MouseButton, x, y int) bool {
	return btn == ansi.MouseLeft
}

// HandleKeyEvent implements KeyEventHandler. Expansion is handled by the
// shared mouse/keyboard paths, so no key is consumed here.
func (g *ExplorationGroupItem) HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd) {
	return false, nil
}

// GroupMessageItems collapses each maximal run of two or more consecutive
// exploration tool items into a single ExplorationGroupItem, preserving order.
// A lone exploration call stays as its own row so its file or pattern remains
// visible without expanding a group.
func GroupMessageItems(sty *styles.Styles, items []MessageItem) []MessageItem {
	if len(items) == 0 {
		return items
	}
	out := make([]MessageItem, 0, len(items))
	var run []ToolMessageItem
	flush := func() {
		switch len(run) {
		case 0:
		case 1:
			out = append(out, run[0])
		default:
			group := NewExplorationGroupItem(sty, run[0])
			for _, tool := range run[1:] {
				group.AddNestedTool(tool)
			}
			out = append(out, group)
		}
		run = nil
	}
	for _, item := range items {
		tool, ok := item.(ToolMessageItem)
		if ok && IsExplorationTool(tool.ToolCall().Name) {
			run = append(run, tool)
			continue
		}
		flush()
		out = append(out, item)
	}
	flush()
	return out
}

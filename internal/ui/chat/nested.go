package chat

import (
	"fmt"

	"charm.land/lipgloss/v2/tree"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// collapsedNestedTools is how many of a subagent's latest tool calls show
// while its item is collapsed. Drawing every call made a busy subagent's
// item slower on each frame and taller than the screen.
const collapsedNestedTools = 10

// nestingToolItem is a tool item that shows the tool calls of the agent
// session it started. While collapsed it lets go of the finished calls that do
// not show, as subagents make thousands of them in a long session.
type nestingToolItem struct {
	*baseToolMessageItem

	tools []ToolMessageItem
	// dropped has the calls let go.
	dropped map[nestedKey]struct{}
}

// nestedKey identifies a nested call. Some providers repeat call IDs, so the
// ID of the message that made it is part of the key.
type nestedKey struct{ messageID, callID string }

func nestedKeyOf(tool ToolMessageItem) nestedKey {
	return nestedKey{tool.MessageID(), tool.ID()}
}

// NestedTools implements [NestedToolContainer].
func (n *nestingToolItem) NestedTools() []ToolMessageItem { return n.tools }

// SetNestedTools implements [NestedToolContainer]. It always bumps the
// version: live updates change the held tools in place and then pass the same
// slice, so there is no telling whether what they draw changed.
func (n *nestingToolItem) SetNestedTools(tools []ToolMessageItem) {
	n.tools = tools
	n.trim()
	n.clearCache()
	n.Bump()
}

// AddNestedTool implements [NestedToolContainer].
func (n *nestingToolItem) AddNestedTool(tool ToolMessageItem) {
	// Mark nested tools as simple (compact) rendering.
	if s, ok := tool.(Compactable); ok {
		s.SetCompact(true)
	}
	n.SetNestedTools(append(n.tools, tool))
}

// DroppedNestedTool implements [NestedToolContainer].
func (n *nestingToolItem) DroppedNestedTool(messageID, callID string) bool {
	_, ok := n.dropped[nestedKey{messageID, callID}]
	return ok
}

// MissingNestedTools implements [NestedToolContainer].
func (n *nestingToolItem) MissingNestedTools() bool {
	return n.expandedContent && len(n.dropped) > 0
}

// RestoreNestedTools implements [NestedToolContainer].
func (n *nestingToolItem) RestoreNestedTools(tools []ToolMessageItem) {
	if !n.expandedContent {
		return // Collapsed again in the meantime.
	}
	held := make(map[nestedKey]ToolMessageItem, len(n.tools))
	for _, tool := range n.tools {
		held[nestedKeyOf(tool)] = tool
	}
	merged := make([]ToolMessageItem, 0, len(tools)+len(n.tools))
	for _, tool := range tools {
		if live, ok := held[nestedKeyOf(tool)]; ok {
			delete(held, nestedKeyOf(tool))
			tool = live
		}
		merged = append(merged, tool)
	}
	// Calls made since the stored ones were read.
	for _, tool := range n.tools {
		if _, ok := held[nestedKeyOf(tool)]; ok {
			merged = append(merged, tool)
		}
	}
	for _, tool := range merged {
		delete(n.dropped, nestedKeyOf(tool))
	}
	n.SetNestedTools(merged)
}

// ToggleExpanded implements [Expandable]. It drops what no longer shows.
func (n *nestingToolItem) ToggleExpanded() bool {
	expanded := n.baseToolMessageItem.ToggleExpanded()
	n.trim()
	return expanded
}

// trim lets go of the finished calls a collapsed item does not show.
func (n *nestingToolItem) trim() {
	older := len(n.tools) - collapsedNestedTools
	if n.expandedContent || older <= 0 {
		return
	}
	kept := make([]ToolMessageItem, 0, collapsedNestedTools)
	for i, tool := range n.tools {
		if s, ok := tool.(Animatable); i >= older || ok && s.Spinning() {
			kept = append(kept, tool)
			continue
		}
		if n.dropped == nil {
			n.dropped = make(map[nestedKey]struct{})
		}
		n.dropped[nestedKeyOf(tool)] = struct{}{}
	}
	n.tools = kept
}

// count returns how many calls the agent made.
func (n *nestingToolItem) count() int { return len(n.dropped) + len(n.tools) }

// addTo adds the calls to an item's tree, only the latest ones unless the
// item is expanded.
func (n *nestingToolItem) addTo(sty *styles.Styles, root *tree.Tree, width int, expanded bool) {
	shown := n.tools
	if !expanded {
		shown = shown[max(0, len(shown)-collapsedNestedTools):]
	}
	if hidden := n.count() - len(shown); hidden > 0 {
		root.Child(sty.Tool.ParamMain.Render(fmt.Sprintf("+ %d earlier tool calls", hidden)))
	}
	for _, tool := range shown {
		root.Child(tool.Render(width))
	}
}

// ReleaseRender implements [list.RenderReleaser].
func (n *nestingToolItem) ReleaseRender() {
	if n.isSpinning() {
		return // Rendered again on every frame.
	}
	n.baseToolMessageItem.ReleaseRender()
	for _, tool := range n.tools {
		if r, ok := tool.(list.RenderReleaser); ok {
			r.ReleaseRender()
		}
	}
}

// restyleAnim implements [animRestyler]. It also reaches nested tools,
// which are not list entries of their own and therefore never receive
// the call directly.
func (n *nestingToolItem) restyleAnim() {
	n.baseToolMessageItem.restyleAnim()
	for _, tool := range n.tools {
		if ar, ok := tool.(animRestyler); ok {
			ar.restyleAnim()
		}
	}
}

// advance steps the item's spinner and those of its nested tools, and reports
// whether any changed. Nested tools are drawn as part of the item, so the list
// only checks the item's version: without the bump their spinners would look
// frozen.
func (n *nestingToolItem) advance() bool {
	changed := n.spinner().Advance()
	for _, tool := range n.tools {
		if s, ok := tool.(Animatable); ok && s.Spinning() && s.Advance() {
			changed = true
		}
	}
	if changed {
		n.Bump()
	}
	return changed
}

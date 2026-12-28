// Package nodes draws what Lua plugins describe with crush.ui.
package nodes

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// Render lays node out in width by height cells and returns the lines, none
// wider than width. With a height of 0 it takes as many lines as it needs.
func Render(t *styles.Styles, node *lua.Node, width, height int) string {
	if node == nil || width <= 0 {
		return ""
	}
	lines := strings.Split(render(t, node, width), "\n")
	if height > 0 && len(lines) > height {
		lines = lines[:height]
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, width, "…")
	}
	return strings.Join(lines, "\n")
}

func render(t *styles.Styles, node *lua.Node, width int) string {
	style := lipgloss.NewStyle().
		Bold(node.Bool("bold")).
		Italic(node.Bool("italic")).
		Faint(node.Bool("faint"))
	if c := t.Tokens.Color(node.Str("fg")); c != nil {
		style = style.Foreground(c)
	}
	if c := t.Tokens.Color(node.Str("bg")); c != nil {
		style = style.Background(c)
	}
	if node.Kind == "box" {
		style = style.Border(lipgloss.RoundedBorder()).BorderForeground(t.Tokens.Color("separator"))
		width -= 2
	}
	parts := make([]string, 0, len(node.Children))
	for _, child := range node.Children {
		parts = append(parts, render(t, child, width))
	}
	content := node.Text
	switch {
	case node.Kind == "row":
		gap := strings.Repeat(" ", min(max(node.Int("gap", 0), 0), width))
		content += strings.Join(parts, gap)
	case len(parts) > 0:
		content += strings.Join(parts, "\n")
	}
	return style.Render(content)
}

// Block draws a view and keeps the result until there is something new to
// draw: the view's nodes, the size or the theme.
type Block struct {
	view *lua.View

	node          *lua.Node
	tokens        *styles.Tokens
	width, height int
	out           string
}

// NewBlock returns a block that draws view.
func NewBlock(view *lua.View) *Block { return &Block{view: view} }

// Render draws the view as [Render] does. It is "" while the plugin has not
// drawn anything yet, or if it has nothing to show.
func (b *Block) Render(t *styles.Styles, width, height int) string {
	node := b.view.Node(width, height)
	if node != b.node || t.Tokens != b.tokens || width != b.width || height != b.height {
		b.node, b.tokens, b.width, b.height = node, t.Tokens, width, height
		b.out = Render(t, node, width, height)
	}
	return b.out
}

package chat

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/ansiext"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// CardItem shows a card that a Lua plugin added to the chat. Without its
// plugin there is just a note of it.
type CardItem struct {
	*list.Versioned
	*highlightableMessageItem
	*cachedMessageItem
	*focusableMessageItem

	id        string
	sessionID string
	card      message.Card
	expanded  bool
	drawing   pluginDrawing
	links     hyperlinkIndex
	sty       *styles.Styles
}

var (
	_ Expandable                 = (*CardItem)(nil)
	_ KeyEventHandler            = (*CardItem)(nil)
	_ list.MouseClickCommandable = (*CardItem)(nil)
)

// NewCardItem creates a [CardItem] for the card in the message with the given
// ID.
func NewCardItem(sty *styles.Styles, id, sessionID string, card message.Card) *CardItem {
	v := list.NewVersioned()
	return &CardItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		cachedMessageItem:        &cachedMessageItem{},
		focusableMessageItem:     newFocusableMessageItem(v),
		id:                       id,
		sessionID:                sessionID,
		card:                     card,
		sty:                      sty,
	}
}

// ID implements [MessageItem].
func (c *CardItem) ID() string { return c.id }

// SetCard changes what the card shows.
func (c *CardItem) SetCard(card message.Card) {
	c.card = card
	c.changed()
}

func (c *CardItem) changed() {
	c.clearCache()
	c.Bump()
}

// SyncPlugins implements [PluginItem].
func (c *CardItem) SyncPlugins(s PluginSync) (changed bool) {
	drawers := func() []*lua.Drawer { return s.Plugins.CardDrawers(c.card.Kind) }
	subject := func() lua.Subject {
		return lua.ChatCard{ID: c.id, Session: c.sessionID, Data: string(c.card.Data), Expanded: c.expanded}
	}
	if !c.drawing.sync(s, c.sty, cappedMessageWidth(s.Width), drawers, subject) {
		return false
	}
	c.changed()
	return true
}

// LeavePlugins implements [PluginItem].
func (c *CardItem) LeavePlugins() { c.drawing.leave() }

// Hidden implements [list.Hideable].
func (c *CardItem) Hidden() bool { return c.drawing.hidden() }

// RawRender implements [MessageItem].
func (c *CardItem) RawRender(width int) string {
	width = cappedMessageWidth(width)
	content, height, ok := c.getCachedRender(width)
	if !ok {
		if c.drawing.drawn {
			content = c.drawing.render(c.sty, width)
		} else {
			content = ansi.Truncate(c.sty.Tool.ResultEmpty.Render(c.note()), max(width, 0), "…")
		}
		height = lipgloss.Height(content)
		c.setCachedRender(content, width, height)
	}
	c.links.index(content)
	return c.renderHighlighted(content, width, height)
}

// note says what is not there to see.
func (c *CardItem) note() string {
	plugin, kind, _ := strings.Cut(c.card.Kind, "/")
	return ansiext.Escape(fmt.Sprintf("%s card of the %s plugin", kind, plugin))
}

// Render implements [MessageItem].
func (c *CardItem) Render(width int) string {
	prefix := c.sty.Messages.ToolCallBlurred
	if c.focused {
		prefix = c.sty.Messages.ToolCallFocused
	}
	return prefixLines(c.RawRender(width), prefix.Render())
}

// ToggleExpanded implements [Expandable].
func (c *CardItem) ToggleExpanded() bool {
	c.expanded = !c.expanded
	c.changed()
	return c.expanded
}

// HandleMouseClickCmd implements [list.MouseClickCommandable]. A click on a
// link opens it, and one anywhere else expands or collapses the card.
func (c *CardItem) HandleMouseClickCmd(btn ansi.MouseButton, x, y int) (bool, tea.Cmd) {
	if btn != ansi.MouseLeft {
		return false, nil
	}
	if url := spanAt(c.links.spans, y, x-MessageLeftPaddingTotal); url != "" {
		return true, openURL(url)
	}
	return true, nil
}

// HandleKeyEvent implements [KeyEventHandler].
func (c *CardItem) HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd) {
	if k := key.String(); k == "c" || k == "y" {
		return true, common.CopyToClipboard(c.copyText(), "Card copied to clipboard")
	}
	return false, nil
}

// copyText is what the card shows, or its data if there is no plugin to show
// it.
func (c *CardItem) copyText() string {
	if c.drawing.drawn {
		return strings.TrimSpace(ansi.Strip(c.drawing.out))
	}
	return string(c.card.Data)
}

package model

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/list"
)

// chatPlugins is the part that Lua plugins have in a [Chat].
type chatPlugins struct {
	manager *lua.Manager
	// generation counts the times plugins registered or removed something.
	generation int
	// active means that a plugin draws in the chat or rewrites its text, or
	// did once, so there may be something of it left.
	active bool
	// near are the items of the last sync.
	near []chat.PluginItem
	// toggled is what the user expanded or collapsed last, until the plugin
	// that draws it has caught up.
	toggled chat.PluginItem
	// expand is whether plugins want the output of tools expanded, nil if
	// they have not said.
	expand *bool
}

// AttachPlugins lets Lua plugins have their part in the chat.
func (m *Chat) AttachPlugins(plugins *lua.Manager) {
	m.plugins = chatPlugins{
		manager: plugins, generation: 1,
		active: plugins.DrawsChat(), expand: plugins.ToolExpansion(),
	}
}

// RefreshPlugins adapts the chat to what plugins have registered and removed.
func (m *Chat) RefreshPlugins() tea.Cmd {
	m.plugins.generation++
	m.plugins.active = m.plugins.active || m.plugins.manager.DrawsChat()
	expand := m.plugins.manager.ToolExpansion()
	if expand == m.plugins.expand {
		return nil
	}
	m.plugins.expand = expand
	m.list.KeepScrollPosition(func() {
		for i := range m.list.Len() {
			if tool, ok := m.list.ItemAt(i).(expandableTool); ok {
				tool.SetExpanded(expand != nil && *expand)
			}
		}
	})
	return m.warmer.beginWarm(0)
}

// expandableTool is a tool call, whose output can be expanded.
type expandableTool interface {
	chat.ToolMessageItem
	SetExpanded(expanded bool)
}

// applyExpansion expands or collapses a new tool call as plugins want it.
func (m *Chat) applyExpansion(msg chat.MessageItem) {
	if tool, ok := msg.(expandableTool); ok && m.plugins.expand != nil {
		tool.SetExpanded(*m.plugins.expand)
	}
}

// maxPluginPasses bounds how often one update goes over the items on screen
// because the drawings of plugins changed which ones these are.
const maxPluginPasses = 5

// SyncPlugins keeps what plugins make of the messages on screen up to date. It
// is for the end of every update. shown is false while there is no chat on
// screen.
//
// A long session costs no more than a short one. Plugins are asked for the
// items in view, and for those around them that could come into view when the
// drawings turn out smaller than Crush's own.
func (m *Chat) SyncPlugins(shown bool) {
	before := m.plugins.near
	m.plugins.near = nil
	if shown && m.plugins.active && m.list.Len() > 0 {
		for range maxPluginPasses {
			if !m.syncPluginsOnce() {
				break
			}
			if m.follow {
				m.list.ScrollToBottom()
			}
		}
	}
	for _, item := range before {
		if !slices.Contains(m.plugins.near, item) {
			item.LeavePlugins()
		}
	}
}

// syncPluginsOnce syncs the items that are near now and reports whether any
// changed.
func (m *Chat) syncPluginsOnce() (changed bool) {
	start, end := m.list.VisibleItemIndices()
	// With the gap after it, an item takes at least two rows.
	ahead := m.list.Height() / 2
	first, last := max(start-ahead, 0), min(end+ahead, m.list.Len()-1)
	sync := chat.PluginSync{Plugins: m.plugins.manager, Generation: m.plugins.generation, Width: m.list.Width()}
	// Plugins answer in the order they are asked, so what is in view goes
	// first.
	for _, sync.Visible = range []bool{true, false} {
		for i := first; i <= last; i++ {
			item, ok := m.list.ItemAt(i).(chat.PluginItem)
			if !ok || sync.Visible != (i >= start && i <= end) {
				continue
			}
			if !slices.Contains(m.plugins.near, item) {
				m.plugins.near = append(m.plugins.near, item)
			}
			if !item.SyncPlugins(sync) {
				continue
			}
			changed = true
			if item == m.plugins.toggled {
				// It grew or shrank because the user wanted it to.
				m.plugins.toggled = nil
				m.list.KeepScrollPosition(func() {})
			}
		}
	}
	return changed
}

// isCard reports whether an item is a card, which can turn up anywhere,
// between the items of one message too.
func isCard(item list.Item) bool {
	_, ok := item.(*chat.CardItem)
	return ok
}

// AppendToMessage appends items that belong to a message that is still being
// written. They go above the cards that plugins have added since, as they do
// when the session is opened again.
func (m *Chat) AppendToMessage(messageID string, msgs ...chat.MessageItem) {
	at := m.list.Len()
	for ; at > 0; at-- {
		if item := m.MessageItemAt(at - 1); !isCard(item) && item.ID() != chat.PendingAssistantID {
			break
		}
	}
	if at == 0 || at == m.list.Len() || !partOf(m.MessageItemAt(at-1), messageID) {
		m.AppendMessages(msgs...)
		return
	}
	items := make([]list.Item, len(msgs))
	for i, msg := range msgs {
		m.applyShowImages(msg)
		m.applyExpansion(msg)
		items[i] = msg
	}
	m.list.InsertItems(at, items...)
	for i := at; i < m.list.Len(); i++ {
		m.idInxMap[m.MessageItemAt(i).ID()] = i
	}
}

// partOf reports whether an item shows a part of the message.
func partOf(item chat.MessageItem, messageID string) bool {
	if tool, ok := item.(chat.ToolMessageItem); ok {
		return tool.MessageID() == messageID
	}
	return item.ID() == messageID || item.ID() == chat.AssistantInfoID(messageID)
}

// appendCard shows a card that a plugin added to the session.
func (m *UI) appendCard(msg *message.Message) {
	m.chat.AppendMessages(chat.ExtractMessageItems(m.com.Styles, msg, nil, "")...)
	m.followCard()
}

// updateCard shows the new data of a card.
func (m *UI) updateCard(msg *message.Message) {
	item, isCard := m.chat.MessageItem(msg.ID).(*chat.CardItem)
	if card, ok := msg.Card(); ok && isCard {
		item.SetCard(card)
		m.followCard()
	}
}

// followCard keeps the end of the chat in view, unless the user is reading
// further up.
func (m *UI) followCard() {
	if m.chat.Follow() {
		m.chat.ScrollToBottom()
	}
}

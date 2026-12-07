package chat

import (
	"encoding/xml"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/attachments"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// skillInvocation represents the XML structure for a loaded skill.
type skillInvocation struct {
	Name         string `xml:"name"`
	Description  string `xml:"description"`
	Location     string `xml:"location"`
	Instructions string `xml:"instructions"`
}

// channelMessage represents the XML structure for a channel-originated
// message pushed by an MCP channel server.
type channelMessage struct {
	XMLName    xml.Name `xml:"channel"`
	Source     string   `xml:"source,attr"`
	Sender     string   `xml:"sender,attr"`
	SenderName string   `xml:"sender_name,attr"`
	Time       string   `xml:"time,attr"`
	Content    string   `xml:",chardata"`
}

// UserMessageItem represents a user message in the chat UI.
type UserMessageItem struct {
	*list.Versioned
	*highlightableMessageItem
	*cachedMessageItem
	*focusableMessageItem

	attachments *attachments.Renderer
	message     *message.Message
	sty         *styles.Styles
	// pending dims the block's left rule while the prompt is queued.
	pending bool
	// hovered brightens the block's left rule under the pointer.
	hovered bool
}

// newAttachmentRenderer builds the renderer user messages use to draw their
// attachments.
func newAttachmentRenderer(sty *styles.Styles) *attachments.Renderer {
	return attachments.NewRenderer(sty.Attachments)
}

// NewUserMessageItem creates a new UserMessageItem.
func NewUserMessageItem(sty *styles.Styles, message *message.Message, attachments *attachments.Renderer) MessageItem {
	v := list.NewVersioned()
	return &UserMessageItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		cachedMessageItem:        &cachedMessageItem{},
		focusableMessageItem:     newFocusableMessageItem(v),
		attachments:              attachments,
		message:                  message,
		sty:                      sty,
	}
}

// Message returns the message the item renders.
func (m *UserMessageItem) Message() *message.Message {
	return m.message
}

// blockChrome returns the raised block chrome for the current state. The
// left rule carries the parent agent's identity hue, brightens on hover or
// focus, and dims to the separator while pending.
func (m *UserMessageItem) blockChrome() lipgloss.Style {
	chrome := m.sty.Messages.Block
	if m.pending {
		return chrome.BorderForeground(m.sty.Identity.Separator)
	}
	rule := m.sty.AgentColor("")
	if m.hovered || m.focused {
		rule = m.sty.AgentHoverColor("")
	}
	return chrome.BorderForeground(rule)
}

// SetFocused implements MessageItem. The block chrome depends on focus, so
// the raw render cache must be dropped when it flips.
func (m *UserMessageItem) SetFocused(focused bool) {
	if m.focused == focused {
		return
	}
	m.focusableMessageItem.SetFocused(focused)
	m.clearCache()
}

// SetHovered implements list.Hoverable. Hover changes the rule color, so
// both the raw and prefixed render caches must be dropped.
func (m *UserMessageItem) SetHovered(hovered bool) {
	if m.hovered == hovered {
		return
	}
	m.hovered = hovered
	m.clearCache()
	m.Bump()
}

// SetPending marks the message as queued, dimming its left rule.
func (m *UserMessageItem) SetPending(pending bool) {
	if m.pending == pending {
		return
	}
	m.pending = pending
	m.clearCache()
	m.Bump()
}

// RawRender implements [MessageItem].
func (m *UserMessageItem) RawRender(width int) string {
	cappedWidth := cappedMessageWidth(width)

	content, height, ok := m.getCachedRender(cappedWidth)
	// cache hit
	if ok {
		return m.renderHighlighted(content, cappedWidth, height)
	}

	block := Block{Chrome: m.blockChrome()}
	block.Body = m.renderBody(block.InnerWidth(cappedWidth))
	content = block.Render(cappedWidth)
	height = lipgloss.Height(content)
	m.setCachedRender(content, cappedWidth, height)
	return m.renderHighlighted(content, cappedWidth, height)
}

// renderBody renders the message text (and any attachments) at the given
// inner width.
func (m *UserMessageItem) renderBody(width int) string {
	msgContent := strings.TrimSpace(m.message.Content().Text)

	var content string
	switch {
	case strings.HasPrefix(msgContent, "<loaded_skill>"):
		content = m.renderSkillInvocation(msgContent, width)
	case strings.HasPrefix(msgContent, "<channel"):
		content = m.renderChannelMessage(msgContent, width)
	default:
		renderer := common.UserMarkdownRenderer(m.sty, width)
		mu := common.LockMarkdownRenderer(renderer)

		mu.Lock()
		result, err := renderer.Render(msgContent)
		mu.Unlock()

		if err != nil {
			content = msgContent
		} else {
			content = strings.TrimSuffix(result, "\n")
		}
	}

	if len(m.message.BinaryContent()) > 0 {
		attachmentsStr := m.renderAttachments(width)
		if content == "" {
			content = attachmentsStr
		} else {
			content = strings.Join([]string{content, "", attachmentsStr}, "\n")
		}
	}

	return content
}

// renderSkillInvocation renders a loaded_skill XML as a special UI element.
func (m *UserMessageItem) renderSkillInvocation(content string, width int) string {
	var skill skillInvocation
	if err := xml.Unmarshal([]byte(content), &skill); err != nil {
		// If parsing fails, just render as markdown
		renderer := common.UserMarkdownRenderer(m.sty, width)
		mu := common.LockMarkdownRenderer(renderer)

		mu.Lock()
		result, err := renderer.Render(content)
		mu.Unlock()

		if err != nil {
			return content
		}
		return strings.TrimSuffix(result, "\n")
	}

	return toolOutputSkillContent(m.sty, skill.Name, skill.Description)
}

// renderChannelMessage parses a <channel source="..." ...>body</channel>
// element and renders only the body as markdown. The metadata
// (sender, channel source, timestamp) is rendered separately by
// ChannelInfoItem so it appears outside the message body, mirroring
// the assistant info line.
func (m *UserMessageItem) renderChannelMessage(raw string, width int) string {
	var ch channelMessage
	if err := xml.Unmarshal([]byte(raw), &ch); err != nil {
		return m.fallbackRender(raw, width)
	}

	body := strings.TrimSpace(ch.Content)
	if body == "" {
		return ""
	}

	renderer := common.UserMarkdownRenderer(m.sty, width)
	mu := common.LockMarkdownRenderer(renderer)
	mu.Lock()
	result, err := renderer.Render(body)
	mu.Unlock()
	if err != nil {
		return body
	}
	return strings.TrimSuffix(result, "\n")
}

// fallbackRender renders text as plain markdown when XML parsing fails.
func (m *UserMessageItem) fallbackRender(content string, width int) string {
	renderer := common.UserMarkdownRenderer(m.sty, width)
	mu := common.LockMarkdownRenderer(renderer)
	mu.Lock()
	result, err := renderer.Render(content)
	mu.Unlock()
	if err != nil {
		return content
	}
	return strings.TrimSuffix(result, "\n")
}

// Render implements MessageItem.
func (m *UserMessageItem) Render(width int) string {
	// The raised block already carries the focus/pending tint, so there is
	// no per-line prefix to prepend. Keep the prefixed cache keyed by focus
	// so it still invalidates when focus flips.
	useCache := !m.isHighlighted()
	var key uint64
	if m.focused {
		key = 1
	}
	if useCache {
		if cached, ok := m.getCachedPrefixedRender(width, key); ok {
			return cached
		}
	}
	out := m.RawRender(width)
	if useCache {
		m.setCachedPrefixedRender(out, width, key)
	}
	return out
}

// ID implements MessageItem.
func (m *UserMessageItem) ID() string {
	return m.message.ID
}

// renderAttachments renders attachments.
func (m *UserMessageItem) renderAttachments(width int) string {
	var attachments []message.Attachment
	for _, at := range m.message.BinaryContent() {
		attachments = append(attachments, message.Attachment{
			FileName: at.Path,
			MimeType: at.MIMEType,
		})
	}
	// This message is already posted, so the attachment can't be removed;
	// don't render the remove button.
	return m.attachments.Render(attachments, false, false, width)
}

// HandleKeyEvent implements KeyEventHandler.
func (m *UserMessageItem) HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd) {
	if k := key.String(); k == "c" || k == "y" {
		text := m.message.Content().Text
		return true, common.CopyToClipboard(text, "Message copied to clipboard")
	}
	return false, nil
}

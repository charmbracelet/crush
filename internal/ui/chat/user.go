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
	"github.com/charmbracelet/x/ansi"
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

	// links indexes the OSC 8 hyperlink spans in the last rendered
	// content, so a plain click on a link opens it in the browser
	// (terminals defer link clicks to the app under mouse reporting;
	// see parseHyperlinkSpans).
	links hyperlinkIndex

	// text is what Lua plugins make of the message, see plugin.go.
	text pluginText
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

// RawRender implements [MessageItem].
func (m *UserMessageItem) RawRender(width int) string {
	cappedWidth := cappedMessageWidth(width)

	content, height, ok := m.getCachedRender(cappedWidth)
	// cache hit
	if ok {
		m.links.index(content)
		return m.renderHighlighted(content, cappedWidth, height)
	}

	msgContent := strings.TrimSpace(m.text.of(m.message.Content().Text))

	// Check if this is a skill invocation (loaded_skill XML)
	if strings.HasPrefix(msgContent, "<loaded_skill>") {
		content = m.renderSkillInvocation(msgContent, cappedWidth)
		height = lipgloss.Height(content)
		m.setCachedRender(content, cappedWidth, height)
		m.links.index(content)
		return m.renderHighlighted(content, cappedWidth, height)
	}

	// Check if this is a channel-originated message.
	if strings.HasPrefix(msgContent, "<channel") {
		content = m.renderChannelMessage(msgContent, cappedWidth)
		height = lipgloss.Height(content)
		m.setCachedRender(content, cappedWidth, height)
		return m.renderHighlighted(content, cappedWidth, height)
	}

	renderer := common.UserMarkdownRenderer(m.sty, cappedWidth)
	mu := common.LockMarkdownRenderer(renderer)

	mu.Lock()
	result, err := renderer.Render(msgContent)
	mu.Unlock()

	if err != nil {
		content = msgContent
	} else {
		content = strings.TrimSuffix(result, "\n")
	}

	if len(m.message.BinaryContent()) > 0 {
		attachmentsStr := m.renderAttachments(cappedWidth)
		if content == "" {
			content = attachmentsStr
		} else {
			content = strings.Join([]string{content, "", attachmentsStr}, "\n")
		}
	}

	height = lipgloss.Height(content)
	m.setCachedRender(content, cappedWidth, height)
	m.links.index(content)
	return m.renderHighlighted(content, cappedWidth, height)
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

// HandleMouseClickCmd implements [list.MouseClickCommandable]. A plain
// click on a hyperlink span opens the URL in the system browser; all
// other clicks fall through unhandled.
func (m *UserMessageItem) HandleMouseClickCmd(btn ansi.MouseButton, x, y int) (bool, tea.Cmd) {
	if btn != ansi.MouseLeft {
		return false, nil
	}
	if url := spanAt(m.links.spans, y, x-MessageLeftPaddingTotal); url != "" {
		return true, openURL(url)
	}
	// The attachment chips are the last line of the message.
	if y == m.height-1 {
		atts := m.attachmentList()
		if i, _ := m.attachments.HitTest(x - MessageLeftPaddingTotal); i >= 0 && i < len(atts) {
			return true, attachments.Preview(atts[i])
		}
	}
	return false, nil
}

// Spot implements [Pointable]: a link, or an attachment chip on the last
// line.
func (m *UserMessageItem) Spot(x, y int) (int, int, bool) {
	if start, end, ok := m.links.spot(x, y); ok || y != m.height-1 {
		return start, end, ok
	}
	start, end, ok := m.attachments.ChipBounds(x - MessageLeftPaddingTotal)
	return start + MessageLeftPaddingTotal, end + MessageLeftPaddingTotal, ok
}

// Render implements MessageItem.
func (m *UserMessageItem) Render(width int) string {
	// Bypass the prefix cache while a highlight range is active so
	// selection drags reflect immediately without invalidating the
	// cache. Highlight changes are intentionally applied "above" the
	// prefix cache.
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
	var prefix string
	if m.focused {
		prefix = m.sty.Messages.UserFocused.Render()
	} else {
		prefix = m.sty.Messages.UserBlurred.Render()
	}
	out := prefixLines(m.RawRender(width), prefix)
	if useCache {
		m.setCachedPrefixedRender(out, width, key)
	}
	return out
}

// ID implements MessageItem.
func (m *UserMessageItem) ID() string {
	return m.message.ID
}

// attachmentList returns the files attached to the message.
func (m *UserMessageItem) attachmentList() []message.Attachment {
	var atts []message.Attachment
	for _, at := range m.message.BinaryContent() {
		atts = append(atts, message.Attachment{
			FilePath: at.Path,
			FileName: at.Path,
			MimeType: at.MIMEType,
			Content:  at.Data,
		})
	}
	return atts
}

// renderAttachments renders attachments.
func (m *UserMessageItem) renderAttachments(width int) string {
	// The renderer copied the styles, and the theme may have changed since.
	m.attachments.SetStyles(m.sty.Attachments)
	// This message is already posted, so the attachment can't be removed;
	// don't render the remove button.
	return m.attachments.Render(m.attachmentList(), false, false, width)
}

// HandleKeyEvent implements KeyEventHandler.
func (m *UserMessageItem) HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd) {
	if k := key.String(); k == "c" || k == "y" {
		text := m.message.Content().Text
		return true, common.CopyToClipboard(text, "Message copied to clipboard")
	}
	return false, nil
}

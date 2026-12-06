package chat

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// CompactionMessageItem renders a session compaction summary as a distinct
// transcript row: a rule line carrying the compaction status and token
// usage, plus an expandable markdown body with the summary itself.
type CompactionMessageItem struct {
	*list.Versioned
	*highlightableMessageItem
	*cachedMessageItem
	*focusableMessageItem

	id       string
	message  *message.Message
	sty      *styles.Styles
	expanded bool
}

var (
	_ MessageItem         = (*CompactionMessageItem)(nil)
	_ Expandable          = (*CompactionMessageItem)(nil)
	_ list.MouseClickable = (*CompactionMessageItem)(nil)
	_ KeyEventHandler     = (*CompactionMessageItem)(nil)
)

// NewCompactionMessageItem creates a [CompactionMessageItem] for a summary
// message.
func NewCompactionMessageItem(sty *styles.Styles, msg *message.Message) MessageItem {
	v := list.NewVersioned()
	return &CompactionMessageItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		cachedMessageItem:        &cachedMessageItem{},
		focusableMessageItem:     newFocusableMessageItem(v),
		id:                       msg.ID,
		message:                  msg,
		sty:                      sty,
	}
}

// ID implements MessageItem. It uses the message ID so the streaming update
// path can find the item and refresh its status as the summary completes.
func (c *CompactionMessageItem) ID() string { return c.id }

// SetMessage replaces the underlying message and invalidates the render.
func (c *CompactionMessageItem) SetMessage(msg *message.Message) {
	c.message = msg
	c.clearCache()
	c.Bump()
}

// ToggleExpanded toggles the summary body.
func (c *CompactionMessageItem) ToggleExpanded() bool {
	c.expanded = !c.expanded
	c.clearCache()
	c.Bump()
	return c.expanded
}

// HandleMouseClick implements MouseClickable. The chat model toggles
// expansion when the item reports the click as handled.
func (c *CompactionMessageItem) HandleMouseClick(btn ansi.MouseButton, x, y int) bool {
	return btn == ansi.MouseLeft
}

// HandleKeyEvent implements KeyEventHandler for copying the summary.
func (c *CompactionMessageItem) HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd) {
	switch key.String() {
	case "c", "y":
		text := strings.TrimSpace(c.message.Content().Text)
		if text == "" {
			return false, nil
		}
		return true, common.CopyToClipboard(text, "Compaction summary copied to clipboard")
	}
	return false, nil
}

// RawRender implements MessageItem.
func (c *CompactionMessageItem) RawRender(width int) string {
	innerWidth := max(0, width-MessageLeftPaddingTotal)
	if content, _, ok := c.getCachedRender(innerWidth); ok {
		return content
	}
	content := c.renderContent(innerWidth)
	c.setCachedRender(content, innerWidth, lipgloss.Height(content))
	return content
}

// Render implements MessageItem.
func (c *CompactionMessageItem) Render(width int) string {
	prefix := c.sty.Messages.SectionHeader.Render()
	lines := strings.Split(c.RawRender(width), "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	out := strings.Join(lines, "\n")
	return c.renderHighlighted(out, width, lipgloss.Height(out))
}

func (c *CompactionMessageItem) renderContent(width int) string {
	if width <= 0 {
		return ""
	}
	header := c.renderHeader(width)
	if !c.expanded {
		return header
	}
	body := strings.TrimSpace(c.message.Content().Text)
	if body == "" {
		return header
	}
	rendered := toolOutputMarkdownContent(c.sty, body, width, true)
	if rendered == "" {
		return header
	}
	return joinToolParts(header, rendered)
}

func (c *CompactionMessageItem) renderHeader(width int) string {
	marker := "▸"
	if c.expanded {
		marker = "▾"
	}
	finish := c.message.FinishPart()
	title := fmt.Sprintf("%s Compaction · %s", marker, compactionStatus(finish))
	var info []string
	if usage := compactionUsage(finish); usage != "" {
		info = append(info, c.sty.Messages.AssistantInfoDuration.Render(usage))
	}
	return common.Section(c.sty, title, width, info...)
}

// compactionStatus maps the summary's finish state onto the label OpenCode
// shows on the rule line. A message with no finish part is still streaming.
func compactionStatus(f *message.Finish) string {
	if f == nil {
		return "Running"
	}
	switch f.Reason {
	case message.FinishReasonCanceled:
		return "Cancelled"
	case message.FinishReasonError, message.FinishReasonContentFilter:
		return "Failed"
	default:
		return "Completed"
	}
}

// compactionUsage formats the tokens consumed by the compaction step.
func compactionUsage(f *message.Finish) string {
	if f == nil {
		return ""
	}
	total := f.TotalTokens
	if total <= 0 {
		total = f.InputTokens + f.CachedTokens + f.OutputTokens
	}
	if total <= 0 {
		return ""
	}
	return formatTokenCount(total) + " tokens"
}

func formatTokenCount(tokens int64) string {
	switch {
	case tokens >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(tokens)/1_000_000)
	case tokens >= 1_000:
		return fmt.Sprintf("%.1fK", float64(tokens)/1_000)
	default:
		return fmt.Sprintf("%d", tokens)
	}
}

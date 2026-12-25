package chat

import (
	"cmp"
	"encoding/xml"
	"fmt"
	"image"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// MessageLeftPaddingTotal is the total width that is taken up by the border +
// padding. We also cap the width so text is readable to the maxTextWidth(120).
const MessageLeftPaddingTotal = 2

// maxTextWidth is the maximum width text messages can be
const maxTextWidth = 120

// Identifiable is an interface for items that can provide a unique identifier.
type Identifiable interface {
	ID() string
}

// Animatable is an interface for items that support animation. Items do
// not schedule their own frames: the UI runs a single animation clock and
// calls Advance on every visible item that reports Spinning.
type Animatable interface {
	// Spinning reports whether the item currently shows a running
	// animation and therefore needs clock ticks.
	Spinning() bool
	// Advance moves the animation forward by one frame and reports
	// whether the rendered output changed. Implementations must bump
	// their version when it did so the list cache re-renders the item.
	Advance() bool
}

// Expandable is an interface for items that can be expanded or collapsed.
type Expandable interface {
	// ToggleExpanded toggles the expanded state of the item. It returns
	// whether the item is now expanded.
	ToggleExpanded() bool
}

// Pointable is an item with spots a click acts on, such as links.
type Pointable interface {
	// Spot returns the columns of the spot at x, y, relative to the item,
	// or ok false if there is none.
	Spot(x, y int) (start, end int, ok bool)
}

// KeyEventHandler is an interface for items that can handle key events.
type KeyEventHandler interface {
	HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd)
}

// MessageItem represents a [message.Message] item that can be displayed in the
// UI and be part of a [list.List] identifiable by a unique ID.
type MessageItem interface {
	list.Item
	list.RawRenderable
	Identifiable
}

// HighlightableMessageItem is a message item that supports highlighting.
type HighlightableMessageItem interface {
	MessageItem
	list.Highlightable
}

// FocusableMessageItem is a message item that supports focus.
type FocusableMessageItem interface {
	MessageItem
	list.Focusable
}

// SendMsg represents a message to send a chat message.
type SendMsg struct {
	Text        string
	Attachments []message.Attachment
}

type highlightableMessageItem struct {
	// version is the parent item's version counter. SetHighlight
	// bumps it on every observable change so the F6 list memo is
	// invalidated when a selection drag enters or leaves the item.
	version *list.Versioned

	startLine int
	startCol  int
	endLine   int
	endCol    int
	// sty supplies the selection style. It is read when highlighting, not
	// copied when the item is built, so a theme switch recolors selections
	// in existing items too.
	sty *styles.Styles
}

var _ list.Highlightable = (*highlightableMessageItem)(nil)

// isHighlighted returns true if the item has a highlight range set.
func (h *highlightableMessageItem) isHighlighted() bool {
	return h.startLine != -1 || h.endLine != -1
}

// renderHighlighted highlights the content if necessary.
func (h *highlightableMessageItem) renderHighlighted(content string, width, height int) string {
	if !h.isHighlighted() {
		return content
	}
	area := image.Rect(0, 0, width, height)
	return list.Highlight(content, area, h.startLine, h.startCol, h.endLine, h.endCol, list.ToHighlighter(h.sty.TextSelection))
}

// SetHighlight implements list.Highlightable.
func (h *highlightableMessageItem) SetHighlight(startLine int, startCol int, endLine int, endCol int) {
	// Adjust columns for the style's left inset (border + padding) since we
	// highlight the content only.
	offset := MessageLeftPaddingTotal
	newStartCol := max(0, startCol-offset)
	newEndCol := endCol
	if endCol >= 0 {
		newEndCol = max(0, endCol-offset)
	}
	if h.startLine == startLine && h.startCol == newStartCol && h.endLine == endLine && h.endCol == newEndCol {
		return
	}
	h.startLine = startLine
	h.startCol = newStartCol
	h.endLine = endLine
	h.endCol = newEndCol
	if h.version != nil {
		h.version.Bump()
	}
}

// Highlight implements list.Highlightable.
func (h *highlightableMessageItem) Highlight() (startLine int, startCol int, endLine int, endCol int) {
	return h.startLine, h.startCol, h.endLine, h.endCol
}

func defaultHighlighter(sty *styles.Styles, v *list.Versioned) *highlightableMessageItem {
	// No highlight as SetHighlight stores it, so drawing an unselected
	// item for the first time does not bump its version.
	return &highlightableMessageItem{
		version:   v,
		startLine: -1,
		startCol:  0,
		endLine:   -1,
		endCol:    -1,
		sty:       sty,
	}
}

// prefixLines prepends prefix to every line of s, empty lines included. It
// allocates once, where splitting, prefixing and joining allocates per line.
func prefixLines(s, prefix string) string {
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}

// cacheClearable is implemented by message items that cache rendered
// output and can be asked to drop the cache.
type cacheClearable interface {
	clearCache()
}

// animRestyler is implemented by message items that own an animated
// spinner whose colors are baked into pre-rendered frames and therefore
// need rebuilding when the theme changes.
type animRestyler interface {
	restyleAnim()
}

// ClearItemCache drops an item's cached rendered output, and that of any
// nested tools, so the next render uses the current styles.
func ClearItemCache(item MessageItem) {
	if cc, ok := item.(cacheClearable); ok {
		cc.clearCache()
	}
	if ar, ok := item.(animRestyler); ok {
		ar.restyleAnim()
	}
	if c, ok := item.(NestedToolContainer); ok {
		for _, nested := range c.NestedTools() {
			if cc, ok := nested.(cacheClearable); ok {
				cc.clearCache()
			}
			if v, ok := nested.(interface{ Bump() }); ok {
				v.Bump()
			}
		}
	}
	if v, ok := item.(interface{ Bump() }); ok {
		v.Bump()
	}
}

// cachedMessageItem caches rendered message content to avoid re-rendering.
//
// This should be used by any message that can store a cached version of its render. e.x user,assistant... and so on
//
// THOUGHT(kujtim): we should consider if its efficient to store the render for different widths
// the issue with that could be memory usage
type cachedMessageItem struct {
	// rendered is the cached rendered string
	rendered string
	// width and height are the dimensions of the cached render
	width  int
	height int

	// prefixedRendered caches the per-line-prefixed Render output (the
	// result of splitting RawRender by newlines and prepending a focus
	// or selection prefix to every line). Items rebuild this every
	// frame today; caching it keyed by (prefixedWidth, prefixedKey)
	// turns Render into a pointer return when item state is stable.
	//
	// Invalidation lives in clearCache; callers must additionally
	// bypass this cache whenever the prefixed output would not be
	// stable (spinner ticks, active highlight ranges) by not calling
	// setCachedPrefixedRender for those frames.
	prefixedRendered string
	prefixedWidth    int
	prefixedKey      uint64
}

// getCachedRender returns the cached render if it exists for the given width.
func (c *cachedMessageItem) getCachedRender(width int) (string, int, bool) {
	if c.width == width && c.rendered != "" {
		return c.rendered, c.height, true
	}
	return "", 0, false
}

// setCachedRender sets the cached render.
func (c *cachedMessageItem) setCachedRender(rendered string, width, height int) {
	c.rendered = rendered
	c.width = width
	c.height = height
}

// getCachedPrefixedRender returns the cached prefixed render if it exists
// for the given (width, key). The key encodes any state that changes the
// per-line prefix (focused/blurred, compact, ...).
func (c *cachedMessageItem) getCachedPrefixedRender(width int, key uint64) (string, bool) {
	if c.prefixedRendered != "" && c.prefixedWidth == width && c.prefixedKey == key {
		return c.prefixedRendered, true
	}
	return "", false
}

// setCachedPrefixedRender stores the cached prefixed render.
func (c *cachedMessageItem) setCachedPrefixedRender(rendered string, width int, key uint64) {
	c.prefixedRendered = rendered
	c.prefixedWidth = width
	c.prefixedKey = key
}

// clearCache clears the cached render.
func (c *cachedMessageItem) clearCache() {
	c.rendered = ""
	c.width = 0
	c.height = 0
	c.prefixedRendered = ""
	c.prefixedWidth = 0
	c.prefixedKey = 0
}

// focusableMessageItem is a base struct for message items that can be focused.
type focusableMessageItem struct {
	// version is the parent item's version counter. SetFocused
	// bumps it whenever focus actually flips so the F6 list memo
	// invalidates the per-line focus prefix.
	version *list.Versioned
	focused bool
}

// newFocusableMessageItem returns a focusableMessageItem wired to the
// shared version counter.
func newFocusableMessageItem(v *list.Versioned) *focusableMessageItem {
	return &focusableMessageItem{version: v}
}

// SetFocused implements MessageItem.
func (f *focusableMessageItem) SetFocused(focused bool) {
	if f.focused == focused {
		return
	}
	f.focused = focused
	if f.version != nil {
		f.version.Bump()
	}
}

// AssistantInfoID returns a stable ID for assistant info items.
func AssistantInfoID(messageID string) string {
	return fmt.Sprintf("%s:assistant-info", messageID)
}

// ShouldShowAssistantInfo reports whether an assistant message should
// render its info footer. The turn that ends the prompt always gets one;
// intermediate turns only get one when a Prism-routed model name is
// available, since that is the only case where the footer adds
// per-turn information. A truncated turn always gets one: it is the
// final turn by definition (the model cannot continue past the token
// limit), and without the footer it would render with the compact
// intermediate-step header, reading as a step of a loop still running.
func ShouldShowAssistantInfo(msg *message.Message) bool {
	finishData := msg.FinishPart()
	if finishData == nil {
		return false
	}
	return finishData.Reason == message.FinishReasonEndTurn ||
		finishData.Reason == message.FinishReasonMaxTokens ||
		msg.PrismModelName != "" || msg.RouterName != ""
}

// AssistantInfoItem renders model info and response time after assistant completes.
type AssistantInfoItem struct {
	*list.Versioned
	*cachedMessageItem

	id                  string
	message             *message.Message
	sty                 *styles.Styles
	cfg                 *config.Config
	lastUserMessageTime time.Time
}

// NewAssistantInfoItem creates a new AssistantInfoItem.
func NewAssistantInfoItem(sty *styles.Styles, message *message.Message, cfg *config.Config, lastUserMessageTime time.Time) MessageItem {
	return &AssistantInfoItem{
		Versioned:           list.NewVersioned(),
		cachedMessageItem:   &cachedMessageItem{},
		id:                  AssistantInfoID(message.ID),
		message:             message,
		sty:                 sty,
		cfg:                 cfg,
		lastUserMessageTime: lastUserMessageTime,
	}
}

// SetConfig has the item follow another config, such as one with another
// format of timestamps.
func (a *AssistantInfoItem) SetConfig(cfg *config.Config) {
	a.cfg = cfg
	a.clearCache()
	a.Bump()
}

// ID implements MessageItem.
func (a *AssistantInfoItem) ID() string {
	return a.id
}

// RawRender implements MessageItem.
func (a *AssistantInfoItem) RawRender(width int) string {
	innerWidth := max(0, width-MessageLeftPaddingTotal)
	content, _, ok := a.getCachedRender(innerWidth)
	if !ok {
		content = a.renderContent(innerWidth)
		height := lipgloss.Height(content)
		a.setCachedRender(content, innerWidth, height)
	}
	return content
}

// Render implements MessageItem.
func (a *AssistantInfoItem) Render(width int) string {
	if width <= MessageLeftPaddingTotal {
		return ""
	}
	// AssistantInfoItem uses a single, state-independent prefix; key 0
	// is sufficient. The cache is invalidated whenever the underlying
	// cachedMessageItem render is cleared.
	if cached, ok := a.getCachedPrefixedRender(width, 0); ok {
		return cached
	}
	prefix := a.sty.Messages.SectionHeader.Render()
	out := prefixLines(a.RawRender(width), prefix)
	a.setCachedPrefixedRender(out, width, 0)
	return out
}

// modelDisplayName resolves the model name shown in the assistant info
// footer. It prefers the current config entry (so a renamed model shows
// its fresh name), then the name persisted with the message (so a
// renamed or removed model still shows a friendly name for old turns),
// then the model ID, which is always identifiable. "Unknown Model" is
// only used when the message carries no model at all.
func (a *AssistantInfoItem) modelDisplayName() string {
	if model := a.cfg.GetModel(a.message.Provider, a.message.Model); model != nil && model.Name != "" {
		return model.Name
	}
	if a.message.ModelName != "" {
		return a.message.ModelName
	}
	if a.message.Model != "" {
		return a.message.Model
	}
	return "Unknown Model"
}

// IsFinalTurn reports whether the footer closes the prompt's last turn.
// The final turn keeps the full footer (duration and separator line);
// intermediate turns render a compact header. A truncated turn never gets a
// follow-up step (the model cannot continue past the token limit), so it
// counts as final too: otherwise the compact header reads as just another
// step of a loop that is still running, and the TRUNCATED banner is the
// only hint the turn is over.
func (a *AssistantInfoItem) IsFinalTurn() bool {
	finishData := a.message.FinishPart()
	return finishData != nil && (finishData.Reason == message.FinishReasonEndTurn ||
		finishData.Reason == message.FinishReasonMaxTokens)
}

func (a *AssistantInfoItem) renderContent(width int) string {
	finishData := a.message.FinishPart()
	if finishData == nil || width <= 0 {
		return ""
	}
	isFinalTurn := a.IsFinalTurn()

	icon := a.sty.Messages.AssistantInfoIcon.Render(styles.ModelIcon)
	mainModelName := a.modelDisplayName()
	modelFormatted := a.sty.Messages.AssistantInfoModel.Render(mainModelName)
	// A Prism-routed turn shows the model that actually served the
	// request, with the arrow and any savings suffix subdued.
	if a.message.PrismModelName != "" {
		routedModelName := a.message.PrismModelName
		// The reasoning effort arrives independently of the model name, so
		// it only shows when the router reported it.
		if a.message.PrismModelEffortName != "" {
			routedModelName = fmt.Sprintf("%s (%s)", routedModelName, a.message.PrismModelEffortName)
		}
		routedModel := a.sty.Messages.AssistantInfoModel.Render(routedModelName)
		arrow := a.sty.Messages.AssistantInfoProvider.Render("→")
		modelFormatted = fmt.Sprintf("%s %s %s", modelFormatted, arrow, routedModel)
	}
	// A classifier-routed turn leads with the router (and the route it
	// chose) and points at the model that served it, Prism-style.
	if a.message.RouterName != "" {
		router := a.sty.Messages.AssistantInfoModel.Render("⇄ " + a.message.RouterName)
		if a.message.RouteName != "" {
			router += a.sty.Messages.AssistantInfoProvider.Render("/" + a.message.RouteName)
		}
		arrow := a.sty.Messages.AssistantInfoProvider.Render("→")
		modelFormatted = fmt.Sprintf("%s %s %s", router, arrow, modelFormatted)
	}
	savings := prismSavingsSuffix(a.sty, a.message)
	if !isFinalTurn {
		if savings != "" {
			return fmt.Sprintf("%s %s %s", icon, modelFormatted, savings)
		}
		return fmt.Sprintf("%s %s", icon, modelFormatted)
	}
	providerName := a.message.Provider
	if providerConfig, ok := a.cfg.Providers.Get(a.message.Provider); ok {
		providerName = providerConfig.Name
	}
	provider := a.sty.Messages.AssistantInfoProvider.Render(fmt.Sprintf("via %s", providerName))
	assistant := fmt.Sprintf("%s %s %s", icon, modelFormatted, provider)
	if finishData.Time > 0 {
		completedAt := time.Unix(finishData.Time, 0)
		if duration := completedAt.Sub(a.lastUserMessageTime); duration >= 0 {
			assistant += " " + a.sty.Messages.AssistantInfoDuration.Render(fmt.Sprintf("in %s", duration))
		}
		if stamp := a.cfg.TimestampFormat().Format(completedAt, time.Now()); stamp != "" {
			assistant += " " + a.sty.Messages.AssistantInfoDuration.Render("• "+stamp)
		}
	}
	if savings != "" {
		assistant = fmt.Sprintf("%s %s", assistant, savings)
	}
	return lipgloss.NewStyle().Width(width).Render(common.Section(a.sty, assistant, width))
}

// ChannelInfoID returns a stable ID for channel-info items.
func ChannelInfoID(messageID string) string {
	return fmt.Sprintf("%s:channel-info", messageID)
}

// ChannelInfoItem renders sender/channel/timestamp metadata for a
// channel-originated user message. It is emitted as a separate list item
// below the message body, mirroring how AssistantInfoItem appears below
// assistant messages.
type ChannelInfoItem struct {
	*list.Versioned
	*cachedMessageItem

	id      string
	message *message.Message
	sty     *styles.Styles
}

// NewChannelInfoItem creates a new ChannelInfoItem.
func NewChannelInfoItem(sty *styles.Styles, msg *message.Message) MessageItem {
	return &ChannelInfoItem{
		Versioned:         list.NewVersioned(),
		cachedMessageItem: &cachedMessageItem{},
		id:                ChannelInfoID(msg.ID),
		message:           msg,
		sty:               sty,
	}
}

// Finished implements list.Item. Channel metadata is immutable once
// rendered, so the entry is always safe to freeze.
func (c *ChannelInfoItem) Finished() bool {
	return true
}

// ID implements MessageItem.
func (c *ChannelInfoItem) ID() string {
	return c.id
}

// RawRender implements MessageItem.
func (c *ChannelInfoItem) RawRender(width int) string {
	innerWidth := max(0, width-MessageLeftPaddingTotal)
	content, _, ok := c.getCachedRender(innerWidth)
	if !ok {
		content = c.renderContent(innerWidth)
		height := lipgloss.Height(content)
		c.setCachedRender(content, innerWidth, height)
	}
	return content
}

// Render implements MessageItem.
func (c *ChannelInfoItem) Render(width int) string {
	if cached, ok := c.getCachedPrefixedRender(width, 0); ok {
		return cached
	}
	prefix := c.sty.Messages.SectionHeader.Render()
	out := prefixLines(c.RawRender(width), prefix)
	c.setCachedPrefixedRender(out, width, 0)
	return out
}

func (c *ChannelInfoItem) renderContent(width int) string {
	info, ok := parseChannelInfo(c.message)
	if !ok {
		return ""
	}

	parts := make([]string, 0, 3)
	if info.sender != "" {
		parts = append(parts, c.sty.Messages.ChannelInfoSender.Render(info.sender))
	}
	if info.source != "" {
		parts = append(parts, c.sty.Messages.ChannelInfoProvider.Render(fmt.Sprintf("via %s", info.source)))
	}
	if info.time != "" {
		parts = append(parts, c.sty.Messages.ChannelInfoTimestamp.Render(fmt.Sprintf("at %s", info.time)))
	}

	icon := c.sty.Messages.ChannelInfoIcon.Render(styles.ChannelIcon)
	metaStr := fmt.Sprintf("%s %s", icon, strings.Join(parts, " "))
	return common.Section(c.sty, metaStr, width)
}

// channelInfo is the metadata shown on a channel message's info line.
type channelInfo struct {
	sender string
	source string
	time   string
}

// parseChannelInfo extracts the info-line metadata from a channel-originated
// message. ok is false when the content is not a well-formed <channel>
// element or carries nothing to show, in which case no info line is added.
func parseChannelInfo(msg *message.Message) (channelInfo, bool) {
	var ch channelMessage
	if err := xml.Unmarshal([]byte(strings.TrimSpace(msg.Content().Text)), &ch); err != nil {
		return channelInfo{}, false
	}
	info := channelInfo{
		sender: cmp.Or(ch.SenderName, ch.Sender),
		source: ch.Source,
		time:   formatChannelTime(ch.Time, msg.CreatedAt),
	}
	return info, info != channelInfo{}
}

// formatChannelTime renders a push's time attribute the way the CreatedAt
// fallback is rendered: local HH:MM:SS. The attribute is whatever the server
// put in its meta, so RFC 3339 timestamps and Unix epochs (seconds or
// milliseconds) are reformatted, and anything else is shown as sent rather
// than dropped.
func formatChannelTime(raw string, createdAt int64) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if createdAt > 0 {
			return time.Unix(createdAt, 0).Format(time.TimeOnly)
		}
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.Local().Format(time.TimeOnly)
	}
	// Only values in epoch range, so a short number such as "1430" is not
	// mistaken for a 1970 timestamp.
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		switch {
		case n >= 1e12:
			return time.UnixMilli(n).Format(time.TimeOnly)
		case n >= 1e9:
			return time.Unix(n, 0).Format(time.TimeOnly)
		}
	}
	return raw
}

// IsChannelMessage reports whether the given message content is a
// channel-originated message (i.e. starts with the <channel XML tag).
func IsChannelMessage(msg *message.Message) bool {
	return strings.HasPrefix(strings.TrimSpace(msg.Content().Text), "<channel")
}

// cappedMessageWidth returns the maximum width for message content for readability.
func cappedMessageWidth(availableWidth int) int {
	return min(availableWidth-MessageLeftPaddingTotal, maxTextWidth)
}

// prismSavingsSuffix returns the styled Prism savings suffix for the
// message, or an empty string when none was reported. The hypercredit
// symbol carries the sidebar's hypercredit color; the rest is subdued
// like the provider. Hypercredits are preferred over dollars when both
// are present, matching Hyper's either/or credit model.
func prismSavingsSuffix(sty *styles.Styles, msg *message.Message) string {
	switch {
	case msg.PrismHypercreditSavings != nil:
		icon := sty.Messages.SubduedHypercreditIcon.Render(styles.HypercreditIcon)
		rest := sty.Messages.AssistantInfoProvider.Render(fmt.Sprintf(" %s Saved", formatHypercreditSavings(*msg.PrismHypercreditSavings)))
		return icon + rest
	case msg.PrismDollarSavings != nil:
		return sty.Messages.AssistantInfoProvider.Render(fmt.Sprintf("• $%.2f Saved", *msg.PrismDollarSavings))
	default:
		return ""
	}
}

// formatHypercreditSavings rounds hypercredits to whole numbers at 1 and
// above, keeping a single decimal below that.
func formatHypercreditSavings(v float64) string {
	if v >= 1 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

// ExtractMessageItems extracts [MessageItem]s from a [message.Message]. It
// returns all parts of the message as [MessageItem]s.
//
// For assistant messages with tool calls, pass a toolResults map to link results.
// Use BuildToolResultMap to create this map from all messages in a session.
func ExtractMessageItems(sty *styles.Styles, msg *message.Message, toolResults map[string]message.ToolResult, workingDir string) []MessageItem {
	switch msg.Role {
	case message.User:
		if msg.Content().Hidden {
			return nil
		}
		// Reconstruct shell command and subagent report items from their
		// parts. Both are carried on user-role messages but neither is
		// something the user typed, so they render as their own items.
		var items []MessageItem
		for _, part := range msg.Parts {
			switch p := part.(type) {
			case message.ShellCommand:
				items = append(items, NewShellItem(sty, p.Command, p.Output, p.ExitCode))
			case message.SubAgentReport:
				if p.IsJob() {
					items = append(items, NewJobReportItem(sty, p))
				} else {
					items = append(items, NewSubAgentReportItem(sty, p))
				}
			}
		}
		if len(items) > 0 {
			return items
		}
		items = []MessageItem{NewUserMessageItem(sty, msg, newAttachmentRenderer(sty))}
		// Skip the info line when there is no metadata to show (or the
		// element is malformed), rather than adding a blank row.
		if IsChannelMessage(msg) {
			if _, ok := parseChannelInfo(msg); ok {
				items = append(items, NewChannelInfoItem(sty, msg))
			}
		}
		return items
	case message.Assistant:
		var items []MessageItem
		if ShouldRenderAssistantMessage(msg) {
			items = append(items, NewAssistantMessageItem(sty, msg))
		}
		for _, tc := range msg.ToolCalls() {
			var result *message.ToolResult
			if tr, ok := toolResults[tc.ID]; ok {
				result = &tr
			}
			item := NewToolMessageItem(
				sty,
				msg.ID,
				tc,
				result,
				msg.FinishReason() == message.FinishReasonCanceled,
				workingDir,
			)
			// History items have no trustworthy start time; clear the
			// constructor timestamp so no misleading timer is shown.
			if !tc.Finished {
				if restorable, ok := item.(interface{ markRestored() }); ok {
					restorable.markRestored()
				}
			}
			items = append(items, item)
		}
		return items
	case message.Plugin:
		if card, ok := msg.Card(); ok {
			return []MessageItem{NewCardItem(sty, msg.ID, msg.SessionID, card)}
		}
	}
	return []MessageItem{}
}

// ShouldRenderAssistantMessage determines if an assistant message should be rendered
//
// In some cases the assistant message only has tools so we do not want to render an
// empty message.
func ShouldRenderAssistantMessage(msg *message.Message) bool {
	content := strings.TrimSpace(msg.Content().Text)
	thinking := strings.TrimSpace(msg.ReasoningContent().Thinking)
	isCancelled := msg.FinishReason() == message.FinishReasonCanceled
	hasToolCalls := len(msg.ToolCalls()) > 0
	// A tool-only turn renders no assistant body, but an error, refusal,
	// or truncation banner still has to appear, so those finishes force
	// the message to render.
	return !hasToolCalls || content != "" || thinking != "" || msg.HasReasoningAwaitingAnswer() || msg.IsErrorLike() || msg.IsTruncated() || isCancelled
}

// BuildToolResultMap creates a map of tool call IDs to their results from a list of messages.
// Tool result messages (role == message.Tool) contain the results that should be linked
// to tool calls in assistant messages.
func BuildToolResultMap(messages []*message.Message) map[string]message.ToolResult {
	resultMap := make(map[string]message.ToolResult)
	for _, msg := range messages {
		if msg.Role == message.Tool {
			for _, result := range msg.ToolResults() {
				if result.ToolCallID != "" {
					resultMap[result.ToolCallID] = result
				}
			}
		}
	}
	return resultMap
}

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
	"github.com/charmbracelet/x/ansi"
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
	return &highlightableMessageItem{
		version:   v,
		startLine: -1,
		startCol:  -1,
		endLine:   -1,
		endCol:    -1,
		sty:       sty,
	}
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
	if msg.IsSummaryMessage {
		// Compaction summaries render their own row, including status
		// and usage, so they do not also get an assistant footer.
		return false
	}
	finishData := msg.FinishPart()
	if finishData == nil {
		return false
	}
	return finishData.Reason == message.FinishReasonEndTurn ||
		finishData.Reason == message.FinishReasonMaxTokens ||
		finishData.Reason == message.FinishReasonCanceled ||
		msg.PrismModelName != ""
}

// AssistantInfoItem renders model info and response time after assistant completes.
type AssistantInfoItem struct {
	*list.Versioned
	*cachedMessageItem
	*focusableMessageItem

	id                  string
	message             *message.Message
	sty                 *styles.Styles
	cfg                 *config.Config
	lastUserMessageTime time.Time
	// steps holds the turn's assistant finish records so the footer can
	// show a summary and per-step token table. It contains the current
	// message's finish as its last entry.
	steps    []message.Finish
	expanded bool
}

var (
	_ Expandable          = (*AssistantInfoItem)(nil)
	_ list.MouseClickable = (*AssistantInfoItem)(nil)
)

// NewAssistantInfoItem creates a new AssistantInfoItem. The optional steps
// are the assistant finishes for the turn; when omitted the item falls back
// to the message's own finish.
func NewAssistantInfoItem(sty *styles.Styles, msg *message.Message, cfg *config.Config, lastUserMessageTime time.Time, steps ...message.Finish) MessageItem {
	v := list.NewVersioned()
	return &AssistantInfoItem{
		Versioned:            v,
		cachedMessageItem:    &cachedMessageItem{},
		focusableMessageItem: newFocusableMessageItem(v),
		id:                   AssistantInfoID(msg.ID),
		message:              msg,
		sty:                  sty,
		cfg:                  cfg,
		lastUserMessageTime:  lastUserMessageTime,
		steps:                append([]message.Finish(nil), steps...),
	}
}

// ID implements MessageItem.
func (a *AssistantInfoItem) ID() string {
	return a.id
}

// SetMessage replaces the underlying message and invalidates the render.
func (a *AssistantInfoItem) SetMessage(msg *message.Message) {
	a.message = msg
	a.clearCache()
	a.Bump()
}

// SetSteps replaces the turn's step finishes and invalidates the render.
func (a *AssistantInfoItem) SetSteps(steps []message.Finish) {
	a.steps = append(a.steps[:0], steps...)
	a.clearCache()
	a.Bump()
}

// ToggleExpanded implements Expandable. Expansion reveals the per-step
// token table; without usage there is nothing to expand.
func (a *AssistantInfoItem) ToggleExpanded() bool {
	if len(a.turnUsageSteps()) == 0 {
		return false
	}
	a.expanded = !a.expanded
	a.clearCache()
	a.Bump()
	return a.expanded
}

// HandleMouseClick implements MouseClickable. Only clicks on the footer with
// usage toggle it, mirroring the keyboard path.
func (a *AssistantInfoItem) HandleMouseClick(btn ansi.MouseButton, _ int, _ int) bool {
	return btn == ansi.MouseLeft && len(a.turnUsageSteps()) > 0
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
	// AssistantInfoItem uses a single, state-independent prefix; key 0
	// is sufficient. The cache is invalidated whenever the underlying
	// cachedMessageItem render is cleared.
	if cached, ok := a.getCachedPrefixedRender(width, 0); ok {
		return cached
	}
	prefix := a.sty.Messages.SectionHeader.Render()
	lines := strings.Split(a.RawRender(width), "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	out := strings.Join(lines, "\n")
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

func (a *AssistantInfoItem) renderContent(width int) string {
	finishData := a.message.FinishPart()
	if finishData == nil {
		return ""
	}
	// The final turn of a prompt keeps the full footer (duration and
	// separator line); intermediate turns render a compact header. A
	// truncated turn never gets a follow-up step (the model cannot
	// continue past the token limit), so it renders the full footer
	// too: otherwise the compact header reads as just another step of a
	// loop that is still running, and the TRUNCATED banner is the only
	// hint the turn is over.
	isFinalTurn := assistantInfoFinalTurn(finishData)

	icon := a.sty.Messages.AssistantInfoIcon.Render(styles.ModelIcon)
	mainModelName := a.modelDisplayName()
	modelFormatted := a.sty.Messages.AssistantInfoModel.Render(mainModelName)
	// A Prism-routed turn shows the model that actually served the
	// request, with the arrow and any savings suffix subdued.
	if a.message.PrismModelName != "" {
		routedModel := a.sty.Messages.AssistantInfoModel.Render(a.message.PrismModelName)
		arrow := a.sty.Messages.AssistantInfoProvider.Render("→")
		modelFormatted = fmt.Sprintf("%s %s %s", modelFormatted, arrow, routedModel)
	}
	savings := prismSavingsSuffix(a.sty, a.message)
	if !isFinalTurn {
		if savings != "" {
			return fmt.Sprintf("%s %s %s", icon, modelFormatted, savings)
		}
		return fmt.Sprintf("%s %s", icon, modelFormatted)
	}

	sep := a.sty.Messages.AssistantInfoProvider.Render(" · ")
	var parts []string
	if agent := strings.TrimSpace(finishData.Agent); agent != "" {
		agentStyle := a.sty.Tool.AgentName
		if a.message.IsErrorLike() || finishData.Reason == message.FinishReasonCanceled {
			agentStyle = a.sty.Messages.AssistantInfoProvider
		}
		parts = append(parts, agentStyle.Render(agent))
	}
	// Below this width the model name costs more than it explains.
	if width >= assistantInfoModelWidth {
		parts = append(parts, fmt.Sprintf("%s %s", icon, modelFormatted))
	}
	duration := turnDuration(finishData, a.lastUserMessageTime)
	// Medium widths keep the model but drop the duration to fit.
	if width >= assistantInfoDurationWidth {
		parts = append(parts, a.sty.Messages.AssistantInfoDuration.Render(fmt.Sprintf("in %s", duration)))
	}
	if rate, ok := assistantInfoTokenRate(finishData, duration); ok {
		parts = append(parts, a.sty.Messages.AssistantInfoDuration.Render(rate))
	}
	if assistantInfoInterrupted(finishData) {
		parts = append(parts, a.sty.Messages.AssistantCanceled.Render("interrupted"))
	}
	if savings != "" {
		parts = append(parts, savings)
	}
	if len(parts) == 0 {
		return ""
	}
	footer := common.Section(a.sty, strings.Join(parts, sep), width)
	if usage := a.renderUsage(width); usage != "" {
		return footer + "\n" + usage
	}
	return footer
}

// assistantInfoFinalTurn reports whether a finish closes the prompt, and so
// warrants the full footer and its token summary.
func assistantInfoFinalTurn(f *message.Finish) bool {
	return f != nil && (f.Reason == message.FinishReasonEndTurn ||
		f.Reason == message.FinishReasonMaxTokens ||
		f.Reason == message.FinishReasonCanceled)
}

// turnUsageSteps returns the token rows for the turn, preferring the
// collected step finishes and falling back to this message's own finish for
// transcripts recorded before per-step data was collected.
func (a *AssistantInfoItem) turnUsageSteps() []UsageStep {
	finish := a.message.FinishPart()
	if !assistantInfoFinalTurn(finish) {
		return nil
	}
	finishes := a.steps
	if len(finishes) == 0 {
		finishes = []message.Finish{*finish}
	}
	return usageSteps(finishes)
}

// renderUsage draws the summary row and, when expanded, the per-step token
// table.
func (a *AssistantInfoItem) renderUsage(width int) string {
	steps := a.turnUsageSteps()
	if len(steps) == 0 {
		return ""
	}
	summary := usageSummary(steps)
	if summary == "" {
		return ""
	}
	marker := "▸"
	if a.expanded {
		marker = "▾"
	}
	line := a.sty.Messages.AssistantInfoDuration.Render(marker + " " + summary)
	if cacheReuseDrop(steps) {
		line += a.sty.Messages.AssistantInfoProvider.Render(" · ") +
			a.sty.Messages.AssistantCanceled.Render("cache bust?")
	}
	if !a.expanded {
		return line
	}
	return line + "\n" + renderUsageTable(a.sty, steps, width)
}

const usageReasonWidth = 48

// renderUsageTable lays out one row per assistant step. The finish reason is
// dropped at narrow widths, where the numeric columns already fill the line.
func renderUsageTable(sty *styles.Styles, steps []UsageStep, width int) string {
	showReason := width >= usageReasonWidth
	header := fmt.Sprintf("%-4s %8s %8s %8s", "Step", "New", "Cached", "Total")
	if showReason {
		header += "  Reason"
	}
	rows := make([]string, 0, len(steps)+1)
	rows = append(rows, sty.Messages.AssistantInfoProvider.Render(header))
	for i, step := range steps {
		row := fmt.Sprintf(
			"%-4d %8s %8s %8s",
			i+1,
			formatTokenCount(step.New),
			formatTokenCount(step.Cached),
			formatTokenCount(step.Total),
		)
		if showReason {
			row += "  " + usageReasonLabel(step.Reason)
		}
		rows = append(rows, sty.Messages.AssistantInfoDuration.Render(row))
	}
	return strings.Join(rows, "\n")
}

// usageReasonLabel maps a finish reason onto the short table label.
func usageReasonLabel(reason message.FinishReason) string {
	switch reason {
	case message.FinishReasonEndTurn:
		return "done"
	case message.FinishReasonCanceled:
		return "canceled"
	case message.FinishReasonMaxTokens:
		return "truncated"
	case message.FinishReasonToolUse:
		return "tools"
	case message.FinishReasonError:
		return "error"
	case message.FinishReasonContentFilter:
		return "refused"
	case message.FinishReasonUnknown, "":
		return "unknown"
	default:
		return string(reason)
	}
}

const (
	assistantInfoModelWidth    = 28
	assistantInfoDurationWidth = 36
)

// assistantInfoInterrupted reports whether the step was cut short rather
// than completing on its own. The footer owns the notice so the message
// body does not also print a Canceled banner.
func assistantInfoInterrupted(f *message.Finish) bool {
	if f.Reason == message.FinishReasonCanceled {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(f.Message)) {
	case "interrupted", "step interrupted":
		return true
	}
	return false
}

// assistantInfoTokenRate formats the step's output rate, falling back to
// the turn duration when the step carried no timing.
func assistantInfoTokenRate(f *message.Finish, fallback time.Duration) (string, bool) {
	duration := time.Duration(f.DurationMs) * time.Millisecond
	if duration <= 0 {
		duration = fallback
	}
	return tokensPerSecond(f.OutputTokens, duration)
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
	lines := strings.Split(c.RawRender(width), "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	out := strings.Join(lines, "\n")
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
func ExtractMessageItems(sty *styles.Styles, msg *message.Message, toolResults map[string]message.ToolResult, workingDir string, opts ...AssistantMessageOption) []MessageItem {
	var options assistantMessageOptions
	for _, opt := range opts {
		opt(&options)
	}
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
				items = append(items, NewSubAgentReportItem(sty, p.Label, p.Model, p.Output, p.Failed))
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
		if msg.IsSummaryMessage {
			return []MessageItem{NewCompactionMessageItem(sty, msg)}
		}
		var items []MessageItem
		if ShouldRenderAssistantMessage(msg) {
			items = append(items, NewAssistantMessageItem(sty, msg, opts...))
		}
		for _, tc := range msg.ToolCalls() {
			if canonical, ok := options.toolAliases[tc.Name]; ok {
				tc.Name = canonical
			}
			var result *message.ToolResult
			if tr, ok := toolResults[tc.ID]; ok {
				tr = normalizeLegacyReadResult(tc, tr)
				result = &tr
			}
			item := NewToolMessageItem(
				sty,
				msg.ID,
				tc,
				result,
				msg.FinishReason() == message.FinishReasonCanceled,
				workingDir,
				WithUnifiedDiffMode(options.diffUnified),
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
	return !hasToolCalls || content != "" || thinking != "" || msg.IsThinking() || msg.IsErrorLike() || msg.IsTruncated() || isCancelled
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

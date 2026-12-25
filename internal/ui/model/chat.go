package model

import (
	"image"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/chat"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/displaywidth"
	"github.com/clipperhouse/uax29/v2/words"
)

// Constants for multi-click detection.
const (
	doubleClickThreshold = 400 * time.Millisecond // 0.4s is typical double-click threshold
	clickTolerance       = 2                      // x,y tolerance for double/tripple click
)

// DelayedClickMsg is sent after the double-click threshold to trigger a
// single-click action (like expansion) if no double-click occurred.
type DelayedClickMsg struct {
	ClickID int
	ItemIdx int
	X, Y    int
}

// scrollbarHideMsg is sent to hide the scrollbar after the timeout period.
type scrollbarHideMsg struct {
	seq int // sequence number to ignore stale messages
}

// sidebarScrollbarHideMsg is sent to hide the sidebar scrollbar after timeout.
type sidebarScrollbarHideMsg struct {
	seq int
}

// scrollbarHideCmd returns a command that sends a scrollbarHideMsg after the timeout.
func scrollbarHideCmd(seq int) tea.Cmd {
	return tea.Tick(scrollbarHideDuration, func(_ time.Time) tea.Msg {
		return scrollbarHideMsg{seq: seq}
	})
}

// sidebarScrollbarHideCmd returns a command that sends a sidebarScrollbarHideMsg
// after the timeout.
func sidebarScrollbarHideCmd(seq int) tea.Cmd {
	return tea.Tick(scrollbarHideDuration, func(_ time.Time) tea.Msg {
		return sidebarScrollbarHideMsg{seq: seq}
	})
}

// Chat represents the chat UI model that handles chat interactions and
// messages.
type Chat struct {
	com      *common.Common
	list     *list.List
	idInxMap map[string]int // Map of message IDs to their indices in the list

	// Mouse state
	mouseDown     bool
	mouseDownItem int // Item index where mouse was pressed
	mouseDownX    int // X position in item content (character offset)
	mouseDownY    int // Y position in item (line offset)
	mouseDragItem int // Current item index being dragged over
	mouseDragX    int // Current X in item content
	mouseDragY    int // Current Y in item

	// Click tracking for double/triple clicks
	lastClickTime time.Time
	lastClickX    int
	lastClickY    int
	clickCount    int

	// Pending single click action (delayed to detect double-click)
	pendingClickID int // Incremented on each click to invalidate old pending clicks

	// follow is a flag to indicate whether the view should auto-scroll to
	// bottom on new messages.
	follow bool

	// showImages lets messages show pictures, such as images the agent
	// viewed.
	showImages bool

	// drawCache memoizes the decoded form of the last list.Render output so
	// repeat frames with byte-identical content skip the per-cell ANSI
	// reparse that uv.StyledString.Draw performs every call. See F9
	// (docs/notes/2026-05-12-chat-rendering-perf.md §4.8). Bounded to one
	// entry; invalidated implicitly by string inequality on the next Draw.
	drawCache *chatDrawCache
	// drawCandidate and drawCandidateMethod remember the last rendered
	// string that was drawn directly. The decoded cache is only built when
	// the same string is drawn a second time: while streaming or animating
	// the output changes every frame, and building a cache that is never
	// hit costs several times a direct draw.
	drawCandidate       string
	drawCandidateMethod ansi.Method

	// Scrollbar visibility state
	scrollbarVisible bool
	scrollbarHideSeq int    // current sequence number for hide timer
	scrollbarMode    string // "default", "always", or "never"
	// scrollbarHideArmed is the hide timeout already scheduled, or zero when
	// none is outstanding. The tick is armed from the UI's Update tail rather
	// than returned by the scroll calls, so a caller ignoring a command can
	// no longer lose the auto-hide.
	scrollbarHideArmed int
	// bar is the scrollbar under the pointer: lit while the pointer is on
	// it, and dragged to scroll.
	bar common.ScrollBar
	// scrollbarNear is whether the pointer is near enough the scrollbar to
	// show it, and to keep it shown.
	scrollbarNear bool
	// pointer is where the pointer is, relative to the chat, or -1, -1
	// while it is elsewhere.
	pointer image.Point

	// warmer caches every message's height after a resize or a session
	// load, a step at a time.
	warmer heightWarmer

	// verbosity is how much of each turn is shown; the rest is folded
	// behind summary items. folded records that a fold is in place, and
	// foldedLen and foldedVersion the list it was computed for.
	verbosity     config.Verbosity
	folded        bool
	foldedLen     int
	foldedVersion uint64
	// plugins is the part that Lua plugins have in the chat.
	plugins chatPlugins
}

// scrollbarHideDuration is how long the scrollbar remains visible after scroll activity.
const scrollbarHideDuration = 2 * time.Second

// chatDrawCache holds the pre-decoded form of the last list.Render output.
// The cache is keyed by the rendered string and the screen's width method
// (graphemes vs wcwidth pick different decoders inside ultraviolet's
// printString, so a cached buffer is only valid for the method it was
// decoded with). The cached buffer is independent of the draw area, so
// resize / scroll changes that produce the same string still hit. We cannot
// use uv.StyledString.Lines because it bottoms out at the first iteration
// against a zero-bounds rectangle (see ultraviolet styled.go line 45 — the
// shared printString loop's `y >= bounds.Max.Y` exit applies to the
// line-building branch too). A Buffer of the rendered text's natural
// dimensions is the cheapest correct shape: StyledString.Draw runs once on
// miss to populate it, and Buffer.Draw is an O(cells) cell copy with no
// ANSI re-parse on hit.
type chatDrawCache struct {
	rendered string
	method   ansi.Method
	buf      uv.ScreenBuffer
}

// NewChat creates a new instance of [Chat] that handles chat interactions and
// messages.
func NewChat(com *common.Common, scrollbarMode string) *Chat {
	c := &Chat{
		com:           com,
		idInxMap:      make(map[string]int),
		scrollbarMode: scrollbarMode,
		verbosity:     config.VerbosityMax,
		// The layout keeps a blank column right of the chat.
		bar: common.ScrollBar{GripsRight: true},
	}
	l := list.NewList()
	l.SetGap(1)
	l.RegisterRenderCallback(c.applyHighlightRange)
	l.RegisterRenderCallback(list.FocusedRenderCallback(l))
	c.list = l
	c.warmer.list = l
	c.warmer.now = time.Now
	c.mouseDownItem = -1
	c.mouseDragItem = -1
	c.pointer = image.Pt(-1, -1)
	return c
}

// Height returns the height of the chat view port.
func (m *Chat) Height() int {
	return m.list.Height()
}

// Draw renders the chat UI component to the screen and the given area.
//
// The list's rendered output is cached in decoded form (see chatDrawCache) so
// that frames with byte-identical content skip the ANSI reparse that
// uv.StyledString.Draw performs on every call. The cache is keyed by the
// rendered string and the screen's width method; area / scroll changes do not
// invalidate it.
func (m *Chat) Draw(scr uv.Screen, area uv.Rectangle) {
	// Determine scrollbar visibility. Skip it entirely while warming: the
	// thumb needs the exact total height (O(N) after a width change or a
	// session load), which is the dominant resize and first-scroll cost.
	// It returns once the cache has been warmed. The needs-scrollbar test
	// itself uses the cheap bounded overflow check.
	listHeight := m.list.Height() - 1
	needsScrollbar := false
	if !m.warmer.warming {
		needsScrollbar = m.list.Overflows(m.list.Height())
	}

	// Determine visibility based on scrollbar mode.
	showScrollbar := false
	switch m.scrollbarMode {
	case config.ScrollbarAlways:
		showScrollbar = needsScrollbar
	case config.ScrollbarDefault:
		showScrollbar = needsScrollbar && m.scrollbarVisible
	case config.ScrollbarNever:
		showScrollbar = false
	}

	rendered := m.list.Render()
	// In follow mode the view stays pinned to the end. Re-anchor whenever
	// the render moved the end: content growing past it (streaming), or
	// shrinking away from it (an item removed, such as the prompt echo
	// giving way to the stored prompt), which would otherwise leave the
	// transcript lifted off the bottom until something else scrolls.
	if m.follow {
		idx, line := m.list.ScrollPosition()
		m.list.ScrollToBottom()
		if newIdx, newLine := m.list.ScrollPosition(); newIdx != idx || newLine != line {
			rendered = m.list.Render()
		}
	}
	method, ok := scr.WidthMethod().(ansi.Method)
	if !ok {
		// Width method isn't an ansi.Method (unlikely in practice — both
		// TerminalScreen and ScreenBuffer store ansi.Method). Fall back
		// to the uncached path so behavior matches upstream exactly.
		uv.NewStyledString(rendered).Draw(scr, area)
	} else {
		switch {
		case m.drawCache != nil &&
			m.drawCache.rendered == rendered &&
			m.drawCache.method == method:
			drawCachedBuffer(scr, area, m.drawCache.buf)
		case m.drawCandidate == rendered && m.drawCandidateMethod == method:
			// Second sighting of the same output: decode it once and
			// serve the following identical frames from the cache.
			m.drawCache = newChatDrawCache(m.drawCache, rendered, method)
			m.drawCandidate = ""
			drawCachedBuffer(scr, area, m.drawCache.buf)
		default:
			// First sighting: the output may change on the next frame
			// (streaming, spinners), so draw it directly and only
			// remember it.
			uv.NewStyledString(rendered).Draw(scr, area)
			m.drawCandidate = rendered
			m.drawCandidateMethod = method
		}
	}

	m.drawLit(scr, area)

	// Never drawn while warming.
	if showScrollbar {
		scrollbar := m.bar.View(m.com.Styles, listHeight, m.list.TotalHeight()-1, m.list.Offset())
		if scrollbar != "" {
			scrollbarArea := image.Rectangle{
				Min: image.Point{X: area.Max.X - m.scrollbarCols(), Y: area.Min.Y},
				Max: image.Point{X: area.Max.X, Y: area.Max.Y},
			}
			uv.NewStyledString(scrollbar).Draw(scr, scrollbarArea)
			m.bar.PaintGrip(scr, m.com.Styles, scrollbarArea.Min)
		}
	}
}

// newChatDrawCache builds a chatDrawCache for the given rendered string by
// running uv.StyledString.Draw into a buffer sized to the text's natural
// bounds under the active width method. This is the only place ANSI
// decoding happens for cached frames — subsequent draws reuse buf via
// drawCachedBuffer. It reuses prev's buffer, if any, to spare the GC a
// fresh heap of cells on every scroll step.
//
// We can't use uv.StyledString.Bounds() here: it is hard-coded to
// ansi.GraphemeWidth, while StyledString.Draw lays cells using the
// destination buffer's WidthMethod (which we capture in `method`). For
// strings where graphemes and wcwidth disagree (emoji ZWJ sequences,
// some CJK, certain combining marks) the two answers diverge, leaving
// the cached buffer either too small (trailing cells dropped on hit) or
// too large (dead cells past the live content). Computing dimensions
// with `method.StringWidth` per line matches what printString tallies
// cell-by-cell, since both decode ANSI sequences and use the same width
// method.
func newChatDrawCache(prev *chatDrawCache, rendered string, method ansi.Method) *chatDrawCache {
	w, h := renderedBounds(rendered, method)
	if w <= 0 {
		w = 1
	}
	if h <= 0 {
		h = 1
	}
	var buf uv.ScreenBuffer
	if prev != nil {
		buf = prev.buf
		buf.Resize(w, h)
		buf.Clear()
	} else {
		buf = uv.NewScreenBuffer(w, h)
	}
	buf.Method = method
	uv.NewStyledString(rendered).Draw(buf, buf.Bounds())
	return &chatDrawCache{
		rendered: rendered,
		method:   method,
		buf:      buf,
	}
}

// renderedBounds returns the (width, height) cell extent of rendered
// when laid out by method. Width is the widest line's StringWidth (which
// strips ANSI sequences and tallies cells via method, exactly like
// printString); height is the line count. Both match what
// uv.StyledString.Draw will write into a buffer whose WidthMethod is
// method, so the cache buffer is always sized to fit the live content.
func renderedBounds(rendered string, method ansi.Method) (w, h int) {
	for line := range strings.SplitSeq(rendered, "\n") {
		w = max(w, method.StringWidth(line))
		h++
	}
	return w, h
}

// drawCachedBuffer blits a previously-decoded buffer into scr at area,
// mirroring uv.StyledString.Draw's screen-mode behavior for the default
// Wrap=false, Tail="" case. The clear loop matches StyledString.Draw line
// 51-56; the buf.Draw call replaces the per-cell ANSI decode that
// printString does on every uncached frame with a pure cell copy.
func drawCachedBuffer(scr uv.Screen, area uv.Rectangle, buf uv.ScreenBuffer) {
	// Clear the area first to match StyledString.Draw — leftover cells
	// from a previous frame outside the new content must be zeroed,
	// because Buffer.Draw skips empty cells (it doesn't clear).
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			scr.SetCell(x, y, nil)
		}
	}
	buf.Draw(scr, area)
}

// BeginResize starts a warm, so the draws until the resize settles and
// the warm finishes reflow only the visible items and skip the scrollbar.
// It returns the command that takes the warm's first step once the resize
// has settled.
func (m *Chat) BeginResize() tea.Cmd {
	return m.warmer.beginWarm(resizeSettleDuration)
}

// WarmStep takes the next step of the warm seq, returning the command for
// the step after and whether the warm finished.
func (m *Chat) WarmStep(seq int) (cmd tea.Cmd, done bool) {
	return m.warmer.step(seq)
}

// SetSize sets the size of the chat view port.
func (m *Chat) SetSize(width, height int) {
	// Capture whether we should stay pinned to the bottom *before* the size
	// change. A width change rewraps every item, so the list's line offsets
	// (offsetIdx/offsetLine) become stale and AtBottom() can no longer be
	// trusted afterward. follow short-circuits the AtBottom() walk in the
	// common streaming case.
	wasFollowing := m.follow || m.AtBottom()
	m.list.SetSize(max(0, width-m.scrollbarCols()), height)
	for i := range m.list.Len() {
		if s, ok := m.list.ItemAt(i).(*chat.SummaryItem); ok {
			s.SetMaxHeight(m.summaryBoxHeight())
		}
	}
	// Re-anchor to bottom if we were pinned there before the resize.
	if wasFollowing {
		m.ScrollToBottom()
	}
}

// scrollbarCols is the width reserved for the scrollbar. It does not depend
// on overflow, so the list width (and every cached render) never flips as
// the transcript crosses the viewport height.
func (m *Chat) scrollbarCols() int {
	if m.scrollbarMode == config.ScrollbarNever {
		return 0
	}
	return 1
}

// Len returns the number of items in the chat list.
func (m *Chat) Len() int {
	return m.list.Len()
}

// Restyle drops cached rendered output on every message item so it
// re-renders with the current styles once drawn. Styles never change
// layout, so the list keeps its heights and only visible items render on
// the next frame.
func (m *Chat) Restyle() {
	m.list.Restyle(func(item list.Item) {
		if msg, ok := item.(chat.MessageItem); ok {
			chat.ClearItemCache(msg)
		}
	})
}

// SetMessages sets the chat messages to the provided list of message items.
// It returns the commands that decode their pictures and warm their
// heights, so the first scroll through a long transcript does not render
// all of it at once.
func (m *Chat) SetMessages(msgs ...chat.MessageItem) tea.Cmd {
	m.idInxMap = make(map[string]int)
	m.resetScrollbar() // Reset scrollbar visibility on new session load
	m.refold()

	items := make([]list.Item, len(msgs))
	var cmds []tea.Cmd
	for i, msg := range msgs {
		m.idInxMap[msg.ID()] = i
		// Register nested tool IDs for tools that contain nested tools.
		if container, ok := msg.(chat.NestedToolContainer); ok {
			for _, nested := range container.NestedTools() {
				m.idInxMap[nested.ID()] = i
			}
		}
		m.applyShowImages(msg)
		m.applyExpansion(msg)
		if item, ok := msg.(chat.ImageShower); ok {
			cmds = append(cmds, item.DecodeImage())
		}
		items[i] = msg
	}
	m.list.SetItems(items...)
	m.ScrollToBottom()
	cmds = append(cmds, m.warmer.beginWarm(0))
	return tea.Batch(cmds...)
}

// AppendMessages appends a new message item to the chat list.
//
// The turn placeholder and the queued prompts are carried to the end, so a
// message that lands while they are up goes above them rather than below:
// the spinner marks the bottom of the transcript for the whole turn instead
// of hopping over each arrival, and the queued prompts wait under it until
// they go out.
func (m *Chat) AppendMessages(msgs ...chat.MessageItem) {
	selected := m.SelectedQueued()
	queued := m.takeQueued()
	items := make([]chat.MessageItem, 0, len(msgs)+1+len(queued))
	items = append(items, msgs...)
	if pending := m.MessageItem(chat.PendingAssistantID); pending != nil && !containsMessage(msgs, chat.PendingAssistantID) {
		m.RemoveMessage(chat.PendingAssistantID)
		items = append(items, pending)
	}
	m.appendItems(append(items, queued...))
	m.selectQueued(selected)
}

// appendItems appends msgs to the chat list as they are.
func (m *Chat) appendItems(msgs []chat.MessageItem) {
	items := make([]list.Item, len(msgs))
	indexOffset := m.list.Len()
	for i, msg := range msgs {
		m.idInxMap[msg.ID()] = indexOffset + i
		// Register nested tool IDs for tools that contain nested tools.
		if container, ok := msg.(chat.NestedToolContainer); ok {
			for _, nested := range container.NestedTools() {
				m.idInxMap[nested.ID()] = indexOffset + i
			}
		}
		m.applyShowImages(msg)
		m.applyExpansion(msg)
		items[i] = msg
	}
	m.list.AppendItems(items...)
	m.refold()
}

// Queued returns the prompts the transcript shows as queued, in order.
func (m *Chat) Queued() []*chat.QueuedUserItem {
	var queued []*chat.QueuedUserItem
	for i := m.list.Len() - 1; i >= 0; i-- {
		item, ok := m.list.ItemAt(i).(*chat.QueuedUserItem)
		if !ok {
			break
		}
		queued = append(queued, item)
	}
	slices.Reverse(queued)
	return queued
}

// SetQueued shows items as the prompts queued behind the running turn, at
// the very end of the transcript, in place of the ones shown before. A
// selected one stays selected; when it went, the one now in its place, or
// else the last message, takes the selection.
func (m *Chat) SetQueued(items []*chat.QueuedUserItem) {
	selected := m.SelectedQueued()
	at := slices.Index(m.Queued(), selected)
	m.takeQueued()
	msgs := make([]chat.MessageItem, len(items))
	for i, item := range items {
		msgs[i] = item
	}
	m.appendItems(msgs)
	switch {
	case selected == nil:
	case slices.Contains(items, selected):
		m.selectQueued(selected)
	case len(items) > 0:
		m.selectQueued(items[min(at, len(items)-1)])
	default:
		m.SelectLast()
	}
}

// HasQueued reports whether the transcript ends with queued prompts.
func (m *Chat) HasQueued() bool {
	_, ok := m.list.ItemAt(m.list.Len() - 1).(*chat.QueuedUserItem)
	return ok
}

// SelectedQueued returns the selected item if it is a queued prompt, or nil.
func (m *Chat) SelectedQueued() *chat.QueuedUserItem {
	item, _ := m.list.SelectedItem().(*chat.QueuedUserItem)
	return item
}

// QueuedCancelAt returns the queued prompt whose cancel button is at x, y
// in the chat, or nil.
func (m *Chat) QueuedCancelAt(x, y int) *chat.QueuedUserItem {
	idx, itemY := m.list.ItemIndexAtPosition(x, y)
	item, ok := m.list.ItemAt(idx).(*chat.QueuedUserItem)
	if !ok || !item.CancelAt(x, itemY) {
		return nil
	}
	return item
}

// HoverQueuedCancel lights up the cancel button at x, y in the chat, if
// any, turns the others off, and reports whether that changed any.
func (m *Chat) HoverQueuedCancel(x, y int) bool {
	hovered := m.QueuedCancelAt(x, y)
	changed := false
	for _, item := range m.Queued() {
		if item.SetCancelHovered(item == hovered) {
			changed = true
		}
	}
	return changed
}

// selectQueued selects item, if the chat holds it.
func (m *Chat) selectQueued(item *chat.QueuedUserItem) {
	if item == nil {
		return
	}
	if idx, ok := m.idInxMap[item.ID()]; ok {
		m.list.SetSelected(idx)
	}
}

// takeQueued removes the queued prompts from the end of the transcript and
// returns them in order.
func (m *Chat) takeQueued() []chat.MessageItem {
	queued := m.Queued()
	for _, item := range slices.Backward(queued) {
		m.RemoveMessage(item.ID())
	}
	msgs := make([]chat.MessageItem, len(queued))
	for i, item := range queued {
		msgs[i] = item
	}
	return msgs
}

// applyShowImages tells an item that can show pictures whether it may.
func (m *Chat) applyShowImages(msg chat.MessageItem) {
	if item, ok := msg.(chat.ImageShower); ok {
		item.SetShowImages(m.showImages)
	}
}

// Images returns the pictures of the visible messages for a chat drawn in
// area, clipped to the list.
func (m *Chat) Images(area image.Rectangle) []tea.Image {
	return m.list.Images(area.Min)
}

// LastPromptID returns the id of the last stored prompt in view, or "".
func (m *Chat) LastPromptID() string {
	for i := m.list.Len() - 1; i >= 0; i-- {
		item, ok := m.list.ItemAt(i).(*chat.UserMessageItem)
		if ok && item.ID() != chat.PendingUserID && item.Message().IsPrompt() {
			return item.ID()
		}
	}
	return ""
}

// containsMessage reports whether any of msgs carries the given id.
func containsMessage(msgs []chat.MessageItem, id string) bool {
	return slices.ContainsFunc(msgs, func(msg chat.MessageItem) bool {
		return msg.ID() == id
	})
}

// UpdateNestedToolIDs updates the ID map for nested tools within a container.
// Call this after modifying nested tools to ensure animations work correctly.
func (m *Chat) UpdateNestedToolIDs(containerID string) {
	idx, ok := m.idInxMap[containerID]
	if !ok {
		return
	}

	item, ok := m.list.ItemAt(idx).(chat.MessageItem)
	if !ok {
		return
	}

	container, ok := item.(chat.NestedToolContainer)
	if !ok {
		return
	}

	// Register all nested tool IDs to point to the container's index.
	for _, nested := range container.NestedTools() {
		m.idInxMap[nested.ID()] = idx
	}
}

// hasVisibleAnimation reports whether any item in the viewport is spinning.
func (m *Chat) hasVisibleAnimation() bool {
	if m.list.Len() == 0 {
		return false
	}
	startIdx, endIdx := m.list.VisibleItemIndices()
	for idx := startIdx; idx <= endIdx; idx++ {
		if animatable, ok := m.list.ItemAt(idx).(chat.Animatable); ok && animatable.Spinning() && !m.isHidden(idx) {
			return true
		}
	}
	return false
}

// advanceVisible steps every visible spinning item by one frame and reports
// whether any rendered output changed.
func (m *Chat) advanceVisible() (changed bool) {
	if m.list.Len() == 0 {
		return false
	}
	startIdx, endIdx := m.list.VisibleItemIndices()
	for idx := startIdx; idx <= endIdx; idx++ {
		if animatable, ok := m.list.ItemAt(idx).(chat.Animatable); ok && animatable.Spinning() && !m.isHidden(idx) && animatable.Advance() {
			changed = true
		}
	}
	return changed
}

// Focus sets the focus state of the chat component.
func (m *Chat) Focus() {
	m.list.Focus()
}

// Blur removes the focus state from the chat component.
func (m *Chat) Blur() {
	m.list.Blur()
}

// ScrollPosition returns the list's first visible item index and the line
// offset into it.
func (m *Chat) ScrollPosition() (offsetIdx, offsetLine int) {
	return m.list.ScrollPosition()
}

// Offset returns the scroll offset in lines from the top of the list.
func (m *Chat) Offset() int {
	return m.list.Offset()
}

// Selected returns the index of the selected item.
func (m *Chat) Selected() int {
	return m.list.Selected()
}

// Focused returns whether the chat list is focused.
func (m *Chat) Focused() bool {
	return m.list.Focused()
}

// RenderState captures everything about the chat that affects its rendered
// output and is not carried by item versions. Anything added to Chat that
// Draw reads belongs here, so callers that memoize whole frames stay correct
// without knowing Chat's internals.
type RenderState struct {
	OffsetIdx        int
	OffsetLine       int
	Selected         int
	Focused          bool
	ScrollbarVisible bool
	ScrollbarHovered bool
	ScrollbarDragged bool
	Lit              chatLit
	// ItemsVersion changes when any message mutates its rendered output.
	ItemsVersion uint64
}

// chatLit is what the pointer lights: the message under it, whose first row
// is top, and the spot a click acts on in that message, columns start to
// end of row, all relative to the chat. item is -1 for none, and end is 0
// for no spot.
type chatLit struct {
	item, top, row, start, end int
}

// RenderState returns the current render-affecting chat state. It renders
// nothing; the only non-constant part is the item version fold, which reads
// one field per message.
func (m *Chat) RenderState() RenderState {
	offsetIdx, offsetLine := m.ScrollPosition()
	return RenderState{
		OffsetIdx:        offsetIdx,
		OffsetLine:       offsetLine,
		Selected:         m.Selected(),
		Focused:          m.Focused(),
		ScrollbarVisible: m.scrollbarVisible,
		ScrollbarHovered: m.bar.Hovered(),
		ScrollbarDragged: m.bar.Dragging(),
		Lit:              m.litAt(m.pointer),
		ItemsVersion:     m.list.ItemsVersion(),
	}
}

// AtBottom returns whether the chat list is currently scrolled to the bottom.
func (m *Chat) AtBottom() bool {
	return m.list.AtBottom()
}

// Follow returns whether the chat view is in follow mode (auto-scroll to
// bottom on new messages).
func (m *Chat) Follow() bool {
	return m.follow
}

// ScrollToBottom scrolls the chat view to the bottom.
// Does not trigger scrollbar visibility (auto-scroll to show new content).
func (m *Chat) ScrollToBottom() {
	m.list.ScrollToBottom()
	m.follow = true
}

// ScrollToTop scrolls the chat view to the top.
func (m *Chat) ScrollToTop() {
	m.list.ScrollToTop()
	m.follow = false // Disable follow mode when user scrolls up
	m.showScrollbar()
}

// ScrollBy scrolls the chat view by the given number of line deltas.
func (m *Chat) ScrollBy(lines int) {
	m.list.ScrollBy(lines)
	if lines < 0 {
		// Scrolling up always disables follow mode.
		m.follow = false
	} else if m.AtBottom() {
		// Scrolling down re-enables follow when we reach the bottom.
		m.follow = true
	}
	m.showScrollbar()
}

// ScrollToSelected scrolls the chat view to the selected item.
func (m *Chat) ScrollToSelected() {
	m.list.ScrollToSelected()
	m.follow = m.AtBottom() // Disable follow mode if user scrolls up
	m.showScrollbar()
}

// ScrollToIndex scrolls the chat view to the item at the given index.
func (m *Chat) ScrollToIndex(index int) {
	m.list.ScrollToIndex(index)
	m.follow = m.AtBottom() // Disable follow mode if user scrolls up
	m.showScrollbar()
}

// showScrollbar reveals the scrollbar and restarts its auto-hide timeout.
// The tick itself is scheduled by EnsureScrollbarHide.
func (m *Chat) showScrollbar() {
	// Only start timer for "default" mode
	if m.scrollbarMode != config.ScrollbarDefault {
		return
	}
	m.scrollbarVisible = true
	m.scrollbarHideSeq++
}

// EnsureScrollbarHide schedules the hide tick for a visible scrollbar whose
// current timeout has none outstanding. Each scroll bumps the sequence, so a
// fresh deadline is armed for the newest activity while earlier ticks go stale
// and get ignored. This is the sole place the timeout is armed, mirroring the
// shared animation clock, so no call site can drop it.
func (m *Chat) EnsureScrollbarHide() tea.Cmd {
	if m.scrollbarMode != config.ScrollbarDefault || !m.scrollbarVisible {
		return nil
	}
	if m.scrollbarHideArmed == m.scrollbarHideSeq {
		return nil
	}
	m.scrollbarHideArmed = m.scrollbarHideSeq
	return scrollbarHideCmd(m.scrollbarHideSeq)
}

// HideScrollbar hides the scrollbar if the sequence matches, unless the
// pointer is on or near it; moving away restarts the timeout.
func (m *Chat) HideScrollbar(seq int) {
	// Only hide scrollbar for "default" mode
	if m.scrollbarMode != config.ScrollbarDefault {
		return
	}
	if seq == m.scrollbarHideSeq && !m.bar.Hovered() && !m.scrollbarNear {
		m.scrollbarVisible = false
		m.scrollbarHideArmed = 0
	}
}

// onScrollbar reports whether x, y, relative to the chat, is on the
// scrollbar of content that overflows, its grip included.
func (m *Chat) onScrollbar(x, y int) bool {
	return m.hasScrollbar(y) && m.bar.Reaches(x-m.list.Width(), y)
}

// nearScrollbar reports whether x, y, relative to the chat, is on the
// scrollbar or within the two columns left of it, near enough to show it.
func (m *Chat) nearScrollbar(x, y int) bool {
	return m.hasScrollbar(y) && x >= m.list.Width()-2 && x <= m.list.Width()
}

// hasScrollbar reports whether the chat's content overflows, so it has a
// scrollbar, and row y is beside it.
func (m *Chat) hasScrollbar(y int) bool {
	return m.scrollbarCols() > 0 && y >= 0 && y < m.list.Height()-1 &&
		!m.warmer.warming && m.list.Overflows(m.list.Height())
}

// Hover lights what the pointer at x, y, relative to the chat, is on, and
// reports whether that changed what is drawn.
func (m *Chat) Hover(x, y int) bool {
	was := m.litAt(m.pointer)
	m.pointer = image.Pt(x, y)
	return m.litAt(m.pointer) != was
}

// litAt returns what the pointer at p lights: the message under it, which a
// click selects, and the link or attachment under it, which a click opens.
// Nothing lights while a button is down or text is selected, so hover never
// hides the selection.
func (m *Chat) litAt(p image.Point) chatLit {
	if p.X < 0 || p.X >= m.list.Width() || m.mouseDown || m.HasHighlight() || m.onScrollbar(p.X, p.Y) {
		return chatLit{item: -1}
	}
	idx, itemY := m.list.ItemIndexAtPosition(p.X, p.Y)
	if idx < 0 || !m.isSelectable(idx) {
		return chatLit{item: -1}
	}
	lit := chatLit{item: idx, top: p.Y - itemY}
	if item, ok := m.list.ItemAt(idx).(chat.Pointable); ok {
		if start, end, ok := item.Spot(p.X, itemY); ok {
			lit.row, lit.start, lit.end = p.Y, start, end
		}
	}
	return lit
}

// drawLit paints what the pointer lights over the drawn messages: the bar
// left of the message under it, and the link or attachment under it, lit
// as rows are. A message shown selected keeps its bar, since the selection
// follows scrolling and so often sits under the pointer.
func (m *Chat) drawLit(scr uv.Screen, area uv.Rectangle) {
	lit := m.litAt(m.pointer)
	if lit.item < 0 {
		return
	}
	if !m.Focused() || lit.item != m.Selected() {
		bottom := min(lit.top+m.list.ItemHeight(lit.item), area.Dy())
		m.drawLitBar(scr, image.Rect(area.Min.X, area.Min.Y+max(lit.top, 0), area.Min.X+1, area.Min.Y+bottom))
	}
	y := area.Min.Y + lit.row
	spot := image.Rect(area.Min.X+lit.start, y, area.Min.X+lit.end, y+1)
	common.PaintHover(scr, m.com.Styles, spot.Intersect(area))
}

// drawLitBar marks the message whose bar is in column rect as hovered. A
// message has no background to shade, so its bar steps up instead: a thin
// bar turns heavy, and a message without a bar gets a thin one, both in the
// muted text colour. Anything else there lights as rows do.
func (m *Chat) drawLitBar(scr uv.Screen, rect image.Rectangle) {
	t := m.com.Styles
	thin := t.Messages.UserBlurred.GetBorderStyle().Left
	heavy := lipgloss.ThickBorder().Left
	muted := t.Messages.ToolCallBlurred.GetForeground()
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		c := scr.CellAt(rect.Min.X, y)
		if c == nil {
			continue
		}
		lit := *c
		switch c.Content {
		case " ":
			lit.Content, lit.Style.Fg = thin, muted
		case thin:
			lit.Content, lit.Style.Fg = heavy, muted
		default:
			common.PaintHover(scr, t, image.Rect(rect.Min.X, y, rect.Min.X+1, y+1))
			continue
		}
		scr.SetCell(rect.Min.X, y, &lit)
	}
}

// HoverScrollbar shows the scrollbar while the pointer at x, y, relative
// to the chat, is near it and lights it while the pointer is on it, and
// reports whether that changed what is drawn.
func (m *Chat) HoverScrollbar(x, y int) bool {
	shown := m.scrollbarVisible
	if near := m.nearScrollbar(x, y); near != m.scrollbarNear || near && !shown {
		// Coming near shows the bar, and going away restarts its timeout.
		m.scrollbarNear = near
		m.showScrollbar()
	}
	if m.bar.Hover(m.onScrollbar(x, y)) {
		m.showScrollbar()
		return true
	}
	return m.scrollbarVisible != shown
}

// PressScrollbar starts dragging the scrollbar when x, y, relative to the
// chat, is on it, and reports whether it was.
func (m *Chat) PressScrollbar(x, y int) bool {
	if !m.onScrollbar(x, y) {
		return false
	}
	m.scrollToLine(m.bar.Press(y, m.list.Offset(), m.list.TotalHeight()-1, m.list.Height()-1))
	return true
}

// DragScrollbar scrolls to follow a drag of the scrollbar to row y,
// relative to the chat, and reports whether one is going on.
func (m *Chat) DragScrollbar(y int) bool {
	if !m.bar.Dragging() {
		return false
	}
	m.bar.Place(m.list.Offset(), m.list.TotalHeight()-1, m.list.Height()-1)
	m.scrollToLine(m.bar.Drag(y))
	return true
}

// ReleaseScrollbar ends a drag of the scrollbar on a release of button at
// x, y, relative to the chat, and reports whether it ended one.
func (m *Chat) ReleaseScrollbar(button tea.MouseButton, x, y int) bool {
	if !m.bar.Release(button, m.onScrollbar(x, y)) {
		return false
	}
	m.showScrollbar()
	return true
}

// scrollToLine scrolls so that the content shows from line top.
func (m *Chat) scrollToLine(top int) {
	if delta := top - m.list.Offset(); delta != 0 {
		m.ScrollBy(delta)
	}
}

// resetScrollbar hides the scrollbar and forgets any outstanding timeout, for
// when the list stops showing the content it was scrolled through.
func (m *Chat) resetScrollbar() {
	m.scrollbarVisible = false
	m.scrollbarHideArmed = 0
}

// ScrollToBottomAndSelectLast scrolls the chat view to the bottom and selects
// the last item.
func (m *Chat) ScrollToBottomAndSelectLast() {
	m.ScrollToBottom()
	m.SelectLast()
}

// SelectedItemInView returns whether the selected item is currently in view.
func (m *Chat) SelectedItemInView() bool {
	return m.list.SelectedItemInView()
}

func (m *Chat) isSelectable(index int) bool {
	item := m.list.ItemAt(index)
	if item == nil || m.list.IsHidden(item) {
		return false
	}
	_, ok := item.(list.Focusable)
	return ok && !list.Hidden(item)
}

// SetSelected sets the selected message index in the chat list.
func (m *Chat) SetSelected(index int) {
	m.list.SetSelected(index)
	if index < 0 || index >= m.list.Len() {
		return
	}
	for {
		if m.isSelectable(m.list.Selected()) {
			return
		}
		if m.list.SelectNext() {
			continue
		}
		// If we're at the end and the last item isn't selectable, walk backwards
		// to find the nearest selectable item.
		for {
			if !m.list.SelectPrev() {
				return
			}
			if m.isSelectable(m.list.Selected()) {
				return
			}
		}
	}
}

// SelectPrev selects the previous message in the chat list.
func (m *Chat) SelectPrev() {
	for {
		if !m.list.SelectPrev() {
			return
		}
		if m.isSelectable(m.list.Selected()) {
			return
		}
	}
}

// SelectNext selects the next message in the chat list.
func (m *Chat) SelectNext() {
	for {
		if !m.list.SelectNext() {
			return
		}
		if m.isSelectable(m.list.Selected()) {
			return
		}
	}
}

// SelectFirst selects the first message in the chat list.
func (m *Chat) SelectFirst() {
	if !m.list.SelectFirst() {
		return
	}
	if m.isSelectable(m.list.Selected()) {
		return
	}
	for {
		if !m.list.SelectNext() {
			return
		}
		if m.isSelectable(m.list.Selected()) {
			return
		}
	}
}

// SelectLast selects the last message in the chat list.
func (m *Chat) SelectLast() {
	if !m.list.SelectLast() {
		return
	}
	if m.isSelectable(m.list.Selected()) {
		return
	}
	for {
		if !m.list.SelectPrev() {
			return
		}
		if m.isSelectable(m.list.Selected()) {
			return
		}
	}
}

// SelectFirstInView selects the first message currently in view.
func (m *Chat) SelectFirstInView() {
	startIdx, endIdx := m.list.VisibleItemIndices()
	for i := startIdx; i <= endIdx; i++ {
		if m.isSelectable(i) {
			m.list.SetSelected(i)
			return
		}
	}
}

// SelectLastInView selects the last message currently in view.
func (m *Chat) SelectLastInView() {
	startIdx, endIdx := m.list.VisibleItemIndices()
	for i := endIdx; i >= startIdx; i-- {
		if m.isSelectable(i) {
			m.list.SetSelected(i)
			return
		}
	}
}

// SelectNearestInView moves an out-of-view selection to the visible edge
// nearest to it: the top row when the selection is above the viewport, the
// bottom row when it is below. With no selection, scrolledUp picks the
// bottom row (the content the user is moving towards) and otherwise the
// top row.
func (m *Chat) SelectNearestInView(scrolledUp bool) {
	startIdx, _ := m.list.VisibleItemIndices()
	sel := m.list.Selected()
	switch {
	case sel < 0:
		if scrolledUp {
			m.SelectLastInView()
		} else {
			m.SelectFirstInView()
		}
	case sel < startIdx:
		m.SelectFirstInView()
	default:
		m.SelectLastInView()
	}
}

// ClearMessages removes all messages from the chat list.
func (m *Chat) ClearMessages() {
	m.idInxMap = make(map[string]int)
	m.resetScrollbar()
	m.list.SetItems()
	m.ClearMouse()
	m.refold()
}

// RemoveMessage removes a message from the chat list by its ID.
func (m *Chat) RemoveMessage(id string) {
	idx, ok := m.idInxMap[id]
	if !ok {
		return
	}

	// Remove from list
	m.list.RemoveItem(idx)
	m.refold()

	// Remove from index map
	delete(m.idInxMap, id)

	// Rebuild index map for all items after the removed one
	for i := idx; i < m.list.Len(); i++ {
		if item, ok := m.list.ItemAt(i).(chat.MessageItem); ok {
			m.idInxMap[item.ID()] = i
		}
	}
}

// RemoveStaleToolCalls removes the tool items of message messageID whose
// calls are not in keep, as a retried response drops what its failed attempt
// streamed. Only the live message is retried, so only the tail is scanned.
func (m *Chat) RemoveStaleToolCalls(messageID string, keep []message.ToolCall) {
	var stale []string
	for i := m.list.Len() - 1; i >= 0; i-- {
		item, ok := m.list.ItemAt(i).(chat.MessageItem)
		if !ok {
			break
		}
		tool, isTool := item.(chat.ToolMessageItem)
		switch {
		case isTool && tool.MessageID() == messageID:
			id := tool.ToolCall().ID
			if !slices.ContainsFunc(keep, func(tc message.ToolCall) bool { return tc.ID == id }) {
				stale = append(stale, id)
			}
		case item.ID() == messageID || item.ID() == chat.AssistantInfoID(messageID) || isCard(item):
		case chat.IsQueuedUserID(item.ID()):
			// The queued prompts wait under the live message.
		case isSummary(item):
		default:
			i = 0
		}
	}
	for _, id := range stale {
		m.RemoveMessage(id)
	}
}

// MessageItem returns the message item with the given ID, or nil if not found.
func (m *Chat) MessageItem(id string) chat.MessageItem {
	idx, ok := m.idInxMap[id]
	if !ok {
		return nil
	}
	item, ok := m.list.ItemAt(idx).(chat.MessageItem)
	if !ok {
		return nil
	}
	return item
}

// MessageItemAt returns the message item at index i, or nil if i is out of
// range or the item is not a [chat.MessageItem].
func (m *Chat) MessageItemAt(i int) chat.MessageItem {
	if i < 0 || i >= m.list.Len() {
		return nil
	}
	item, ok := m.list.ItemAt(i).(chat.MessageItem)
	if !ok {
		return nil
	}
	return item
}

// lastItemBeforeTurnTimer returns the last item, ignoring the turn timer, the
// queued prompts under it, and cards, which are not part of the turn.
func (m *Chat) lastItemBeforeTurnTimer() chat.MessageItem {
	for i := m.list.Len() - 1; i >= 0; i-- {
		if item := m.MessageItemAt(i); item != nil && item.ID() != chat.PendingAssistantID && !chat.IsQueuedUserID(item.ID()) && !isCard(item) {
			return item
		}
	}
	return nil
}

// lastBeforeQueued returns the last item above the queued prompts.
func (m *Chat) lastBeforeQueued() chat.MessageItem {
	for i := m.list.Len() - 1; i >= 0; i-- {
		if item := m.MessageItemAt(i); item != nil && !chat.IsQueuedUserID(item.ID()) {
			return item
		}
	}
	return nil
}

// ToggleExpandedSelectedItem expands the selected message item if it is expandable.
func (m *Chat) ToggleExpandedSelectedItem() {
	if expandable, ok := m.list.SelectedItem().(chat.Expandable); ok {
		m.toggleExpanded(expandable)
	}
}

// toggleExpanded expands or collapses an item in place. In follow mode Draw
// re-pins the view to the bottom.
func (m *Chat) toggleExpanded(expandable chat.Expandable) {
	m.list.KeepScrollPosition(func() { expandable.ToggleExpanded() })
	m.plugins.toggled, _ = expandable.(chat.PluginItem)
}

// IsSelectedShellItem returns true if the currently selected item is a
// ShellItem (bang-mode result).
func (m *Chat) IsSelectedShellItem() bool {
	_, ok := m.list.SelectedItem().(*chat.ShellItem)
	return ok
}

// ScrollSelectedShellHorizontal scrolls the selected ShellItem horizontally
// by delta columns. No-op if the selected item is not a ShellItem.
func (m *Chat) ScrollSelectedShellHorizontal(delta int) {
	if shell, ok := m.list.SelectedItem().(*chat.ShellItem); ok {
		shell.ScrollHorizontal(delta)
	}
}

// HandleKeyMsg handles key events for the chat component.
func (m *Chat) HandleKeyMsg(key tea.KeyMsg) (bool, tea.Cmd) {
	if m.list.Focused() {
		if handler, ok := m.list.SelectedItem().(chat.KeyEventHandler); ok {
			return handler.HandleKeyEvent(key)
		}
	}
	return false, nil
}

// HandleMouseDown handles mouse down events for the chat component.
// It detects single, double, and triple clicks for text selection.
// Returns whether the click was handled and an optional command for delayed
// single-click actions.
func (m *Chat) HandleMouseDown(x, y int) (bool, tea.Cmd) {
	if m.list.Len() == 0 {
		return false, nil
	}

	itemIdx, itemY := m.list.ItemIndexAtPosition(x, y)
	if itemIdx < 0 {
		return false, nil
	}
	if !m.isSelectable(itemIdx) {
		return false, nil
	}

	// Increment pending click ID to invalidate any previous pending clicks.
	m.pendingClickID++
	clickID := m.pendingClickID

	// Detect multi-click (double/triple)
	now := time.Now()
	if now.Sub(m.lastClickTime) <= doubleClickThreshold &&
		abs(x-m.lastClickX) <= clickTolerance &&
		abs(y-m.lastClickY) <= clickTolerance {
		m.clickCount++
	} else {
		m.clickCount = 1
	}
	m.lastClickTime = now
	m.lastClickX = x
	m.lastClickY = y

	// Select the item that was clicked
	m.list.SetSelected(itemIdx)

	var cmd tea.Cmd

	switch m.clickCount {
	case 1:
		// Single click - start selection and schedule delayed click action.
		m.mouseDown = true
		m.mouseDownItem = itemIdx
		m.mouseDownX = x
		m.mouseDownY = itemY
		m.mouseDragItem = itemIdx
		m.mouseDragX = x
		m.mouseDragY = itemY

		// Schedule delayed click action (e.g., expansion) after a short delay.
		// If a double-click occurs, the clickID will be invalidated.
		cmd = tea.Tick(doubleClickThreshold, func(t time.Time) tea.Msg {
			return DelayedClickMsg{
				ClickID: clickID,
				ItemIdx: itemIdx,
				X:       x,
				Y:       itemY,
			}
		})
	case 2:
		// Double click - select word (no delayed action)
		m.selectWord(itemIdx, x, itemY)
	case 3:
		// Triple click - select line (no delayed action)
		m.selectLine(itemIdx, itemY)
		m.clickCount = 0 // Reset after triple click
	}

	return true, cmd
}

// HandleDelayedClick handles a delayed single-click action (like expansion).
// It only executes if the click ID matches (i.e., no double-click occurred)
// and no text selection was made (drag to select). A non-nil returned
// command (e.g. opening a hyperlink) must be run by the caller.
func (m *Chat) HandleDelayedClick(msg DelayedClickMsg) (bool, tea.Cmd) {
	// Ignore if this click was superseded by a newer click (double/triple).
	if msg.ClickID != m.pendingClickID {
		return false, nil
	}

	// Don't expand if user dragged to select text.
	if m.HasHighlight() {
		return false, nil
	}

	// Execute the click action (e.g., expansion).
	selectedItem := m.list.SelectedItem()
	if cmdable, ok := selectedItem.(list.MouseClickCommandable); ok {
		handled, cmd := cmdable.HandleMouseClickCmd(ansi.MouseButton1, msg.X, msg.Y)
		// Toggle expansion only when the item signalled it handled the
		// click and produced no command of its own, so a discrete action
		// like opening a link never also toggles the item.
		if handled && cmd == nil {
			if expandable, ok := selectedItem.(chat.Expandable); ok {
				m.toggleExpanded(expandable)
			}
		}
		return handled, cmd
	}
	if clickable, ok := selectedItem.(list.MouseClickable); ok {
		handled := clickable.HandleMouseClick(ansi.MouseButton1, msg.X, msg.Y)
		// Toggle expansion only when the item signalled it handled the
		// click. Items like AssistantMessageItem only report handled when
		// the click is on their expandable region, so this avoids
		// toggling expansion for clicks outside the clickable area.
		if handled {
			if expandable, ok := selectedItem.(chat.Expandable); ok {
				m.toggleExpanded(expandable)
			}
		}
		return handled, nil
	}

	return false, nil
}

// HandleMouseUp handles mouse up events for the chat component.
func (m *Chat) HandleMouseUp(x, y int) bool {
	if !m.mouseDown {
		return false
	}

	m.mouseDown = false
	return true
}

// HandleMouseDrag handles mouse drag events for the chat component.
func (m *Chat) HandleMouseDrag(x, y int) bool {
	if !m.mouseDown {
		return false
	}

	if m.list.Len() == 0 {
		return false
	}

	itemIdx, itemY := m.list.ItemIndexAtPosition(x, y)
	if itemIdx < 0 {
		return false
	}

	m.mouseDragItem = itemIdx
	m.mouseDragX = x
	m.mouseDragY = itemY

	return true
}

// HasHighlight returns whether there is currently highlighted content.
func (m *Chat) HasHighlight() bool {
	startItemIdx, startLine, startCol, endItemIdx, endLine, endCol := m.getHighlightRange()
	return startItemIdx >= 0 && endItemIdx >= 0 && (startLine != endLine || startCol != endCol)
}

// HighlightContent returns the currently highlighted content based on the mouse
// selection. It returns an empty string if no content is highlighted.
func (m *Chat) HighlightContent() string {
	startItemIdx, startLine, startCol, endItemIdx, endLine, endCol := m.getHighlightRange()
	if startItemIdx < 0 || endItemIdx < 0 || startLine == endLine && startCol == endCol {
		return ""
	}

	var sb strings.Builder
	for i := startItemIdx; i <= endItemIdx; i++ {
		item := m.list.ItemAt(i)
		if m.list.IsHidden(item) {
			continue
		}
		if ht, ok := item.(interface{ HighlightedText(int) string }); ok {
			sb.WriteString(strings.TrimRight(ht.HighlightedText(m.list.Width()), "\n") + "\n")
			sb.WriteString(strings.Repeat("\n", m.list.Gap()))
			continue
		}
		if hi, ok := item.(list.Highlightable); ok {
			startLine, startCol, endLine, endCol := hi.Highlight()
			listWidth := m.list.Width()
			var rendered string
			if rr, ok := item.(list.RawRenderable); ok {
				rendered = rr.RawRender(listWidth)
			} else {
				rendered = item.Render(listWidth)
			}
			sb.WriteString(list.HighlightContent(
				rendered,
				uv.Rect(0, 0, listWidth, lipgloss.Height(rendered)),
				startLine,
				startCol,
				endLine,
				endCol,
			))
			sb.WriteString(strings.Repeat("\n", m.list.Gap()))
		}
	}

	return strings.TrimSpace(sb.String())
}

// ClearMouse clears the current mouse interaction state.
func (m *Chat) ClearMouse() {
	m.mouseDown = false
	m.mouseDownItem = -1
	m.mouseDragItem = -1
	m.lastClickTime = time.Time{}
	m.lastClickX = 0
	m.lastClickY = 0
	m.clickCount = 0
	m.pendingClickID++ // Invalidate any pending delayed click
}

// applyHighlightRange applies the current highlight range to the chat items.
func (m *Chat) applyHighlightRange(idx, selectedIdx int, item list.Item) list.Item {
	if hi, ok := item.(list.Highlightable); ok {
		// Apply highlight
		startItemIdx, startLine, startCol, endItemIdx, endLine, endCol := m.getHighlightRange()
		sLine, sCol, eLine, eCol := -1, -1, -1, -1
		if idx >= startItemIdx && idx <= endItemIdx {
			if idx == startItemIdx && idx == endItemIdx {
				// Single item selection
				sLine = startLine
				sCol = startCol
				eLine = endLine
				eCol = endCol
			} else if idx == startItemIdx {
				// First item - from start position to end of item
				sLine = startLine
				sCol = startCol
				eLine = -1
				eCol = -1
			} else if idx == endItemIdx {
				// Last item - from start of item to end position
				sLine = 0
				sCol = 0
				eLine = endLine
				eCol = endCol
			} else {
				// Middle item - fully highlighted
				sLine = 0
				sCol = 0
				eLine = -1
				eCol = -1
			}
		}

		hi.SetHighlight(sLine, sCol, eLine, eCol)
		return hi.(list.Item)
	}

	return item
}

// getHighlightRange returns the current highlight range.
func (m *Chat) getHighlightRange() (startItemIdx, startLine, startCol, endItemIdx, endLine, endCol int) {
	if m.mouseDownItem < 0 {
		return -1, -1, -1, -1, -1, -1
	}

	downItemIdx := m.mouseDownItem
	dragItemIdx := m.mouseDragItem

	// Determine selection direction
	draggingDown := dragItemIdx > downItemIdx ||
		(dragItemIdx == downItemIdx && m.mouseDragY > m.mouseDownY) ||
		(dragItemIdx == downItemIdx && m.mouseDragY == m.mouseDownY && m.mouseDragX >= m.mouseDownX)

	if draggingDown {
		// Normal forward selection
		startItemIdx = downItemIdx
		startLine = m.mouseDownY
		startCol = m.mouseDownX
		endItemIdx = dragItemIdx
		endLine = m.mouseDragY
		endCol = m.mouseDragX
	} else {
		// Backward selection (dragging up)
		startItemIdx = dragItemIdx
		startLine = m.mouseDragY
		startCol = m.mouseDragX
		endItemIdx = downItemIdx
		endLine = m.mouseDownY
		endCol = m.mouseDownX
	}

	return startItemIdx, startLine, startCol, endItemIdx, endLine, endCol
}

// selectWord selects the word at the given position within an item.
func (m *Chat) selectWord(itemIdx, x, itemY int) {
	item := m.list.ItemAt(itemIdx)
	if item == nil {
		return
	}

	// Get the rendered content for this item
	var rendered string
	if rr, ok := item.(list.RawRenderable); ok {
		rendered = rr.RawRender(m.list.Width())
	} else {
		rendered = item.Render(m.list.Width())
	}

	lines := strings.Split(rendered, "\n")
	if itemY < 0 || itemY >= len(lines) {
		return
	}

	// Adjust x for the item's left padding (border + padding) to get content column.
	// The mouse x is in viewport space, but we need content space for boundary detection.
	offset := chat.MessageLeftPaddingTotal
	contentX := max(x-offset, 0)

	line := ansi.Strip(lines[itemY])
	startCol, endCol := findWordBoundaries(line, contentX)
	if startCol == endCol {
		// No word found at position, fallback to single click behavior
		m.mouseDown = true
		m.mouseDownItem = itemIdx
		m.mouseDownX = x
		m.mouseDownY = itemY
		m.mouseDragItem = itemIdx
		m.mouseDragX = x
		m.mouseDragY = itemY
		return
	}

	// Set selection to the word boundaries (convert back to viewport space).
	// Keep mouseDown true so HandleMouseUp triggers the copy.
	m.mouseDown = true
	m.mouseDownItem = itemIdx
	m.mouseDownX = startCol + offset
	m.mouseDownY = itemY
	m.mouseDragItem = itemIdx
	m.mouseDragX = endCol + offset
	m.mouseDragY = itemY
}

// selectLine selects the entire line at the given position within an item.
func (m *Chat) selectLine(itemIdx, itemY int) {
	item := m.list.ItemAt(itemIdx)
	if item == nil {
		return
	}

	// Get the rendered content for this item
	var rendered string
	if rr, ok := item.(list.RawRenderable); ok {
		rendered = rr.RawRender(m.list.Width())
	} else {
		rendered = item.Render(m.list.Width())
	}

	lines := strings.Split(rendered, "\n")
	if itemY < 0 || itemY >= len(lines) {
		return
	}

	// Get line length (stripped of ANSI codes) and account for padding.
	// SetHighlight will subtract the offset, so we need to add it here.
	offset := chat.MessageLeftPaddingTotal
	lineLen := ansi.StringWidth(lines[itemY])

	// Set selection to the entire line.
	// Keep mouseDown true so HandleMouseUp triggers the copy.
	m.mouseDown = true
	m.mouseDownItem = itemIdx
	m.mouseDownX = 0
	m.mouseDownY = itemY
	m.mouseDragItem = itemIdx
	m.mouseDragX = lineLen + offset
	m.mouseDragY = itemY
}

// findWordBoundaries finds the start and end column of the word at the given column.
// Returns (startCol, endCol) where endCol is exclusive.
func findWordBoundaries(line string, col int) (startCol, endCol int) {
	if line == "" || col < 0 {
		return 0, 0
	}

	i := displaywidth.StringGraphemes(line)
	for i.Next() {
	}

	// Segment the line into words using UAX#29.
	lineCol := 0 // tracks the visited column widths
	lastCol := 0 // tracks the start of the current token
	iter := words.FromString(line)
	for iter.Next() {
		token := iter.Value()
		tokenWidth := displaywidth.String(token)

		graphemeStart := lineCol
		graphemeEnd := lineCol + tokenWidth
		lineCol += tokenWidth

		// If clicked before this token, return the previous token boundaries.
		if col < graphemeStart {
			return lastCol, lastCol
		}

		// Update lastCol to the end of this token for next iteration.
		lastCol = graphemeEnd

		// If clicked within this token, return its boundaries.
		if col >= graphemeStart && col < graphemeEnd {
			// If clicked on whitespace, return empty selection.
			if strings.TrimSpace(token) == "" {
				return col, col
			}
			return graphemeStart, graphemeEnd
		}
	}

	return col, col
}

// abs returns the absolute value of an integer.
func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

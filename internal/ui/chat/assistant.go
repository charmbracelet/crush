package chat

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/home"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/plan"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// assistantMessageTruncateFormat is the text shown when an assistant message is
// truncated in the collapsed state.
const assistantMessageTruncateFormat = "… (%d lines hidden) [click or space to expand]"

// assistantMessageTailWindowFormat is shown above a tail-windowed thinking
// block to advertise that earlier lines exist and that the user can
// promote the view to a full expansion. The promotion is wired through
// the existing ToggleExpanded path (click / space) — F5 deliberately
// does not add a new keybinding.
const assistantMessageTailWindowFormat = "… %d earlier lines hidden [click or space for full view]"

// maxCollapsedThinkingHeight defines the maximum height of the thinking
const maxCollapsedThinkingHeight = 10

// Default copy for a provider-refusal banner. The agent persists only
// the FinishReasonContentFilter reason; the TUI owns this text and
// fills it in when the finish part carries no message/details (the
// normal live path, and restored sessions). Kept here as the single
// source of truth so the render path and tests cannot drift apart.
const (
	refusalTagLabel = "REFUSED"
	refusalTitle    = "Model refused to continue"
	refusalDetails  = "The provider's safety classifier stopped this response before any usable content was produced. Rephrase the request, start a fresh session, or try a different model."
)

// Default copy for a truncated-response banner. As with refusals, the
// agent persists only the FinishReasonMaxTokens reason and the TUI owns
// the text, so a response that stops mid-sentence says why instead of
// looking complete. The hint matters: raising max tokens is the one
// thing the user can do about it.
const (
	truncatedTagLabel = "TRUNCATED"
	truncatedTitle    = "Response cut off at the token limit"
	truncatedDetails  = "The model reached its output token limit and stopped mid-response. Raise the model's max tokens to get the full answer, or retry with a narrower request."
)

// maxExpandedThinkingTailLines is the F5 tail-window cap. When the user
// expands a thinking block whose post-glamour line count exceeds this
// threshold, only the last N lines are shown with an affordance line
// indicating how many earlier lines are hidden. Clicking / pressing
// space again promotes the view to a full expansion. The slice is
// taken AFTER glamour render (not before) so fenced code blocks,
// lists, and tables are not torn at arbitrary boundaries.
const maxExpandedThinkingTailLines = 200

// thinkingViewMode is the F5 three-state view machine for the thinking
// block. ToggleExpanded cycles
// collapsed → tail-window → full-expanded → collapsed, skipping the
// tail-window step when the rendered thinking fits within the cap so
// short blocks still toggle in two clicks.
type thinkingViewMode uint8

const (
	thinkingCollapsed thinkingViewMode = iota
	thinkingTailWindow
	thinkingFullExpanded
)

// assistantSection is a per-section render cache for AssistantMessageItem.
// Each section (thinking, content, error) carries its own keys so that
// streaming a section does not invalidate a different — often more
// expensive — section's cached render. srcHash is an FNV-64 of the
// section's source text; extra captures any other state that changes
// the rendered output (e.g. thinkingExpanded, the thinking footer
// inputs). valid disambiguates a real cache hit from the zero value
// when both source text and extras hash to zero. aux carries any
// per-section side data that the caller needs to recover on a hit
// (e.g. the thinking box height for click detection).
type assistantSection struct {
	width   int
	srcHash uint64
	extra   uint64
	out     string
	h       int
	aux     int
	valid   bool
}

// hit reports whether the cache entry matches the requested key.
func (s *assistantSection) hit(width int, srcHash, extra uint64) bool {
	return s.valid && s.width == width && s.srcHash == srcHash && s.extra == extra
}

// store records the rendered output under the given key.
func (s *assistantSection) store(width int, srcHash, extra uint64, out string, aux int) {
	s.width = width
	s.srcHash = srcHash
	s.extra = extra
	s.out = out
	s.h = lipgloss.Height(out)
	s.aux = aux
	s.valid = true
}

// reset drops the cached output.
func (s *assistantSection) reset() {
	*s = assistantSection{}
}

// fnv64 hashes a single string with FNV-64.
func fnv64(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

// countLines returns the number of lines in s (i.e. the number of
// newline-separated segments). Equivalent to len(strings.Split(s,
// "\n")) but allocates nothing. See CHARM-1785.
func countLines(s string) int {
	if s == "" {
		return 1
	}
	n := 1
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			n++
		}
	}
	return n
}

// tailLines returns the last n lines of s and the count of hidden
// (earlier) lines. totalLines is the pre-computed line count of s
// (from countLines). It finds the cut point with a bounded backward
// scan so the cost is O(n) in the number of kept lines, not O(L)
// in the total document length. See CHARM-1785.
func tailLines(s string, n, totalLines int) (tail string, hidden int) {
	if n <= 0 {
		return "", totalLines
	}
	if totalLines <= n {
		return s, 0
	}
	// Find the nth newline from the end. The tail starts after it.
	count := 0
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '\n' {
			count++
			if count == n {
				return s[i+1:], totalLines - n
			}
		}
	}
	return s, 0
}

// fnvFields hashes a list of byte fields with length-prefix framing
// so that no concatenation collision can occur between distinct
// field tuples (a NUL inside one field cannot impersonate a
// boundary between two fields). Each field is preceded by its
// length encoded as 8 bytes little-endian.
func fnvFields(fields ...[]byte) uint64 {
	h := fnv.New64a()
	var lenBuf [8]byte
	for _, f := range fields {
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(f)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write(f)
	}
	return h.Sum64()
}

// AssistantMessageItem represents an assistant message in the chat UI.
//
// This item includes thinking, and the content but does not include the tool calls.
type AssistantMessageItem struct {
	*list.Versioned
	*highlightableMessageItem
	*cachedMessageItem
	*focusableMessageItem

	message           *message.Message
	sty               *styles.Styles
	anim              *anim.Anim
	thinkingViewMode  thinkingViewMode
	thinkingBoxHeight int // Tracks the rendered thinking box height for click detection.

	// links indexes the OSC 8 hyperlink spans in the last rendered
	// content, so a plain click on a link can open it in the browser.
	// Terminals defer link handling to the application while mouse
	// reporting is active, so terminal-level modifier-click never fires
	// while Crush holds the mouse.
	links hyperlinkIndex

	// planAgent marks this item as plan-agent output. While the plan
	// streams (the message is not finished) and the plan-start marker
	// has arrived, the content renders as an open plan card: top and
	// side borders only, with the bottom border withheld until the
	// plan-ready marker lands.
	planAgent bool

	// thinkingHidden leaves the thinking section out, for when the
	// verbosity setting folds it into a summary above the message.
	thinkingHidden bool

	// Incremental FNV-64a hash of the thinking text. Avoids
	// re-hashing the entire accumulated text on every streaming
	// tick. thinkingHashSample holds a short prefix of the hashed
	// text so we can detect divergence (e.g. a user retry that
	// rewrites the thinking from scratch) without re-hashing the
	// whole thing. See CHARM-1785.
	thinkingHash       uint64
	thinkingHashLen    int
	thinkingHashSample string

	// contentHash memoizes the FNV-64a hash of contentHashText, so one
	// Render hashes the content once rather than once for the prefix
	// cache key and again for the content section. Holding the hashed
	// string keeps the comparison exact: equal strings that share their
	// backing array compare in O(1).
	contentHash      uint64
	contentHashText  string
	contentHashValid bool

	// Per-section render caches. Splitting these out means content
	// streaming does not invalidate the (often expensive) thinking
	// render, and vice versa.
	thinkingSec assistantSection
	contentSec  assistantSection
	errorSec    assistantSection

	// streamingContent caches a "stable prefix" glamour render of
	// the assistant content body so each streaming flush only
	// re-renders the trailing partial. F8 of
	// docs/notes/2026-05-12-chat-rendering-perf.md. See
	// streaming_markdown.go for the full algorithm.
	streamingContent streamingMarkdown

	// streamingThinking applies the same stable-prefix caching to
	// the thinking/reasoning section. Without this, every streaming
	// delta forces a full glamour re-render of the entire accumulated
	// thinking text, which burns CPU and starves the terminal emulator
	// during long reasoning traces.
	streamingThinking streamingMarkdown

	// streamingPlan applies the same stable-prefix caching to the plan
	// card while the plan streams, so each streaming flush only
	// re-renders the trailing partial of the plan document. Kept apart
	// from streamingContent because it renders through the plan
	// renderer, whose cached prefix is not interchangeable.
	streamingPlan streamingMarkdown

	// streamingSummary applies the same stable-prefix caching to a session
	// checkpoint while it streams.
	streamingSummary streamingMarkdown

	// turnTimer is set while the UI has handed this spinner the turn time.
	turnTimer turnTimerSlot

	// thinkingText and answerText are what Lua plugins make of the message,
	// see plugin.go.
	thinkingText, answerText pluginText
	// empty means that the last render had nothing to show.
	empty bool
}

var _ Expandable = (*AssistantMessageItem)(nil)

// NewAssistantMessageItem creates a new AssistantMessageItem.
func NewAssistantMessageItem(sty *styles.Styles, message *message.Message) MessageItem {
	v := list.NewVersioned()
	a := &AssistantMessageItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		cachedMessageItem:        &cachedMessageItem{},
		focusableMessageItem:     newFocusableMessageItem(v),
		message:                  message,
		sty:                      sty,
	}

	// A summary streams outside a turn, so it times itself from creation.
	timer := a.turnTimer.text
	if message.IsSummaryMessage {
		startedAt := time.Now()
		timer = func() string { return common.FormatDuration(common.ElapsedSince(startedAt, time.Now())) }
	}
	a.anim = newTurnAnim(sty, a.ID(), timer)
	return a
}

// Spinning implements [Animatable].
func (a *AssistantMessageItem) Spinning() bool {
	return a.isSpinning()
}

// CarriesTurnTimer reports whether the message's spinner is showing.
func (a *AssistantMessageItem) CarriesTurnTimer() bool { return a.isSpinning() }

// SetTurnTimer makes the spinner show sessionID's turn time, or nothing
// when sessionID is empty.
func (a *AssistantMessageItem) SetTurnTimer(sessionID string) {
	if a.turnTimer.set(sessionID) {
		a.Bump()
	}
}

// restyleAnim implements [animRestyler].
func (a *AssistantMessageItem) restyleAnim() { restyleWorkingAnim(a.anim, a.sty) }

// Advance implements [Animatable].
func (a *AssistantMessageItem) Advance() bool {
	if !a.isSpinning() || !a.anim.Advance() {
		return false
	}
	// Bump the F6 list-cache version so the next draw re-renders
	// this item: a spinner frame mutates anim's internal counter,
	// which changes the rendered output but is invisible to the
	// per-section content hashes. Without the bump the list cache
	// would serve the previously rendered frame indefinitely and
	// the spinner would appear frozen.
	a.Bump()
	return true
}

// ID implements MessageItem.
func (a *AssistantMessageItem) ID() string {
	return a.message.ID
}

// thinking and answer return the texts to show, which are the message's own
// unless plugins rewrite them.
func (a *AssistantMessageItem) thinking() string {
	return a.thinkingText.of(a.message.ReasoningContent().Thinking)
}

func (a *AssistantMessageItem) answer() string {
	return a.answerText.of(a.message.Content().Text)
}

// RawRender implements [MessageItem].
func (a *AssistantMessageItem) RawRender(width int) string {
	cappedWidth := cappedMessageWidth(width)

	var spinner string
	if a.isSpinning() {
		spinner = a.renderSpinning()
	}

	content, height := a.renderMessageContent(cappedWidth)
	a.empty = content == "" && spinner == ""
	highlightedContent := a.renderHighlighted(content, cappedWidth, height)
	if spinner != "" {
		if highlightedContent != "" {
			highlightedContent += "\n\n"
		}
		return highlightedContent + spinner
	}

	return highlightedContent
}

// Render implements MessageItem.
func (a *AssistantMessageItem) Render(width int) string {
	// XXX: Here, we're manually applying the focused/blurred styles because
	// using lipgloss.Render can degrade performance for long messages due to
	// it's wrapping logic.
	// We already know that the content is wrapped to the correct width in
	// RawRender, so we can just apply the styles directly to each line.
	//
	// The split + per-line prefix loop is O(L); cache the result keyed
	// by (width, focused, sectionsFingerprint) so steady-state Render
	// becomes a pointer return. The sectionsFingerprint folds in the
	// per-section srcHash/extra so that any sub-cache change
	// invalidates this prefix cache without requiring an explicit
	// drop. Bypass the cache while spinning (RawRender's spinner
	// suffix changes every animation frame) or while a highlight
	// range is active (selection drag).
	useCache := !a.isSpinning() && !a.isHighlighted()
	cappedWidth := cappedMessageWidth(width)
	key := a.prefixCacheKey(cappedWidth)
	prefix := a.sty.Messages.AssistantBlurred.Render()
	oldPrefix := a.sty.Messages.AssistantFocused.Render()
	if a.focused {
		prefix, oldPrefix = oldPrefix, prefix
	}
	if !useCache {
		return prefixLines(a.RawRender(width), prefix)
	}
	// Every cached path releases the content: a highlighted render refills
	// it around the cache.
	defer a.releaseFinishedContent()
	if cached, ok := a.getCachedPrefixedRender(width, key); ok {
		return cached
	}
	// A focus flip changes nothing but the prefix, and the content section
	// is dropped once prefixed, so swap the prefix on every line rather
	// than re-rendering the markdown.
	if cached, ok := a.getCachedPrefixedRender(width, a.prefixCacheKeyFor(cappedWidth, !a.focused)); ok {
		if rest, ok := strings.CutPrefix(cached, oldPrefix); ok {
			out := prefix + strings.ReplaceAll(rest, "\n"+oldPrefix, "\n"+prefix)
			a.setCachedPrefixedRender(out, width, key)
			return out
		}
	}
	out := prefixLines(a.RawRender(width), prefix)
	a.setCachedPrefixedRender(out, width, key)
	return out
}

// releaseFinishedContent drops the content section and the link index's
// copy of the unprefixed output once the message is finished: the prefixed
// render already holds the content, which no longer changes.
func (a *AssistantMessageItem) releaseFinishedContent() {
	if a.message.IsFinished() {
		a.contentSec.reset()
		a.links.source = ""
	}
}

// prefixCacheKey builds the F3 prefixed-render cache key. We pack the
// focus bit into bit 0 and a fingerprint of the section caches into
// the upper bits, so any change to a sub-section's source text or
// extras forces the prefix cache to miss without needing an explicit
// drop. cappedWidth is included so a cached prefix never survives a
// section-cache miss caused by a width change. The finish reason is
// folded in too because it controls the composition of
// renderMessageContent (e.g. appending the constant "Canceled"
// string) — that decision lives outside any section's own hash.
func (a *AssistantMessageItem) prefixCacheKey(cappedWidth int) uint64 {
	return a.prefixCacheKeyFor(cappedWidth, a.focused)
}

// prefixCacheKeyFor is prefixCacheKey as it would be with the given focus.
func (a *AssistantMessageItem) prefixCacheKeyFor(cappedWidth int, focused bool) uint64 {
	thinkSrc, thinkExtra := a.thinkingKey()
	contentSrc, contentExtra := a.contentKey()
	errSrc, errExtra := a.errorKey()
	h := fnv.New64a()
	var buf [8]byte
	writeU64 := func(v uint64) {
		for i := range 8 {
			buf[i] = byte(v >> (8 * i))
		}
		_, _ = h.Write(buf[:])
	}
	writeU64(uint64(cappedWidth))
	writeU64(thinkSrc)
	writeU64(thinkExtra)
	writeU64(contentSrc)
	writeU64(contentExtra)
	writeU64(errSrc)
	writeU64(errExtra)
	writeU64(a.compositionKey())
	fingerprint := h.Sum64()
	var focusBit uint64
	if focused {
		focusBit = 1
	}
	return (fingerprint &^ 1) | focusBit
}

// compositionKey hashes the inputs to renderMessageContent's structural
// decisions (which sections to include, whether to append the
// constant "Canceled" footer) so that flipping IsFinished or the
// finish reason invalidates the prefix cache even when no section's
// own source text changed.
func (a *AssistantMessageItem) compositionKey() uint64 {
	var finishedFlag, thinkingHidden byte
	var reason string
	if a.message.IsFinished() {
		finishedFlag = 1
		reason = string(a.message.FinishReason())
	}
	if a.thinkingHidden {
		thinkingHidden = 1
	}
	// Length-prefixed framing keeps the flags and the reason string
	// from blending into one another.
	return fnvFields([]byte{finishedFlag, thinkingHidden}, []byte(reason))
}

// renderMessageContent renders the message content including thinking, main
// content, and finish reason. Each section is served from its own cache;
// only the section whose source text or extras changed since the last
// render is recomputed.
func (a *AssistantMessageItem) renderMessageContent(width int) (string, int) {
	var messageParts []string
	thinking := strings.TrimSpace(a.thinking())
	content := strings.TrimSpace(a.answer())

	if thinking != "" && !a.thinkingHidden {
		messageParts = append(messageParts, a.cachedThinking(width))
	} else {
		a.thinkingBoxHeight = 0
	}

	if content != "" {
		if len(messageParts) > 0 {
			messageParts = append(messageParts, "")
		}
		messageParts = append(messageParts, a.cachedContent(width))
	}

	if a.message.IsFinished() {
		var banner string
		switch {
		case !a.hasBanner():
		case a.message.FinishReason() == message.FinishReasonCanceled:
			banner = a.sty.Messages.AssistantCanceled.Render("Canceled")
		default:
			// ERROR, REFUSED and TRUNCATED all render through the same
			// banner section: a tag, a one-line title, and the details
			// the finish part carries (or the TUI's defaults).
			banner = a.cachedError(width)
		}
		if banner != "" {
			// Set the banner off from the text above it, or it reads as
			// the end of the sentence the model was in the middle of.
			if len(messageParts) > 0 {
				messageParts = append(messageParts, "")
			}
			messageParts = append(messageParts, banner)
		}
	}

	out := strings.Join(messageParts, "\n")
	// Index hyperlink spans for click-to-open. Reparsing the joined
	// output (rather than tracking spans through each section cache)
	// keeps the index consistent with what is actually on screen
	// regardless of which section caches hit.
	a.links.index(out)
	return out, lipgloss.Height(out)
}

// hasBanner reports whether the finished message closes with a banner:
// canceled, error, refusal, or truncation.
func (a *AssistantMessageItem) hasBanner() bool {
	if !a.message.IsFinished() {
		return false
	}
	if a.message.FinishReason() == message.FinishReasonCanceled {
		// Tool calls render below this item, and cancelling a turn
		// closes each unfinished one out with its own interrupted
		// result. Saying it here too would put "Canceled" above the
		// tools it is describing.
		return len(a.message.ToolCalls()) == 0
	}
	return a.message.IsErrorLike() || a.message.IsTruncated()
}

// HasThinking reports whether the message carries thinking.
func (a *AssistantMessageItem) HasThinking() bool {
	return strings.TrimSpace(a.message.ReasoningContent().Thinking) != ""
}

// HasBody reports whether the message shows anything besides its
// thinking: text, a spinner, or a closing banner.
func (a *AssistantMessageItem) HasBody() bool {
	return strings.TrimSpace(a.message.Content().Text) != "" || a.isSpinning() || a.hasBanner()
}

// RenderThinking renders only the thinking section, as Render shows it.
func (a *AssistantMessageItem) RenderThinking(width int) string {
	if !a.HasThinking() {
		return ""
	}
	out := a.cachedThinking(cappedMessageWidth(width))
	if a.thinkingHidden {
		// The message itself shows no thinking box to click.
		a.thinkingBoxHeight = 0
	}
	return prefixLines(out, a.sty.Messages.AssistantBlurred.Render())
}

// SetThinkingHidden leaves the thinking section out of the render, or puts
// it back.
func (a *AssistantMessageItem) SetThinkingHidden(hidden bool) {
	if a.thinkingHidden == hidden {
		return
	}
	a.thinkingHidden = hidden
	if hidden {
		// There is no thinking box left to click.
		a.thinkingBoxHeight = 0
	}
	a.Bump()
}

// thinkingKey returns the (srcHash, extra) cache key components for the
// thinking section. extra folds in everything other than the raw
// thinking text that affects the rendered output: the view mode
// (collapsed / tail-window / full) and the footer state (which
// depends on HasReasoningAwaitingAnswer, ToolCalls, and ThinkingDuration).
//
// The source hash is computed incrementally: during streaming the
// thinking text only grows by appending, so we continue the FNV-64a
// hash from the saved state rather than re-hashing the entire
// accumulated text. See CHARM-1785.
func (a *AssistantMessageItem) thinkingKey() (uint64, uint64) {
	thinking := a.thinking()
	var srcHash uint64
	if a.thinkingText.rewritten() {
		// Plugins can change any of it from one time to the next.
		srcHash = fnv64(thinking)
	} else {
		srcHash = a.thinkingHashIncremental(thinking)
	}

	showFooter := !a.message.HasReasoningAwaitingAnswer() || len(a.message.ToolCalls()) > 0
	var durationStr string
	if showFooter {
		duration := a.message.ThinkingDuration()
		if duration.String() != "0s" {
			durationStr = duration.String()
		}
	}
	var footer byte
	if showFooter {
		footer = 1
	}
	// Length-prefixed framing avoids any delimiter collision between
	// the flag bytes and the duration string. The view mode is folded
	// in so that toggling collapsed ↔ tail-window ↔ full invalidates
	// only the thinking section, not content/error.
	extra := fnvFields([]byte{byte(a.thinkingViewMode), footer}, []byte(durationStr))
	return srcHash, extra
}

// thinkingHashIncremental returns the FNV-64a hash of thinking,
// continuing from the saved state when thinking is a prefix-extension
// of the previously hashed text. Falls back to a full re-hash when
// the text shrinks or diverges (e.g. user retried the turn).
func (a *AssistantMessageItem) thinkingHashIncremental(thinking string) uint64 {
	// Detect divergence: if the saved sample no longer matches the
	// start of the current text, the content was rewritten (retry)
	// and we must re-hash from scratch.
	sampleLen := min(len(thinking), 64)
	if a.thinkingHashLen > 0 && len(thinking) >= a.thinkingHashLen &&
		thinking[:sampleLen] == a.thinkingHashSample {
		// Fast path: continue hashing from saved state.
		h := a.thinkingHash
		for i := a.thinkingHashLen; i < len(thinking); i++ {
			h ^= uint64(thinking[i])
			h *= 1099511628211
		}
		a.thinkingHash = h
		a.thinkingHashLen = len(thinking)
		return h
	}
	// Full re-hash (first call, or text diverged/shrank).
	h := fnv64(thinking)
	a.thinkingHash = h
	a.thinkingHashLen = len(thinking)
	a.thinkingHashSample = thinking[:sampleLen]
	return h
}

// contentKey returns the (srcHash, extra) cache key components for the
// main content section. extra folds in the streaming-plan state so a
// message flips between the plain, open-card, and closed-card renders
// as the plan run progresses.
func (a *AssistantMessageItem) contentKey() (uint64, uint64) {
	var extra byte
	if a.planStreaming() {
		extra = 1
	}
	if a.message.IsSummaryMessage && !a.message.IsFinished() {
		extra |= 2
	}
	if a.message.IsSummaryMessage && a.message.IsErrorLike() {
		// A compaction that fails flips from card to plain text without the
		// text itself changing, so without this bit the cached card would
		// outlive the failure and keep vouching for a summary that never
		// landed.
		extra |= 4
	}
	if a.answerText.rewritten() {
		// The markers of a plan decide about its card, and plugins don't
		// get to see them.
		text := a.message.Content().Text
		if plan.StartMarkerPresent(text) {
			extra |= 8
		}
		if plan.ReadyMarkerPresent(text) {
			extra |= 16
		}
	}
	return a.contentHashOf(a.answer()), uint64(extra)
}

// contentHashOf returns the FNV-64a hash of text, reusing the last result
// when text is the string that was hashed last.
func (a *AssistantMessageItem) contentHashOf(text string) uint64 {
	if !a.contentHashValid || text != a.contentHashText {
		a.contentHash = fnv64(text)
		a.contentHashText = text
		a.contentHashValid = true
	}
	return a.contentHash
}

// SetPlanAgent flags this item as plan-agent output (or clears the
// flag). The flag scopes plan-card rendering to plan mode; the plan
// start marker decides which message is the plan.
func (a *AssistantMessageItem) SetPlanAgent(plan bool) {
	if a.planAgent == plan {
		return
	}
	a.planAgent = plan
	a.Bump()
}

// planStreaming reports whether the plan is still streaming into
// this message: the item belongs to the plan agent and the message
// has not finished. The bottom border is withheld until the
// plan-ready marker lands.
func (a *AssistantMessageItem) planStreaming() bool {
	return a.planAgent && !a.message.IsFinished()
}

// errorKey returns the (srcHash, extra) cache key components for the
// error / refusal / truncation section. Returns (0, 0) when no banner
// finish is present so the cache stays a no-op for normal messages.
func (a *AssistantMessageItem) errorKey() (uint64, uint64) {
	if !a.message.IsFinished() || (!a.message.IsErrorLike() && !a.message.IsTruncated()) {
		return 0, 0
	}
	finishPart := a.message.FinishPart()
	if finishPart == nil {
		return 0, 0
	}
	// Length-prefixed framing prevents Message+Details collisions
	// between distinct (Message, Details) tuples that would
	// otherwise concatenate to the same byte sequence. Fold the
	// reason in so ERROR vs REFUSED banners never share a cache slot.
	return fnvFields([]byte(finishPart.Reason), []byte(finishPart.Message), []byte(finishPart.Details)), 0
}

// cachedThinking returns the rendered thinking section, computing and
// caching it on miss. The thinking-box height (used for click target
// detection) is preserved across hits via assistantSection.aux so the
// cached path never desyncs click detection.
func (a *AssistantMessageItem) cachedThinking(width int) string {
	if a.thinkingSettled() && a.streamingThinking.fence.text != "" {
		// As in cachedContent, replace the chunked highlighting.
		a.streamingThinking.Reset()
		a.thinkingSec = assistantSection{}
	}
	srcHash, extra := a.thinkingKey()
	if a.thinkingSec.hit(width, srcHash, extra) {
		a.thinkingBoxHeight = a.thinkingSec.aux
	} else {
		out := a.renderThinking(a.thinking(), width)
		a.thinkingSec.store(width, srcHash, extra, out, a.thinkingBoxHeight)
	}
	if a.thinkingSettled() {
		// The thinking can no longer change, so every later miss is a
		// width, view-mode or theme change, and each of those renders
		// in full anyway. Drop the streaming cache: it holds a full
		// render of the whole trace, which the collapsed box never
		// shows.
		a.streamingThinking.Reset()
	}
	return a.thinkingSec.out
}

// thinkingSettled reports whether the thinking section's cache key can
// no longer change on its own: the message is finished and the thinking
// duration is fixed rather than measured against the current time.
func (a *AssistantMessageItem) thinkingSettled() bool {
	if !a.message.IsFinished() {
		return false
	}
	rc := a.message.ReasoningContent()
	return rc.StartedAt == 0 || rc.FinishedAt != 0
}

// cachedContent returns the rendered content section.
func (a *AssistantMessageItem) cachedContent(width int) string {
	if a.message.IsFinished() && a.streamingContent.fence.text != "" {
		// The message ended inside a code block, so nothing else will
		// replace the block's chunked highlighting.
		a.streamingContent.Reset()
		a.contentSec = assistantSection{}
	}
	srcHash, extra := a.contentKey()
	if !a.contentSec.hit(width, srcHash, extra) {
		a.contentSec.store(width, srcHash, extra, a.renderContent(width), 0)
	}
	if a.message.IsFinished() {
		// A finished message's content no longer changes, so later
		// misses render in full anyway. Drop the streaming caches and
		// the stable-prefix render they hold.
		a.streamingContent.Reset()
		a.streamingPlan.Reset()
	}
	return a.contentSec.out
}

// renderContent renders the content section without consulting its cache.
func (a *AssistantMessageItem) renderContent(width int) string {
	text := a.message.Content().Text
	shown := plan.StripMarkers(a.answer())
	// In plan mode the agent ends its final plan with a sentinel marker.
	// Hide the end plan marker and wrap the message in a background "card" so
	// the plan stands out from regular assistant replies. Mirrors the
	// ThinkingBox treatment.
	switch {
	case a.hasCheckpoint():
		return a.renderCompactionCard(width)
	case plan.ReadyMarkerPresent(text):
		return a.renderPlanCard(shown, width)
	case a.planStreaming() && plan.StartMarkerPresent(text):
		// While the plan streams, draw the card as an open box: top
		// and side borders only. The bottom border closes once the
		// plan-ready marker arrives. The plan-start marker gates the
		// card so intermediate exploratory replies in plan mode never
		// grow a border.
		return a.renderPlanCardStreaming(shown, width)
	default:
		return a.renderMarkdown(shown, width)
	}
}

// renderPlanCard renders the final plan message as a full-width bordered
// card. The markdown is rendered at the card's inner width (accounting for
// PlanBox's horizontal frame) with the PlanMarkdown style; PlanBox then
// draws the border and padding and pads each line out to full width. The
// plan is final by the time the marker appears, so this bypasses the
// streaming-markdown cache and renders directly, like renderThinking.
func (a *AssistantMessageItem) renderPlanCard(text string, width int) string {
	box, innerWidth := boxLayout(a.sty.Messages.PlanBox, width)
	renderer := common.PlanMarkdownRenderer(a.sty, innerWidth)
	mu := common.LockMarkdownRenderer(renderer)
	mu.Lock()
	rendered, err := renderer.Render(text)
	mu.Unlock()
	if err != nil {
		rendered = text
	}
	return renderPlanBox(box, rendered, width, true)
}

// renderPlanCardStreaming renders the plan while it is still streaming
// as an open card: top and side borders only, no bottom border. It
// routes through the stable-prefix streaming cache so each streaming
// flush only re-renders the trailing partial of the plan document.
func (a *AssistantMessageItem) renderPlanCardStreaming(text string, width int) string {
	box, innerWidth := boxLayout(a.sty.Messages.PlanBox, width)
	renderer := common.PlanMarkdownRenderer(a.sty, innerWidth)
	rendered := a.streamingPlan.Render(text, innerWidth, renderer)
	return renderPlanBox(box, rendered, width, false)
}

// renderPlanBox applies the card layout: an un-filled bordered box whose
// padding lets the terminal background show through. Only intentional
// backgrounds (the inline-code chip, the H1 badge) keep a color of their
// own; everything else renders on the terminal background. With closed
// false the bottom border is withheld, leaving the card open while the
// plan streams.
func renderPlanBox(style lipgloss.Style, content string, width int, closed bool) string {
	style, innerWidth := boxLayout(style, width)
	if !closed {
		style = style.BorderBottom(false)
	}
	lines := strings.Split(strings.TrimSpace(content), "\n")
	needsCellLayout := false
	for i, line := range lines {
		graphemeWidth := ansi.StringWidth(line)
		needsCellLayout = needsCellLayout || graphemeWidth != ansi.WcWidth.StringWidth(line)
		if graphemeWidth > innerWidth {
			// Keep the existing clipping of intentionally overlong lines.
			lines[i] = ansi.WcWidth.Truncate(line, innerWidth, "")
		}
	}
	content = strings.Join(lines, "\n")
	if !needsCellLayout {
		// In lipgloss v2 Width is the total box width: border and padding live
		// inside it, so the content area ends up Width minus the frame. Glamour
		// already wrapped at innerWidth (width minus the frame), so size the box
		// to the full width or every line gets re-wrapped narrower.
		return style.Width(max(1, width)).Render(content)
	}

	// Lay the text out in cells with the UI's widths, re-wrap the lines that
	// no longer fit, and splice the rows into an empty frame so lipgloss
	// never measures them by grapheme width.
	canvasWidth := 1
	for _, line := range lines {
		canvasWidth = max(canvasWidth, ansi.WcWidth.StringWidth(line))
	}
	canvas := uv.NewScreenBuffer(canvasWidth, len(lines))
	uv.NewStyledString(content).Draw(canvas, canvas.Bounds())
	var rows []uv.Line
	for _, line := range canvas.Lines {
		rows = append(rows, wrapPlanLine(line, innerWidth)...)
	}
	frame := style.Width(max(1, width)).Render(strings.Repeat("\n", len(rows)-1))
	frameLines := strings.Split(frame, "\n")
	frameWidth := lipgloss.Width(frame)
	left := style.GetBorderLeftSize() + style.GetPaddingLeft()
	top := style.GetBorderTopSize() + style.GetPaddingTop()
	for i, row := range rows {
		rowWidth := 0
		for j := range row {
			rowWidth += row[j].Width
			if row[j].Width > 0 && row[j].Style.Fg == nil {
				row[j].Style.Fg = style.GetForeground()
			}
		}
		frameRow := frameLines[top+i]
		frameLines[top+i] = ansi.Cut(frameRow, 0, left) + row.Render() +
			strings.Repeat(" ", innerWidth-rowWidth) +
			ansi.Cut(frameRow, left+innerWidth, frameWidth)
	}
	return strings.Join(frameLines, "\n")
}

// wrapPlanLine fits a line of cells to width the way glamour wraps: it
// breaks at the last space that fits, and starts each added row with the
// line's indent (leading spaces and blockquote bars), so list items and
// quotes stay aligned. Padding past the edge is dropped, and so is a
// cluster too wide for any row, without losing the text after it.
func wrapPlanLine(line uv.Line, width int) []uv.Line {
	lineWidth := 0
	for _, c := range line {
		lineWidth += c.Width
	}
	for lineWidth > width && len(line) > 0 && line[len(line)-1].Content == " " {
		line = line[:len(line)-1]
		lineWidth--
	}
	if lineWidth <= width {
		return []uv.Line{line}
	}

	indent := 0
	for indent < len(line) && (line[indent].Content == " " || line[indent].Content == "│") {
		indent++
	}
	var rows []uv.Line
	row := append(uv.Line(nil), line[:indent]...)
	rowWidth := indent
	// The last space in the row, and the row's width up to it.
	space, spaceWidth := -1, 0
	for _, c := range line[indent:] {
		if c.Width > width-indent {
			continue
		}
		for rowWidth+c.Width > width {
			next := append(uv.Line(nil), line[:indent]...)
			nextWidth := indent
			if space >= 0 {
				next = append(next, row[space+1:]...)
				nextWidth += rowWidth - spaceWidth - 1
				row = row[:space]
			}
			rows = append(rows, row)
			row, rowWidth, space = next, nextWidth, -1
		}
		if c.Content == " " {
			space, spaceWidth = len(row), rowWidth
		}
		row = append(row, c)
		rowWidth += c.Width
	}
	return append(rows, row)
}

// boxLayout returns a style and content width whose combined horizontal
// frame fits within the available message width.
func boxLayout(style lipgloss.Style, width int) (lipgloss.Style, int) {
	width = max(1, width)
	frameWidth := style.GetHorizontalFrameSize()
	if frameWidth >= width {
		style = style.PaddingLeft(0).PaddingRight(0)
		frameWidth = style.GetHorizontalFrameSize()
	}
	return style, max(1, width-frameWidth)
}

// cachedError returns the rendered error section.
func (a *AssistantMessageItem) cachedError(width int) string {
	srcHash, extra := a.errorKey()
	if a.errorSec.hit(width, srcHash, extra) {
		return a.errorSec.out
	}
	out := a.renderError(width)
	a.errorSec.store(width, srcHash, extra, out, 0)
	return out
}

// renderThinking renders the thinking/reasoning content with footer.
//
// Slicing happens AFTER glamour rendering so fenced code blocks, list
// continuations, and tables are not split mid-block — the same
// boundary problem §4.4 of the design note flags. The bordered
// ThinkingBox style is applied on top of the (already-windowed)
// lines so the visual box matches what the user sees today.
func (a *AssistantMessageItem) renderThinking(thinking string, width int) string {
	renderer := common.QuietMarkdownRenderer(a.sty, width)
	rendered := a.streamingThinking.Render(thinking, width, renderer)
	rendered = strings.TrimSpace(rendered)
	// The renderer already knows this count from its cached prefix, so
	// take it rather than rescanning a document that only grows.
	renderedLines := a.streamingThinking.LastLines()

	// Count lines and, for the windowed view modes, slice the tail
	// WITHOUT splitting the entire rendered document. Splitting a
	// 1200-line render just to keep the last 10 lines is O(n) per
	// tick; tailLines finds the cut point with a bounded backward
	// scan. See CHARM-1785.
	var lines []string
	var totalLines int
	switch a.thinkingViewMode {
	case thinkingCollapsed:
		totalLines = renderedLines
		// Avoid hiding a single line; showing it beats the hint.
		if totalLines > maxCollapsedThinkingHeight+1 {
			tail, hidden := tailLines(rendered, maxCollapsedThinkingHeight, totalLines)
			hint := a.sty.Messages.ThinkingTruncationHint.Render(
				fmt.Sprintf(assistantMessageTruncateFormat, hidden),
			)
			lines = append([]string{hint, ""}, strings.Split(tail, "\n")...)
		} else {
			lines = strings.Split(rendered, "\n")
		}
	case thinkingTailWindow:
		totalLines = renderedLines
		if totalLines > maxExpandedThinkingTailLines+1 {
			tail, hidden := tailLines(rendered, maxExpandedThinkingTailLines, totalLines)
			hint := a.sty.Messages.ThinkingTruncationHint.Render(
				fmt.Sprintf(assistantMessageTailWindowFormat, hidden),
			)
			lines = append([]string{hint, ""}, strings.Split(tail, "\n")...)
		} else {
			lines = strings.Split(rendered, "\n")
		}
	default:
		lines = strings.Split(rendered, "\n")
	}

	thinkingStyle := a.sty.Messages.ThinkingBox.Width(width)
	result := thinkingStyle.Render(strings.Join(lines, "\n"))
	a.thinkingBoxHeight = lipgloss.Height(result)

	var footer string
	// if thinking is done add the thought for footer
	if !a.message.HasReasoningAwaitingAnswer() || len(a.message.ToolCalls()) > 0 {
		duration := a.message.ThinkingDuration()
		if duration.String() != "0s" {
			footer = a.sty.Messages.ThinkingFooterTitle.Render("Thought for ") +
				a.sty.Messages.ThinkingFooterDuration.Render(duration.String())
		}
	}

	if footer != "" {
		result += "\n\n" + footer
	}

	return result
}

// hasCheckpoint reports whether this message should present itself as a session
// checkpoint.
//
// A summarization that fails partway leaves a half-written summary in the
// transcript with no footer and no cut pointing at it. Framing that as a
// "Session Summary" would claim the conversation above it had been replaced,
// when nothing of the sort happened, so it renders as ordinary text under its
// error banner instead, where the failure is at least legible.
func (a *AssistantMessageItem) hasCheckpoint() bool {
	return a.message.IsSummaryMessage && !a.message.IsErrorLike()
}

// renderCompactionCard sets a checkpoint off from the conversation with a
// scissors line, a nod to git's "cut here" marker. Without it a summary is plain
// assistant text in the middle of a conversation, and the natural reading is
// that the agent said it about the last message rather than that it replaced
// everything above.
func (a *AssistantMessageItem) renderCompactionCard(width int) string {
	width = max(1, width)
	text := a.message.Content().Text
	streaming := !a.message.IsFinished()

	title := "Session Summary"
	if streaming {
		// The footer lands last, so there is nothing to report about what was
		// replaced until the checkpoint is finished.
		title = "Summarizing\u2026"
	}
	parts := []string{
		a.sty.Messages.CompactionScissors.Render(scissorsLine(width)),
		"",
		a.sty.Messages.CompactionHeader.Render(title),
	}
	if body := strings.TrimSpace(compaction.Body(text)); body != "" {
		parts = append(parts, "")
		if streaming {
			renderer := common.MarkdownRenderer(a.sty, width)
			parts = append(parts, a.streamingSummary.Render(body, width, renderer))
		} else {
			parts = append(parts, a.renderMarkdownAt(body, width))
		}
	}
	if note := a.compactionNote(text, streaming, width); len(note) > 0 {
		parts = append(parts, "")
		parts = append(parts, note...)
	}

	lines := strings.Split(strings.Join(parts, "\n"), "\n")
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, width, "")
	}
	return strings.Join(lines, "\n")
}

// scissorsLine is a dashed rule with git's ">8" scissors in the middle.
func scissorsLine(width int) string {
	const scissors = " >8 "
	dashes := max(0, width-len(scissors))
	return strings.Repeat("-", dashes/2) + scissors + strings.Repeat("-", dashes-dashes/2)
}

// compactionNote answers the question a summary in the middle of a session
// provokes: how much of the conversation did this replace, and is anything of
// it still around?
func (a *AssistantMessageItem) compactionNote(text string, streaming bool, width int) []string {
	if streaming {
		return nil
	}
	info, ok := compaction.ParseInfo(text)
	if !ok {
		return nil
	}
	// One fact per line: the note is the first thing a reader looks for, and a
	// single long sentence gets truncated at ordinary terminal widths. Each
	// line is also conditional, because a footer that was reworded, cut short,
	// or written by a build that counted differently yields partial data - and
	// "Replaced 0 earlier messages" is a false statement about the session
	// where saying nothing is merely quiet.
	var lines []string
	if info.ReplacedMessages > 0 {
		lines = append(lines, fmt.Sprintf(
			"Replaced %d earlier messages \u2022 ~%s tokens",
			info.ReplacedMessages, formatTokenCount(info.ReplacedTokens)))
	}
	if info.KeptMessages > 0 {
		lines = append(lines, fmt.Sprintf(
			"Kept the %d most recent verbatim \u2022 ~%s tokens",
			info.KeptMessages, formatTokenCount(info.KeptTokens)))
	}
	if info.Observed > 0 {
		lines = append(lines, fmt.Sprintf(
			"Keeps %d recorded memories verbatim across compactions",
			info.Observed))
	}
	if info.TranscriptPath != "" {
		lines = append(lines, "Full transcript: "+home.Short(info.TranscriptPath))
	}
	// Wrapped rather than cut, so the whole transcript path stays there to
	// open, breaking at the separators of either kind of path.
	for i, line := range lines {
		lines[i] = a.sty.Messages.CompactionNote.Render(ansi.Wrap(line, width, `/\`))
	}
	return strings.Split(strings.Join(lines, "\n"), "\n")
}

// renderMarkdownAt renders finished markdown at an explicit width, for text
// that lives inside a box rather than directly in the message column.
func (a *AssistantMessageItem) renderMarkdownAt(content string, width int) string {
	renderer := common.MarkdownRenderer(a.sty, width)
	mu := common.LockMarkdownRenderer(renderer)
	mu.Lock()
	rendered, err := renderer.Render(content)
	mu.Unlock()
	if err != nil {
		return content
	}
	return strings.TrimSpace(rendered)
}

// renderMarkdown renders content as markdown. F8 routes the call
// through streamingContent, which caches the glamour render of a
// "stable prefix" so each streaming flush only re-renders the
// trailing partial. The streaming cache invalidates itself on
// width change and on any content that is not a prefix-extension
// of the previously rendered content (e.g. user retried the
// turn), and falls back to a full render whenever boundary
// detection has the slightest doubt — see
// findSafeMarkdownBoundary.
func (a *AssistantMessageItem) renderMarkdown(content string, width int) string {
	renderer := common.MarkdownRenderer(a.sty, width)
	return a.streamingContent.Render(content, width, renderer)
}

func (a *AssistantMessageItem) renderSpinning() string {
	var label string
	switch {
	case a.message.IsSummaryMessage:
		label = "Summarizing"
	case a.message.IsStreamingReasoning():
		label = "Thinking"
	}
	if a.anim.Label() != label {
		a.anim.SetLabel(label)
	}
	return a.anim.Render()
}

// renderError renders an error, provider-refusal, or truncation banner.
func (a *AssistantMessageItem) renderError(width int) string {
	finishPart := a.message.FinishPart()
	tagLabel := "ERROR"
	titleText := finishPart.Message
	detailsText := finishPart.Details
	switch finishPart.Reason {
	case message.FinishReasonContentFilter:
		tagLabel = refusalTagLabel
		titleText = cmp.Or(titleText, refusalTitle)
		detailsText = cmp.Or(detailsText, refusalDetails)
	case message.FinishReasonMaxTokens:
		tagLabel = truncatedTagLabel
		titleText = cmp.Or(titleText, truncatedTitle)
		detailsText = cmp.Or(detailsText, truncatedDetails)
	}
	errTag := a.sty.Messages.ErrorTag.Render(tagLabel)
	truncated := ansi.Truncate(titleText, width-2-lipgloss.Width(errTag), "...")
	title := fmt.Sprintf("%s %s", errTag, a.sty.Messages.ErrorTitle.Render(truncated))
	if detailsText == "" {
		return title
	}
	details := a.sty.Messages.ErrorDetails.Width(width - 2).Render(detailsText)
	return fmt.Sprintf("%s\n\n%s", title, details)
}

// isSpinning returns true while the message is unfinished and has shown
// neither answer text nor tool calls.
func (a *AssistantMessageItem) isSpinning() bool {
	hasContent := strings.TrimSpace(a.answer()) != ""
	return !a.message.IsFinished() && !hasContent && len(a.message.ToolCalls()) == 0
}

// SetMessage is used to update the underlying message. Only the
// sub-section caches whose source text or extras changed are
// invalidated; the others survive and serve cache hits on the next
// RawRender.
func (a *AssistantMessageItem) SetMessage(msg *message.Message) {
	a.message = msg
	// Bump the F6 version even if the underlying *message.Message
	// pointer is identical: callers may have mutated the message in
	// place (delta append) and we cannot tell from here. The
	// per-section caches dedupe identical content via FNV-64 hashes,
	// so a redundant bump only costs one list-cache repopulation.
	a.Bump()
	// The prefix cache is keyed by a fingerprint that includes every
	// section's source hash, so an unchanged section keeps its prefix
	// cache valid while a changed section forces a miss naturally.
	// Section caches themselves are content-keyed, so they do not
	// need an explicit drop here either. If the message started
	// spinning the UI's animation clock picks it up on the next
	// update.
}

// clearCache drops every cached render for this item, including the
// per-section caches. Shadows the embedded cachedMessageItem.clearCache
// so ClearItemCache (style change) wipes the section caches too.
// F8: also drop the streaming-markdown stable-prefix cache because
// the cached glamour render embeds the OLD style's ANSI sequences
// and is no longer visually consistent with the new style.
func (a *AssistantMessageItem) clearCache() {
	a.cachedMessageItem.clearCache()
	a.thinkingSec.reset()
	a.contentSec.reset()
	a.errorSec.reset()
	a.streamingContent.Reset()
	a.streamingThinking.Reset()
	a.streamingPlan.Reset()
	a.streamingSummary.Reset()
	a.thinkingHash = 0
	a.thinkingHashLen = 0
	a.thinkingHashSample = ""
	a.contentHash = 0
	a.contentHashText = ""
	a.contentHashValid = false
}

// ToggleExpanded advances the F5 thinking view-mode cycle and returns
// whether the item is now in any expanded state (tail-window or full).
// The cycle is collapsed → tail-window → full → collapsed, with the
// tail-window step skipped when the rendered thinking fits within
// maxExpandedThinkingTailLines so short blocks remain a two-click
// toggle. Both the thinking section cache and the F3 prefix cache
// fold thinkingViewMode into their keys, so no explicit invalidation
// is required here.
//
// When the message carries no thinking text the toggle is a no-op:
// there is nothing to expand, and mutating the view mode would
// thrash the thinking-section cache key for no visible benefit.
func (a *AssistantMessageItem) ToggleExpanded() bool {
	if strings.TrimSpace(a.thinking()) == "" {
		return a.thinkingViewMode != thinkingCollapsed
	}
	switch a.thinkingViewMode {
	case thinkingCollapsed:
		if a.tailWindowWouldTruncate() {
			a.thinkingViewMode = thinkingTailWindow
		} else {
			a.thinkingViewMode = thinkingFullExpanded
		}
	case thinkingTailWindow:
		a.thinkingViewMode = thinkingFullExpanded
	case thinkingFullExpanded:
		a.thinkingViewMode = thinkingCollapsed
	}
	// View-mode changes alter the windowing slice applied after
	// glamour render. The streaming prefix cache may have been
	// seeded under a different slice regime, and glued renders are
	// not byte-identical to monolithic ones. Drop the prefix cache
	// so the next render is clean.
	a.streamingThinking.Reset()
	a.Bump()
	return a.thinkingViewMode != thinkingCollapsed
}

// tailWindowWouldTruncate reports whether the current thinking text
// is long enough that the tail-window step is worth inserting into
// the toggle cycle. We use a cheap source-text logical-line count
// as the heuristic rather than peeking into the cache: the cache
// may be populated in collapsed state (where its height is bounded
// by maxCollapsedThinkingHeight and tells us nothing about the
// underlying length), and re-running glamour just to count lines
// would defeat the cache. The heuristic can over-trigger (a source
// with many short lines may wrap to fewer than N lines), in which
// case the tail-window render is visually identical to full and
// the cycle costs the user one extra toggle — preferred over the
// alternative of failing to show the affordance on a genuinely
// long block.
//
// Logical line count is `1 + newlineCount` (a string with no
// newlines is one line). Comparing newline count alone introduced
// an off-by-one that let a source whose post-newline-split length
// equalled the cap skip the tail-window step.
func (a *AssistantMessageItem) tailWindowWouldTruncate() bool {
	lineCount := 1 + strings.Count(a.thinking(), "\n")
	return lineCount > maxExpandedThinkingTailLines
}

// HandleMouseClick implements MouseClickable. It signals (via a true return)
// that the click lies on the thinking box so the caller can invoke
// [AssistantMessageItem.ToggleExpanded] through the generic [Expandable]
// path. Toggling here directly would double-toggle because the caller always
// runs the generic path after a handled click.
func (a *AssistantMessageItem) HandleMouseClick(btn ansi.MouseButton, x, y int) bool {
	handled, _ := a.HandleMouseClickCmd(btn, x, y)
	return handled
}

// HandleMouseClickCmd implements [list.MouseClickCommandable]. A plain
// click on a hyperlink span opens the URL in the browser; producing a
// command suppresses the generic expansion toggle. A click on the
// thinking box falls through to the expansion path as before.
func (a *AssistantMessageItem) HandleMouseClickCmd(btn ansi.MouseButton, x, y int) (bool, tea.Cmd) {
	if btn != ansi.MouseLeft {
		return false, nil
	}
	if url := spanAt(a.links.spans, y, x-MessageLeftPaddingTotal); url != "" {
		return true, openURL(url)
	}
	// Only the thinking box is clickable; other regions of the assistant
	// message should not trigger expansion.
	return a.thinkingBoxHeight > 0 && y < a.thinkingBoxHeight, nil
}

// Spot implements [Pointable].
func (a *AssistantMessageItem) Spot(x, y int) (int, int, bool) { return a.links.spot(x, y) }

// HandleKeyEvent implements KeyEventHandler.
func (a *AssistantMessageItem) HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd) {
	if k := key.String(); k == "c" || k == "y" {
		text := a.message.Content().Text
		return true, common.CopyToClipboard(text, "Message copied to clipboard")
	}
	return false, nil
}

// formatTokenCount shortens a token count the way the context meter does, so a
// checkpoint's note and the status bar never disagree about the same number.
func formatTokenCount(tokens int64) string {
	switch {
	case tokens >= 1_000_000:
		return strings.Replace(fmt.Sprintf("%.1fM", float64(tokens)/1_000_000), ".0M", "M", 1)
	case tokens >= 1_000:
		return strings.Replace(fmt.Sprintf("%.1fK", float64(tokens)/1_000), ".0K", "K", 1)
	default:
		return fmt.Sprintf("%d", tokens)
	}
}

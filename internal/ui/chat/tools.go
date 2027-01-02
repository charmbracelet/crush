package chat

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/tree"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/diff"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/mcpname"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/crush/internal/ui/anim"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/diffview"
	"github.com/charmbracelet/crush/internal/ui/list"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// responseContextHeight limits the number of lines displayed in tool output.
const responseContextHeight = 10

// toolBodyLeftPaddingTotal represents the padding that should be applied to each tool body
const toolBodyLeftPaddingTotal = 2

// collapsedMaxLines returns the number of lines to display when content
// is collapsed. If collapsing would hide only a single line, all lines
// are shown instead.
func collapsedMaxLines(totalLines int) int {
	if totalLines <= responseContextHeight+1 {
		return totalLines
	}
	return responseContextHeight
}

// ToolStatus represents the current state of a tool call.
type ToolStatus int

const (
	ToolStatusAwaitingPermission ToolStatus = iota
	ToolStatusRunning
	ToolStatusSuccess
	ToolStatusError
	ToolStatusCanceled
	// ToolStatusQueued is a call that has not started running, because
	// the calls ahead of it, or the model's reply, are not done. It is
	// derived for rendering; an item's own status stays ToolStatusRunning.
	ToolStatusQueued
)

// ToolMessageItem represents a tool call message in the chat UI.
type ToolMessageItem interface {
	MessageItem

	ToolCall() message.ToolCall
	SetToolCall(tc message.ToolCall)
	SetResult(res *message.ToolResult)
	MessageID() string
	SetMessageID(id string)
	SetStatus(status ToolStatus)
	Status() ToolStatus
}

// Compactable is an interface for tool items that can render in a compacted mode.
// When compact mode is enabled, tools render as a compact single-line header.
type Compactable interface {
	SetCompact(compact bool)
}

// SpinningState contains the state passed to SpinningFunc for custom spinning logic.
type SpinningState struct {
	ToolCall message.ToolCall
	Result   *message.ToolResult
	Status   ToolStatus
}

// IsCanceled returns true if the tool status is canceled.
func (s *SpinningState) IsCanceled() bool {
	return s.Status == ToolStatusCanceled
}

// HasResult returns true if the result is not nil.
func (s *SpinningState) HasResult() bool {
	return s.Result != nil
}

// SpinningFunc is a function type for custom spinning logic.
// Returns true if the tool should show the spinning animation.
type SpinningFunc func(state SpinningState) bool

// DefaultToolRenderContext implements the default [ToolRenderer] interface.
type DefaultToolRenderContext struct{}

// RenderTool implements the [ToolRenderer] interface.
func (d *DefaultToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	return "TODO: Implement Tool Renderer For: " + opts.ToolCall.Name
}

// ToolRenderOpts contains the data needed to render a tool call.
type ToolRenderOpts struct {
	ToolCall        message.ToolCall
	Result          *message.ToolResult
	Anim            *anim.Anim
	ExpandedContent bool
	Compact         bool
	IsSpinning      bool
	Status          ToolStatus
	// Elapsed is how long the call has run, or zero when that is unknown.
	Elapsed time.Duration
	// WorkingDir is the session's working directory, used to shorten
	// displayed paths that live inside it.
	WorkingDir string
	// LiveOutput is output streamed while the tool runs, shown instead of
	// the result until the tool finishes.
	LiveOutput string
}

// IsStreamingInput reports whether the model is still writing the call's
// arguments, so there is no complete input to show yet.
func (o *ToolRenderOpts) IsStreamingInput() bool {
	return !o.ToolCall.Finished && !o.IsCanceled()
}

// IsCanceled returns true if the tool status is canceled.
func (o *ToolRenderOpts) IsCanceled() bool {
	return o.Status == ToolStatusCanceled
}

// HasResult returns true if the result is not nil.
func (o *ToolRenderOpts) HasResult() bool {
	return o.Result != nil
}

// HasEmptyResult returns true if the result is nil or has empty content.
func (o *ToolRenderOpts) HasEmptyResult() bool {
	return o.Result == nil || o.Result.Content == ""
}

// ToolRenderer represents an interface for rendering tool calls.
type ToolRenderer interface {
	RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string
}

// ToolRendererFunc is a function type that implements the [ToolRenderer] interface.
type ToolRendererFunc func(sty *styles.Styles, width int, opts *ToolRenderOpts) string

// RenderTool implements the ToolRenderer interface.
func (f ToolRendererFunc) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	return f(sty, width, opts)
}

// baseToolMessageItem represents a tool call message that can be displayed in the UI.
type baseToolMessageItem struct {
	*list.Versioned
	*highlightableMessageItem
	*cachedMessageItem
	*focusableMessageItem

	toolRenderer ToolRenderer
	toolCall     message.ToolCall
	result       *message.ToolResult
	messageID    string
	status       ToolStatus
	// we use this so we can efficiently cache
	// tools that have a capped width (e.x bash.. and others)
	hasCappedWidth bool
	// isCompact indicates this tool should render in compact mode.
	isCompact bool
	// spinningFunc overrides the default: spin until a result or cancel.
	spinningFunc SpinningFunc
	// liveOutput is output streamed while the tool runs. It is display
	// only and is cleared once the result arrives.
	liveOutput string

	sty *styles.Styles
	// anim is nil until [baseToolMessageItem.spinner] makes it.
	anim            *anim.Anim
	expandedContent bool
	// workingDir is the session's working directory, used to display
	// tool paths inside it as relative paths.
	workingDir string
	// turnTimer is set while the UI has handed this call's spinner the turn time.
	turnTimer turnTimerSlot

	// rendered, animDrawn and renderedTimer describe the last render:
	// whether it drew the spinner, and the timer text it was based on.
	// Once a running tool's input is complete most renderers stop
	// drawing the spinner, and only the timer can change what they
	// draw, so animation frames re-render the item only when it does.
	rendered      bool
	animDrawn     bool
	renderedTimer string

	// showImages makes the item show the picture of an image result.
	showImages bool
	image      toolImage
}

// LiveOutputItem is implemented by tool items that can show output while
// the tool is still running.
type LiveOutputItem interface {
	SetLiveOutput(output string) bool
}

// SetLiveOutput sets the output to show while the tool runs. It is ignored
// once a result is set or the tool is canceled, and reports whether the
// item changed.
func (t *baseToolMessageItem) SetLiveOutput(output string) bool {
	if t.result != nil || t.status == ToolStatusCanceled || t.liveOutput == output {
		return false
	}
	t.liveOutput = output
	t.clearCache()
	t.Bump()
	return true
}

var _ Expandable = (*baseToolMessageItem)(nil)

// newBaseToolMessageItem is the internal constructor for base tool message items.
func newBaseToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	toolRenderer ToolRenderer,
	canceled bool,
) *baseToolMessageItem {
	// we only do full width for diffs (as far as I know)
	hasCappedWidth := toolCall.Name != tools.EditToolName && toolCall.Name != tools.MultiEditToolName

	status := ToolStatusRunning
	if canceled {
		status = ToolStatusCanceled
	}

	v := list.NewVersioned()
	t := &baseToolMessageItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		cachedMessageItem:        &cachedMessageItem{},
		focusableMessageItem:     newFocusableMessageItem(v),
		sty:                      sty,
		toolRenderer:             toolRenderer,
		toolCall:                 toolCall,
		result:                   result,
		status:                   status,
		hasCappedWidth:           hasCappedWidth,
	}

	return t
}

// spinner returns the call's animation, made on first use: it takes more
// memory than the rest of a finished call, which never shows one.
func (t *baseToolMessageItem) spinner() *anim.Anim {
	if t.anim == nil {
		t.anim = newTurnAnim(t.sty, t.toolCall.ID, t.turnTimer.text)
	}
	return t.anim
}

// takeSpinnerDrawn reports whether the spinner was drawn since the last call.
func (t *baseToolMessageItem) takeSpinnerDrawn() bool {
	return t.anim != nil && t.anim.TakeDrawn()
}

// CarriesTurnTimer reports whether the call's spinner is showing, which for
// most tools is only while the model writes its arguments.
func (t *baseToolMessageItem) CarriesTurnTimer() bool {
	return !t.toolCall.Finished && t.status != ToolStatusCanceled && t.result == nil
}

// SetTurnTimer makes the spinner show sessionID's turn time, or nothing
// when sessionID is empty.
func (t *baseToolMessageItem) SetTurnTimer(sessionID string) {
	if t.turnTimer.set(sessionID) {
		t.Bump()
	}
}

// NewToolMessageItem creates a new [ToolMessageItem] based on the tool call name.
//
// It returns a specific tool message item type if implemented, otherwise it
// returns a generic tool message item. The messageID is the ID of the assistant
// message containing this tool call.
func NewToolMessageItem(
	sty *styles.Styles,
	messageID string,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
	workingDir string,
) ToolMessageItem {
	var item ToolMessageItem
	switch renderedToolName(toolCall) {
	case tools.BashToolName:
		item = NewBashToolMessageItem(sty, toolCall, result, canceled, workingDir)
	case tools.TerminalToolName:
		item = NewTerminalToolMessageItem(sty, toolCall, result, canceled)
	case tools.JobOutputToolName:
		item = NewJobOutputToolMessageItem(sty, toolCall, result, canceled, workingDir)
	case tools.JobKillToolName:
		item = NewJobKillToolMessageItem(sty, toolCall, result, canceled)
	case tools.JobListToolName:
		item = NewJobListToolMessageItem(sty, toolCall, result, canceled)
	case tools.ViewToolName:
		item = NewViewToolMessageItem(sty, toolCall, result, canceled)
	case tools.WriteToolName:
		item = NewWriteToolMessageItem(sty, toolCall, result, canceled)
	case tools.EditToolName, tools.MultiEditToolName:
		item = NewEditToolMessageItem(sty, toolCall, result, canceled)
	case tools.GlobToolName:
		item = NewGlobToolMessageItem(sty, toolCall, result, canceled)
	case tools.GrepToolName:
		item = NewGrepToolMessageItem(sty, toolCall, result, canceled)
	case tools.LSToolName:
		item = NewLSToolMessageItem(sty, toolCall, result, canceled)
	case tools.DownloadToolName:
		item = NewDownloadToolMessageItem(sty, toolCall, result, canceled)
	case tools.FetchToolName:
		item = NewFetchToolMessageItem(sty, toolCall, result, canceled)
	case tools.SourcegraphToolName:
		item = NewSourcegraphToolMessageItem(sty, toolCall, result, canceled)
	case tools.DiagnosticsToolName:
		item = NewDiagnosticsToolMessageItem(sty, toolCall, result, canceled)
	case agent.AgentToolName, agent.AgentDispatchToolName:
		item = NewAgentToolMessageItem(sty, toolCall, result, canceled)
	case agent.AgentSendToolName, agent.AgentStatusToolName, agent.AgentStopToolName:
		item = NewAgentControlToolMessageItem(sty, toolCall, result, canceled)
	case tools.AgenticFetchToolName:
		item = NewAgenticFetchToolMessageItem(sty, toolCall, result, canceled)
	case tools.WebFetchToolName:
		item = NewWebFetchToolMessageItem(sty, toolCall, result, canceled)
	case tools.WebSearchToolName:
		item = NewWebSearchToolMessageItem(sty, toolCall, result, canceled)
	case tools.TodosToolName:
		item = NewTodosToolMessageItem(sty, toolCall, result, canceled)
	case tools.QuestionToolName:
		item = NewQuestionToolMessageItem(sty, toolCall, result, canceled)
	case tools.ReferencesToolName:
		item = NewReferencesToolMessageItem(sty, toolCall, result, canceled)
	case tools.DefinitionToolName:
		item = NewDefinitionToolMessageItem(sty, toolCall, result, canceled)
	case tools.RenameToolName:
		item = NewRenameToolMessageItem(sty, toolCall, result, canceled)
	case tools.ReplaceSymbolToolName:
		item = NewReplaceSymbolToolMessageItem(sty, toolCall, result, canceled)
	case tools.CallHierarchyToolName:
		item = NewCallHierarchyToolMessageItem(sty, toolCall, result, canceled)
	case tools.SymbolsToolName:
		item = NewSymbolsToolMessageItem(sty, toolCall, result, canceled)
	case tools.LSPRestartToolName:
		item = NewLSPRestartToolMessageItem(sty, toolCall, result, canceled)
	default:
		if IsDockerMCPTool(toolCall.Name) {
			item = NewDockerMCPToolMessageItem(sty, toolCall, result, canceled)
		} else if strings.HasPrefix(toolCall.Name, "mcp_") {
			item = NewMCPToolMessageItem(sty, toolCall, result, canceled)
		} else {
			item = NewGenericToolMessageItem(sty, toolCall, result, canceled)
		}
	}
	item.SetMessageID(messageID)
	if s, ok := item.(interface{ setWorkingDir(string) }); ok {
		s.setWorkingDir(workingDir)
	}
	return item
}

// setWorkingDir records the session's working directory on the item so its
// renderer can shorten displayed paths that live inside it.
func (t *baseToolMessageItem) setWorkingDir(workingDir string) {
	if t.workingDir == workingDir {
		return
	}
	t.workingDir = workingDir
	t.clearCache()
	t.Bump()
}

// SetCompact implements the Compactable interface.
func (t *baseToolMessageItem) SetCompact(compact bool) {
	if t.isCompact == compact {
		return
	}
	t.isCompact = compact
	t.dropCompactOutput()
	t.clearCache()
	t.Bump()
}

// dropCompactOutput lets go of the output of a compact call, which shows as
// its header alone. Subagents run thousands of calls in a long session.
func (t *baseToolMessageItem) dropCompactOutput() {
	if t.isCompact && t.result != nil {
		result := *t.result
		result.Content, result.Data = "", ""
		t.result = &result
	}
}

// ReleaseRender implements [list.RenderReleaser].
func (t *baseToolMessageItem) ReleaseRender() {
	if t.isSpinning() {
		return // Rendered again on every frame.
	}
	t.clearCache()
}

// ID returns the unique identifier for this tool message item.
func (t *baseToolMessageItem) ID() string {
	return t.toolCall.ID
}

// Spinning implements [Animatable].
func (t *baseToolMessageItem) Spinning() bool {
	return t.isSpinning()
}

// restyleAnim implements [animRestyler].
func (t *baseToolMessageItem) restyleAnim() {
	if t.anim != nil {
		restyleWorkingAnim(t.anim, t.sty)
	}
}

// Advance implements [Animatable].
//
// Bumps the F6 list-cache version so the next draw re-renders this
// item: a spinner frame mutates anim's internal counter, which changes
// the rendered output but is invisible to the per-item caches. Without
// the bump the list cache would serve the previously rendered frame
// indefinitely and the spinner would appear frozen.
//
// When the last render did not draw the spinner, a frame cannot change
// the output, so the item only bumps once the timer text it showed is
// out of date. The anim still advances, so it keeps its phase for when
// it is drawn again.
func (t *baseToolMessageItem) Advance() bool {
	if !t.isSpinning() || !t.spinner().Advance() {
		return false
	}
	if !t.renderStale() {
		return false
	}
	t.Bump()
	return true
}

// timerKey returns the time-dependent text a running tool can draw
// without its spinner: its own elapsed time and the turn's.
func (t *baseToolMessageItem) timerKey() string {
	return common.FormatDuration(t.elapsed()) + "|" + t.turnTimer.text()
}

// renderStale reports whether a running tool's last render may no longer
// match what a render now would draw: there was none, it drew the
// spinner, or the timer has moved on since.
func (t *baseToolMessageItem) renderStale() bool {
	return !t.rendered || t.animDrawn || t.renderedTimer != t.timerKey()
}

// RawRender implements [MessageItem].
func (t *baseToolMessageItem) RawRender(width int) string {
	toolItemWidth := t.itemWidth(width)

	content, height, ok := t.getCachedRender(toolItemWidth)
	// Rerender when there is no cache, or while running when the cached
	// render may be out of date. Every other change clears the cache.
	if !ok || (t.isSpinning() && t.renderStale()) {
		// Take the timer before rendering, so a second that ticks over
		// mid-render makes the next frame render again.
		timer := t.timerKey()
		t.takeSpinnerDrawn()
		content = t.appendImageRows(t.renderTool(toolItemWidth), toolItemWidth)
		t.rendered = true
		t.animDrawn = t.takeSpinnerDrawn()
		t.renderedTimer = timer

		if t.result != nil {
			content = withHookLines(t.sty, content, t.result.Metadata, toolItemWidth, t.isCompact)
		}

		height = lipgloss.Height(content)
		// cache the rendered content
		t.setCachedRender(content, toolItemWidth, height)
	}

	// Index hyperlink spans only when the rendered content changed; the
	// index self-invalidates so cached renders skip the scan entirely.
	t.links.index(content)

	return t.renderHighlighted(content, toolItemWidth, height)
}

// renderTool renders the call with its tool's renderer, except a call that
// failed before any input was written: its renderer would only say the
// input is invalid, so it gets its name and the real error instead.
func (t *baseToolMessageItem) renderTool(width int) string {
	if t.result != nil && t.result.IsError && strings.TrimSpace(t.toolCall.Input) == "" {
		width = cappedMessageWidth(width)
		name := prettifyToolName(t.toolCall.Name)
		if parts, ok := mcpname.Parse(t.toolCall.Name); ok {
			name = mcpHeaderName(t.sty, parts)
		}
		header := toolHeader(t.sty, t.computeStatus(), name, width, nil)
		if t.isCompact {
			return header
		}
		return joinToolParts(header, toolErrorContent(t.sty, t.result, width))
	}
	var spinner *anim.Anim
	if t.isSpinning() || !t.toolCall.Finished {
		spinner = t.spinner()
	}
	return t.toolRenderer.RenderTool(t.sty, width, &ToolRenderOpts{
		ToolCall:        t.toolCall,
		Result:          t.result,
		Anim:            spinner,
		ExpandedContent: t.expandedContent,
		Compact:         t.isCompact,
		IsSpinning:      t.isSpinning(),
		Status:          t.computeStatus(),
		Elapsed:         t.elapsed(),
		LiveOutput:      t.liveOutput,
		WorkingDir:      t.workingDir,
	})
}

// Render renders the tool message item at the given width.
func (t *baseToolMessageItem) Render(width int) string {
	// Cache the prefixed output keyed by (width, prefix variant).
	// Bypass the cache while spinning (RawRender output is
	// frame-dependent) or while a highlight range is active.
	useCache := !t.isSpinning() && !t.isHighlighted()
	var key uint64
	switch {
	case t.isCompact:
		key = 2
	case t.focused:
		key = 1
	default:
		key = 0
	}
	if useCache {
		if cached, ok := t.getCachedPrefixedRender(width, key); ok {
			return cached
		}
	}
	out := prefixLines(t.RawRender(width), t.prefix())
	if useCache {
		t.setCachedPrefixedRender(out, width, key)
	}
	return out
}

// itemWidth is the width the tool renders at inside a list of the given
// width.
func (t *baseToolMessageItem) itemWidth(width int) int {
	if t.hasCappedWidth {
		return cappedMessageWidth(width)
	}
	return width - MessageLeftPaddingTotal
}

// prefix is the gutter drawn before every line of the item.
func (t *baseToolMessageItem) prefix() string {
	switch {
	case t.isCompact:
		return t.sty.Messages.ToolCallCompact.Render()
	case t.focused:
		return t.sty.Messages.ToolCallFocused.Render()
	default:
		return t.sty.Messages.ToolCallBlurred.Render()
	}
}

// ToolCall returns the tool call associated with this message item.
func (t *baseToolMessageItem) ToolCall() message.ToolCall {
	return t.toolCall
}

// SetToolCall sets the tool call associated with this message item.
func (t *baseToolMessageItem) SetToolCall(tc message.ToolCall) {
	t.toolCall = tc
	t.clearCache()
	t.Bump()
}

// elapsed returns how long the call has run, from its recorded start to its
// reply or to now. Zero when either end is unknown.
func (t *baseToolMessageItem) elapsed() time.Duration {
	start, end := t.toolCall.StartedAtMs, time.Now().UnixMilli()
	switch {
	case t.result != nil:
		end = t.result.FinishedAtMs
	case t.status == ToolStatusCanceled, t.status == ToolStatusAwaitingPermission:
		// Nothing has run yet: the clock restarts when the prompt is granted.
		end = 0
	}
	if start == 0 || end < start {
		return 0
	}
	return common.ElapsedSince(time.UnixMilli(start), time.UnixMilli(end))
}

// toolTimerThreshold is how long a call must run before its header shows took=.
const toolTimerThreshold = 2 * time.Second

// SetResult sets the tool result associated with this message item.
func (t *baseToolMessageItem) SetResult(res *message.ToolResult) {
	t.result = res
	t.dropCompactOutput()
	if res != nil {
		t.liveOutput = ""
	}
	t.clearCache()
	t.Bump()
}

// MessageID returns the ID of the message containing this tool call.
func (t *baseToolMessageItem) MessageID() string {
	return t.messageID
}

// SetMessageID sets the ID of the message containing this tool call.
// MessageID is metadata only and does not affect the rendered output,
// so we deliberately do not bump the version here.
func (t *baseToolMessageItem) SetMessageID(id string) {
	t.messageID = id
}

// SetStatus sets the tool status.
func (t *baseToolMessageItem) SetStatus(status ToolStatus) {
	if t.status == status {
		return
	}
	t.status = status
	if status == ToolStatusCanceled {
		t.liveOutput = ""
	}
	t.clearCache()
	t.Bump()
}

// Status returns the current tool status.
func (t *baseToolMessageItem) Status() ToolStatus {
	return t.status
}

// hasStarted reports whether the call is known to be running: the agent
// stamped its start, it already streams output, or the provider runs it,
// which leaves no local start.
func (t *baseToolMessageItem) hasStarted() bool {
	return t.toolCall.StartedAtMs != 0 || t.toolCall.ProviderExecuted || t.liveOutput != ""
}

// computeStatus computes the effective status considering the result. A
// running call that has not started waits for the calls ahead of it.
func (t *baseToolMessageItem) computeStatus() ToolStatus {
	switch {
	case t.result == nil && t.status == ToolStatusRunning && !t.hasStarted():
		return ToolStatusQueued
	case t.result == nil:
		return t.status
	case t.result.IsError && t.status == ToolStatusCanceled:
		return ToolStatusCanceled // an interruption, not a real error
	case t.result.IsError:
		return ToolStatusError
	}
	return ToolStatusSuccess
}

// isSpinning reports whether the tool is still running; Finished only
// means its arguments are complete.
func (t *baseToolMessageItem) isSpinning() bool {
	if t.spinningFunc != nil {
		return t.spinningFunc(SpinningState{
			ToolCall: t.toolCall,
			Result:   t.result,
			Status:   t.status,
		})
	}
	return t.result == nil && t.status != ToolStatusCanceled
}

// SetSpinningFunc sets a custom function to determine if the tool should spin.
func (t *baseToolMessageItem) SetSpinningFunc(fn SpinningFunc) {
	t.spinningFunc = fn
}

// ToggleExpanded toggles the expanded state of the thinking box.
func (t *baseToolMessageItem) ToggleExpanded() bool {
	t.expandedContent = !t.expandedContent
	t.clearCache()
	t.Bump()
	return t.expandedContent
}

// HandleMouseClick implements MouseClickable.
func (t *baseToolMessageItem) HandleMouseClick(btn ansi.MouseButton, x, y int) bool {
	handled, _ := t.HandleMouseClickCmd(btn, x, y)
	return handled
}

// HandleMouseClickCmd implements [list.MouseClickCommandable]. A plain
// click on a hyperlink span in the tool output opens the URL in the
// browser (producing a command, which suppresses the expansion toggle);
// any other left click reports handled with a nil command so the generic
// Expandable path toggles the item as before.
func (t *baseToolMessageItem) HandleMouseClickCmd(btn ansi.MouseButton, x, y int) (bool, tea.Cmd) {
	if btn != ansi.MouseLeft {
		return false, nil
	}
	if url := spanAt(t.links.spans, y, x-MessageLeftPaddingTotal); url != "" {
		return true, openURL(url)
	}
	return true, nil
}

// HandleKeyEvent implements KeyEventHandler.
func (t *baseToolMessageItem) HandleKeyEvent(key tea.KeyMsg) (bool, tea.Cmd) {
	if k := key.String(); k == "c" || k == "y" {
		text := t.formatToolForCopy()
		return true, common.CopyToClipboard(text, "Tool content copied to clipboard")
	}
	return false, nil
}

// pendingTool renders a tool that is still in progress with an animation.
func pendingTool(sty *styles.Styles, name string, anim *anim.Anim, nested bool) string {
	icon := sty.Tool.IconPending.Render()
	nameStyle := sty.Tool.NameNormal
	if nested {
		nameStyle = sty.Tool.NameNested
	}
	toolName := nameStyle.Render(name)

	var animView string
	if anim != nil {
		animView = anim.Render()
	}

	return fmt.Sprintf("%s %s %s", icon, toolName, animView)
}

// partialJSONStringValue matches the raw remainder of a partial JSON
// object after the decoder stopped, when the value of the pending key
// is an in-flight string, e.g. `: "hel`.
var partialJSONStringValue = regexp.MustCompile(`^\s*:\s*"((?:[^"\\]|\\.)*\\?)$`)

// partialJSONFields extracts every complete top-level scalar field of a
// JSON object that may be cut off mid-stream, e.g. while a tool call
// input is still being streamed. The value currently streaming is also
// recovered as far as it is unambiguous: a string value is included
// while it grows (a cut escape at its end is dropped), while partial
// keys, numbers, booleans, and nested values are omitted. Nested
// objects and arrays are skipped: tool parameter schemas are flat.
func partialJSONFields(input string) map[string]any {
	fields := make(map[string]any)
	dec := json.NewDecoder(strings.NewReader(input))
	var key string
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch v := tok.(type) {
		case json.Delim:
			if v == '{' || v == '[' {
				depth++
			} else {
				depth--
				if depth == 1 {
					// A nested value of the top-level object just closed;
					// drop its dangling key so the next key/value pair stays
					// in sync.
					key = ""
				}
			}
		case string:
			if depth != 1 {
				continue
			}
			if key == "" {
				key = v
			} else {
				fields[key] = v
				key = ""
			}
		default:
			if depth == 1 && key != "" {
				fields[key] = v
				key = ""
			}
		}
	}
	if key != "" && depth == 1 {
		offset := min(int(dec.InputOffset()), len(input))
		if m := partialJSONStringValue.FindStringSubmatch(input[offset:]); m != nil {
			fields[key] = unescapePartialString(m[1])
		}
	}
	return fields
}

// unescapePartialString unescapes a string value cut off mid-stream,
// dropping a trailing incomplete escape such as a lone backslash or a
// short \u sequence. Unescaping is best-effort: the value is a prefix
// of the final one and self-corrects as more input arrives.
func unescapePartialString(s string) string {
	// JSON allows \/ where Go string syntax does not.
	s = strings.ReplaceAll(s, `\/`, `/`)
	for {
		if v, err := strconv.Unquote(`"` + s + `"`); err == nil {
			return v
		}
		idx := strings.LastIndexByte(s, '\\')
		if idx < 0 || len(s)-idx > len(`\uXXXX`) {
			// No escape to trim: the failure is not a cut tail, so the
			// raw prefix is the best display we have.
			return s
		}
		s = s[:idx]
	}
}

// toolStateBlock renders everything a non-finished tool shows: the error,
// cancellation, permission-wait or not-yet-started text under its header. A
// running tool has no body, so it is only the header, whose took= shows its
// progress.
func toolStateBlock(sty *styles.Styles, opts *ToolRenderOpts, width int, header string) (string, bool) {
	var msg string
	switch opts.Status {
	case ToolStatusError:
		msg = toolErrorBlock(sty, opts.Result, width, opts.ExpandedContent)
	case ToolStatusQueued:
		msg = sty.Tool.StateQueued.Render("Waiting for tool to start...")
	case ToolStatusCanceled:
		msg = sty.Tool.StateCancelled.Render("Canceled.")
	case ToolStatusAwaitingPermission:
		msg = sty.Tool.StateWaiting.Render("Requesting permission...")
	case ToolStatusRunning:
		return header, true
	default:
		return "", false
	}
	if opts.Status != ToolStatusError {
		// The state line sits flush with the item, so it may use the
		// gutter the capped content width leaves on the right.
		msg = truncateToWidth(msg, width+MessageLeftPaddingTotal)
	}
	return joinToolParts(header, msg), true
}

// truncateToWidth cuts each line of s to width cells, marking a cut with
// an ellipsis.
func truncateToWidth(s string, width int) string {
	width = max(1, width)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if lipgloss.Width(line) > width {
			lines[i] = ansi.Truncate(line, width, "…")
		}
	}
	return strings.Join(lines, "\n")
}

const interruptedToolResultPrefix = "tool call was interrupted and did not produce a result"

// toolWarningOutcome reads the result's typed outcome. Older messages only
// have prose, so those retain a legacy fallback.
func toolWarningOutcome(result *message.ToolResult) message.ToolResultOutcome {
	if result == nil {
		return ""
	}
	switch result.Outcome {
	case message.ToolResultOutcomeDenied,
		message.ToolResultOutcomeCancelled,
		message.ToolResultOutcomeInterrupted:
		return result.Outcome
	}

	content := strings.ToLower(result.Content)
	switch {
	case strings.Contains(content, "user denied permission"):
		return message.ToolResultOutcomeDenied
	case strings.Contains(content, "user cancelled"):
		return message.ToolResultOutcomeCancelled
	case strings.HasPrefix(content, interruptedToolResultPrefix):
		return message.ToolResultOutcomeInterrupted
	default:
		return ""
	}
}

// toolErrorText gives user-initiated endings short UI copy in every mode.
func toolErrorText(result *message.ToolResult) string {
	if result == nil {
		return ""
	}
	switch toolWarningOutcome(result) {
	case message.ToolResultOutcomeDenied:
		return "Permission denied."
	case message.ToolResultOutcomeCancelled:
		return "Cancelled."
	case message.ToolResultOutcomeInterrupted:
		return "Tool call interrupted."
	default:
		return result.Content
	}
}

// toolErrorContent formats an error message with an ERROR or WARN tag.
func toolErrorContent(sty *styles.Styles, result *message.ToolResult, width int) string {
	if result == nil || blockedByHook(result.Metadata) {
		return ""
	}
	errContent := strings.ReplaceAll(toolErrorText(result), "\n", " ")
	if toolWarningOutcome(result) != "" {
		deniedTag := sty.Tool.WarnTag.Render("WARN")
		deniedTagWidth := lipgloss.Width(deniedTag)
		errContent = ansi.Truncate(errContent, width-deniedTagWidth-3, "…")
		return fmt.Sprintf("%s %s", deniedTag, sty.Tool.WarnMessage.Render(errContent))
	}
	errTag := sty.Tool.ErrorTag.Render("ERROR")
	tagWidth := lipgloss.Width(errTag)
	errContent = ansi.Truncate(errContent, width-tagWidth-3, "…")
	return fmt.Sprintf("%s %s", errTag, sty.Tool.ErrorMessage.Render(errContent))
}

// toolErrorBlock formats a tool error under its ERROR or WARN tag. When
// expanded the whole message wraps with a hanging indent under the tag;
// collapsed it keeps to one line and says how much it hid.
func toolErrorBlock(sty *styles.Styles, result *message.ToolResult, width int, expanded bool) string {
	if result == nil || blockedByHook(result.Metadata) {
		return ""
	}
	tag, msgStyle := sty.Tool.ErrorTag.Render("ERROR"), sty.Tool.ErrorMessage
	if toolWarningOutcome(result) != "" {
		tag, msgStyle = sty.Tool.WarnTag.Render("WARN"), sty.Tool.WarnMessage
	}
	indent := lipgloss.Width(tag) + 1
	textWidth := max(1, width-indent-2)
	var lines []string
	for _, para := range strings.Split(strings.TrimSpace(toolErrorText(result)), "\n") {
		// Paths break at their slashes rather than mid-name, so a long
		// path does not leave the word before it alone on a line.
		lines = append(lines, strings.Split(ansi.Wrap(strings.TrimRight(para, " \t"), textWidth, "/"), "\n")...)
	}
	// Short errors show in full; only long ones collapse, like tool output.
	hidden := 0
	if !expanded && len(lines) > responseContextHeight {
		hidden = len(lines) - responseContextHeight
		lines = lines[:responseContextHeight]
	}
	pad := strings.Repeat(" ", indent)
	out := make([]string, len(lines))
	for i, ln := range lines {
		lead := pad
		if i == 0 {
			lead = tag + " "
		}
		out[i] = lead + msgStyle.Render(ln)
	}
	if hidden > 0 {
		out = append(out, sty.Tool.ContentTruncation.
			Width(max(1, width)).
			Render(ansi.Truncate(fmt.Sprintf(assistantMessageTruncateFormat, hidden), max(1, width), "…")))
	}
	return strings.Join(out, "\n")
}

// toolIcon returns the status icon for a tool call.
// toolIcon returns the status icon for a tool call based on its status.
func toolIcon(sty *styles.Styles, status ToolStatus) string {
	switch status {
	case ToolStatusQueued:
		return sty.Tool.IconQueued.String()
	case ToolStatusSuccess:
		return sty.Tool.IconSuccess.String()
	case ToolStatusError:
		return sty.Tool.IconError.String()
	case ToolStatusCanceled:
		return sty.Tool.IconCancelled.String()
	default:
		return sty.Tool.IconPending.String()
	}
}

// toolParamList formats a header's main parameter and its options as
// "main (key=value, ...)". An empty main parameter leaves just the options.
func toolParamList(sty *styles.Styles, main string, pairs []string, width int, opts *ToolRenderOpts) string {
	// minSpaceForMainParam is the min space required for the main param
	// if this is less that the value set we will only show the main param nothing else
	const minSpaceForMainParam = 30
	if main == "" && len(pairs) == 0 {
		return ""
	}

	var kvPairs []string
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			kvPairs = append(kvPairs, fmt.Sprintf("%s=%s", pairs[i], pairs[i+1]))
		}
	}

	// Try to include key=value pairs if there's enough space.
	output := main
	if len(kvPairs) > 0 {
		partsStr := strings.Join(kvPairs, ", ")
		if main == "" || width-lipgloss.Width(partsStr)-3 >= minSpaceForMainParam {
			rendered := sty.Tool.ParamMain.Render(fmt.Sprintf("(%s)", partsStr))
			output = rendered
			if main != "" {
				output = fmt.Sprintf("%s %s", main, rendered)
			}
		}
	}

	// Compact tools are the children of an agent tree, where a wrapped
	// header would push continuation lines past the tree's branch drawing
	// and break the bars. They truncate even when expanded, and stay on one
	// line even when a parameter has newlines of its own.
	if opts != nil && opts.Compact {
		output = strings.ReplaceAll(output, "\n", " ")
	}
	if width >= 0 && (opts == nil || !opts.ExpandedContent || opts.Compact) {
		return sty.Tool.ParamMain.Render(ansi.Truncate(output, width, "…"))
	}
	if opts != nil && opts.ExpandedContent && width > 0 && lipgloss.Width(output) > width {
		// Let Lip Gloss do the wrapping rather than wrapping and styling in
		// separate steps. A parameter is often syntax highlighted, and a
		// wrap falls wherever the width runs out, usually part-way through a
		// coloured token. Lip Gloss carries the colours that are open at the
		// break and re-opens them on the next line, on top of the parameter
		// style. Hard-wrapping first and styling after would emit only the
		// parameter colour there and drop the highlight; styling first and
		// hard-wrapping after would emit nothing there and drop both.
		return capLineWidths(sty.Tool.ParamMain.Width(width).Render(output), width)
	}
	return sty.Tool.ParamMain.Render(output)
}

// capLineWidths holds every line of s to width.
//
// Word wrapping keeps the space it broke on, so a word that ends exactly at
// the edge leaves its line a column wider than the space it was given, and
// the header spills past the pane. The space is invisible and sits before
// the closing reset, out of reach of a plain trim, so the line is cut with
// the escape sequences accounted for.
func capLineWidths(s string, width int) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if lipgloss.Width(line) > width {
			lines[i] = ansi.Truncate(line, width, "")
		}
	}
	return strings.Join(lines, "\n")
}

// toolHeader builds the tool header line: "● ToolName params..."
// When opts.ExpandedContent is true, long parameters wrap instead of truncating.
func toolHeader(sty *styles.Styles, status ToolStatus, name string, width int, opts *ToolRenderOpts, params ...string) string {
	var main string
	var pairs []string
	if len(params) > 0 {
		main = params[0]
		pairs = params[1:]
	}
	// Show how long the call ran (or has been running), but only once it
	// has taken long enough to matter; on quick tools it is noise.
	if opts != nil && opts.Elapsed >= toolTimerThreshold {
		pairs = append(slices.Clip(pairs), "took", common.FormatDuration(opts.Elapsed))
	}
	prefix := toolHeaderPrefix(sty, status, name, opts)
	prefixWidth := lipgloss.Width(prefix)
	paramsStr := toolParamList(sty, main, pairs, width-prefixWidth, opts)

	// When expanded, toolParamList may return multiple lines. Indent
	// continuation lines to align with the first line's param text.
	if first, rest, found := strings.Cut(paramsStr, "\n"); found {
		return prefix + first + "\n" + indentLines(rest, prefixWidth)
	}
	return prefix + paramsStr
}

// toolHeaderPrefix returns the styled "● ToolName " that leads a tool header.
func toolHeaderPrefix(sty *styles.Styles, status ToolStatus, name string, opts *ToolRenderOpts) string {
	nameStyle := sty.Tool.NameNormal
	if opts != nil && opts.Compact {
		nameStyle = sty.Tool.NameNested
	}
	return fmt.Sprintf("%s %s ", toolIcon(sty, status), nameStyle.Render(name))
}

// indentLines indents every line of s by n spaces.
func indentLines(s string, n int) string {
	indent := strings.Repeat(" ", n)
	return indent + strings.ReplaceAll(s, "\n", "\n"+indent)
}

// toolOutputPlainContent renders plain text with optional expansion support.
func toolOutputPlainContent(sty *styles.Styles, content string, width int, expanded bool) string {
	return renderPlainToolOutput(sty, content, width, expanded, false)
}

func renderPlainToolOutput(sty *styles.Styles, content string, width int, expanded, tail bool) string {
	content = stringext.NormalizeSpace(content)
	content = common.StripCursorControl(content)
	if tail && content == "" {
		return ""
	}
	content = common.RemapANSI16(content, sty.ANSI)
	content = hyperlinkizeURLs(content)
	lines := strings.Split(content, "\n")

	maxLines := collapsedMaxLines(len(lines))
	if expanded {
		maxLines = len(lines) // Show all
	}

	hidden := max(len(lines)-maxLines, 0)
	visible := lines
	if hidden > 0 {
		if tail {
			visible = lines[len(lines)-maxLines:]
		} else {
			visible = lines[:maxLines]
		}
	}

	var out []string
	if tail && !expanded && hidden > 0 {
		out = append(out, sty.Tool.ContentTruncation.
			Width(width).
			Render(fmt.Sprintf(assistantMessageTruncateFormat, hidden)))
	}
	for _, ln := range visible {
		ln = " " + ln
		if lipgloss.Width(ln) > width {
			ln = ansi.Truncate(ln, width, "…")
		}
		out = append(out, sty.Tool.ContentLine.Width(width).Render(ln))
	}
	if !tail && !expanded && hidden > 0 {
		out = append(out, sty.Tool.ContentTruncation.
			Width(width).
			Render(fmt.Sprintf(assistantMessageTruncateFormat, hidden)))
	}

	return strings.Join(out, "\n")
}

// toolOutputCodeContent renders code with syntax highlighting and line numbers.
func toolOutputCodeContent(sty *styles.Styles, path, content string, offset, width int, expanded bool) string {
	lines := strings.Split(stringext.NormalizeSpace(content), "\n")
	for i, line := range lines {
		// By line, so a control string that never ends hides no others.
		lines[i] = ansi.Strip(line)
	}
	maxLines := collapsedMaxLines(len(lines))
	if expanded {
		maxLines = len(lines)
	}

	// Truncate if needed.
	displayLines := lines
	if len(lines) > maxLines {
		displayLines = lines[:maxLines]
	}

	bg := sty.Tool.ContentCodeBg
	highlighted, _ := common.SyntaxHighlight(sty, strings.Join(displayLines, "\n"), path, bg)
	highlightedLines := strings.Split(highlighted, "\n")

	// Calculate line number width.
	maxLineNumber := len(displayLines) + offset
	maxDigits := getDigits(maxLineNumber)
	numFmt := fmt.Sprintf("%%%dd", maxDigits)

	bodyWidth := width - toolBodyLeftPaddingTotal
	codeWidth := bodyWidth - maxDigits

	var out []string
	for i, ln := range highlightedLines {
		lineNum := sty.Tool.ContentLineNumber.Render(fmt.Sprintf(numFmt, i+1+offset))

		// Truncate accounting for padding that will be added.
		ln = ansi.Truncate(ln, codeWidth-sty.Tool.ContentCodeLine.GetHorizontalPadding(), "…")

		codeLine := sty.Tool.ContentCodeLine.
			Width(codeWidth).
			Render(ln)

		out = append(out, lipgloss.JoinHorizontal(lipgloss.Left, lineNum, codeLine))
	}

	// Add truncation message if needed.
	if len(lines) > maxLines && !expanded {
		out = append(
			out, sty.Tool.ContentCodeTruncation.
				Width(width).
				Render(fmt.Sprintf(assistantMessageTruncateFormat, len(lines)-maxLines)),
		)
	}

	return sty.Tool.Body.Render(strings.Join(out, "\n"))
}

// toolOutputImageContent renders image data with size info.
func toolOutputImageContent(sty *styles.Styles, data, mediaType string) string {
	dataSize := len(data) * 3 / 4
	sizeStr := formatSize(dataSize)

	return sty.Tool.Body.Render(fmt.Sprintf(
		"%s %s %s %s",
		sty.Tool.ResourceLoadedText.Render("Loaded Image"),
		sty.Tool.ResourceLoadedIndicator.Render(styles.ArrowRightIcon),
		sty.Tool.MediaType.Render(mediaType),
		sty.Tool.ResourceSize.Render(sizeStr),
	))
}

// toolOutputSkillContent renders a skill loaded indicator.
func toolOutputSkillContent(sty *styles.Styles, name, description string) string {
	return sty.Tool.Body.Render(fmt.Sprintf(
		"%s %s %s %s",
		sty.Tool.ResourceLoadedText.Render("Loaded Skill"),
		sty.Tool.ResourceLoadedIndicator.Render(styles.ArrowRightIcon),
		sty.Tool.ResourceName.Render(name),
		sty.Tool.ResourceSize.Render(description),
	))
}

// withHookLines adds the hooks that ran for a tool call to its content. A
// compact call is one line in a list, so it leads, and only hooks that changed
// or blocked something follow it.
func withHookLines(sty *styles.Styles, content, metadata string, width int, compact bool) string {
	ran := toolHooks(metadata)
	if !compact {
		width = cappedMessageWidth(width)
		if lines := renderHookLines(sty, ran, width); lines != "" {
			return wrapHookLines(lines, width) + "\n\n" + content
		}
		return content
	}
	ran = slices.DeleteFunc(ran, func(hi hooks.HookInfo) bool {
		return hi.Decision != hooks.DecisionDeny.String() && !hi.Halt && !hi.InputRewrite && !hi.OutputRewrite
	})
	const indent = 2 // Under the tool's name, past its icon.
	if lines := renderHookLines(sty, ran, width-indent); lines != "" {
		return content + "\n" + indentLines(wrapHookLines(lines, width-indent), indent)
	}
	return content
}

// wrapHookLines wraps lines that do not fit, indenting what continues.
func wrapHookLines(lines string, width int) string {
	const indent = 2
	out := strings.Split(lines, "\n")
	for i, line := range out {
		if lipgloss.Width(line) > width {
			wrapped := lipgloss.Wrap(line, max(1, width-indent), "/")
			out[i] = strings.ReplaceAll(wrapped, "\n", "\n"+strings.Repeat(" ", indent))
		}
	}
	return strings.Join(out, "\n")
}

// blockedByHook reports whether a hook stopped the call before it ran. Its
// error then only repeats what the hook's line says.
func blockedByHook(metadata string) bool {
	return slices.ContainsFunc(toolHooks(metadata), func(hi hooks.HookInfo) bool {
		return hi.Event == hooks.EventPreToolUse && (hi.Halt || hi.Decision == hooks.DecisionDeny.String())
	})
}

// toolHooks reads the hooks that ran for a tool call from its metadata.
func toolHooks(metadata string) []hooks.HookInfo {
	var meta struct {
		Hook hooks.HookMetadata `json:"hook"`
	}
	if metadata == "" || json.Unmarshal([]byte(metadata), &meta) != nil {
		return nil
	}
	return meta.Hook.Hooks
}

// renderHookLines renders one line for each hook. Names are sanitized
// (newlines replaced with ¶) and truncated to fit the available horizontal
// space.
func renderHookLines(sty *styles.Styles, ran []hooks.HookInfo, width int) string {
	if len(ran) == 0 {
		return ""
	}

	// Sanitize names (replace newlines with ¶) and compute max widths
	// for the name, matcher, and detail columns so they align. The name
	// column is capped at maxHookNameWidth characters, and a long reason only
	// takes minHookDetailWidth from it.
	const (
		maxHookNameWidth   = 30
		minHookDetailWidth = 20
	)
	sanitizedNames := make([]string, len(ran))
	details := make([]string, len(ran))
	maxNameWidth := 0
	maxMatcherWidth := 0
	maxDetailWidth := 0
	for i, hi := range ran {
		sanitizedNames[i] = strings.ReplaceAll(hi.Name, "\n", "¶")
		w := lipgloss.Width(sty.Tool.HookName.Render(sanitizedNames[i]))
		if w > maxNameWidth {
			maxNameWidth = w
		}
		if hi.Matcher != "" {
			mw := lipgloss.Width(sty.Tool.HookMatcher.Render(hi.Matcher))
			if mw > maxMatcherWidth {
				maxMatcherWidth = mw
			}
		}
		details[i] = hookDetail(sty, hi)
		maxDetailWidth = max(maxDetailWidth, min(lipgloss.Width(details[i]), minHookDetailWidth))
	}

	if maxNameWidth > maxHookNameWidth {
		maxNameWidth = maxHookNameWidth
	}

	// Cap the name column so the widest line still fits in width. The
	// per-line layout is:
	//   "Hook " + name(padded) + [" " + matcher(padded)] + " → " + detail
	if width > 0 {
		fixed := lipgloss.Width(sty.Tool.HookLabel.Render("Hook")) + 1
		if maxMatcherWidth > 0 {
			fixed += 1 + maxMatcherWidth
		}
		fixed += 1 + lipgloss.Width(sty.Tool.HookArrow.Render(styles.ArrowRightIcon)) + 1
		fixed += maxDetailWidth
		if budget := width - fixed; budget < maxNameWidth {
			maxNameWidth = max(1, budget)
		}
	}

	var lines []string
	for i, hi := range ran {
		name := truncateHookName(sanitizedNames[i], maxNameWidth)
		lines = append(lines, renderHookLine(sty, hi, name, details[i], maxNameWidth, maxMatcherWidth))
	}
	return strings.Join(lines, "\n")
}

// truncateHookName truncates a hook name to fit within maxWidth cells,
// using left-truncation for absolute paths (e.g. `…/format.sh`) and
// right-truncation for everything else. Left-truncation is only applied
// when the name looks unambiguously like a path: absolute, single-line,
// and contains no spaces.
func truncateHookName(name string, maxWidth int) string {
	if ansi.StringWidth(name) <= maxWidth {
		return name
	}
	if isLikelyPath(name) {
		// ansi.TruncateLeft removes n graphemes from the start; pick n
		// so the result plus the "…" prefix fits in maxWidth.
		n := ansi.StringWidth(name) - maxWidth + 1
		return ansi.TruncateLeft(name, n, "…")
	}
	return ansi.Truncate(name, maxWidth, "…")
}

// isLikelyPath reports whether s looks unambiguously like a filesystem
// path, suitable for left-truncation. We accept absolute paths and
// relative paths that contain a separator and no shell-ish characters.
func isLikelyPath(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\n¶'\"|&;<>$`*?(){}[]\\") {
		return false
	}
	if filepath.IsAbs(s) {
		return true
	}
	return strings.Contains(s, "/")
}

// renderHookLine renders a single hook indicator line with aligned columns.
func renderHookLine(sty *styles.Styles, hi hooks.HookInfo, rawName, detail string, maxNameWidth, maxMatcherWidth int) string {
	name := sty.Tool.HookName.Render(rawName)
	namePad := strings.Repeat(" ", max(0, maxNameWidth-lipgloss.Width(name)))

	var matcherPart string
	if maxMatcherWidth > 0 {
		if hi.Matcher != "" {
			matcher := sty.Tool.HookMatcher.Render(hi.Matcher)
			matcherPad := strings.Repeat(" ", maxMatcherWidth-lipgloss.Width(matcher))
			matcherPart = " " + matcher + matcherPad
		} else {
			matcherPart = " " + strings.Repeat(" ", maxMatcherWidth)
		}
	}

	labelStyle := sty.Tool.HookLabel
	arrowStyle := sty.Tool.HookArrow
	if hi.Decision == hooks.DecisionDeny.String() || hi.Halt {
		labelStyle = sty.Tool.HookDeniedLabel
		arrowStyle = sty.Tool.HookDeniedLabel
	}

	return fmt.Sprintf(
		"%s %s%s%s %s %s",
		labelStyle.Render("Hook"),
		name,
		namePad,
		matcherPart,
		arrowStyle.Render(styles.ArrowRightIcon),
		detail,
	)
}

// hookDetail returns the styled detail text for a single hook result.
func hookDetail(sty *styles.Styles, hi hooks.HookInfo) string {
	stopped := ""
	switch {
	case hi.Decision == hooks.DecisionDeny.String():
		stopped = "Denied"
	case hi.Halt:
		stopped = "Halted"
	}
	if stopped != "" {
		detail := sty.Tool.HookDenied.Render(stopped)
		if hi.Reason != "" {
			detail += " " + sty.Tool.HookDeniedReason.Render(strings.Join(strings.Fields(hi.Reason), " "))
		}
		return detail
	}
	detail := sty.Tool.HookOK.Render("OK")
	if hi.InputRewrite || hi.OutputRewrite {
		detail += " " + sty.Tool.HookRewrote.Render("Rewrote Output")
	}
	return detail
}

// getDigits returns the number of digits in a number.
func getDigits(n int) int {
	if n == 0 {
		return 1
	}
	if n < 0 {
		n = -n
	}
	digits := 0
	for n > 0 {
		n /= 10
		digits++
	}
	return digits
}

// formatSize formats byte size into human readable format.
func formatSize(bytes int) string {
	const (
		kb = 1024
		mb = kb * 1024
	)
	switch {
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// fileDiff returns a diff formatter for a change to file that its tool
// result keeps as a unified diff or, in sessions saved before that, as the
// whole file before and after.
func fileDiff(sty *styles.Styles, file, patch, oldContent, newContent string) *diffview.DiffView {
	formatter := common.DiffFormatter(sty)
	if patch != "" {
		return formatter.Patch(file, patch)
	}
	return formatter.Before(file, oldContent).After(file, newContent)
}

// toolOutputDiffContent renders the change formatter holds.
func toolOutputDiffContent(sty *styles.Styles, formatter *diffview.DiffView, width int, expanded bool) string {
	bodyWidth := width - toolBodyLeftPaddingTotal
	formatter = formatter.Width(bodyWidth)

	// Use split view for wide terminals.
	if width > maxTextWidth {
		formatter = formatter.Split()
	}

	formatted, hidden := renderToolDiff(formatter, expanded)
	if hidden > 0 {
		truncMsg := sty.Tool.DiffTruncation.
			Width(bodyWidth).
			Render(fmt.Sprintf(assistantMessageTruncateFormat, hidden))
		formatted = formatted + "\n" + truncMsg
	}

	return sty.Tool.Body.Render(formatted)
}

// renderToolDiff renders a diff and returns the rows to show and how many
// rows were left out. A collapsed view shows at most collapsedMaxLines rows,
// so the formatter is told to stop one row past them rather than highlight
// and style the whole diff only to drop most of it.
func renderToolDiff(formatter *diffview.DiffView, expanded bool) (string, int) {
	if expanded {
		return formatter.String(), 0
	}
	formatted := formatter.Height(responseContextHeight + 1).String()
	total := formatter.TotalLines()
	maxLines := collapsedMaxLines(total)
	if total <= maxLines {
		return formatted, 0
	}
	lines := strings.SplitN(formatted, "\n", maxLines+1)
	return strings.Join(lines[:min(maxLines, len(lines))], "\n"), total - maxLines
}

// formatTimeout converts timeout seconds to a duration string (e.g., "30s").
// Returns empty string if timeout is 0.
func formatTimeout(timeout int) string {
	if timeout == 0 {
		return ""
	}
	return fmt.Sprintf("%ds", timeout)
}

// formatNonZero returns string representation of non-zero integers, empty string for zero.
func formatNonZero(value int) string {
	if value == 0 {
		return ""
	}
	return fmt.Sprintf("%d", value)
}

// roundedTree styles a tool tree so multiline children stay aligned: the
// enumerator draws each branch and the indenter continues it down the child's
// wrapped lines. They share one width because the continuation bar only lines
// up with the branch when their geometry matches.
func roundedTree(t *tree.Tree, width int) *tree.Tree {
	return t.
		Enumerator(roundedEnumerator(2, width)).
		Indenter(roundedIndenter(2, width))
}

// roundedEnumerator creates a tree enumerator with rounded corners.
func roundedEnumerator(lPadding, width int) tree.Enumerator {
	lPadding, width = enumeratorDims(lPadding, width)
	return func(children tree.Children, index int) string {
		line := strings.Repeat("─", width)
		padding := strings.Repeat(" ", lPadding)
		if children.Length()-1 == index {
			return padding + "╰" + line
		}
		return padding + "├" + line
	}
}

// roundedIndenter continues a branch down a child's wrapped lines, matching
// roundedEnumerator's geometry so the bar stays under the branch.
func roundedIndenter(lPadding, width int) tree.Indenter {
	lPadding, width = enumeratorDims(lPadding, width)
	return func(children tree.Children, index int) string {
		padding := strings.Repeat(" ", lPadding)
		if children.Length()-1 == index {
			return padding + " " + strings.Repeat(" ", width)
		}
		return padding + "│" + strings.Repeat(" ", width)
	}
}

// enumeratorDims applies the shared defaults so the enumerator and indenter
// agree on geometry.
func enumeratorDims(lPadding, width int) (int, int) {
	if width == 0 {
		width = 2
	}
	if lPadding == 0 {
		lPadding = 1
	}
	return lPadding, width
}

// toolOutputMarkdownContent renders markdown content with optional truncation.
func toolOutputMarkdownContent(sty *styles.Styles, content string, width int, expanded bool) string {
	content = stringext.NormalizeSpace(content)

	// Cap width for readability.
	if width > maxTextWidth {
		width = maxTextWidth
	}

	renderer := common.QuietMarkdownRenderer(sty, width)
	mu := common.LockMarkdownRenderer(renderer)
	mu.Lock()
	rendered, err := renderer.Render(content)
	mu.Unlock()
	if err != nil {
		return toolOutputPlainContent(sty, content, width, expanded)
	}

	// Glamour ends with a blank, still-painted line, sometimes only a
	// code block's margin wide; drop it so the box ends with its text.
	lines := strings.Split(rendered, "\n")
	for len(lines) > 0 && strings.TrimSpace(ansi.Strip(lines[len(lines)-1])) == "" {
		lines = lines[:len(lines)-1]
	}
	maxLines := collapsedMaxLines(len(lines))
	if expanded {
		maxLines = len(lines)
	}

	var out []string
	for i, ln := range lines {
		if i >= maxLines {
			break
		}
		out = append(out, ln)
	}

	if len(lines) > maxLines && !expanded {
		out = append(
			out, sty.Tool.ContentTruncation.
				Width(width).
				Render(fmt.Sprintf(assistantMessageTruncateFormat, len(lines)-maxLines)),
		)
	}

	return sty.Tool.Body.Render(strings.Join(out, "\n"))
}

// formatToolForCopy formats the tool call for clipboard copying.
func (t *baseToolMessageItem) formatToolForCopy() string {
	var parts []string

	toolName := prettifyToolName(t.toolCall.Name)
	parts = append(parts, fmt.Sprintf("## %s Tool Call", toolName))

	if t.toolCall.Input != "" {
		params := t.formatParametersForCopy()
		if params != "" {
			parts = append(parts, "### Parameters:")
			parts = append(parts, params)
		}
	}

	if t.result != nil && t.result.ToolCallID != "" {
		if t.result.IsError {
			parts = append(parts, "### Error:")
			parts = append(parts, t.result.Content)
		} else {
			parts = append(parts, "### Result:")
			content := t.formatResultForCopy()
			if content != "" {
				parts = append(parts, content)
			}
		}
	} else if t.status == ToolStatusCanceled {
		parts = append(parts, "### Status:")
		parts = append(parts, "Cancelled")
	} else {
		parts = append(parts, "### Status:")
		parts = append(parts, "Pending...")
	}

	return strings.Join(parts, "\n\n")
}

// formatParametersForCopy formats tool parameters for clipboard copying.
func (t *baseToolMessageItem) formatParametersForCopy() string {
	switch t.toolCall.Name {
	case tools.BashToolName:
		var params tools.BashParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			cmd := strings.ReplaceAll(params.Command, "\n", " ")
			cmd = strings.ReplaceAll(cmd, "\t", "    ")
			return fmt.Sprintf("**Command:** %s", cmd)
		}
	case tools.ViewToolName:
		var params tools.ViewParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**File:** %s", fsext.PrettyPathIn(params.FilePath, t.workingDir)))
			if params.Limit > 0 {
				parts = append(parts, fmt.Sprintf("**Limit:** %d", params.Limit))
			}
			if params.Offset > 0 {
				parts = append(parts, fmt.Sprintf("**Offset:** %d", params.Offset))
			}
			return strings.Join(parts, "\n")
		}
	case tools.EditToolName, tools.MultiEditToolName:
		var params tools.EditParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			file := fmt.Sprintf("**File:** %s", fsext.PrettyPathIn(params.FilePath, t.workingDir))
			if len(params.Edits) > 0 {
				return fmt.Sprintf("%s\n**Edits:** %d", file, len(params.Edits))
			}
			return file
		}
	case tools.WriteToolName:
		var params tools.WriteParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			return fmt.Sprintf("**File:** %s", fsext.PrettyPathIn(params.FilePath, t.workingDir))
		}
	case tools.FetchToolName:
		var params tools.FetchParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**URL:** %s", params.URL))
			if params.Format != "" {
				parts = append(parts, fmt.Sprintf("**Format:** %s", params.Format))
			}
			if params.Timeout > 0 {
				parts = append(parts, fmt.Sprintf("**Timeout:** %ds", params.Timeout))
			}
			return strings.Join(parts, "\n")
		}
	case tools.AgenticFetchToolName:
		var params tools.AgenticFetchParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			if params.URL != "" {
				parts = append(parts, fmt.Sprintf("**URL:** %s", params.URL))
			}
			if params.Prompt != "" {
				parts = append(parts, fmt.Sprintf("**Prompt:** %s", params.Prompt))
			}
			return strings.Join(parts, "\n")
		}
	case tools.WebFetchToolName:
		var params tools.WebFetchParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			return fmt.Sprintf("**URL:** %s", params.URL)
		}
	case tools.GrepToolName:
		var params tools.GrepParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**Pattern:** %s", params.Pattern))
			if params.Path != "" {
				parts = append(parts, fmt.Sprintf("**Path:** %s", fsext.PrettyPathIn(params.Path, t.workingDir)))
			}
			if params.Include != "" {
				parts = append(parts, fmt.Sprintf("**Include:** %s", params.Include))
			}
			if params.LiteralText {
				parts = append(parts, "**Literal:** true")
			}
			return strings.Join(parts, "\n")
		}
	case tools.GlobToolName:
		var params tools.GlobParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**Pattern:** %s", params.Pattern))
			if params.Path != "" {
				parts = append(parts, fmt.Sprintf("**Path:** %s", fsext.PrettyPathIn(params.Path, t.workingDir)))
			}
			return strings.Join(parts, "\n")
		}
	case tools.LSToolName:
		var params tools.LSParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			path := params.Path
			if path == "" {
				path = "."
			}
			return fmt.Sprintf("**Path:** %s", fsext.PrettyPathIn(path, t.workingDir))
		}
	case tools.DownloadToolName:
		var params tools.DownloadParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**URL:** %s", params.URL))
			parts = append(parts, fmt.Sprintf("**File Path:** %s", fsext.PrettyPathIn(params.FilePath, t.workingDir)))
			if params.Timeout > 0 {
				parts = append(parts, fmt.Sprintf("**Timeout:** %s", (time.Duration(params.Timeout)*time.Second).String()))
			}
			return strings.Join(parts, "\n")
		}
	case tools.SourcegraphToolName:
		var params tools.SourcegraphParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**Query:** %s", params.Query))
			if params.Count > 0 {
				parts = append(parts, fmt.Sprintf("**Count:** %d", params.Count))
			}
			if params.ContextWindow > 0 {
				parts = append(parts, fmt.Sprintf("**Context:** %d", params.ContextWindow))
			}
			return strings.Join(parts, "\n")
		}
	case tools.DiagnosticsToolName:
		return "**Project:** diagnostics"
	case agent.AgentToolName:
		var params agent.AgentParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			return fmt.Sprintf("**Task:**\n%s", params.Prompt)
		}
	case agent.AgentDispatchToolName:
		var params agent.AgentDispatchParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			return fmt.Sprintf("**Task (%s):**\n%s", params.Label, params.Prompt)
		}
	case agent.AgentSendToolName:
		var params agent.AgentSendParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			return fmt.Sprintf("**To %s:**\n%s", params.Label, params.Message)
		}
	case agent.AgentStatusToolName:
		var params agent.AgentStatusParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			if params.Label == "" {
				return "**Subagents:** all"
			}
			return fmt.Sprintf("**Subagent:** %s", params.Label)
		}
	case agent.AgentStopToolName:
		var params agent.AgentStopParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			if params.Reason == "" {
				return fmt.Sprintf("**Stop:** %s", params.Label)
			}
			return fmt.Sprintf("**Stop:** %s\n**Reason:** %s", params.Label, params.Reason)
		}
	}

	var params map[string]any
	if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
		var parts []string
		for key, value := range params {
			displayKey := strings.ReplaceAll(key, "_", " ")
			if len(displayKey) > 0 {
				displayKey = strings.ToUpper(displayKey[:1]) + displayKey[1:]
			}
			parts = append(parts, fmt.Sprintf("**%s:** %v", displayKey, value))
		}
		return strings.Join(parts, "\n")
	}

	return ""
}

// formatResultForCopy formats tool results for clipboard copying.
func (t *baseToolMessageItem) formatResultForCopy() string {
	if t.result == nil {
		return ""
	}

	if t.result.Data != "" {
		if strings.HasPrefix(t.result.MIMEType, "image/") {
			return fmt.Sprintf("[Image: %s]", t.result.MIMEType)
		}
		return fmt.Sprintf("[Media: %s]", t.result.MIMEType)
	}

	switch t.toolCall.Name {
	case tools.BashToolName:
		return t.formatBashResultForCopy()
	case tools.ViewToolName:
		return t.formatViewResultForCopy()
	case tools.EditToolName, tools.MultiEditToolName:
		return t.formatEditResultForCopy()
	case tools.WriteToolName:
		return t.formatWriteResultForCopy()
	case tools.FetchToolName:
		return t.formatFetchResultForCopy()
	case tools.AgenticFetchToolName:
		return t.formatAgenticFetchResultForCopy()
	case tools.WebFetchToolName:
		return t.formatWebFetchResultForCopy()
	case agent.AgentToolName, agent.AgentDispatchToolName:
		return t.formatAgentResultForCopy()
	case tools.DownloadToolName, tools.GrepToolName, tools.GlobToolName, tools.LSToolName, tools.SourcegraphToolName, tools.DiagnosticsToolName, tools.TodosToolName:
		return fmt.Sprintf("```\n%s\n```", t.result.Content)
	default:
		return t.result.Content
	}
}

// formatBashResultForCopy formats bash tool results for clipboard.
func (t *baseToolMessageItem) formatBashResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var meta tools.BashResponseMetadata
	if t.result.Metadata != "" {
		json.Unmarshal([]byte(t.result.Metadata), &meta)
	}

	output := tools.BashDisplayOutput(t.result.Content, meta)
	if output == "" {
		return ""
	}

	return fmt.Sprintf("```bash\n%s\n```", output)
}

// formatViewResultForCopy formats view tool results for clipboard.
func (t *baseToolMessageItem) formatViewResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var meta tools.ViewResponseMetadata
	if t.result.Metadata != "" {
		json.Unmarshal([]byte(t.result.Metadata), &meta)
	}

	content, ok := tools.ViewFileContent(t.result.Content, meta)
	if !ok {
		return content
	}

	lang := ""
	if meta.FilePath != "" {
		ext := strings.ToLower(filepath.Ext(meta.FilePath))
		switch ext {
		case ".go":
			lang = "go"
		case ".js", ".mjs":
			lang = "javascript"
		case ".ts":
			lang = "typescript"
		case ".py":
			lang = "python"
		case ".rs":
			lang = "rust"
		case ".java":
			lang = "java"
		case ".c":
			lang = "c"
		case ".cpp", ".cc", ".cxx":
			lang = "cpp"
		case ".sh", ".bash":
			lang = "bash"
		case ".json":
			lang = "json"
		case ".yaml", ".yml":
			lang = "yaml"
		case ".xml":
			lang = "xml"
		case ".html":
			lang = "html"
		case ".css":
			lang = "css"
		case ".md":
			lang = "markdown"
		}
	}

	var result strings.Builder
	if lang != "" {
		fmt.Fprintf(&result, "```%s\n", lang)
	} else {
		result.WriteString("```\n")
	}
	result.WriteString(content)
	result.WriteString("\n```")

	return result.String()
}

// formatEditResultForCopy formats edit tool results for clipboard.
func (t *baseToolMessageItem) formatEditResultForCopy() string {
	if t.result == nil || t.result.Metadata == "" {
		if t.result != nil {
			return t.result.Content
		}
		return ""
	}

	var meta tools.EditResponseMetadata
	if json.Unmarshal([]byte(t.result.Metadata), &meta) != nil {
		return t.result.Content
	}

	var params tools.EditParams
	json.Unmarshal([]byte(t.toolCall.Input), &params)

	var result strings.Builder

	if meta.Diff != "" || meta.OldContent != "" || meta.NewContent != "" {
		fileName := params.FilePath
		if fileName != "" {
			fileName = fsext.PrettyPathIn(fileName, t.workingDir)
		}
		diffContent, additions, removals := editDiffForCopy(fileName, meta.Diff, meta.OldContent, meta.NewContent, meta.Additions, meta.Removals)

		fmt.Fprintf(&result, "Changes: +%d -%d\n", additions, removals)
		result.WriteString("```diff\n")
		result.WriteString(diffContent)
		result.WriteString("\n```")
	}

	return result.String()
}

// editDiffForCopy returns the unified diff of an edit to fileName and its
// counts, labelled as diff.GenerateDiff labels it, from the diff the result
// keeps or, in sessions saved before that, the whole file before and after.
func editDiffForCopy(fileName, patch, oldContent, newContent string, additions, removals int) (string, int, int) {
	if patch == "" {
		return diff.GenerateDiff(oldContent, newContent, fileName)
	}
	return diff.Relabel(patch, fileName), additions, removals
}

// formatWriteResultForCopy formats write tool results for clipboard.
func (t *baseToolMessageItem) formatWriteResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var params tools.WriteParams
	if json.Unmarshal([]byte(t.toolCall.Input), &params) != nil {
		return t.result.Content
	}

	lang := ""
	if params.FilePath != "" {
		ext := strings.ToLower(filepath.Ext(params.FilePath))
		switch ext {
		case ".go":
			lang = "go"
		case ".js", ".mjs":
			lang = "javascript"
		case ".ts":
			lang = "typescript"
		case ".py":
			lang = "python"
		case ".rs":
			lang = "rust"
		case ".java":
			lang = "java"
		case ".c":
			lang = "c"
		case ".cpp", ".cc", ".cxx":
			lang = "cpp"
		case ".sh", ".bash":
			lang = "bash"
		case ".json":
			lang = "json"
		case ".yaml", ".yml":
			lang = "yaml"
		case ".xml":
			lang = "xml"
		case ".html":
			lang = "html"
		case ".css":
			lang = "css"
		case ".md":
			lang = "markdown"
		}
	}

	var result strings.Builder
	fmt.Fprintf(&result, "File: %s\n", fsext.PrettyPathIn(params.FilePath, t.workingDir))
	if lang != "" {
		fmt.Fprintf(&result, "```%s\n", lang)
	} else {
		result.WriteString("```\n")
	}
	result.WriteString(params.Content)
	result.WriteString("\n```")

	return result.String()
}

// formatFetchResultForCopy formats fetch tool results for clipboard.
func (t *baseToolMessageItem) formatFetchResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var params tools.FetchParams
	if json.Unmarshal([]byte(t.toolCall.Input), &params) != nil {
		return t.result.Content
	}

	var result strings.Builder
	if params.URL != "" {
		fmt.Fprintf(&result, "URL: %s\n", params.URL)
	}
	if params.Format != "" {
		fmt.Fprintf(&result, "Format: %s\n", params.Format)
	}
	if params.Timeout > 0 {
		fmt.Fprintf(&result, "Timeout: %ds\n", params.Timeout)
	}
	result.WriteString("\n")

	result.WriteString(t.result.Content)

	return result.String()
}

// formatAgenticFetchResultForCopy formats agentic fetch tool results for clipboard.
func (t *baseToolMessageItem) formatAgenticFetchResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var params tools.AgenticFetchParams
	if json.Unmarshal([]byte(t.toolCall.Input), &params) != nil {
		return t.result.Content
	}

	var result strings.Builder
	if params.URL != "" {
		fmt.Fprintf(&result, "URL: %s\n", params.URL)
	}
	if params.Prompt != "" {
		fmt.Fprintf(&result, "Prompt: %s\n\n", params.Prompt)
	}

	result.WriteString("```markdown\n")
	result.WriteString(t.result.Content)
	result.WriteString("\n```")

	return result.String()
}

// formatWebFetchResultForCopy formats web fetch tool results for clipboard.
func (t *baseToolMessageItem) formatWebFetchResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var params tools.WebFetchParams
	if json.Unmarshal([]byte(t.toolCall.Input), &params) != nil {
		return t.result.Content
	}

	var result strings.Builder
	fmt.Fprintf(&result, "URL: %s\n\n", params.URL)
	result.WriteString("```markdown\n")
	result.WriteString(t.result.Content)
	result.WriteString("\n```")

	return result.String()
}

// formatAgentResultForCopy formats agent tool results for clipboard.
func (t *baseToolMessageItem) formatAgentResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var result strings.Builder

	if t.result.Content != "" {
		fmt.Fprintf(&result, "```markdown\n%s\n```", t.result.Content)
	}

	return result.String()
}

// renderedToolName is the tool a call is drawn as when a merged tool does
// what a retired one did: job_output without a shell_id lists jobs, as
// job_list did, and fetch with a file_path saves a file, as download did.
func renderedToolName(toolCall message.ToolCall) string {
	switch toolCall.Name {
	case tools.JobOutputToolName:
		var params tools.JobOutputParams
		if json.Unmarshal([]byte(toolCall.Input), &params) == nil && params.ShellID == "" {
			return tools.JobListToolName
		}
	case tools.FetchToolName:
		var params tools.FetchParams
		if json.Unmarshal([]byte(toolCall.Input), &params) == nil && params.FilePath != "" {
			return tools.DownloadToolName
		}
	}
	return toolCall.Name
}

// prettifyToolName returns a human-readable name for tool names.
func prettifyToolName(name string) string {
	switch name {
	case agent.AgentToolName:
		return "Agent"
	case agent.AgentDispatchToolName:
		return "Create Subagent"
	case agent.AgentSendToolName:
		return "Message Subagent"
	case agent.AgentStatusToolName:
		return "Subagent Status"
	case agent.AgentStopToolName:
		return "Stop Subagent"
	case tools.BashToolName:
		return "Bash"
	case tools.JobOutputToolName:
		return "Job: Output"
	case tools.JobKillToolName:
		return "Job: Kill"
	case tools.JobListToolName:
		return "Job: List"
	case tools.DownloadToolName:
		return "Download"
	case tools.EditToolName:
		return "Edit"
	case tools.MultiEditToolName:
		return "Multi-Edit"
	case tools.FetchToolName:
		return "Fetch"
	case tools.AgenticFetchToolName:
		return "Agentic Fetch"
	case tools.WebFetchToolName:
		return "Fetch"
	case tools.WebSearchToolName:
		return "Search"
	case tools.GlobToolName:
		return "Glob"
	case tools.GrepToolName:
		return "Grep"
	case tools.LSToolName:
		return "List"
	case tools.SourcegraphToolName:
		return "Sourcegraph"
	case tools.TodosToolName:
		return "To-Do"
	case tools.ViewToolName:
		return "View"
	case tools.WriteToolName:
		return "Write"
	}
	if parts, ok := mcpname.Parse(name); ok {
		return humanizedToolName(parts.Server) + " " + styles.ArrowRightIcon + " " + humanizedToolName(parts.Tool)
	}
	return humanizedToolName(name)
}

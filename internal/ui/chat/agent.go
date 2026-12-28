package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/tree"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// -----------------------------------------------------------------------------
// Agent Tool
// -----------------------------------------------------------------------------

// NestedToolContainer is an interface for tool items that can contain nested tool calls.
type NestedToolContainer interface {
	NestedTools() []ToolMessageItem
	SetNestedTools(tools []ToolMessageItem)
	AddNestedTool(tool ToolMessageItem)
}

// HasNestedTools reports whether calls of the named tool render as a
// [NestedToolContainer], showing the tool calls of the agent session they
// started. Loading a transcript uses it to know which nested sessions to
// read before the items are built.
func HasNestedTools(toolName string) bool {
	switch toolName {
	case agent.AgentToolName, agent.AgentDispatchToolName, tools.AgenticFetchToolName:
		return true
	}
	return false
}

// AgentToolMessageItem is a message item that represents an agent tool call.
type AgentToolMessageItem struct {
	*baseToolMessageItem

	nestedTools []ToolMessageItem

	// dispatchLabel is set for agent_dispatch calls, which return as soon
	// as the subagent starts. Such an item keeps spinning until the
	// subagent's report arrives and clears it, since the tool result
	// landing says only that the subagent launched, not that it is done.
	dispatchLabel    string
	dispatchReported bool
	// dispatchInline marks a blocking call whose inline result carried a
	// continuation label: its error result is a report, not a refusal.
	dispatchInline  bool
	dispatchStarted time.Time
	// dispatchReportedAt is when the report landed. The sidebar retires a
	// subagent that has been finished a while, so the section does not
	// grow for the whole session.
	dispatchReportedAt time.Time
}

var (
	_ ToolMessageItem     = (*AgentToolMessageItem)(nil)
	_ NestedToolContainer = (*AgentToolMessageItem)(nil)
)

// NewAgentToolMessageItem creates a new [AgentToolMessageItem].
func NewAgentToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) *AgentToolMessageItem {
	t := &AgentToolMessageItem{}
	t.baseToolMessageItem = newBaseToolMessageItem(sty, toolCall, result, &AgentToolRenderContext{agent: t}, canceled)
	t.parseDispatchLabel(toolCall)
	t.adoptDispatchName(result)
	// For the agent tool we keep spinning until the tool call is finished.
	// A dispatched subagent runs on past its tool result, so it spins
	// until its report arrives instead.
	t.spinningFunc = func(state SpinningState) bool {
		if t.dispatchLabel != "" {
			return !t.dispatchSettled() && !state.IsCanceled()
		}
		return !state.HasResult() && !state.IsCanceled()
	}
	return t
}

// parseDispatchLabel reads the subagent's label out of an agent_dispatch
// call. The tool call arrives with its input still streaming, so the label is
// re-read on every update until it parses rather than once at construction.
func (a *AgentToolMessageItem) parseDispatchLabel(toolCall message.ToolCall) {
	if toolCall.Name != agent.AgentDispatchToolName || a.dispatchLabel != "" {
		return
	}
	var params agent.AgentDispatchParams
	if json.Unmarshal([]byte(toolCall.Input), &params) == nil && strings.TrimSpace(params.Label) != "" {
		a.dispatchLabel = strings.TrimSpace(params.Label)
		a.dispatchStarted = time.Now()
	}
}

// adoptDispatchName takes the subagent name the result gave, which is the
// name the report arrives under. A blocking agent call that moved to the
// background becomes a dispatched subagent here; one that stopped early
// keeps its label as a finished subagent until agent_send reopens it.
func (a *AgentToolMessageItem) adoptDispatchName(result *message.ToolResult) {
	if result == nil || result.Metadata == "" {
		return
	}
	var meta struct {
		Label        string `json:"label"`
		Backgrounded bool   `json:"backgrounded"`
	}
	if json.Unmarshal([]byte(result.Metadata), &meta) != nil || meta.Label == "" {
		return
	}
	if a.dispatchLabel == "" && meta.Backgrounded {
		a.dispatchStarted = time.Now()
	}
	a.dispatchLabel = meta.Label
	// An inline continuation result is already a report: mark it so a later
	// agent_send can reopen the item instead of being ignored.
	if !meta.Backgrounded && result.Name != agent.AgentDispatchToolName && !a.dispatchInline {
		a.dispatchInline = true
		a.dispatchReported = true
		a.dispatchReportedAt = time.Now()
	}
}

// SetResult records the result and, for a dispatch, the name it returned.
func (a *AgentToolMessageItem) SetResult(res *message.ToolResult) {
	a.baseToolMessageItem.SetResult(res)
	a.adoptDispatchName(res)
}

// SetToolCall updates the tool call, picking up the dispatch label once the
// streamed input is complete enough to parse.
func (a *AgentToolMessageItem) SetToolCall(tc message.ToolCall) {
	a.baseToolMessageItem.SetToolCall(tc)
	a.parseDispatchLabel(tc)
}

// DispatchLabel returns the label of the subagent this item dispatched, or
// the empty string for a synchronous agent call.
func (a *AgentToolMessageItem) DispatchLabel() string { return a.dispatchLabel }

// MarkDispatchRunning puts the item back into its working state after its
// subagent was reopened with a follow-up.
func (a *AgentToolMessageItem) MarkDispatchRunning() {
	if !a.dispatchReported {
		return
	}
	a.dispatchReported = false
	a.dispatchStarted = time.Now()
	a.dispatchReportedAt = time.Time{}
	a.clearCache()
	a.Bump()
}

// MarkDispatchReported records that the dispatched subagent reported back,
// which stops the item's spinner.
func (a *AgentToolMessageItem) MarkDispatchReported() {
	if a.dispatchReported {
		return
	}
	a.dispatchReported = true
	a.dispatchReportedAt = time.Now()
	a.clearCache()
	a.Bump()
}

// dispatchSettled reports whether a dispatched subagent is done: it reported
// back, or the dispatch was refused and nothing ever started.
func (a *AgentToolMessageItem) dispatchSettled() bool {
	return a.dispatchReported || a.dispatchRefused()
}

// dispatchRefused reports whether the call failed without starting a
// subagent. An inline continuation's error result is its report instead.
func (a *AgentToolMessageItem) dispatchRefused() bool {
	return !a.dispatchInline && a.result != nil && a.result.IsError
}

// CarriesTurnTimer reports whether the subagent's spinner is showing: until
// its result lands, or for a dispatch, until its report does.
func (a *AgentToolMessageItem) CarriesTurnTimer() bool {
	switch {
	case a.Status() == ToolStatusCanceled:
		return false
	case a.dispatchLabel != "":
		return !a.dispatchSettled()
	default:
		return a.result == nil
	}
}

// Advance implements [Animatable].
//
// Advances the parent's own spinner and every spinning nested tool in
// one frame, bumping the parent's F6 list-cache version. Nested tools
// are not list entries of their own — their IDs map to this parent's
// index in idInxMap and their renders are embedded inline in this
// parent's output — so the list only checks the parent's version.
// Without the bump, the list cache would serve the previously rendered
// frame indefinitely and the spinner would appear frozen.
func (a *AgentToolMessageItem) Advance() bool {
	if !a.CarriesTurnTimer() {
		return false
	}
	changed := a.anim.Advance()
	changed = advanceNested(a.nestedTools) || changed
	if changed {
		a.Bump()
	}
	return changed
}

// restyleAnim implements [animRestyler]. It also reaches nested tools,
// which are not list entries of their own and therefore never receive
// the call directly.
func (a *AgentToolMessageItem) restyleAnim() {
	a.baseToolMessageItem.restyleAnim()
	for _, nested := range a.nestedTools {
		if ar, ok := nested.(animRestyler); ok {
			ar.restyleAnim()
		}
	}
}

// advanceNested advances every spinning animatable tool in tools and
// reports whether any of them changed.
func advanceNested(tools []ToolMessageItem) bool {
	changed := false
	for _, nestedTool := range tools {
		if s, ok := nestedTool.(Animatable); ok && s.Spinning() && s.Advance() {
			changed = true
		}
	}
	return changed
}

// NestedTools returns the nested tools.
func (a *AgentToolMessageItem) NestedTools() []ToolMessageItem {
	return a.nestedTools
}

// SetNestedTools sets the nested tools.
//
// SetNestedTools always bumps the version. The previous design
// deduped when the slice's length and element pointers were
// unchanged, but the live update path in internal/ui/model/ui.go
// mutates existing children in place (SetToolCall / SetResult on the
// same pointers) and then calls SetNestedTools with the same slice.
// Pointer-equality dedupe in that case skips the parent Bump even
// though the parent's rendered output (which embeds the children
// inline) has changed, leaving a stale parent entry in the list
// cache. Always bumping is cheap (one uint64 increment) and called
// at most once per agent event; in the rare case the slice is
// truly unchanged the worst case is one extra parent re-render
// while every child cache hit stays warm.
func (a *AgentToolMessageItem) SetNestedTools(tools []ToolMessageItem) {
	a.nestedTools = tools
	a.clearCache()
	a.Bump()
}

// AddNestedTool adds a nested tool.
func (a *AgentToolMessageItem) AddNestedTool(tool ToolMessageItem) {
	// Mark nested tools as simple (compact) rendering.
	if s, ok := tool.(Compactable); ok {
		s.SetCompact(true)
	}
	a.nestedTools = append(a.nestedTools, tool)
	a.clearCache()
	a.Bump()
}

// DispatchStatus reports what a dispatched subagent is up to. The second
// return is false for a synchronous agent call or a refused dispatch.
func (a *AgentToolMessageItem) DispatchStatus() (DispatchStatus, bool) {
	if a.dispatchLabel == "" || a.dispatchRefused() {
		return DispatchStatus{}, false
	}
	status := DispatchStatus{
		Label:    a.dispatchLabel,
		Running:  !a.dispatchSettled() && a.Status() != ToolStatusCanceled,
		Started:  a.dispatchStarted,
		Finished: a.dispatchReportedAt,
	}
	return status, true
}

// DispatchStatus describes what a dispatched subagent is up to.
type DispatchStatus struct {
	Label    string
	Running  bool
	Started  time.Time
	Finished time.Time // When its report landed; zero while running.
}

// AgentToolRenderContext renders agent tool messages.
type AgentToolRenderContext struct {
	agent *AgentToolMessageItem
}

// RenderTool implements the [ToolRenderer] interface.
func (r *AgentToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := cappedMessageWidth(width)
	if !opts.ToolCall.Finished && !opts.IsCanceled() && len(r.agent.nestedTools) == 0 {
		return pendingTool(sty, prettifyToolName(opts.ToolCall.Name), opts.Anim, opts.Compact)
	}

	var params agent.AgentParams
	_ = json.Unmarshal([]byte(opts.ToolCall.Input), &params)

	prompt := params.Prompt
	if !opts.ExpandedContent {
		prompt = strings.ReplaceAll(prompt, "\n", " ")
	}

	// A dispatch is named for the subagent it launched, so its header
	// pairs with the report item that arrives later under the same label.
	var header string
	if r.agent.dispatchLabel != "" {
		header = subagentHeader(sty, opts.Status, prettifyToolName(opts.ToolCall.Name), r.agent.dispatchLabel, dispatchRun(opts), cappedWidth, opts)
	} else {
		header = toolHeader(sty, opts.Status, "Agent", cappedWidth, opts)
	}
	if opts.Compact {
		return header
	}

	// Build the task tag and prompt.
	taskTag := sty.Tool.AgentTaskTag.Render("Task")
	taskTagWidth := lipgloss.Width(taskTag)

	// Calculate remaining width for prompt.
	remainingWidth := min(cappedWidth-taskTagWidth-3, maxTextWidth-taskTagWidth-3) // -3 for spacing

	promptText := sty.Tool.AgentPrompt.Width(remainingWidth).Render(prompt)

	header = lipgloss.JoinVertical(
		lipgloss.Left,
		header,
		"",
		lipgloss.JoinHorizontal(
			lipgloss.Left,
			taskTag,
			" ",
			promptText,
		),
	)

	// Build tree with nested tool calls.
	childTools := tree.Root(header)

	addNestedTools(sty, childTools, r.agent.nestedTools, remainingWidth, opts.ExpandedContent)

	// Build parts.
	var parts []string
	parts = append(parts, roundedTree(childTools, taskTagWidth-5).String())

	// Show animation if still running. A dispatch has its result the
	// moment the subagent starts, so it animates until the report lands
	// instead.
	stillRunning := !opts.HasResult()
	if r.agent.dispatchLabel != "" {
		stillRunning = !r.agent.dispatchSettled()
	}
	if stillRunning && !opts.IsCanceled() {
		parts = append(parts, "", opts.Anim.Render())
	}

	result := lipgloss.JoinVertical(lipgloss.Left, parts...)

	// Add body content when completed. A dispatch result only says the
	// subagent started, which is bookkeeping rather than output; its real
	// output arrives later as its own report item. An inline continuation is
	// a real result and keeps its body.
	if r.agent.dispatchLabel != "" && !r.agent.dispatchInline {
		return result
	}
	if opts.HasResult() && opts.Result.Content != "" {
		body := toolOutputMarkdownContent(sty, opts.Result.Content, cappedWidth-toolBodyLeftPaddingTotal, opts.ExpandedContent)
		return joinToolParts(result, body)
	}

	return result
}

// -----------------------------------------------------------------------------
// Agentic Fetch Tool
// -----------------------------------------------------------------------------

// AgenticFetchToolMessageItem is a message item that represents an agentic fetch tool call.
type AgenticFetchToolMessageItem struct {
	*baseToolMessageItem

	nestedTools []ToolMessageItem
}

var (
	_ ToolMessageItem     = (*AgenticFetchToolMessageItem)(nil)
	_ NestedToolContainer = (*AgenticFetchToolMessageItem)(nil)
)

// NewAgenticFetchToolMessageItem creates a new [AgenticFetchToolMessageItem].
func NewAgenticFetchToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) *AgenticFetchToolMessageItem {
	t := &AgenticFetchToolMessageItem{}
	t.baseToolMessageItem = newBaseToolMessageItem(sty, toolCall, result, &AgenticFetchToolRenderContext{fetch: t}, canceled)
	// For the agentic fetch tool we keep spinning until the tool call is finished.
	t.spinningFunc = func(state SpinningState) bool {
		return !state.HasResult() && !state.IsCanceled()
	}
	return t
}

// CarriesTurnTimer reports whether the fetch's spinner is showing, which is
// until its result lands.
func (a *AgenticFetchToolMessageItem) CarriesTurnTimer() bool {
	return a.result == nil && a.Status() != ToolStatusCanceled
}

// Advance implements [Animatable]. See [AgentToolMessageItem.Advance]
// for the parent-bump rationale; without an override the embedded base
// Advance would never advance the nested children.
func (a *AgenticFetchToolMessageItem) Advance() bool {
	if !a.CarriesTurnTimer() {
		return false
	}
	changed := a.anim.Advance()
	changed = advanceNested(a.nestedTools) || changed
	if changed {
		a.Bump()
	}
	return changed
}

// restyleAnim implements [animRestyler]. See
// [AgentToolMessageItem.restyleAnim] for the nested-tool rationale.
func (a *AgenticFetchToolMessageItem) restyleAnim() {
	a.baseToolMessageItem.restyleAnim()
	for _, nested := range a.nestedTools {
		if ar, ok := nested.(animRestyler); ok {
			ar.restyleAnim()
		}
	}
}

// NestedTools returns the nested tools.
func (a *AgenticFetchToolMessageItem) NestedTools() []ToolMessageItem {
	return a.nestedTools
}

// SetNestedTools sets the nested tools. Always bumps the version;
// see [AgentToolMessageItem.SetNestedTools] for the rationale.
func (a *AgenticFetchToolMessageItem) SetNestedTools(tools []ToolMessageItem) {
	a.nestedTools = tools
	a.clearCache()
	a.Bump()
}

// AddNestedTool adds a nested tool.
func (a *AgenticFetchToolMessageItem) AddNestedTool(tool ToolMessageItem) {
	// Mark nested tools as simple (compact) rendering.
	if s, ok := tool.(Compactable); ok {
		s.SetCompact(true)
	}
	a.nestedTools = append(a.nestedTools, tool)
	a.clearCache()
	a.Bump()
}

// AgenticFetchToolRenderContext renders agentic fetch tool messages.
type AgenticFetchToolRenderContext struct {
	fetch *AgenticFetchToolMessageItem
}

// agenticFetchParams matches tools.AgenticFetchParams.
type agenticFetchParams struct {
	URL    string `json:"url,omitempty"`
	Prompt string `json:"prompt"`
}

// RenderTool implements the [ToolRenderer] interface.
func (r *AgenticFetchToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := cappedMessageWidth(width)
	if !opts.ToolCall.Finished && !opts.IsCanceled() && len(r.fetch.nestedTools) == 0 {
		return pendingTool(sty, "Agentic Fetch", opts.Anim, opts.Compact)
	}

	var params agenticFetchParams
	_ = json.Unmarshal([]byte(opts.ToolCall.Input), &params)

	prompt := params.Prompt
	if !opts.ExpandedContent {
		prompt = strings.ReplaceAll(prompt, "\n", " ")
	}

	// Build header with optional URL param.
	var toolParams []string
	if params.URL != "" {
		toolParams = append(toolParams, params.URL)
	}

	if name := backgroundedName(opts); name != "" {
		toolParams = []string{subagentTarget(sty, name)}
	}
	header := toolHeader(sty, opts.Status, "Agentic Fetch", cappedWidth, opts, toolParams...)
	if opts.Compact {
		return header
	}

	// Build the prompt tag.
	promptTag := sty.Tool.AgenticFetchPromptTag.Render("Prompt")
	promptTagWidth := lipgloss.Width(promptTag)

	// Calculate remaining width for prompt text.
	remainingWidth := min(cappedWidth-promptTagWidth-3, maxTextWidth-promptTagWidth-3) // -3 for spacing

	promptText := sty.Tool.AgentPrompt.Width(remainingWidth).Render(prompt)

	header = lipgloss.JoinVertical(
		lipgloss.Left,
		header,
		"",
		lipgloss.JoinHorizontal(
			lipgloss.Left,
			promptTag,
			" ",
			promptText,
		),
	)

	// Build tree with nested tool calls.
	childTools := tree.Root(header)

	addNestedTools(sty, childTools, r.fetch.nestedTools, remainingWidth, opts.ExpandedContent)

	// Build parts.
	var parts []string
	parts = append(parts, roundedTree(childTools, promptTagWidth-5).String())

	// Show animation if still running.
	if !opts.HasResult() && !opts.IsCanceled() {
		parts = append(parts, "", opts.Anim.Render())
	}

	result := lipgloss.JoinVertical(lipgloss.Left, parts...)

	// Add body content when completed.
	if opts.HasResult() && opts.Result.Content != "" {
		body := toolOutputMarkdownContent(sty, opts.Result.Content, cappedWidth-toolBodyLeftPaddingTotal, opts.ExpandedContent)
		return joinToolParts(result, body)
	}

	return result
}

// collapsedNestedTools is how many of a subagent's latest tool calls show
// while its item is collapsed. Drawing every call made a busy subagent's
// item slower on each frame and taller than the screen.
const collapsedNestedTools = 10

// addNestedTools adds a subagent's tool calls to its tree, only the latest
// ones unless the item is expanded.
func addNestedTools(sty *styles.Styles, root *tree.Tree, nested []ToolMessageItem, width int, expanded bool) {
	if hidden := len(nested) - collapsedNestedTools; hidden > 0 && !expanded {
		root.Child(sty.Tool.ParamMain.Render(fmt.Sprintf("… %d earlier tool calls", hidden)))
		nested = nested[hidden:]
	}
	for _, tool := range nested {
		root.Child(tool.Render(width))
	}
}

// subagentRun is how a subagent runs, as far as a transcript header names
// it: the model it runs on and the reasoning level its call selected.
// Either may be unset, and the header then leaves it out.
type subagentRun struct {
	Model     string
	Reasoning string
}

// minRunWidth is the least width the run gets, a key and a start of its
// value. Under it the header names the subagent alone, as it did when the
// model was all it had.
const minRunWidth = 12

// minRunValueWidth is the least of a pair's value the header shows. A pair
// a cut would leave shorter is left out instead: "effort=…" says
// nothing.
const minRunValueWidth = 4

// subagentHeader renders "✓ Create Subagent → Betty date-impl (model=hyper/glm-5, effort=high)".
func subagentHeader(sty *styles.Styles, status ToolStatus, name, label string, run subagentRun, width int, opts *ToolRenderOpts) string {
	header := toolHeader(sty, status, name, width, opts, subagentTarget(sty, label))
	room := width - lipgloss.Width(header) - 1
	if room < minRunWidth {
		return header
	}
	text := run.headerText(room)
	if text == "" {
		return header
	}
	return header + " " + sty.Tool.ParamMain.Render(text)
}

// headerText is the run as "(model=hyper/glm-5, effort=high)" within
// width columns, or "" when no part of it fits. The model comes first and
// is cut rather than dropped. The reasoning level follows it whole or cut
// to minRunValueWidth or more of its value, and is left out when the width
// allows less.
func (r subagentRun) headerText(width int) string {
	var pairs []string
	if r.Model != "" {
		pairs = append(pairs, "model="+r.Model)
	}
	if r.Reasoning != "" {
		pairs = append(pairs, "effort="+r.Reasoning)
	}
	for len(pairs) > 0 {
		text := "(" + strings.Join(pairs, ", ") + ")"
		if lipgloss.Width(text) <= width {
			return text
		}
		// Truncation cuts the end of the text, so the last pair is the one
		// it shortens. It keeps shown columns.
		last := pairs[len(pairs)-1]
		shown := width - lipgloss.Width(text) + lipgloss.Width(last)
		if key, _, _ := strings.Cut(last, "="); shown >= len(key)+1+minRunValueWidth {
			return ansi.Truncate(text, width, "…")
		}
		pairs = pairs[:len(pairs)-1]
	}
	return ""
}

// jobReportName heads the report a finished background job sends.
const jobReportName = "Job Report"

// ReportTitle renders "Subagent Report → Name label", or "Job Report →
// label" for a background job, as a report's header does, for places that
// show a report without its status icon.
func ReportTitle(sty *styles.Styles, report message.SubAgentReport) string {
	if report.IsJob() {
		return sty.Tool.NameNormal.Render(jobReportName) + " " + jobTarget(sty, report.Label)
	}
	return sty.Tool.NameNormal.Render("Subagent Report") + " " + subagentTarget(sty, report.Label)
}

// jobTarget renders "→ label" for a background job, whose label is a
// command or description rather than a subagent's name.
func jobTarget(sty *styles.Styles, label string) string {
	return sty.Tool.MCPArrow.String() + " " + sty.Tool.AgentLabel.Render(label)
}

// subagentTarget renders "→ Name label", how every subagent header names one.
func subagentTarget(sty *styles.Styles, label string) string {
	return sty.Tool.MCPArrow.String() + " " + RenderSubagentName(sty, label)
}

// RenderSubagentName renders the accented first name apart from the label.
func RenderSubagentName(sty *styles.Styles, label string) string {
	first, rest := agent.SubagentDisplayName(label)
	if first == "" {
		return sty.Tool.AgentLabel.Render(rest)
	}
	return sty.Tool.AgentName.Render(first) + " " + sty.Tool.AgentLabel.Render(rest)
}

// backgroundedName is the name a blocking call took when it was backgrounded.
func backgroundedName(opts *ToolRenderOpts) string {
	if !opts.HasResult() || opts.Result.Metadata == "" {
		return ""
	}
	var meta agent.AgentBackgroundMetadata
	if json.Unmarshal([]byte(opts.Result.Metadata), &meta) != nil || !meta.Backgrounded {
		return ""
	}
	return meta.Label
}

// dispatchRun reads how a dispatch ran once its subagent started: the model
// it runs on, and the reasoning level the call selected, if it selected one.
func dispatchRun(opts *ToolRenderOpts) subagentRun {
	var meta agent.AgentDispatchResponseMetadata
	if opts.HasResult() {
		_ = json.Unmarshal([]byte(opts.Result.Metadata), &meta)
	}
	return subagentRun{Model: meta.RunModel, Reasoning: meta.Reasoning}
}

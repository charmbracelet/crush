package chat

import (
	"encoding/json"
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
	// NestedTools returns the nested calls held, which leaves out those
	// that [NestedToolContainer.DroppedNestedTool] reports.
	NestedTools() []ToolMessageItem
	SetNestedTools(tools []ToolMessageItem)
	AddNestedTool(tool ToolMessageItem)
	// DroppedNestedTool reports whether a call of a message was let
	// go, as a collapsed item only shows the latest ones.
	DroppedNestedTool(messageID, callID string) bool
	// MissingNestedTools reports whether the item is expanded but lacks
	// calls it let go.
	MissingNestedTools() bool
	// RestoreNestedTools adds tools, every nested call as stored, to those
	// held. Held ones are kept over their stored version.
	RestoreNestedTools(tools []ToolMessageItem)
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

// CompactTranscript strips msgs, the transcript of an agent session, in place
// down to what nested tools show: the calls, and results without their output.
func CompactTranscript(msgs []message.Message) {
	for i := range msgs {
		var parts []message.ContentPart
		for _, part := range msgs[i].Parts {
			switch part := part.(type) {
			case message.ToolCall, message.Finish:
				parts = append(parts, part)
			case message.ToolResult:
				part.Content, part.Data = "", ""
				parts = append(parts, part)
			}
		}
		msgs[i].Parts = parts
	}
}

// AgentToolMessageItem is a message item that represents an agent tool call.
type AgentToolMessageItem struct {
	nestingToolItem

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
	// dispatchInterrupted means Crush closed before the subagent reported.
	dispatchInterrupted bool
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
	a.dispatchInterrupted = false
	a.dispatchStarted = time.Now()
	a.dispatchReportedAt = time.Time{}
	a.clearCache()
	a.Bump()
}

// MarkDispatchReported records that the dispatched subagent reported back at
// the given time, which stops the item's spinner.
func (a *AgentToolMessageItem) MarkDispatchReported(at time.Time) { a.settleDispatch(false, at) }

// MarkDispatchInterrupted marks the subagent as cut off, not finished.
func (a *AgentToolMessageItem) MarkDispatchInterrupted(at time.Time) { a.settleDispatch(true, at) }

func (a *AgentToolMessageItem) settleDispatch(interrupted bool, at time.Time) {
	if a.dispatchReported && a.dispatchInterrupted == interrupted && a.dispatchReportedAt.Equal(at) {
		return
	}
	a.dispatchReported = true
	a.dispatchInterrupted = interrupted
	a.dispatchReportedAt = at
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
func (a *AgentToolMessageItem) Advance() bool { return a.CarriesTurnTimer() && a.advance() }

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

		Interrupted: a.dispatchInterrupted,
	}
	return status, true
}

// DispatchStatus describes what a dispatched subagent is up to.
type DispatchStatus struct {
	Label    string
	Running  bool
	Started  time.Time
	Finished time.Time // When its report landed; zero while running.
	// Interrupted is set when Crush closed before it reported.
	Interrupted bool
}

// AgentToolRenderContext renders agent tool messages.
type AgentToolRenderContext struct {
	agent *AgentToolMessageItem
}

// RenderTool implements the [ToolRenderer] interface.
func (r *AgentToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := cappedMessageWidth(width)
	if !opts.ToolCall.Finished && !opts.IsCanceled() && r.agent.count() == 0 {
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
		status := opts.Status
		if r.agent.dispatchInterrupted {
			status = ToolStatusCanceled
		}
		header = subagentHeader(sty, status, prettifyToolName(opts.ToolCall.Name), r.agent.dispatchLabel, dispatchRunModel(opts), cappedWidth, opts)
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

	r.agent.addTo(sty, childTools, remainingWidth, opts.ExpandedContent)

	// Build parts.
	var parts []string
	parts = append(parts, roundedTree(childTools, taskTagWidth-5).String())

	// A dispatch has its result the moment the subagent starts, so it
	// spins until the report lands instead.
	if opts.IsSpinning {
		parts = append(parts, "", opts.Anim.Render())
	}
	if r.agent.dispatchInterrupted {
		parts = append(parts, "", sty.Tool.StateCancelled.Render("Interrupted."))
	}

	result := lipgloss.JoinVertical(lipgloss.Left, parts...)

	// Add body content when completed. A dispatch result only says the
	// subagent started, which is bookkeeping rather than output; its real
	// output arrives later as its own report item. An inline continuation is
	// a real result and keeps its body.
	if r.agent.dispatchLabel != "" && !r.agent.dispatchInline {
		return result
	}
	if opts.HasResult() && opts.Result.Content != "" && !blockedByHook(opts.Result.Metadata) {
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
	nestingToolItem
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

// Advance implements [Animatable].
func (a *AgenticFetchToolMessageItem) Advance() bool { return a.CarriesTurnTimer() && a.advance() }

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
	if !opts.ToolCall.Finished && !opts.IsCanceled() && r.fetch.count() == 0 {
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

	r.fetch.addTo(sty, childTools, remainingWidth, opts.ExpandedContent)

	// Build parts.
	var parts []string
	parts = append(parts, roundedTree(childTools, promptTagWidth-5).String())

	if opts.IsSpinning {
		parts = append(parts, "", opts.Anim.Render())
	}

	result := lipgloss.JoinVertical(lipgloss.Left, parts...)

	// Add body content when completed.
	if opts.HasResult() && opts.Result.Content != "" && !blockedByHook(opts.Result.Metadata) {
		body := toolOutputMarkdownContent(sty, opts.Result.Content, cappedWidth-toolBodyLeftPaddingTotal, opts.ExpandedContent)
		return joinToolParts(result, body)
	}

	return result
}

// subagentHeader renders "✓ Create Subagent → Betty date-impl (model=hyper/glm-5)", truncating the model rather than dropping it.
func subagentHeader(sty *styles.Styles, status ToolStatus, name, label, model string, width int, opts *ToolRenderOpts) string {
	header := toolHeader(sty, status, name, width, opts, subagentTarget(sty, label))
	const minModelWidth = 12
	room := width - lipgloss.Width(header) - 1
	if model == "" || room < minModelWidth {
		return header
	}
	return header + " " + sty.Tool.ParamMain.Render(ansi.Truncate("(model="+model+")", room, "…)"))
}

// jobReportName heads the report a finished background job sends.
const jobReportName = "Job Report"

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

// dispatchRunModel reads the model a dispatch recorded once its subagent started.
func dispatchRunModel(opts *ToolRenderOpts) string {
	var meta agent.AgentDispatchResponseMetadata
	if opts.HasResult() {
		_ = json.Unmarshal([]byte(opts.Result.Metadata), &meta)
	}
	return meta.RunModel
}

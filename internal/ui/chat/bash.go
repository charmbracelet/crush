package chat

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

// -----------------------------------------------------------------------------
// Bash Tool
// -----------------------------------------------------------------------------

// BashToolMessageItem is a message item that represents a bash tool call.
type BashToolMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*BashToolMessageItem)(nil)

// NewBashToolMessageItem creates a new [BashToolMessageItem].
func NewBashToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
	workingDir string,
) ToolMessageItem {
	base := newBaseToolMessageItem(sty, toolCall, result, &BashToolRenderContext{workingDir: workingDir}, canceled)
	return &BashToolMessageItem{baseToolMessageItem: base}
}

// BashToolRenderContext renders bash tool messages.
type BashToolRenderContext struct {
	workingDir string
}

// RenderTool implements the [ToolRenderer] interface.
func (b *BashToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := cappedMessageWidth(width)
	if opts.IsStreamingInput() {
		return truncateToWidth(pendingTool(sty, "Bash", opts.Anim, opts.Compact), cappedWidth)
	}

	var params tools.BashParams
	if err := json.Unmarshal([]byte(opts.ToolCall.Input), &params); err != nil {
		params.Command = "failed to parse command"
	}

	// Check if this is a background job.
	var meta tools.BashResponseMetadata
	if opts.HasResult() {
		_ = json.Unmarshal([]byte(opts.Result.Metadata), &meta)
	}

	cwd := cwdHint(b.workingDir, cmp.Or(meta.WorkingDirectory, params.WorkingDir), params.Command)

	if meta.Background {
		description := withCwd(cmp.Or(meta.Description, params.Command), cwd)
		content := "Command: " + params.Command + "\n" + opts.Result.Content
		return renderJobTool(sty, opts, cappedWidth, "Start", meta.ShellID, description, content)
	}

	cmd := params.Command
	if opts.Compact {
		cmd = singleLine(cmd)
	}
	cmd = strings.ReplaceAll(cmd, "\t", "    ")
	cmd = common.StripBashDisplayPrefix(cmd, b.workingDir)
	if highlighted, err := common.SyntaxHighlightLexerName(sty, cmd, "bash", nil); err == nil {
		cmd = highlighted
	}

	var options []string
	if cwd != "" {
		options = append(options, "cwd", cwd)
	}
	if params.RunInBackground {
		options = append(options, "background", "true")
	}

	header := bashHeader(sty, opts, cappedWidth, params.Description, cmd, options)
	if opts.Compact {
		return header
	}

	if live, ok := toolLiveOutputContent(sty, opts, cappedWidth); ok {
		return joinToolParts(header, live)
	}

	if block, ok := toolStateBlock(sty, opts, cappedWidth, header); ok {
		return block
	}

	if !opts.HasResult() {
		return header
	}

	output := tools.BashDisplayOutput(opts.Result.Content, meta)
	if output == "" {
		return header
	}

	bodyWidth := cappedWidth - toolBodyLeftPaddingTotal
	body := sty.Tool.Body.Render(toolOutputPlainContent(sty, output, bodyWidth, opts.ExpandedContent))
	return joinToolParts(header, body)
}

// bashHeader leads with the model's description, when there is one, and puts
// the command below it. The command always wraps and is never truncated.
func bashHeader(sty *styles.Styles, opts *ToolRenderOpts, width int, description, cmd string, options []string) string {
	description = strings.ReplaceAll(strings.TrimSpace(description), "\t", "    ")
	showDescription := description != "" && !opts.Compact

	cmdOpts := *opts
	cmdOpts.ExpandedContent = true
	lead, leadOpts := cmd, &cmdOpts
	if showDescription {
		if !opts.ExpandedContent {
			description, _, _ = strings.Cut(description, "\n")
		}
		lead, leadOpts = sty.Tool.Description.Render(description), opts
	}

	header := toolHeader(sty, opts.Status, "Bash", width, leadOpts, append([]string{lead}, options...)...)
	if !showDescription {
		return header
	}
	// The command sits below the description, in the output's column.
	indent := toolBodyLeftPaddingTotal
	return header + "\n\n" + indentLines(toolParamList(sty, cmd, nil, width-indent, &cmdOpts), indent)
}

// singleLine joins a multi-line command onto one line, dropping each
// continuation line's indent. A subagent's tool calls are one line each,
// and a heredoc or inline script would otherwise spill its first lines into
// the tree before the truncation hides the rest.
func singleLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	return strings.Join(slices.DeleteFunc(lines, func(l string) bool { return l == "" }), " ")
}

// cwdHint returns where a command ran, relative to the workspace, or "" when
// it ran in the workspace or the command itself starts with a cd.
func cwdHint(workspace, dir, command string) string {
	if dir == "" || workspace == "" {
		return ""
	}
	if strings.HasPrefix(strings.TrimSpace(common.StripBashDisplayPrefix(command, workspace)), "cd ") {
		return ""
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(workspace, dir)
	}
	rel, err := filepath.Rel(workspace, dir)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// withCwd appends a "(cwd=dir)" hint to a job description.
func withCwd(description, cwd string) string {
	if cwd == "" {
		return description
	}
	return strings.TrimSpace(description + " (cwd=" + cwd + ")")
}

// -----------------------------------------------------------------------------
// Job Output Tool
// -----------------------------------------------------------------------------

// JobOutputToolMessageItem is a message item for job_output tool calls.
type JobOutputToolMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*JobOutputToolMessageItem)(nil)

// NewJobOutputToolMessageItem creates a new [JobOutputToolMessageItem].
func NewJobOutputToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
	workingDir string,
) ToolMessageItem {
	return newBaseToolMessageItem(sty, toolCall, result, &JobOutputToolRenderContext{workingDir: workingDir}, canceled)
}

// JobOutputToolRenderContext renders job_output tool messages.
type JobOutputToolRenderContext struct {
	workingDir string
}

// RenderTool implements the [ToolRenderer] interface.
func (j *JobOutputToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := cappedMessageWidth(width)
	if opts.IsStreamingInput() {
		return truncateToWidth(pendingTool(sty, "Job", opts.Anim, opts.Compact), cappedWidth)
	}

	var params tools.JobOutputParams
	if err := json.Unmarshal([]byte(opts.ToolCall.Input), &params); err != nil {
		return toolErrorContent(sty, &message.ToolResult{Content: "Invalid parameters"}, cappedWidth)
	}

	var description string
	if opts.HasResult() && opts.Result.Metadata != "" {
		var meta tools.JobOutputResponseMetadata
		if err := json.Unmarshal([]byte(opts.Result.Metadata), &meta); err == nil {
			cwd := cwdHint(j.workingDir, meta.WorkingDirectory, meta.Command)
			description = withCwd(cmp.Or(meta.Description, meta.Command), cwd)
		}
	}

	content := ""
	if opts.HasResult() {
		content = opts.Result.Content
	}
	return renderJobTool(sty, opts, cappedWidth, "Output", params.ShellID, description, content)
}

// -----------------------------------------------------------------------------
// Job Kill Tool
// -----------------------------------------------------------------------------

// JobKillToolMessageItem is a message item for job_kill tool calls.
type JobKillToolMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*JobKillToolMessageItem)(nil)

// NewJobKillToolMessageItem creates a new [JobKillToolMessageItem].
func NewJobKillToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) ToolMessageItem {
	return newBaseToolMessageItem(sty, toolCall, result, &JobKillToolRenderContext{}, canceled)
}

// JobKillToolRenderContext renders job_kill tool messages.
type JobKillToolRenderContext struct{}

// RenderTool implements the [ToolRenderer] interface.
func (j *JobKillToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := cappedMessageWidth(width)
	if opts.IsStreamingInput() {
		return truncateToWidth(pendingTool(sty, "Job", opts.Anim, opts.Compact), cappedWidth)
	}

	var params tools.JobKillParams
	if err := json.Unmarshal([]byte(opts.ToolCall.Input), &params); err != nil {
		return toolErrorContent(sty, &message.ToolResult{Content: "Invalid parameters"}, cappedWidth)
	}

	var description string
	if opts.HasResult() && opts.Result.Metadata != "" {
		var meta tools.JobKillResponseMetadata
		if err := json.Unmarshal([]byte(opts.Result.Metadata), &meta); err == nil {
			description = cmp.Or(meta.Description, meta.Command)
		}
	}

	content := ""
	if opts.HasResult() {
		content = opts.Result.Content
	}
	return renderJobTool(sty, opts, cappedWidth, "Kill", params.ShellID, description, content)
}

// -----------------------------------------------------------------------------
// Job List Tool
// -----------------------------------------------------------------------------

// JobListToolMessageItem is a message item for job_list tool calls.
type JobListToolMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*JobListToolMessageItem)(nil)

// NewJobListToolMessageItem creates a new [JobListToolMessageItem].
func NewJobListToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) ToolMessageItem {
	return newBaseToolMessageItem(sty, toolCall, result, &JobListToolRenderContext{}, canceled)
}

// JobListToolRenderContext renders job_list tool messages.
type JobListToolRenderContext struct{}

// RenderTool implements the [ToolRenderer] interface.
func (j *JobListToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := cappedMessageWidth(width)
	if opts.IsStreamingInput() {
		return pendingTool(sty, "Job", opts.Anim, opts.Compact)
	}

	var description, content string
	if opts.HasResult() {
		content = opts.Result.Content
		var meta tools.JobListResponseMetadata
		if opts.Result.Metadata != "" && json.Unmarshal([]byte(opts.Result.Metadata), &meta) == nil {
			description = jobListSummary(meta.Jobs)
		}
	}
	return renderJobTool(sty, opts, cappedWidth, "List", "", description, content)
}

// jobListSummary counts the running and finished jobs in a job_list result.
func jobListSummary(jobs []tools.JobListEntry) string {
	running := 0
	for _, job := range jobs {
		if job.Running {
			running++
		}
	}
	return fmt.Sprintf("%d running, %d finished", running, len(jobs)-running)
}

// renderJobTool renders a job-related tool with the common pattern:
// header → nested check → early state → body.
func renderJobTool(sty *styles.Styles, opts *ToolRenderOpts, width int, action, shellID, description, content string) string {
	header := jobHeader(sty, opts, action, shellID, description, width)
	if opts.Compact {
		return header
	}

	if live, ok := toolLiveOutputContent(sty, opts, width); ok {
		return joinToolParts(header, live)
	}

	if block, ok := toolStateBlock(sty, opts, width, header); ok {
		return block
	}

	if content == "" {
		return header
	}

	bodyWidth := width - toolBodyLeftPaddingTotal
	body := sty.Tool.Body.Render(toolOutputPlainContent(sty, content, bodyWidth, opts.ExpandedContent))
	return joinToolParts(header, body)
}

// renderTerminalTool renders an interactive terminal session row using
// the same pattern as [renderJobTool].
func renderTerminalTool(sty *styles.Styles, opts *ToolRenderOpts, width int, action, sessionID, description, content string) string {
	header := terminalHeader(sty, opts, action, sessionID, description, width)
	if opts.Compact {
		return header
	}

	if live, ok := toolLiveOutputContent(sty, opts, width); ok {
		return joinToolParts(header, live)
	}

	if block, ok := toolStateBlock(sty, opts, width, header); ok {
		return block
	}

	if content == "" {
		return header
	}

	bodyWidth := width - toolBodyLeftPaddingTotal
	body := sty.Tool.Body.Render(toolOutputPlainContent(sty, content, bodyWidth, opts.ExpandedContent))
	return joinToolParts(header, body)
}

// terminalHeader builds the header for interactive terminal sessions:
// "● Terminal Write ID <id> <detail>", with the action chip colored by
// what the agent did to the session.
func terminalHeader(sty *styles.Styles, opts *ToolRenderOpts, action, sessionID, description string, width int) string {
	icon := toolDot(sty, opts.Status, opts)
	label := sty.Tool.JobToolName.Render("Terminal")
	actionPart := terminalActionStyle(sty, action).Render(terminalActionLabel(action))
	prefix := fmt.Sprintf("%s %s %s %s", icon, label, actionPart, sty.Tool.JobPID.Render("ID "+sessionID))

	if description == "" {
		return prefix
	}

	prefixWidth := lipgloss.Width(prefix)
	availableWidth := width - prefixWidth - 1
	if availableWidth < 10 {
		return prefix
	}

	truncatedDesc := ansi.Truncate(description, availableWidth, "…")
	return prefix + " " + sty.Tool.JobDescription.Render(truncatedDesc)
}

// terminalActionStyle picks the header style for a terminal action. Start
// is green, write and paste carry the info accent, read stays muted, and
// kill is red.
func terminalActionStyle(sty *styles.Styles, action string) lipgloss.Style {
	switch action {
	case "start":
		return sty.Tool.TerminalActionStart
	case "write", "paste":
		return sty.Tool.TerminalActionWrite
	case "read":
		return sty.Tool.TerminalActionRead
	case "kill":
		return sty.Tool.TerminalActionKill
	default:
		return sty.Tool.JobAction
	}
}

// minJobPrefixWidth is the least of a job header's prefix ("● Job (…")
// worth keeping beside its duration when the column is too narrow for both.
const minJobPrefixWidth = 8

// jobHeader builds a header for job-related tools.
// Format: "● Job (Action) PID shellID description...", without the PID
// part when shellID is empty.
// A long-running call shows its duration, like every other tool header:
// "description... (took=3s)".
func jobHeader(sty *styles.Styles, opts *ToolRenderOpts, action, shellID, description string, width int) string {
	icon := toolDot(sty, opts.Status, opts)
	jobPart := sty.Tool.JobToolName.Render("Job")
	actionPart := sty.Tool.JobAction.Render("(" + action + ")")
	prefix := fmt.Sprintf("%s %s %s", icon, jobPart, actionPart)
	if shellID != "" {
		prefix += " " + sty.Tool.JobPID.Render("PID "+shellID)
	}

	// Match the other headers: the duration shows once the call has
	// taken long enough to matter, and never loses its place to a
	// long description.
	var took string
	if opts.Elapsed >= toolTimerThreshold {
		took = " " + sty.Tool.ParamMain.Render("(took="+common.FormatDuration(opts.Elapsed)+")")
	}

	// In a column too narrow for the whole prefix, cut the prefix rather
	// than the duration, unless too little of the prefix would remain.
	if lipgloss.Width(prefix+took) > width {
		if room := width - lipgloss.Width(took); took != "" && room >= minJobPrefixWidth {
			return ansi.Truncate(prefix, room, "…") + took
		}
		return ansi.Truncate(prefix+took, max(1, width), "…")
	}
	if description == "" {
		return prefix + took
	}

	availableWidth := width - lipgloss.Width(prefix+took) - 1
	if availableWidth < 10 {
		return prefix + took
	}

	truncatedDesc := ansi.Truncate(description, availableWidth, "…")
	return prefix + " " + sty.Tool.JobDescription.Render(truncatedDesc) + took
}

// joinToolParts joins header and body with a blank line separator, or returns
// just the header when there is no body.
func joinToolParts(header, body string) string {
	if body == "" {
		return header
	}
	return strings.Join([]string{header, "", body}, "\n")
}

// toolLiveOutputContent renders output streamed while a tool is still
// running. When collapsed it shows the newest lines rather than the first,
// since those are the ones still changing. Returns false when there is a
// result or no visible live output yet.
func toolLiveOutputContent(sty *styles.Styles, opts *ToolRenderOpts, width int) (string, bool) {
	if opts.HasResult() || opts.LiveOutput == "" || opts.Status != ToolStatusRunning {
		return "", false
	}
	bodyWidth := width - toolBodyLeftPaddingTotal
	content := renderPlainToolOutput(sty, opts.LiveOutput, bodyWidth, opts.ExpandedContent, true)
	if content == "" {
		return "", false
	}
	return sty.Tool.Body.Render(content), true
}

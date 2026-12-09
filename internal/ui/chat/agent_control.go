package chat

import (
	"encoding/json"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/x/ansi"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// NewAgentControlToolMessageItem renders agent_send, agent_status, and agent_stop.
func NewAgentControlToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) ToolMessageItem {
	return newBaseToolMessageItem(sty, toolCall, result, &AgentControlToolRenderContext{}, canceled)
}

// AgentControlToolRenderContext renders calls addressed to a subagent.
type AgentControlToolRenderContext struct{}

// RenderTool implements the [ToolRenderer] interface.
func (r *AgentControlToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := cappedMessageWidth(width)
	name := prettifyToolName(opts.ToolCall.Name)
	if opts.IsStreamingInput() {
		return pendingTool(sty, name, opts.Anim, opts.Compact)
	}

	label, prose := agentControlParts(opts.ToolCall)
	var header string
	if label != "" {
		header = subagentHeader(sty, opts.Status, name, label, sendRun(opts), cappedWidth, opts)
	} else {
		header = toolHeader(sty, opts.Status, name, cappedWidth, opts)
	}
	if opts.Compact {
		return header
	}

	if earlyState, ok := toolEarlyStateContent(sty, opts, cappedWidth); ok {
		return joinToolParts(header, earlyState)
	}

	bodyWidth := cappedWidth - toolBodyLeftPaddingTotal
	if prose != "" {
		return joinToolParts(header, sty.Tool.Body.Render(agentMessageContent(sty, prose, bodyWidth, opts.ExpandedContent)))
	}
	if rows := agentStatusRows(sty, opts.Result, bodyWidth); rows != "" {
		return joinToolParts(header, sty.Tool.Body.Render(rows))
	}
	if opts.HasResult() && opts.Result.Content != "" {
		body := renderToolResultTextContent(sty, opts.Result.Content, toolResultContentWidths{Body: bodyWidth, Diff: cappedWidth}, opts.ExpandedContent)
		return joinToolParts(header, body)
	}
	return header
}

// sendRun is how a follow-up moved its subagent, if it did: to another
// model, another reasoning level, or both.
func sendRun(opts *ToolRenderOpts) subagentRun {
	if opts.ToolCall.Name != agent.AgentSendToolName || !opts.HasResult() || opts.Result.Metadata == "" {
		return subagentRun{}
	}
	var meta agent.AgentSendResponseMetadata
	if json.Unmarshal([]byte(opts.Result.Metadata), &meta) != nil {
		return subagentRun{}
	}
	return subagentRun{Model: meta.RunModel, Reasoning: meta.Reasoning}
}

// agentControlParts returns the addressed label and the prose to show: a message, a stop reason, or none.
func agentControlParts(tc message.ToolCall) (label, prose string) {
	switch tc.Name {
	case agent.AgentSendToolName:
		var p agent.AgentSendParams
		_ = json.Unmarshal([]byte(tc.Input), &p)
		return p.Label, p.Message
	case agent.AgentStopToolName:
		var p agent.AgentStopParams
		_ = json.Unmarshal([]byte(tc.Input), &p)
		return p.Label, p.Reason
	default:
		var p agent.AgentStatusParams
		_ = json.Unmarshal([]byte(tc.Input), &p)
		return p.Label, ""
	}
}

// agentMessageContent wraps prose and collapses it like tool output.
func agentMessageContent(sty *styles.Styles, text string, width int, expanded bool) string {
	width = min(width, maxTextWidth)
	lines := strings.Split(sty.Tool.AgentMessage.Width(width).Render(strings.TrimSpace(text)), "\n")
	maxLines := collapsedMaxLines(len(lines))
	if expanded || len(lines) <= maxLines {
		return strings.Join(lines, "\n")
	}
	// The hint takes the prose's own style rather than the tool-output
	// truncation bar, whose background stood out under unshaded text.
	hidden := sty.Tool.AgentMessage.
		Render(fmt.Sprintf(assistantMessageTruncateFormat, len(lines)-maxLines))
	return strings.Join(append(lines[:maxLines], hidden), "\n")
}

// agentStatusRows draws an agent_status result as one aligned row per
// subagent, or returns "" when the result carries no status metadata.
func agentStatusRows(sty *styles.Styles, result *message.ToolResult, width int) string {
	var meta agent.AgentStatusResponseMetadata
	if result == nil || json.Unmarshal([]byte(result.Metadata), &meta) != nil || len(meta.Agents) == 0 {
		return ""
	}
	names := make([]string, len(meta.Agents))
	nameWidth := 0
	for i, a := range meta.Agents {
		names[i] = RenderSubagentName(sty, a.Label)
		nameWidth = max(nameWidth, lipgloss.Width(names[i]))
	}
	rows := make([]string, len(meta.Agents))
	for i, a := range meta.Agents {
		state := string(a.State)
		if a.Detail != "" {
			state += " (" + a.Detail + ")"
		}
		if a.Timing != "" {
			state += " " + a.Timing
		}
		facts := []string{state, toolCallCount(a.ToolCalls)}
		if a.Access == "write" {
			facts = append(facts, "can write")
		}
		if a.Cost > 0 {
			facts = append(facts, fmt.Sprintf("$%.2f", a.Cost))
		}
		row := fmt.Sprintf("%s %s  %s",
			agentStateIcon(sty, a.State),
			names[i]+strings.Repeat(" ", nameWidth-lipgloss.Width(names[i])),
			sty.Tool.ParamMain.Render(strings.Join(facts, " · ")),
		)
		rows[i] = ansi.Truncate(row, width, "…")
	}
	return strings.Join(rows, "\n")
}

func toolCallCount(n int) string {
	if n == 1 {
		return "1 tool call"
	}
	return fmt.Sprintf("%d tool calls", n)
}

func agentStateIcon(sty *styles.Styles, state agent.SubagentState) string {
	switch state {
	case agent.SubagentFinished:
		return toolIcon(sty, ToolStatusSuccess)
	case agent.SubagentRunning, agent.SubagentStopping:
		return toolIcon(sty, ToolStatusRunning)
	case agent.SubagentStopped:
		return toolIcon(sty, ToolStatusCanceled)
	default:
		return toolIcon(sty, ToolStatusError)
	}
}

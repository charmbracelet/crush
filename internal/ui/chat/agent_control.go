package chat

import (
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/ui/styles"
)

// agentStateIcon renders the icon for a subagent's state.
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

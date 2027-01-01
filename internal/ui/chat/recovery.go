package chat

import (
	"strings"

	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

func recoveryID(messageID string) string { return messageID + ":recovery" }

// NewRecoveryItem creates the line under a prompt that says what became of
// the work a restart cut off.
func NewRecoveryItem(sty *styles.Styles, messageID string, recovery message.Recovery) MessageItem {
	return newInfoLineItem(sty, recoveryID(messageID), func(width int) string {
		return recoveryLine(sty, recovery, width)
	})
}

func recoveryLine(sty *styles.Styles, recovery message.Recovery, width int) string {
	var resumed, stopped []string
	for _, item := range recovery.Items {
		name := RenderWorkLabel(sty, item.Label, item.IsJob())
		if item.Resumable {
			resumed = append(resumed, name)
		} else {
			stopped = append(stopped, name)
		}
	}
	subtle := sty.Messages.RecoveryText
	comma := subtle.Render(", ")
	icon := styles.LoadingIcon
	var parts []string
	if len(resumed) > 0 {
		parts = append(parts, subtle.Render("Resumed ")+strings.Join(resumed, comma))
	} else {
		icon = styles.ToolError
	}
	if len(stopped) > 0 {
		parts = append(parts, subtle.Render("Stopped ")+strings.Join(stopped, comma))
	}
	line := sty.Messages.RecoveryIcon.Render(icon) + " " + strings.Join(parts, subtle.Render(" · "))
	return common.Section(sty, ansi.Truncate(line, width, "…"), width)
}

// RenderWorkLabel names a subagent or job the way its tool call does.
func RenderWorkLabel(sty *styles.Styles, label string, job bool) string {
	if job {
		return sty.Tool.AgentLabel.Render(label)
	}
	return RenderSubagentName(sty, label)
}

package message

import (
	"fmt"
	"strings"
)

// InterruptedWork is a subagent or job cut off when Crush closed.
type InterruptedWork struct {
	// Label is the subagent's name, or a job's one-line description.
	Label string `json:"label"`
	// Job is the background shell's ID, empty for a subagent.
	Job string `json:"job,omitempty"`
	// Command is what the job ran.
	Command string `json:"command,omitempty"`
	// Resumable means it will resume or, in a stored [Recovery], did.
	Resumable bool `json:"resumable,omitempty"`
	// ReadOnly marks the only subagents plan mode may resume.
	ReadOnly bool `json:"read_only,omitempty"`
	// Instance is the Crush a job ran in, as job IDs repeat between them.
	Instance string `json:"instance,omitempty"`
}

// IsJob reports whether this is a background job rather than a subagent.
func (w InterruptedWork) IsJob() bool { return w.Job != "" }

// Recovery is what the first prompt after a restart did with cut-off work.
type Recovery struct {
	Items []InterruptedWork `json:"items"`
	// Instance is the running Crush that resumed the subagents.
	Instance string `json:"instance,omitempty"`
}

// Recovery returns what the message's prompt picked up again, or nil.
func (m *Message) Recovery() *Recovery { return m.Content().Recovery }

// PromptText is the recovery as the model reads it, ahead of the prompt.
func (r Recovery) PromptText() string {
	var resumed, stopped, jobs []string
	for _, item := range r.Items {
		switch {
		case item.IsJob():
			jobs = append(jobs, fmt.Sprintf("- job %s: %s", item.Job, item.Command))
		case item.Resumable:
			resumed = append(resumed, item.Label)
		default:
			stopped = append(stopped, item.Label)
		}
	}
	var sb strings.Builder
	sb.WriteString("<system_reminder>\nCrush restarted and cut off background work. The user already knows.\n")
	if len(resumed) > 0 {
		fmt.Fprintf(&sb, "Resumed subagents, which will report: %s. If the message below makes one pointless, stop it with the agent_stop tool.\n", strings.Join(resumed, ", "))
	}
	if len(stopped) > 0 {
		fmt.Fprintf(&sb, "Stopped subagents, which will not report: %s.\n", strings.Join(stopped, ", "))
	}
	if len(jobs) > 0 {
		fmt.Fprintf(&sb, "Killed jobs, which will not report. Rerun one only if it is still needed and safe to repeat:\n%s\n", strings.Join(jobs, "\n"))
	}
	sb.WriteString("</system_reminder>\n\n")
	return sb.String()
}

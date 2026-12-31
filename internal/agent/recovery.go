package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lock"
	"github.com/charmbracelet/crush/internal/message"
)

const resumePrompt = "Crush restarted and killed your background jobs. " +
	"Your last step may be half done, so check it first. Then finish the task and report as asked."

// Interrupted lists the subagents and jobs in a transcript that were cut off
// when their Crush closed. busy reports which subagents run in this process.
func Interrupted(msgs []message.Message, dataDir string, busy func(messageID, callID string) bool) []message.InterruptedWork {
	agents, jobs := cutOff(msgs, liveInstances(dataDir), busy)
	work := make([]message.InterruptedWork, len(agents))
	for i, record := range agents {
		work[i] = record.work()
	}
	return append(work, jobs...)
}

func (r *dispatchRecord) work() message.InterruptedWork {
	return message.InterruptedWork{
		Label: r.Label,
		// One without an instance may be from long ago.
		Resumable: r.Instance != "" && r.rebuildable(),
		ReadOnly:  r.ReadOnly,
	}
}

// cutOff is [Interrupted] with the records needed to resume the subagents.
func cutOff(msgs []message.Message, live []string, busy func(messageID, callID string) bool) (agents []*dispatchRecord, jobs []message.InterruptedWork) {
	records := dispatchHistory(msgs)
	for _, label := range records.order {
		record, ok := records.byLabel[label]
		if ok && record.Open && !slices.Contains(live, record.Instance) && !busy(record.MessageID, record.CallID) {
			agents = append(agents, record)
		}
	}
	for _, job := range openJobs(msgs) {
		if !slices.Contains(live, job.Instance) {
			jobs = append(jobs, job)
		}
	}
	return agents, jobs
}

// openJobs returns the jobs with no sign of finishing. Ones without an
// instance are skipped, as every old session has some.
func openJobs(msgs []message.Message) []message.InterruptedWork {
	var open []message.InterruptedWork
	closeJob := func(id, instance string) {
		for i, job := range slices.Backward(open) {
			if job.Job == id && (instance == "" || job.Instance == instance) {
				open = slices.Delete(open, i, i+1)
				return
			}
		}
	}
	commands := map[string]string{}
	for _, msg := range msgs {
		for _, call := range msg.ToolCalls() {
			var params tools.BashParams
			if call.Name == tools.BashToolName && json.Unmarshal([]byte(call.Input), &params) == nil {
				commands[call.ID] = params.Command
			}
		}
		for _, result := range msg.ToolResults() {
			// A kill still counts when the job was slow to exit.
			if result.Metadata == "" || result.IsError && result.Name != tools.JobKillToolName {
				continue
			}
			switch result.Name {
			case tools.BashToolName:
				var meta tools.BashResponseMetadata
				if json.Unmarshal([]byte(result.Metadata), &meta) != nil || meta.ShellID == "" || meta.Instance == "" {
					continue
				}
				command := commands[result.ToolCallID]
				open = append(open, message.InterruptedWork{
					Label:    tools.JobName(meta.Description, command),
					Job:      meta.ShellID,
					Command:  command,
					Instance: meta.Instance,
				})
			case tools.JobKillToolName:
				var meta tools.JobKillResponseMetadata
				if json.Unmarshal([]byte(result.Metadata), &meta) == nil {
					closeJob(meta.ShellID, meta.Instance)
				}
			case tools.JobOutputToolName:
				var meta tools.JobOutputResponseMetadata
				if json.Unmarshal([]byte(result.Metadata), &meta) == nil && meta.Done {
					closeJob(meta.ShellID, meta.Instance)
				}
			}
		}
		for _, report := range msg.SubAgentReports() {
			if report.IsJob() {
				closeJob(report.Job, report.Instance)
			}
		}
		if recovery := msg.Recovery(); recovery != nil {
			for _, item := range recovery.Items {
				if item.IsJob() {
					closeJob(item.Job, item.Instance)
				}
			}
		}
	}
	return open
}

// recoveryLockWait bounds the wait for another window to store its prompt.
const recoveryLockWait = 2 * time.Second

// cutOff lists what this process may pick up in a session.
func (c *coordinator) cutOff(ctx context.Context, sessionID string) (agents []*dispatchRecord, jobs []message.InterruptedWork) {
	msgs, err := c.messages.List(ctx, sessionID)
	if err != nil {
		slog.Warn("Failed to look for interrupted work", "session_id", sessionID, "error", err)
		return nil, nil
	}
	return cutOff(msgs, liveInstances(c.cfg.Config().Options.DataDirectory), func(messageID, callID string) bool {
		return c.subSessionBusy(c.sessions.CreateAgentToolSessionID(messageID, callID))
	})
}

// recoversWork reports whether a prompt picks interrupted work up again. Only
// one a person sent to an interactive Crush does.
func (c *coordinator) recoversWork(ctx context.Context, report *reportDelivery) bool {
	return report == nil && c.isInteractive() && ChannelFromContext(ctx) == "" &&
		!message.HiddenUserMessage(ctx) && !message.Headless(ctx)
}

// storeWithRecovery stores a prompt along with what becomes of cut-off work,
// and then resumes it, so no report lands ahead of the prompt.
func (c *coordinator) storeWithRecovery(ctx context.Context, agentName, sessionID string, store func(*message.Recovery) error) error {
	resume, err := c.claimCutOff(ctx, agentName, sessionID, store)
	if err != nil {
		return err
	}
	// The stored prompt says these resume, so a cancel must not stop it.
	ctx = context.WithoutCancel(ctx)
	for _, record := range resume {
		entry, err := c.rebuildDispatch(ctx, sessionID, record)
		if err == nil && (c.reopen(entry, resumePrompt, nil) || c.subSessionBusy(entry.SessionID)) {
			continue
		}
		slog.Warn("Could not resume an interrupted subagent", "label", record.Label, "error", err)
		output := "Could not resume this subagent after Crush restarted. Call the agent_send tool to try again."
		if err != nil {
			output = fmt.Sprintf("Could not resume this subagent after Crush restarted: %s.", err)
		}
		// Queued behind the prompt that said it resumes, so its turn reads it.
		c.dispatchRuns.add()
		handedOver := c.reports.add(sessionID)
		go func() {
			defer c.dispatchRuns.done()
			defer handedOver()
			c.deliverReport(sessionID, reportDelivery{
				message.SubAgentReport{Label: record.Label, Output: output, Failed: true}, handedOver,
			})
		}()
	}
	return nil
}

// claimCutOff stores a prompt that takes over the cut-off work, and returns
// the subagents to resume. The lock keeps two windows from both taking it.
func (c *coordinator) claimCutOff(ctx context.Context, agentName, sessionID string, store func(*message.Recovery) error) ([]*dispatchRecord, error) {
	// Without an instance, another window would take what resumes here for dead.
	if c.instance == "" {
		return nil, store(nil)
	}
	if records, jobs := c.cutOff(ctx, sessionID); len(records)+len(jobs) == 0 {
		return nil, store(nil)
	}
	lockCtx, cancel := context.WithTimeout(ctx, recoveryLockWait)
	defer cancel()
	unlock, err := lock.File(lockCtx, filepath.Join(c.cfg.Config().Options.DataDirectory, "recovery.lock"))
	if err != nil {
		slog.Warn("Failed to lock interrupted work", "session_id", sessionID, "error", err)
		return nil, store(nil)
	}
	defer unlock()
	// Another window may have picked it up meanwhile.
	records, jobs := c.cutOff(ctx, sessionID)
	if len(records)+len(jobs) == 0 {
		return nil, store(nil)
	}
	recovery := &message.Recovery{Instance: c.instance}
	var resume []*dispatchRecord
	for _, record := range records {
		work := record.work()
		// Plan mode must not set a subagent that can edit files going.
		work.Resumable = work.Resumable && (agentName != config.AgentPlan || record.ReadOnly)
		if work.Resumable {
			resume = append(resume, record)
		}
		recovery.Items = append(recovery.Items, work)
	}
	recovery.Items = append(recovery.Items, jobs...)
	return resume, store(recovery)
}

// runsElsewhere reports whether another window is running the subagent.
func (c *coordinator) runsElsewhere(record *dispatchRecord) bool {
	return record.Open && record.Instance != "" && record.Instance != c.instance &&
		slices.Contains(liveInstances(c.cfg.Config().Options.DataDirectory), record.Instance)
}

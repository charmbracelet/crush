package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
)

//go:embed templates/agent_status_tool.md
var agentStatusToolDescription string

const AgentStatusToolName = "agent_status"

type AgentStatusParams struct {
	Label string `json:"label,omitempty" description:"Subagent name for detail; omit to list all"`
}

// dispatchRecord is what a parent transcript says about one subagent label:
// the latest dispatch under it, and whether that dispatch is still waiting
// on a report.
type dispatchRecord struct {
	Label     string
	Access    string
	Task      string
	MessageID string
	CallID    string
	// Tool is the tool call that started this run: agent_dispatch, or the
	// agent or agentic_fetch tool when a blocking call was moved to the
	// background. It picks which agent a follow-up reopens into.
	Tool string
	// The model override as asked for; the result fills in the provider.
	Model     string
	Provider  string
	Reasoning string
	// ReadOnly is set for a subagent started from plan mode.
	ReadOnly bool
	// Open is true while the latest dispatch or follow-up has no report.
	Open bool
	// StoppedEarly marks a blocking call whose inline result was an early
	// stop, which reads as failed until a later report says otherwise.
	StoppedEarly bool
	LastReport   *message.SubAgentReport
	// EndedAt is the last sign of the run, in Unix seconds: its report, or
	// its start when it never reported.
	EndedAt int64
	// Instance is the Crush that ran the latest dispatch or follow-up.
	Instance string
	// Interrupted means Crush closed first and nothing resumed it.
	Interrupted bool
	prev        *dispatchRecord
}

// rebuildable reports whether the subagent can go on after a restart. A
// search cannot, as its fetch subagent is gone.
func (r *dispatchRecord) rebuildable() bool { return r.Tool != tools.AgenticFetchToolName }

// dispatchRecords indexes a transcript's dispatches by label, keeping the
// order labels were first dispatched in.
type dispatchRecords struct {
	byLabel map[string]*dispatchRecord
	// runs holds every run, those whose label was used again included.
	runs  []*dispatchRecord
	order []string
}

// link files record as the latest under label.
func (r *dispatchRecords) link(record *dispatchRecord, label string) {
	record.Label = label
	record.prev = r.byLabel[label]
	if record.prev == nil {
		r.order = append(r.order, label)
	}
	r.byLabel[label] = record
}

// unlink takes record back out, so its label means what it did before.
func (r *dispatchRecords) unlink(record *dispatchRecord) {
	if r.byLabel[record.Label] != record {
		return
	}
	if record.prev != nil {
		r.byLabel[record.Label] = record.prev
		return
	}
	delete(r.byLabel, record.Label)
	r.order = slices.DeleteFunc(r.order, func(label string) bool { return label == record.Label })
}

// dispatchHistory replays a parent transcript in order to find, for each
// label, its latest dispatch and whether it has reported since. A label can
// be reused across a long session, and a finished subagent can be reopened
// by a follow-up, so only replaying the events in order gets this right.
func dispatchHistory(msgs []message.Message) dispatchRecords {
	records := dispatchRecords{byLabel: map[string]*dispatchRecord{}}
	byCallID := map[string]*dispatchRecord{}
	// bgCallMsg records the message a blocking subagent call lives in, so a
	// later "moved to background" result can derive its child session from
	// the same IDs the run used.
	bgCallMsg := map[string]string{}
	for _, msg := range msgs {
		for _, call := range msg.ToolCalls() {
			switch call.Name {
			case AgentToolName, tools.AgenticFetchToolName:
				bgCallMsg[call.ID] = msg.ID
				continue
			case AgentDispatchToolName:
			default:
				continue
			}
			var params AgentDispatchParams
			if json.Unmarshal([]byte(call.Input), &params) != nil {
				continue
			}
			label := strings.TrimSpace(params.Label)
			if label == "" {
				continue
			}
			record := &dispatchRecord{
				Label:     label,
				Access:    accessOrRead(params.Access),
				Task:      params.Prompt,
				MessageID: msg.ID,
				CallID:    call.ID,
				Tool:      AgentDispatchToolName,
				Model:     strings.TrimSpace(params.Model),
				Provider:  strings.TrimSpace(params.Provider),
				Reasoning: strings.TrimSpace(params.Reasoning),
				Open:      true,
				EndedAt:   msg.CreatedAt,
			}
			// Filed under the label asked for until the result names it.
			records.link(record, label)
			byCallID[call.ID] = record
			records.runs = append(records.runs, record)
		}
		for _, result := range msg.ToolResults() {
			switch result.Name {
			case AgentDispatchToolName:
				record, ok := byCallID[result.ToolCallID]
				if !ok {
					continue
				}
				// A refused dispatch never started anything, so the label
				// still means whatever it meant before.
				if result.IsError {
					records.unlink(record)
					continue
				}
				// A started dispatch records the name it gave the subagent
				// and the model override it resolved, so a restart resumes
				// on the provider the dispatch actually used.
				var meta AgentDispatchResponseMetadata
				if result.Metadata != "" && json.Unmarshal([]byte(result.Metadata), &meta) == nil {
					record.Model = meta.Model
					record.Provider = meta.Provider
					record.Reasoning = meta.Reasoning
					record.ReadOnly = meta.ReadOnly
					record.Instance = meta.Instance
				}
				if name := strings.TrimSpace(meta.Label); name != "" && name != record.Label {
					records.unlink(record)
					records.link(record, name)
				}
			case AgentSendToolName:
				var meta AgentSendResponseMetadata
				if result.Metadata == "" || json.Unmarshal([]byte(result.Metadata), &meta) != nil || !meta.Reopened {
					continue
				}
				if record, ok := records.byLabel[meta.Label]; ok {
					record.Open, record.Interrupted = true, false
					record.EndedAt = msg.CreatedAt
					record.Instance = meta.Instance
					if meta.Model != "" || meta.Reasoning != "" {
						record.Model, record.Provider, record.Reasoning = meta.Model, meta.Provider, meta.Reasoning
					}
				}
			case AgentToolName, tools.AgenticFetchToolName:
				// A blocking subagent's result carries its label: backgrounded
				// calls were handed off, inline ones stopped early and stay
				// continuable. Either way the record lets agent_send and
				// rehydrate reach the subagent.
				if result.Metadata == "" {
					continue
				}
				var meta AgentBackgroundMetadata
				if json.Unmarshal([]byte(result.Metadata), &meta) != nil {
					continue
				}
				label := strings.TrimSpace(meta.Label)
				if label == "" {
					continue
				}
				record := &dispatchRecord{
					Access:       accessOrRead(meta.Access),
					Task:         meta.Task,
					MessageID:    bgCallMsg[result.ToolCallID],
					CallID:       result.ToolCallID,
					Tool:         result.Name,
					ReadOnly:     meta.ReadOnly,
					Instance:     meta.Instance,
					Open:         meta.Backgrounded,
					StoppedEarly: !meta.Backgrounded,
					EndedAt:      msg.CreatedAt,
				}
				records.link(record, label)
				records.runs = append(records.runs, record)
			}
		}
		for _, report := range msg.DispatchReports() {
			if record, ok := records.byLabel[report.Label]; ok {
				record.Open, record.Interrupted = false, false
				record.EndedAt = msg.CreatedAt
				record.LastReport = &report
			}
		}
		if recovery := msg.Recovery(); recovery != nil {
			for _, item := range recovery.Items {
				if record, ok := records.byLabel[item.Label]; ok && !item.IsJob() {
					record.Open, record.Interrupted = item.Resumable, !item.Resumable
					record.Instance = recovery.Instance
				}
			}
		}
	}
	return records
}

// agentStatusTool lets the main agent see what its subagents are doing.
func (c *coordinator) agentStatusTool() fantasy.AgentTool {
	return fantasy.NewParallelAgentTool(
		AgentStatusToolName,
		agentStatusToolDescription,
		func(ctx context.Context, params AgentStatusParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			parentSessionID := tools.GetSessionFromContext(ctx)
			if parentSessionID == "" {
				return fantasy.ToolResponse{}, errors.New("session id missing from context")
			}
			msgs, err := c.messages.List(ctx, parentSessionID)
			if err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("read session: %w", err)
			}
			records := dispatchHistory(msgs)

			if label := strings.TrimSpace(params.Label); label != "" {
				record, ok := records.byLabel[label]
				if !ok {
					return fantasy.NewTextErrorResponse(fmt.Sprintf(
						"no subagent %q; known: %s",
						label, knownLabels(records),
					)), nil
				}
				text, sum := c.describeDispatch(ctx, parentSessionID, record, true)
				if sum.State == SubagentRunning {
					text += "\n\n" + stillRunningNote
				}
				return fantasy.WithResponseMetadata(fantasy.NewTextResponse(text),
					AgentStatusResponseMetadata{Agents: []AgentStatusSummary{sum}}), nil
			}

			if len(records.order) == 0 {
				return fantasy.NewTextResponse("No subagents dispatched."), nil
			}
			var (
				lines   []string
				meta    AgentStatusResponseMetadata
				running bool
			)
			for _, label := range records.order {
				record, ok := records.byLabel[label]
				if !ok {
					continue
				}
				text, sum := c.describeDispatch(ctx, parentSessionID, record, false)
				lines = append(lines, text)
				meta.Agents = append(meta.Agents, sum)
				running = running || sum.State == SubagentRunning
			}
			if running {
				lines = append(lines, "", stillRunningNote)
			}
			return fantasy.WithResponseMetadata(fantasy.NewTextResponse(strings.Join(lines, "\n")), meta), nil
		},
	)
}

// stillRunningNote ends a status result that shows a subagent still at work.
// A model that has run out of other work reaches for agent_status as a way
// to wait, and calls it again on every answer that says "running".
const stillRunningNote = "Running subagents report on their own and wake you when they do. " +
	"If nothing else needs doing, end your turn now rather than checking again."

func knownLabels(records dispatchRecords) string {
	var labels []string
	for _, label := range records.order {
		if _, ok := records.byLabel[label]; ok {
			labels = append(labels, label)
		}
	}
	if len(labels) == 0 {
		return "none"
	}
	return strings.Join(labels, ", ")
}

// AgentStatusResponseMetadata lets the UI draw agent_status results as rows.
type AgentStatusResponseMetadata struct {
	Agents []AgentStatusSummary `json:"agents"`
}

// AgentStatusSummary is one subagent's state, as agent_status reports it.
type AgentStatusSummary struct {
	Label     string        `json:"label"`
	State     SubagentState `json:"state"`
	Detail    string        `json:"detail,omitempty"` // Stop reason.
	Timing    string        `json:"timing,omitempty"` // "for 2m" or "5m ago".
	Access    string        `json:"access"`
	ToolCalls int           `json:"tool_calls"`
	Cost      float64       `json:"cost,omitempty"`
}

// summarizeDispatch reads one subagent's state. The registry is the
// authority on a subagent this process is running; the transcript covers
// the rest, including those cut off by a restart.
func (c *coordinator) summarizeDispatch(parentSessionID string, record *dispatchRecord, activity subAgentProgress) AgentStatusSummary {
	sum := AgentStatusSummary{
		Label:     record.Label,
		State:     SubagentFinished,
		Access:    record.Access,
		ToolCalls: activity.toolCalls,
		Cost:      activity.cost,
	}
	if (record.LastReport != nil && record.LastReport.Failed) || (record.LastReport == nil && record.StoppedEarly) {
		sum.State = SubagentFailed
	}
	childID := c.sessions.CreateAgentToolSessionID(record.MessageID, record.CallID)
	entry, ok := c.dispatched.Get(dispatchKey(parentSessionID, record.Label))
	if (!ok || !entry.running()) && c.runsElsewhere(record) {
		sum.State, sum.Detail = SubagentRunning, "in another Crush window"
		return sum
	}
	if !ok || entry.SessionID != childID {
		if record.Open {
			sum.State, sum.Detail = SubagentInterrupted, "Crush exited"
		} else if record.Interrupted {
			sum.State, sum.Detail = SubagentInterrupted, "Crush exited; agent_send resumes it"
			if !record.rebuildable() {
				sum.Detail = "Crush exited; a search cannot be resumed"
			}
		}
		return sum
	}
	snap := entry.snapshot()
	sum.State = snap.State.reported()
	switch {
	case snap.State == dispatchRunning:
		if snap.StopReason != "" {
			sum.State = SubagentStopping
		} else if len(c.backgroundWork(context.Background(), entry.SessionID).jobs) > 0 {
			sum.Detail = "has a background job running"
		}
		sum.Timing = "for " + formatElapsed(time.Since(snap.Started))
	case !snap.Ended.IsZero():
		sum.Timing = formatElapsed(time.Since(snap.Ended)) + " ago"
	}
	if snap.State == dispatchStopped {
		sum.Detail = snap.StopReason
	}
	return sum
}

// describeDispatch renders one subagent's status for the model.
func (c *coordinator) describeDispatch(ctx context.Context, parentSessionID string, record *dispatchRecord, detail bool) (string, AgentStatusSummary) {
	activity := c.subAgentActivity(ctx, c.sessions.CreateAgentToolSessionID(record.MessageID, record.CallID))
	sum := c.summarizeDispatch(parentSessionID, record, activity)

	var sb strings.Builder
	fmt.Fprintf(&sb, "- %s: %s", sum.Label, sum.State)
	if sum.Detail != "" {
		fmt.Fprintf(&sb, " (%s)", sum.Detail)
	}
	if sum.Timing != "" {
		fmt.Fprintf(&sb, " %s", sum.Timing)
	}
	fmt.Fprintf(&sb, ", %s access, %d tool calls", sum.Access, sum.ToolCalls)
	if sum.Cost > 0 {
		fmt.Fprintf(&sb, ", $%.2f", sum.Cost)
	}
	if activity.lastCall != "" {
		fmt.Fprintf(&sb, "\n  latest: %s", activity.lastCall)
	}
	if !detail {
		return sb.String(), sum
	}

	fmt.Fprintf(&sb, "\n\nTask:\n%s", truncateForStatus(record.Task, 1500))
	if len(activity.recentCalls) > 0 {
		sb.WriteString("\n\nRecent tool calls, oldest first:")
		for _, line := range activity.recentCalls {
			fmt.Fprintf(&sb, "\n- %s", line)
		}
	}
	if activity.lastText != "" {
		fmt.Fprintf(&sb, "\n\nLatest output:\n%s", truncateForStatus(activity.lastText, 2000))
	}
	if record.LastReport != nil {
		fmt.Fprintf(&sb, "\n\nLast report:\n%s", truncateForStatus(record.LastReport.Output, 2000))
	}
	return sb.String(), sum
}

// subAgentProgress summarizes what a subagent session has done so far.
type subAgentProgress struct {
	toolCalls   int
	lastCall    string
	recentCalls []string
	lastText    string
	cost        float64
}

func (c *coordinator) subAgentActivity(ctx context.Context, sessionID string) subAgentProgress {
	var progress subAgentProgress
	if session, err := c.sessions.Get(ctx, sessionID); err == nil {
		progress.cost = session.Cost
	}
	msgs, err := c.messages.List(ctx, sessionID)
	if err != nil {
		return progress
	}

	results := map[string]message.ToolResult{}
	for _, msg := range msgs {
		for _, result := range msg.ToolResults() {
			results[result.ToolCallID] = result
		}
	}

	const recent = 8
	var calls []message.ToolCall
	for _, msg := range msgs {
		if msg.Role != message.Assistant {
			continue
		}
		if text := strings.TrimSpace(msg.Content().Text); text != "" {
			progress.lastText = text
		}
		calls = append(calls, msg.ToolCalls()...)
	}
	progress.toolCalls = len(calls)
	// Only the calls shown are formatted; formatting every call made each
	// status check cost as much as the subagent's whole history.
	for _, call := range calls[max(0, len(calls)-recent):] {
		outcome := "running"
		if result, ok := results[call.ID]; ok {
			outcome = "ok"
			if result.IsError {
				outcome = "error"
			}
		}
		line := call.Name
		if input := truncateForStatus(compactJSON(call.Input), 120); input != "" {
			line += " " + input
		}
		progress.recentCalls = append(progress.recentCalls, fmt.Sprintf("%s [%s]", line, outcome))
	}
	if n := len(progress.recentCalls); n > 0 {
		progress.lastCall = progress.recentCalls[n-1]
	}
	return progress
}

// compactJSON squeezes tool input onto one line.
func compactJSON(input string) string {
	var v any
	if json.Unmarshal([]byte(input), &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
	}
	return strings.Join(strings.Fields(input), " ")
}

func truncateForStatus(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) <= limit {
		return s
	}
	return strings.TrimSpace(s[:limit]) + "..."
}

func formatElapsed(d time.Duration) string {
	return d.Round(time.Second).String()
}

// DispatchRun names a subagent run by the tool call that started it. The call
// ID alone is not enough, as some providers repeat them.
type DispatchRun struct{ MessageID, CallID string }

// DispatchState is where one run of a subagent stands, as far as a parent
// transcript can tell.
type DispatchState struct {
	// Open is true for the latest run under a label while it has not reported
	// since it was dispatched or last reopened. It is either still running or
	// was cut off; only the backend can say which.
	Open bool
	// EndedAt is when it reported or, if it never did, was started.
	EndedAt time.Time
	// Interrupted means Crush closed first and nothing resumed it.
	Interrupted bool
}

// DispatchStates returns the state of each subagent run in a parent
// transcript.
func DispatchStates(msgs []*message.Message) map[DispatchRun]DispatchState {
	plain := make([]message.Message, 0, len(msgs))
	for _, msg := range msgs {
		if msg != nil {
			plain = append(plain, *msg)
		}
	}
	records := dispatchHistory(plain)
	states := make(map[DispatchRun]DispatchState, len(records.runs))
	for _, record := range records.runs {
		states[DispatchRun{record.MessageID, record.CallID}] = DispatchState{
			Open:        record.Open && records.byLabel[record.Label] == record,
			EndedAt:     time.Unix(record.EndedAt, 0),
			Interrupted: record.Interrupted,
		}
	}
	return states
}

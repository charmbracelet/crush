package agent

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/fantasy"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/message"
)

//go:embed templates/agent_dispatch_tool.md
var agentDispatchToolDescription string

//go:embed templates/agent_send_tool.md
var agentSendToolDescription string

//go:embed templates/agent_stop_tool.md
var agentStopToolDescription string

const (
	AgentDispatchToolName = "agent_dispatch"
	AgentSendToolName     = "agent_send"
	AgentStopToolName     = "agent_stop"
)

// stopForShutdown is the stop reason used when Crush itself is quitting.
// No report is written then, so the next prompt can resume the subagent.
const stopForShutdown = "Crush is shutting down"

// stopForDelete is the stop reason used when the parent session is being
// deleted. A report would go into its transcript, so none is written.
const stopForDelete = "the session was deleted"

type AgentDispatchParams struct {
	Prompt string `json:"prompt" description:"Self-contained task brief"`
	Label  string `json:"label" description:"Short scope label"`
	Access string `json:"access,omitempty" description:"read (default) or write"`

	// Model override. When none of these is given the subagent runs on the
	// session's subagent model with its configured settings.
	Model     string `json:"model,omitempty" description:"Model ID override from the list"`
	Provider  string `json:"provider,omitempty" description:"Provider ID; requires model"`
	Reasoning string `json:"reasoning,omitempty" description:"Reasoning level from the list"`
}

// AgentSendResponseMetadata tells the UI which subagent a message went to,
// and whether it restarted a finished one, so the transcript can show that
// subagent as working again.
type AgentSendResponseMetadata struct {
	Label    string `json:"label"`
	Reopened bool   `json:"reopened,omitempty"`
	// Set when the message moved the subagent to another model, so a
	// restart resumes it there.
	Model     string `json:"model,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
	RunModel  string `json:"run_model,omitempty"`
	// Instance is the running Crush the subagent works in.
	Instance string `json:"instance,omitempty"`
}

// AgentDispatchResponseMetadata records a started dispatch's override as the
// call asked for it, with the provider resolved, so a resume after restart
// runs on the same provider whatever the session's model is by then.
type AgentDispatchResponseMetadata struct {
	Label     string `json:"label"`
	Model     string `json:"model,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
	// RunModel is provider/model for display; rehydration ignores it.
	RunModel string `json:"run_model,omitempty"`
	// ReadOnly records a subagent started from plan mode, so a restart
	// rebuilds it without bash, and only such a subagent can be resumed
	// from plan mode.
	ReadOnly bool `json:"read_only,omitempty"`
	// Instance is the running Crush the subagent works in.
	Instance string `json:"instance,omitempty"`
}

type AgentSendParams struct {
	Label   string `json:"label" description:"Subagent name"`
	Message string `json:"message" description:"Message to deliver"`

	// Model switch, for a subagent that is not running. Same meaning as on
	// agent_dispatch; the subagent keeps its session.
	Model     string `json:"model,omitempty" description:"Model ID to move a non-running subagent to"`
	Provider  string `json:"provider,omitempty" description:"Provider ID; requires model"`
	Reasoning string `json:"reasoning,omitempty" description:"Reasoning level from the list"`
}

func (p AgentSendParams) switchesModel() bool {
	return strings.TrimSpace(p.Model) != "" || strings.TrimSpace(p.Provider) != "" || strings.TrimSpace(p.Reasoning) != ""
}

type AgentStopParams struct {
	Label  string `json:"label" description:"Subagent name"`
	Reason string `json:"reason,omitempty" description:"Reason, recorded in its report"`
}

// dispatchState is where a dispatched subagent is in its life.
type dispatchState int

const (
	dispatchRunning dispatchState = iota
	dispatchFinished
	dispatchFailed
	dispatchStopped
)

// reportArrivesOnItsOwn closes every result that leaves a subagent working.
// Models read a started-but-unfinished job as something to wait on, and
// without this they sleep and poll agent_status until the report lands,
// which it would have done anyway.
const reportArrivesOnItsOwn = " The report arrives on its own and wakes you, so carry on with" +
	" anything that does not need it, then end your turn. Do not sleep or" +
	" check agent_status to wait for it."

// SubagentState is a subagent's state as agent_status reports it.
type SubagentState string

const (
	SubagentRunning     SubagentState = "running"
	SubagentStopping    SubagentState = "stopping"
	SubagentFinished    SubagentState = "finished"
	SubagentFailed      SubagentState = "failed"
	SubagentStopped     SubagentState = "stopped"
	SubagentInterrupted SubagentState = "interrupted"
)

func (s dispatchState) reported() SubagentState {
	switch s {
	case dispatchRunning:
		return SubagentRunning
	case dispatchFailed:
		return SubagentFailed
	case dispatchStopped:
		return SubagentStopped
	}
	return SubagentFinished
}

// dispatchedAgent tracks one detached subagent across all of its runs: the
// first one, and every follow-up that reopens it.
type dispatchedAgent struct {
	Label           string
	SessionID       string
	ParentSessionID string
	Access          string
	// readOnly marks a subagent built for a read-only parent: no editing
	// tools and no bash. Only these may be messaged from plan mode.
	readOnly bool
	// agent is the SessionAgent instance actually running this subagent.
	// Busy state and the message queue live on that instance, not on the
	// coordinator's main agent, so a message meant for a subagent has to
	// be addressed to it directly.
	agent SessionAgent

	mu sync.Mutex
	// gen numbers the runs. Each run settles only its own generation, so a
	// run that is slow to unwind cannot mark a newer run as finished.
	gen        uint64
	state      dispatchState
	cancel     context.CancelFunc
	stopReason string
	started    time.Time
	ended      time.Time
	// done closes when the current run settles.
	done chan struct{}
	// inline is set while a caller waits on the run and takes its outcome
	// instead of a report.
	inline  bool
	outcome runOutcome

	// rolledUpCost is the child session's cumulative cost already added to
	// the parent. Each run rolls up only what it spent since, since the
	// child's own total is cumulative across every turn.
	rolledUpCost atomic.Uint64
}

// runOutcome is what one run of a subagent returned.
type runOutcome struct {
	resp fantasy.ToolResponse
	err  error
}

// newDispatchedAgent returns an entry for a subagent that is not running.
// Callers start it with claim.
func newDispatchedAgent(label, access, sessionID, parentSessionID string, agent SessionAgent) *dispatchedAgent {
	return &dispatchedAgent{
		Label:           label,
		Access:          access,
		SessionID:       sessionID,
		ParentSessionID: parentSessionID,
		agent:           agent,
		state:           dispatchFinished,
	}
}

// claim starts a new run if the subagent is idle. The returned context is
// detached from whatever turn asked for the run: a subagent outlives the
// turn that started it and is stopped only through stop.
func (d *dispatchedAgent) claim() (context.Context, uint64, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state == dispatchRunning {
		return nil, 0, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.gen++
	d.state = dispatchRunning
	d.cancel = cancel
	d.stopReason = ""
	d.started = time.Now()
	d.ended = time.Time{}
	d.done = make(chan struct{})
	d.inline = false
	d.outcome = runOutcome{}
	return ctx, d.gen, true
}

// settle records how run gen ended. It returns the stop reason if the run
// was stopped, and whether the outcome should be reported rather than taken
// by an inline caller. A stale generation is ignored. underway is called
// before the subagent stops running if its report will wake the parent, which
// then always sees one or the other.
func (d *dispatchedAgent) settle(gen uint64, out runOutcome, underway func()) (stopReason string, report bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if gen != d.gen {
		return "", false
	}
	if d.stopReason == "" && !d.inline {
		underway()
	}
	switch {
	case d.stopReason != "":
		d.state = dispatchStopped
	case out.err != nil || out.resp.IsError:
		d.state = dispatchFailed
	default:
		d.state = dispatchFinished
	}
	d.ended = time.Now()
	d.outcome = out
	d.cancel()
	close(d.done)
	return d.stopReason, !d.inline
}

// runInline marks run gen as having a caller that takes its outcome, and
// returns the channel that closes when it settles.
func (d *dispatchedAgent) runInline(gen uint64) <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if gen == d.gen {
		d.inline = true
	}
	return d.done
}

// detach hands run gen over to the report path. It returns false if the run
// already settled, in which case the inline caller takes its outcome.
func (d *dispatchedAgent) detach(gen uint64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if gen != d.gen || d.state != dispatchRunning {
		return false
	}
	d.inline = false
	return true
}

func (d *dispatchedAgent) result() (fantasy.ToolResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.outcome.resp, d.outcome.err
}

// stop cancels the run in flight. It returns false if nothing is running.
// The entry stays running until the run has actually unwound.
func (d *dispatchedAgent) stop(reason string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state != dispatchRunning {
		return false
	}
	if d.stopReason == "" {
		d.stopReason = reason
	}
	d.cancel()
	return true
}

func (d *dispatchedAgent) running() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state == dispatchRunning
}

// stopping reports whether a stop was requested for a run still unwinding.
func (d *dispatchedAgent) stopping() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state == dispatchRunning && d.stopReason != ""
}

// dispatchSnapshot is a consistent read of an entry's lifecycle fields.
type dispatchSnapshot struct {
	State      dispatchState
	StopReason string
	Started    time.Time
	Ended      time.Time
}

func (d *dispatchedAgent) snapshot() dispatchSnapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return dispatchSnapshot{
		State:      d.state,
		StopReason: d.stopReason,
		Started:    d.started,
		Ended:      d.ended,
	}
}

// awaitSettled waits until the run in flight has unwound, or the timeout
// passes. It reports whether the subagent is idle.
func (d *dispatchedAgent) awaitSettled(timeout time.Duration) bool {
	d.mu.Lock()
	running, done := d.state == dispatchRunning, d.done
	d.mu.Unlock()
	if !running {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// awaitDeliverable waits until the subagent's session is actually running and
// can accept a message. It reports whether it can. A run is claimed before its
// goroutine has started the session, so a message sent right
// after dispatching arrives while the session is not yet busy; treating that
// window as "finished" would drop the message. Waiting closes the gap
// without blocking indefinitely on a subagent that died on startup.
func (d *dispatchedAgent) awaitDeliverable(ctx context.Context) bool {
	const (
		pollEvery = 50 * time.Millisecond
		giveUp    = 10 * time.Second
	)
	deadline := time.NewTimer(giveUp)
	defer deadline.Stop()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()

	for {
		if !d.running() || d.stopping() {
			return false
		}
		if d.runner().HasActiveTurn(d.SessionID) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return false
		case <-ticker.C:
		}
	}
}

// dispatchKey namespaces a label to its parent session, so two sessions can
// use the same label without colliding.
func dispatchKey(parentSessionID, label string) string {
	return parentSessionID + "\x00" + label
}

// agentDispatchTool launches a subagent that runs detached from this tool
// call. The tool returns as soon as the subagent starts; the result is
// delivered later as a message into the parent session.
func (c *coordinator) agentDispatchTool(ctx context.Context, parentAgentID string) (fantasy.AgentTool, error) {
	readOnly := readOnlyParent(parentAgentID)
	agents, err := c.taskAgents(ctx, readOnly)
	if err != nil {
		return nil, err
	}

	return fantasy.NewParallelAgentTool(
		AgentDispatchToolName,
		c.agentDispatchDescription(),
		func(ctx context.Context, params AgentDispatchParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			if params.Prompt == "" {
				return fantasy.NewTextErrorResponse("prompt is required"), nil
			}
			if strings.TrimSpace(params.Label) == "" {
				return fantasy.NewTextErrorResponse("label is required"), nil
			}

			agent, refusal := resolveSubAgent(agents, params.Access, readOnly)
			if refusal != "" {
				return fantasy.NewTextErrorResponse(refusal), nil
			}
			agentMessageID := tools.GetMessageFromContext(ctx)
			if agentMessageID == "" {
				return fantasy.ToolResponse{}, errors.New("agent message id missing from context")
			}

			parentSessionID := tools.GetSessionFromContext(ctx)
			if parentSessionID == "" {
				return fantasy.ToolResponse{}, errors.New("session id missing from context")
			}

			// A subagent off the shared one's model gets a dedicated agent.
			// It is resolved before the label is taken, so a refused
			// override leaves the label free for an immediate retry.
			access := accessOrRead(params.Access)
			overrideAgent, sel, hasOverride, refusal := c.overrideDispatchAgent(ctx, access, readOnly, params, parentSessionID)
			if refusal != "" {
				return fantasy.NewTextErrorResponse(refusal), nil
			}
			if overrideAgent != nil {
				agent = overrideAgent
			}

			// The sub-session ID derives from the bare tool call ID so the
			// UI can walk back from a child-session event to this tool's
			// chat item and nest the subagent's tool calls under it.
			toolCallID := call.ID

			// Named last, so a refused dispatch does not use up a first name.
			label := c.names.name(params.Label)

			// Checking the label and registering the entry happen under
			// one lock, so two parallel dispatches cannot both take it.
			key := dispatchKey(parentSessionID, label)
			c.dispatchMu.Lock()
			if existing, ok := c.dispatched.Get(key); ok && existing.running() {
				c.dispatchMu.Unlock()
				return fantasy.NewTextErrorResponse(fmt.Sprintf("subagent %q is already running; pick another label or stop it first", label)), nil
			}
			entry := newDispatchedAgent(
				label,
				access,
				c.sessions.CreateAgentToolSessionID(agentMessageID, toolCallID),
				parentSessionID,
				agent,
			)
			entry.readOnly = readOnly
			runCtx, gen, _ := entry.claim()
			c.dispatched.Set(key, entry)
			c.dispatchMu.Unlock()

			c.runDispatched(runCtx, entry, gen, func(ctx context.Context) (fantasy.ToolResponse, error) {
				return c.runSubAgent(ctx, subAgentParams{
					Agent:          agent,
					SessionID:      parentSessionID,
					AgentMessageID: agentMessageID,
					ToolCallID:     toolCallID,
					Prompt:         params.Prompt,
					SessionTitle:   "Subagent: " + label,
					SkipCostRollup: true,
					Label:          label,
					Access:         access,
					ReadOnly:       readOnly,
					Tool:           AgentDispatchToolName,
				})
			})

			meta := AgentDispatchResponseMetadata{
				Instance: c.instance,
				Label:    label,
				RunModel: modelDisplayName(agent.Model()),
				ReadOnly: readOnly,
			}
			if hasOverride {
				meta.Model, meta.Provider, meta.Reasoning = overrideRecord(params, sel)
			}
			return fantasy.WithResponseMetadata(
				fantasy.NewTextResponse(fmt.Sprintf("Started subagent %q.", label)+reportArrivesOnItsOwn),
				meta,
			), nil
		},
	), nil
}

// runDispatched runs one generation of a subagent in the background, then
// settles the entry and reports the outcome to the parent.
func (c *coordinator) runDispatched(ctx context.Context, entry *dispatchedAgent, gen uint64, run func(context.Context) (fantasy.ToolResponse, error)) {
	// Tracked from here, not from when the session starts, so the busy
	// check never sees a claimed run as idle.
	untrack := c.trackSubSession(entry.SessionID)
	c.dispatchRuns.add()
	go func() {
		defer c.dispatchRuns.done()
		resp, err := run(ctx)
		// A message can have started more during the wrap-up.
		c.stopJobsOf(entry.SessionID)
		untrack()
		c.rollUpDispatchCost(context.Background(), entry)
		// Settle before reporting: the report starts a parent turn, and
		// that turn may well send this subagent a follow-up, which needs
		// it idle.
		handedOver := func() {}
		stopReason, report := entry.settle(gen, runOutcome{resp, err}, func() {
			handedOver = c.reports.add(entry.ParentSessionID)
		})
		defer handedOver()
		c.pruneDispatched()
		if !report {
			return
		}

		switch stopReason {
		case "":
			c.reportDispatchResult(entry, resp, err, handedOver)
		case stopForShutdown, stopForDelete:
		default:
			// A stopped subagent has nothing to report and its parent
			// already knows it was stopped, so record the outcome
			// without starting a turn over it.
			c.recordReport(entry.ParentSessionID, message.SubAgentReport{
				Label:  entry.Label,
				Output: "Stopped: " + stopReason + ".",
				Failed: true,
			})
		}
	}()
}

// runner is the agent running this subagent; agent_send can swap it.
func (d *dispatchedAgent) runner() SessionAgent {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.agent
}

func (d *dispatchedAgent) setRunner(agent SessionAgent) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.agent = agent
}

// reopen runs another turn on a finished subagent's existing session, so it
// answers with its whole task still in context. This is what makes a
// subagent answerable rather than a one-shot: the session is real and its
// history is intact, so a follow-up is just the next turn on it.
//
// A non-nil agent replaces the subagent's runner, and only when the claim
// succeeds, so a refused reopen leaves the subagent as it was.
//
// Returns false if the subagent is not idle, meaning somebody else claimed
// it first or it is still working.
func (c *coordinator) reopen(entry *dispatchedAgent, prompt string, agent SessionAgent) bool {
	// Claiming and registering are one step under dispatchMu: two concurrent
	// follow-ups resolve to one reopen, and an entry pruned meanwhile is put
	// back rather than left running outside the registry.
	c.dispatchMu.Lock()
	key := dispatchKey(entry.ParentSessionID, entry.Label)
	// An idle one with another session only shares the label.
	if current, ok := c.dispatched.Get(key); ok && (current.SessionID == entry.SessionID || current.running()) {
		entry = current
	}
	swap := agent != nil
	if !swap {
		agent = entry.runner()
	}
	agentCall, err := c.subAgentCall(agent, entry.SessionID, prompt)
	if err != nil {
		c.dispatchMu.Unlock()
		return false
	}
	runCtx, gen, ok := entry.claim()
	if ok {
		if swap {
			entry.setRunner(agent)
		}
		c.dispatched.Set(key, entry)
	}
	c.dispatchMu.Unlock()
	if !ok {
		return false
	}

	c.runDispatched(runCtx, entry, gen, func(ctx context.Context) (fantasy.ToolResponse, error) {
		turn, err := c.runSubAgentToEnd(ctx, agent, agentCall)
		if err != nil {
			return fantasy.NewTextErrorResponse(withEarlierAnswer(fmt.Sprintf("Subagent failed: %s", err), turn)), nil
		}
		resp, _ := c.subAgentTurnResponse(ctx, agent, entry.SessionID, entry.Label, true, turn)
		return resp, nil
	})
	return true
}

// rollUpDispatchCost adds what a subagent spent since the last roll-up to
// its parent session.
func (c *coordinator) rollUpDispatchCost(ctx context.Context, entry *dispatchedAgent) {
	child, err := c.sessions.Get(ctx, entry.SessionID)
	if err != nil {
		return
	}
	previous := math.Float64frombits(entry.rolledUpCost.Load())
	delta := child.Cost - previous
	if delta <= 0 {
		return
	}
	if _, err := c.sessions.AddCost(ctx, entry.ParentSessionID, delta); err != nil {
		slog.Warn("Failed to roll up subagent cost", "label", entry.Label, "error", err)
		return
	}
	entry.rolledUpCost.Store(math.Float64bits(child.Cost))
}

// reportDispatchResult delivers a finished subagent's output to the parent:
// it folds into a turn in progress or starts one. A busy parent queues it,
// and it reaches the transcript when the model reads it; if waking the parent
// fails before then, it is recorded anyway so it is never lost.
func (c *coordinator) reportDispatchResult(entry *dispatchedAgent, resp fantasy.ToolResponse, err error, handedOver func()) {
	var (
		body   string
		failed bool
	)
	switch {
	case err != nil:
		body, failed = fmt.Sprintf("Subagent failed: %s", err), true
	case resp.Content == "":
		body, failed = "Subagent completed but produced no text output.", true
	default:
		body, failed = resp.Content, resp.IsError
	}

	report := message.SubAgentReport{
		Label:  entry.Label,
		Output: body,
		Failed: failed,
		Model:  modelDisplayName(entry.runner().Model()),
	}
	c.deliverReport(entry.ParentSessionID, reportDelivery{report, handedOver})
}

// reportToSubAgent adds a report to a subagent's run. A job is of no use to
// one that is gone, but what a subagent of its own found is kept.
func (c *coordinator) reportToSubAgent(sessionID string, report reportDelivery) {
	err := ErrSessionIdle
	for _, entry := range c.dispatched.Seq2() {
		if entry.SessionID != sessionID {
			continue
		}
		agent := entry.runner()
		var call SessionAgentCall
		if call, err = c.subAgentCall(agent, sessionID, report.PromptText()); err == nil {
			call.Report, call.handedOver, call.QueueOnly = &report.SubAgentReport, report.handedOver, true
			_, err = agent.Run(context.Background(), call)
		}
		break
	}
	if err == nil {
		return
	}
	slog.Warn("Failed to report to a subagent", "label", report.Label, "job", report.Job, "session", sessionID, "error", err)
	if !report.IsJob() {
		c.recordReport(sessionID, report.SubAgentReport)
	}
}

// deliverReport folds report into sessionID's turn in progress or starts
// one. If waking the session fails, the report is recorded anyway so it is
// never lost.
func (c *coordinator) deliverReport(sessionID string, report reportDelivery) {
	ctx := context.Background()
	// The main agent must not run in a subagent's session.
	if root, err := c.roots.Resolve(ctx, c.sessions, sessionID); err == nil && root != sessionID {
		c.reportToSubAgent(sessionID, report)
		return
	}
	if _, err := c.runReport(ctx, sessionID, report); err != nil {
		slog.Error(
			"Failed to wake the session with a report",
			"label", report.Label,
			"job", report.Job,
			"session", sessionID,
			"error", err,
		)
		if !c.reportRecorded(ctx, sessionID, report.SubAgentReport) {
			c.recordReport(sessionID, report.SubAgentReport)
		}
	}
}

// reportRecorded reports whether report is already in the parent's
// transcript, as it is when the turn it started failed after writing it.
func (c *coordinator) reportRecorded(ctx context.Context, parentSessionID string, report message.SubAgentReport) bool {
	msgs, err := c.messages.List(ctx, parentSessionID)
	if err != nil {
		return false
	}
	for _, msg := range slices.Backward(msgs) {
		if slices.ContainsFunc(msg.SubAgentReports(), report.SameReport) {
			return true
		}
	}
	return false
}

// recordReport stores a report in the parent session without starting
// a turn. The model reads it with the rest of the history on its next turn,
// and the UI settles the subagent's item when it lands.
func (c *coordinator) recordReport(parentSessionID string, report message.SubAgentReport) (message.Message, bool) {
	msg, err := c.messages.Create(context.Background(), parentSessionID, message.CreateMessageParams{
		Role:  message.User,
		Parts: []message.ContentPart{report},
	})
	if err != nil {
		slog.Error(
			"Failed to record report",
			"label", report.Label,
			"parent_session", parentSessionID,
			"error", err,
		)
		return message.Message{}, false
	}
	return msg, true
}

// agentSendTool delivers a message to a running detached subagent. The
// message is queued on the subagent's session, where sessionAgent folds it
// into the subagent's turn at its next step.
func (c *coordinator) agentSendTool(parentAgentID string) fantasy.AgentTool {
	readOnly := readOnlyParent(parentAgentID)
	return fantasy.NewParallelAgentTool(
		AgentSendToolName,
		agentSendToolDescription,
		func(ctx context.Context, params AgentSendParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			label := strings.TrimSpace(params.Label)
			if label == "" {
				return fantasy.NewTextErrorResponse("label is required"), nil
			}
			if params.Message == "" {
				return fantasy.NewTextErrorResponse("message is required"), nil
			}

			parentSessionID := tools.GetSessionFromContext(ctx)
			if parentSessionID == "" {
				return fantasy.ToolResponse{}, errors.New("session id missing from context")
			}

			key := dispatchKey(parentSessionID, label)
			entry, ok := c.dispatched.Get(key)
			if !ok {
				// Not in the registry, which after a restart is every
				// subagent. The transcript and the child session still hold
				// the work, so rebuild the entry rather than refusing.
				rebuilt, err := c.rehydrateDispatch(ctx, parentSessionID, label)
				if errors.Is(err, errRunsElsewhere) {
					return fantasy.NewTextErrorResponse(err.Error()), nil
				}
				if err != nil {
					return fantasy.NewTextErrorResponse(fmt.Sprintf(
						"no subagent %q; running: %s",
						label, c.runningDispatchLabels(parentSessionID),
					)), nil
				}
				entry = rebuilt
			} else if !entry.running() {
				// Another window may have reopened it since it finished here,
				// or used its label again.
				record, err := c.dispatchRecordFor(ctx, parentSessionID, label)
				if errors.Is(err, errRunsElsewhere) {
					return fantasy.NewTextErrorResponse(err.Error()), nil
				}
				if err == nil && c.sessions.CreateAgentToolSessionID(record.MessageID, record.CallID) != entry.SessionID {
					if entry, err = c.rehydrateDispatch(ctx, parentSessionID, label); err != nil {
						return fantasy.NewTextErrorResponse(err.Error()), nil
					}
				}
			}
			if readOnly && !entry.readOnly {
				return fantasy.NewTextErrorResponse(fmt.Sprintf(
					"subagent %q was started outside plan mode and can edit files or run commands; plan mode cannot message it",
					label,
				)), nil
			}

			if params.switchesModel() {
				return c.sendOnNewModel(ctx, entry, params, parentSessionID), nil
			}

			// Each pass either folds the message into a running turn or
			// reopens a finished subagent. Losing a race to another follow-up
			// that reopened it first means its new run takes the message.
			for range 3 {
				if current, ok := c.dispatched.Get(key); ok {
					entry = current
				}
				if entry.stopping() {
					entry.awaitSettled(10 * time.Second)
				}
				if entry.awaitDeliverable(ctx) {
					agent := entry.runner()
					agentCall, err := c.subAgentCall(agent, entry.SessionID, params.Message)
					if err != nil {
						return fantasy.NewTextErrorResponse("Failed to deliver message: " + err.Error()), nil
					}
					agentCall.QueueOnly = true
					_, err = agent.Run(context.WithoutCancel(ctx), agentCall)
					if err == nil {
						return fantasy.WithResponseMetadata(fantasy.NewTextResponse(fmt.Sprintf(
							"Delivered to %q. It will answer in its report.",
							label,
						)+reportArrivesOnItsOwn), AgentSendResponseMetadata{Label: label}), nil
					}
					if !errors.Is(err, ErrSessionIdle) {
						return fantasy.NewTextErrorResponse("Failed to deliver message: " + err.Error()), nil
					}
					entry.awaitSettled(10 * time.Second)
				}
				if c.reopen(entry, params.Message, nil) {
					return fantasy.WithResponseMetadata(fantasy.NewTextResponse(fmt.Sprintf(
						"Delivered to %q, which had finished. It will answer in a new report.",
						label,
					)+reportArrivesOnItsOwn), AgentSendResponseMetadata{Label: label, Reopened: true, Instance: c.instance}), nil
				}
			}
			if ctx.Err() != nil {
				return fantasy.ToolResponse{}, ctx.Err()
			}
			return fantasy.NewTextErrorResponse(fmt.Sprintf(
				"subagent %q is still starting up and could not take the message yet; try again shortly",
				label,
			)), nil
		},
	)
}

// agentStopTool stops a running detached subagent. Its session is kept, so a
// later agent_send resumes it with its work still in context.
func (c *coordinator) agentStopTool() fantasy.AgentTool {
	return fantasy.NewParallelAgentTool(
		AgentStopToolName,
		agentStopToolDescription,
		func(ctx context.Context, params AgentStopParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			label := strings.TrimSpace(params.Label)
			if label == "" {
				return fantasy.NewTextErrorResponse("label is required"), nil
			}
			parentSessionID := tools.GetSessionFromContext(ctx)
			if parentSessionID == "" {
				return fantasy.ToolResponse{}, errors.New("session id missing from context")
			}

			entry, ok := c.dispatched.Get(dispatchKey(parentSessionID, label))
			if !ok || !entry.running() {
				if _, err := c.dispatchRecordFor(ctx, parentSessionID, label); errors.Is(err, errRunsElsewhere) {
					return fantasy.NewTextErrorResponse(err.Error() + "; only that window can stop it"), nil
				}
				return fantasy.NewTextErrorResponse(fmt.Sprintf(
					"subagent %q is not running; running: %s",
					label, c.runningDispatchLabels(parentSessionID),
				)), nil
			}
			reason := strings.TrimSpace(params.Reason)
			if reason == "" {
				reason = "stopped by the main agent"
			}
			entry.stop(reason)
			if !entry.awaitSettled(10 * time.Second) {
				return fantasy.NewTextResponse(fmt.Sprintf("Stopping subagent %q.", label)), nil
			}
			return fantasy.NewTextResponse(fmt.Sprintf("Stopped subagent %q.", label)), nil
		},
	)
}

// keptFinishedDispatches is how many finished subagents stay in the registry.
// Each pins its agent; a forgotten one is rebuilt from the transcript if it
// is messaged again.
const keptFinishedDispatches = 8

// pruneDispatched forgets all but the most recently finished subagents.
func (c *coordinator) pruneDispatched() {
	c.dispatchMu.Lock()
	defer c.dispatchMu.Unlock()
	type finished struct {
		key   string
		ended time.Time
	}
	var idle []finished
	for key, entry := range c.dispatched.Seq2() {
		if snap := entry.snapshot(); snap.State != dispatchRunning {
			idle = append(idle, finished{key, snap.Ended})
		}
	}
	if len(idle) <= keptFinishedDispatches {
		return
	}
	slices.SortFunc(idle, func(a, b finished) int { return b.ended.Compare(a.ended) })
	for _, f := range idle[keptFinishedDispatches:] {
		c.dispatched.Del(f.key)
	}
}

// runningDispatchLabels lists the subagents still running for a session.
func (c *coordinator) runningDispatchLabels(parentSessionID string) string {
	var labels []string
	for _, entry := range c.dispatched.Seq2() {
		if entry.ParentSessionID == parentSessionID && entry.running() {
			labels = append(labels, entry.Label)
		}
	}
	if len(labels) == 0 {
		return "none"
	}
	sort.Strings(labels)
	return strings.Join(labels, ", ")
}

// dispatchRunProvider reads the provider a subagent ran on from its own
// transcript, for a dispatch whose result never landed. A read failure is an
// error, not "never ran", so a resume cannot pick the wrong provider.
func (c *coordinator) dispatchRunProvider(ctx context.Context, sessionID string) (string, error) {
	msgs, err := c.messages.List(ctx, sessionID)
	if err != nil {
		return "", err
	}
	for _, msg := range msgs {
		if msg.Role == message.Assistant && msg.Provider != "" {
			return msg.Provider, nil
		}
	}
	return "", nil
}

var errRunsElsewhere = errors.New("is running in another Crush window")

// dispatchRecordFor reads the latest run under label from the transcript. It
// fails with [errRunsElsewhere] if another window is running it.
func (c *coordinator) dispatchRecordFor(ctx context.Context, parentSessionID, label string) (*dispatchRecord, error) {
	messages, err := c.messages.List(ctx, parentSessionID)
	if err != nil {
		return nil, err
	}
	record, ok := dispatchHistory(messages).byLabel[label]
	if !ok {
		return nil, fmt.Errorf("no dispatch recorded for label %q", label)
	}
	if c.runsElsewhere(record) {
		return nil, fmt.Errorf("subagent %q %w", label, errRunsElsewhere)
	}
	return record, nil
}

// rehydrateDispatch rebuilds a subagent's registry entry from what is on
// disk. The registry is in-memory, so a restart empties it, but nothing that
// matters was in memory to begin with: the parent's transcript records the
// dispatch call, the child session ID derives from that call's IDs, and the
// child session holds the whole conversation. The entry is reconstructed as a
// finished subagent, which is what it is, so the caller reopens it.
func (c *coordinator) rehydrateDispatch(ctx context.Context, parentSessionID, label string) (*dispatchedAgent, error) {
	record, err := c.dispatchRecordFor(ctx, parentSessionID, label)
	if err != nil {
		return nil, err
	}
	entry, err := c.rebuildDispatch(ctx, parentSessionID, record)
	if err != nil {
		return nil, err
	}
	c.dispatchMu.Lock()
	defer c.dispatchMu.Unlock()
	if existing, ok := c.dispatched.Get(dispatchKey(parentSessionID, label)); ok && (existing.SessionID == entry.SessionID || existing.running()) {
		return existing, nil
	}
	c.dispatched.Set(dispatchKey(parentSessionID, label), entry)
	return entry, nil
}

// rebuildDispatch rebuilds a recorded subagent without registering it.
func (c *coordinator) rebuildDispatch(ctx context.Context, parentSessionID string, record *dispatchRecord) (*dispatchedAgent, error) {
	label := record.Label
	// A backgrounded search ran on a fetch subagent, not a task agent, so
	// it cannot be rebuilt from the task variants below. Its session is
	// kept, but reopening it after a restart is not supported.
	if !record.rebuildable() {
		return nil, fmt.Errorf("subagent %q was a search and cannot be resumed", label)
	}

	// Rehydration replays the access level and tool set recorded in the
	// transcript. A plan mode dispatch is recorded read-only: it only ever
	// had the read variant, and comes back without bash.
	agents, err := c.taskAgents(ctx, record.ReadOnly)
	if err != nil {
		return nil, err
	}
	agent, ok := agents[record.Access]
	if !ok {
		return nil, fmt.Errorf("unknown access %q", record.Access)
	}

	// An override resumes as it was asked for, re-resolved against the live
	// config; if it no longer serves, the subagent is not quietly moved to
	// the session default. One without an override follows its session.
	params := AgentDispatchParams{Model: record.Model, Provider: record.Provider, Reasoning: record.Reasoning}
	if params.Model != "" && params.Provider == "" {
		// The result never landed: use the provider it ran on, else the session's.
		provider, err := c.dispatchRunProvider(ctx, c.sessions.CreateAgentToolSessionID(record.MessageID, record.CallID))
		if err != nil {
			return nil, fmt.Errorf("subagent %q cannot be resumed: reading its transcript failed: %w", label, err)
		}
		params.Provider = provider
	}
	overrideAgent, _, _, refusal := c.overrideDispatchAgent(ctx, record.Access, record.ReadOnly, params, parentSessionID)
	if refusal != "" {
		return nil, fmt.Errorf("subagent %q cannot be resumed on its model override: %s", label, refusal)
	}
	if overrideAgent != nil {
		agent = overrideAgent
	}

	sessionID := c.sessions.CreateAgentToolSessionID(record.MessageID, record.CallID)
	child, err := c.sessions.Get(ctx, sessionID)
	if err != nil {
		// The dispatch was recorded but its session is gone, so there is
		// no history to reopen into.
		return nil, err
	}

	entry := newDispatchedAgent(label, record.Access, sessionID, parentSessionID, agent)
	entry.readOnly = record.ReadOnly
	// Seed the roll-up with what the child has already cost. The parent was
	// billed for all of it during the original run, so starting from zero
	// would bill the whole total a second time.
	entry.rolledUpCost.Store(math.Float64bits(child.Cost))
	return entry, nil
}

// stopAllDispatched stops every running subagent and waits, up to timeout,
// for them to unwind and for every run to finish writing its report, so
// none writes into a database being closed.
func (c *coordinator) stopAllDispatched(reason string, timeout time.Duration) {
	var stopped []*dispatchedAgent
	for _, entry := range c.dispatched.Seq2() {
		if entry.stop(reason) {
			stopped = append(stopped, entry)
		}
	}
	deadline := time.Now().Add(timeout)
	for _, entry := range stopped {
		if !entry.awaitSettled(time.Until(deadline)) {
			slog.Warn("Subagent still running after being stopped", "label", entry.Label)
		}
	}
	if !c.dispatchRuns.wait(time.Until(deadline)) {
		slog.Warn("Gave up waiting for subagents to record their reports")
	}
}

// trackSubSession marks a subagent session as live until the returned func
// is called. The coordinator's busy check consults this, so a reader settling
// half-finished sessions never mistakes a working subagent for a dead one.
func (c *coordinator) trackSubSession(sessionID string) func() {
	c.subSessionsMu.Lock()
	if c.subSessions == nil {
		c.subSessions = map[string]int{}
	}
	c.subSessions[sessionID]++
	c.subSessionsMu.Unlock()
	return func() {
		c.subSessionsMu.Lock()
		defer c.subSessionsMu.Unlock()
		if c.subSessions[sessionID]--; c.subSessions[sessionID] <= 0 {
			delete(c.subSessions, sessionID)
		}
	}
}

func (c *coordinator) subSessionBusy(sessionID string) bool {
	c.subSessionsMu.Lock()
	defer c.subSessionsMu.Unlock()
	return c.subSessions[sessionID] > 0
}

// agentDispatchDescription points the model at crush_info for the models it
// can pick, or lists them inline when crush_info is disabled.
func (c *coordinator) agentDispatchDescription() string {
	desc := strings.TrimSpace(agentDispatchToolDescription)
	if !slices.Contains(c.cfg.Config().Options.DisabledTools, tools.CrushInfoToolName) {
		return desc
	}
	catalog := dispatchModelCatalog(c.cfg.Config())
	if catalog == "" {
		return desc
	}
	desc = strings.Replace(desc, "call the crush_info tool with `models: true` for", "the list below has", 1)
	return desc + "\n\nModels available to `model`, by `provider`:\n" + catalog
}

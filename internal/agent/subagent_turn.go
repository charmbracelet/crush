package agent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"

	"charm.land/fantasy/v2"
	fantasyagent "charm.land/fantasy/v2/agent"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/discover"
)

// subAgentParams holds the parameters for running a subagent.
type subAgentParams struct {
	Agent          SessionAgent
	SessionID      string
	AgentMessageID string
	ToolCallID     string
	Prompt         string
	SessionTitle   string
	// SkipCostRollup leaves billing the parent to the caller. Detached
	// subagents roll their cost up themselves after every run, including
	// runs that fail or are stopped part-way.
	SkipCostRollup bool
	// Label is the name the parent can reach this subagent by when one was
	// assigned (a detached dispatch or an interactive blocking call).
	Label string
	// Access and ReadOnly record how the subagent was built, so a blocking
	// subagent that stopped early can be rebuilt after a restart.
	Access   string
	ReadOnly bool
	// Tool is the tool that started the subagent. A search subagent cannot
	// be resumed after a restart, so it is not offered a continuation.
	Tool string
	// Cleanup, when set, runs once the subagent's run is over, which can be
	// long after the tool call that moved it to the background returned.
	Cleanup func()
}

// callTopK returns topK for use on fantasy.Call.TopK, suppressing it for
// known custom providers: getProviderOptions already carries top_k for
// them via extra_body, and passing it here too makes Fantasy emit a
// spurious "top_k unsupported" warning for every turn.
func callTopK(providerCfg config.ProviderConfig, topK *int64) *int64 {
	if discover.IsKnownCustomProvider(string(providerCfg.Type)) {
		return nil
	}
	return topK
}

// subAgentCall assembles the call a subagent turn runs under: the model
// settings for the subagent's own model, not the parent's. Both the initial
// task and any message sent to a running subagent go through it, so a
// mid-flight message cannot start a turn with an unconfigured model.
func (c *coordinator) subAgentCall(agent SessionAgent, sessionID, prompt string) (SessionAgentCall, error) {
	model := agent.Model()
	maxTokens := model.CatwalkCfg.DefaultMaxTokens
	if model.ModelCfg.MaxTokens != 0 {
		maxTokens = model.ModelCfg.MaxTokens
	}

	providerCfg, ok := c.cfg.Config().Providers.Get(model.ModelCfg.Provider)
	if !ok {
		return SessionAgentCall{}, errModelProviderNotConfigured
	}

	opts := getProviderOptions(model, providerCfg)
	injectOpenrouterSessionID(&opts, providerCfg, sessionID)

	return SessionAgentCall{
		SessionID:        sessionID,
		Prompt:           prompt,
		Model:            model,
		MaxOutputTokens:  maxTokens,
		ProviderOptions:  opts,
		Temperature:      model.ModelCfg.Temperature,
		TopP:             model.ModelCfg.TopP,
		TopK:             callTopK(providerCfg, model.ModelCfg.TopK),
		FrequencyPenalty: model.ModelCfg.FrequencyPenalty,
		PresencePenalty:  model.ModelCfg.PresencePenalty,
		NonInteractive:   true,
		MaxSteps:         c.cfg.Config().Options.GetMaxSubagentSteps(),
		OnAuthRefresh:    c.makeAuthRefreshCallback(providerCfg),
	}, nil
}

// subAgentTurn is a finished subagent turn and whether it ended on its step
// budget, which the run reports rather than leaving it to be inferred.
type subAgentTurn struct {
	result      *RunResult
	stepLimited bool
	// earlier is the last full answer, when this turn failed to give one.
	earlier string
}

// runSubAgentTurn runs one model turn for a subagent and asks the user to
// sign in again on an auth failure.
func (c *coordinator) runSubAgentTurn(ctx context.Context, agent SessionAgent, call SessionAgentCall) (subAgentTurn, error) {
	call.stepLimit = new(atomic.Bool)
	result, err := agent.Run(ctx, call)
	c.askToSignInAgain(err, call.Model)
	return subAgentTurn{result: result, stepLimited: call.stepLimit.Load()}, err
}

// subAgentRun is one subagent turn's response and whether the parent can
// continue it by label.
type subAgentRun struct {
	resp        fantasyagent.Result
	continuable bool
}

// runSubAgent runs a subagent and handles session management and cost accumulation.
// It creates a sub-session, runs the agent with the given prompt, and propagates
// the cost to the parent session.
func (c *coordinator) runSubAgent(ctx context.Context, params subAgentParams) (fantasyagent.Result, error) {
	run, err := c.runSubAgentWithOutcome(ctx, params)
	return run.resp, err
}

// runSubAgentWithOutcome is runSubAgent with the continuation handle exposed
// to the caller, so a blocking call knows whether to keep its registry entry.
// As for any tool, a returned error marks the result as failed.
func (c *coordinator) runSubAgentWithOutcome(ctx context.Context, params subAgentParams) (subAgentRun, error) {
	if params.Cleanup != nil {
		defer params.Cleanup()
	}
	// Create sub-session
	agentToolSessionID := c.sessions.CreateAgentToolSessionID(params.AgentMessageID, params.ToolCallID)
	session, err := c.sessions.CreateTaskSession(ctx, agentToolSessionID, params.SessionID, params.SessionTitle)
	if err != nil {
		return subAgentRun{}, fmt.Errorf("create session: %w", err)
	}

	// A subagent works on its parent's behalf, so it inherits the parent's
	// automatic approval. crush run approves its own session that way, and
	// nobody would be there to answer the subagent's prompts otherwise.
	c.permissions.InheritAutoApproval(params.SessionID, session.ID)

	call, err := c.subAgentCall(params.Agent, session.ID, params.Prompt)
	if err != nil {
		return subAgentRun{}, err
	}

	// Keep the session busy across the main run and any wrap-up, so a headless
	// reader never mistakes the child for dead mid-turn.
	done := c.trackSubSession(session.ID)
	defer done()

	turn, err := c.runSubAgentToEnd(ctx, params.Agent, call)
	if err != nil {
		resp, respErr := textErrorResult(withEarlierAnswer(fmt.Sprintf("Failed to generate response: %s", err), turn))
		return subAgentRun{resp: resp}, respErr
	}

	resumable := params.Tool != tools.AgenticFetchToolName
	resp, continuable, respErr := c.subAgentTurnResponse(ctx, params.Agent, session.ID, params.Label, resumable, turn)
	if continuable {
		resp = withResponseMetadata(resp, AgentBackgroundMetadata{
			Label:    params.Label,
			Access:   params.Access,
			Task:     truncateForStatus(params.Prompt, 1500),
			ReadOnly: params.ReadOnly,
		})
	}

	// Roll up cost after any wrap-up, so the parent's total covers the whole
	// turn. A failure here must not discard output already produced.
	if !params.SkipCostRollup {
		if err := c.updateParentSessionCost(ctx, session.ID, params.SessionID); err != nil {
			slog.Warn(
				"Failed to update parent session cost",
				"child_session", session.ID,
				"parent_session", params.SessionID,
				"error", err,
			)
		}
	}

	return subAgentRun{resp: resp, continuable: continuable}, respErr
}

// subAgentWrapUpPrompt asks a subagent cut off by its step limit for a progress report.
const subAgentWrapUpPrompt = "You have reached the step limit for this task. Reply now with a concise report of what you completed, what remains unfinished, and what the next step needs to know."

const subAgentWrapUpSteps = 1

const (
	subAgentNoOutput  = "Subagent completed but produced no text output."
	subAgentStepLimit = "Subagent stopped early: it hit its step limit before finishing the task."
	subAgentLoop      = "Subagent stopped early: it kept repeating the same tool calls, so it never finished the task."
	subAgentCutShort  = "Subagent stopped early: its turn ended with tool calls still pending (for example, a hook blocked compaction), so it never finished the task."
	subAgentHalted    = "Subagent stopped early: a tool call was denied or a hook halted its turn, so it never finished the task. Do not retry the denied action without asking the user."
	subAgentRefused   = "Subagent stopped early: the provider's safety classifier refused its response, so it never finished the task. The same task on the same model will likely be refused again; rephrase it or dispatch a new subagent on a different model."
	subAgentTruncated = "Subagent stopped early: it ran out of output tokens mid-response, so it never finished the task. Ask it to continue in smaller steps."
)

// subAgentStop classifies how a subagent run ended.
type subAgentStop int

const (
	subAgentStopReport subAgentStop = iota
	subAgentStopStepLimit
	subAgentStopLoop
	subAgentStopCutShort
	subAgentStopHalted
	subAgentStopRefused
	subAgentStopTruncated
)

// classifySubAgentStop returns the last step of a turn and how it ended. A
// tool-call finish without a halt is the loop detector, the step budget the
// run reported, or some other cut-short end such as blocked compaction.
func classifySubAgentStop(turn subAgentTurn) (StepResult, subAgentStop) {
	result := turn.result
	if result == nil || len(result.Steps) == 0 {
		return StepResult{}, subAgentStopReport
	}
	last := result.Steps[len(result.Steps)-1]
	switch last.Response.Finish {
	case fantasy.FinishContentFilter:
		return last, subAgentStopRefused
	case fantasy.FinishLength:
		return last, subAgentStopTruncated
	case fantasy.FinishToolCalls:
		if last.Halt {
			return last, subAgentStopHalted
		}
		if hasRepeatedToolCalls(result.Steps, loopDetectionWindowSize, loopDetectionMaxRepeats) {
			return last, subAgentStopLoop
		}
		if turn.stepLimited {
			return last, subAgentStopStepLimit
		}
		return last, subAgentStopCutShort
	}
	return last, subAgentStopReport
}

// subAgentTurnResponse turns a finished subagent turn into the parent's result,
// and reports whether the subagent can be continued by label. A step-limited
// turn gets a wrap-up step so the model reads its last tool results and reports
// progress; a loop or cut-short turn gets the same continuation handle.
func (c *coordinator) subAgentTurnResponse(ctx context.Context, agent SessionAgent, sessionID, label string, resumable bool, turn subAgentTurn) (fantasyagent.Result, bool, error) {
	resp, continuable, err := c.subAgentStopResponse(ctx, agent, sessionID, label, resumable, turn)
	if turn.earlier == "" {
		return resp, continuable, err
	}
	text := withEarlierAnswer(resultText(resp), turn)
	if err != nil {
		// The error's text is what the model reads, so it carries the answer too.
		resp, err = textErrorResult(text)
		return resp, continuable, err
	}
	return textResult(text), continuable, nil
}

// withEarlierAnswer adds the answer given before turn failed or stopped early.
func withEarlierAnswer(text string, turn subAgentTurn) string {
	if turn.earlier == "" {
		return text
	}
	return text + "\n\nIts last full answer, from before that:\n\n" + turn.earlier
}

func (c *coordinator) subAgentStopResponse(ctx context.Context, agent SessionAgent, sessionID, label string, resumable bool, turn subAgentTurn) (fantasyagent.Result, bool, error) {
	last, stop := classifySubAgentStop(turn)
	continuable := label != "" && resumable
	switch stop {
	case subAgentStopStepLimit:
		msg := subAgentStepLimit
		if continuable {
			msg += fmt.Sprintf(" Its session and context are intact; continue it with %s using label %q.", AgentSendToolName, label)
		} else {
			msg += " Dispatch a new subagent with a narrower task."
		}
		if report := c.subAgentWrapUpReport(ctx, agent, sessionID, last); report != "" {
			msg += "\n\nIts report before stopping:\n\n" + report
		}
		resp, err := textErrorResult(msg)
		return resp, continuable, err
	case subAgentStopLoop, subAgentStopCutShort:
		if !continuable {
			label = ""
		}
		resp, err := textErrorResult(withLastWords(subAgentStoppedMessage(stop, label), last))
		return resp, continuable, err
	default:
		resp, err := subAgentResponse(turn)
		return resp, false, err
	}
}

// subAgentWrapUpReport asks a step-limited subagent for a progress report,
// falling back to the text of its last step when the wrap-up cannot run.
func (c *coordinator) subAgentWrapUpReport(ctx context.Context, agent SessionAgent, sessionID string, last StepResult) string {
	var parts []string
	for _, wrapped := range c.wrapUpSubAgent(ctx, agent, sessionID) {
		if resp, err := subAgentResponse(wrapped); err == nil {
			parts = append(parts, strings.TrimSpace(resultText(resp)))
			continue
		}
		wlast, _ := classifySubAgentStop(wrapped)
		if text := strings.TrimSpace(wlast.Response.Message.Text()); text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return strings.TrimSpace(last.Response.Message.Text())
	}
	return strings.Join(parts, "\n\n")
}

// wrapUpSubAgent runs one tool-free turn on a subagent that exhausted its
// step budget, so it can read its last tool results and report progress. The
// prompt is harness scaffolding, so it stays out of the visible transcript.
// Messages sent meanwhile get turns of their own after it.
func (c *coordinator) wrapUpSubAgent(ctx context.Context, agent SessionAgent, sessionID string) []subAgentTurn {
	call, err := c.subAgentCall(agent, sessionID, subAgentWrapUpPrompt)
	if err != nil {
		slog.Warn("Failed to build wrap-up call", "session_id", sessionID, "error", err)
		return nil
	}
	recorder := &turnRecorder{}
	call.keeper = recorder
	call.MaxSteps = subAgentWrapUpSteps
	call.DisableTools = true
	call.HiddenUserMessage = true
	turn, err := c.runSubAgentTurn(ctx, agent, call)
	if err != nil {
		slog.Warn("Failed to wrap up step-limited subagent", "session_id", sessionID, "error", err)
	}
	if len(recorder.turns) == 0 && err == nil {
		return []subAgentTurn{turn}
	}
	return recorder.turns
}

// subAgentStoppedMessage explains a loop or cut-short stop and how to move
// past it, naming the label when the subagent can be continued.
func subAgentStoppedMessage(stop subAgentStop, label string) string {
	reason := subAgentCutShort
	if stop == subAgentStopLoop {
		reason = subAgentLoop
	}
	if label != "" {
		return reason + fmt.Sprintf(" Send it different instructions with %s using label %q, or dispatch a new subagent with a narrower task.", AgentSendToolName, label)
	}
	return reason + " Send it different instructions or dispatch a new subagent with a narrower task."
}

// subAgentResponse turns a finished subagent run into the parent's tool
// result. The run's last step decides how it ended: an earlier step's text
// stands in for a blank last one only after a normal stop, since after a
// cut-short step it is narration, not a report.
func subAgentResponse(turn subAgentTurn) (fantasyagent.Result, error) {
	last, stop := classifySubAgentStop(turn)
	switch stop {
	case subAgentStopRefused:
		return textErrorResult(withLastWords(subAgentRefused, last))
	case subAgentStopTruncated:
		return textErrorResult(withLastWords(subAgentTruncated, last))
	case subAgentStopHalted:
		return textErrorResult(withLastWords(subAgentHalted, last))
	case subAgentStopLoop, subAgentStopCutShort:
		return textErrorResult(withLastWords(subAgentStoppedMessage(stop, ""), last))
	case subAgentStopStepLimit:
		return textErrorResult(withLastWords(subAgentStepLimit, last))
	}
	output := last.Response.Message.Text()
	if strings.TrimSpace(output) == "" && turn.result != nil {
		// The model reported before its last tool calls and then had nothing
		// to add; the run's response is the last step that said something.
		output = strings.TrimSpace(turn.result.Response.Message.Text())
	}
	if output != "" {
		return textResult(output), nil
	}
	return textErrorResult(subAgentNoOutput)
}

// withLastWords appends whatever text the cut-short step did produce.
func withLastWords(reason string, step StepResult) string {
	text := strings.TrimSpace(step.Response.Message.Text())
	if text == "" {
		return reason
	}
	return reason + "\n\nIts last output before stopping:\n\n" + text
}

// updateParentSessionCost accumulates the cost from a child session to its parent session.
func (c *coordinator) updateParentSessionCost(ctx context.Context, childSessionID, parentSessionID string) error {
	childSession, err := c.sessions.Get(ctx, childSessionID)
	if err != nil {
		return fmt.Errorf("get child session: %w", err)
	}

	if _, err := c.sessions.AddCost(ctx, parentSessionID, childSession.Cost); err != nil {
		return fmt.Errorf("add cost to parent session: %w", err)
	}
	return nil
}

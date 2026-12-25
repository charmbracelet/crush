package backend

import (
	"context"
	"errors"
	"os"

	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools"
	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/shell"
)

// SendMessage validates and accepts a prompt for the workspace's agent,
// then dispatches the run on a goroutine bound to the workspace context
// and returns immediately. It does not wait for the LLM turn to
// complete: the run's lifetime is owned by the workspace, not by the
// caller. Errors from the dispatched run reach observers through the
// agent event channels (a notify.TypeAgentError notification), not
// through this return value.
//
// SendMessage returns synchronously when the request cannot be accepted:
// ErrWorkspaceNotFound if the workspace is missing, ErrAgentNotInitialized
// if its coordinator is nil, the structural validation errors from
// agent.ValidateCall (ErrEmptyPrompt, ErrSessionMissing) when the prompt
// or session is missing, ErrInvalidClientID if it names a malformed client,
// whose runs could not be cancelled by it, and ErrWorkspaceClosing if the
// workspace is being torn down.
func (b *Backend) SendMessage(workspaceID string, msg proto.AgentMessage) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if msg.ClientID != "" {
		if _, err := validateClientID(msg.ClientID); err != nil {
			return err
		}
	}
	return b.dispatchRun(ws, msg, "")
}

// dispatchRun validates and accepts a prompt for the workspace's agent
// and dispatches the run. channel names the MCP server that originated
// the turn when the run was dispatched by the server-side channel
// injection path (injectChannelMessage); it is empty for every
// client-initiated run because proto.AgentMessage cannot carry a
// channel from the wire, so only this package can bind a channel to a
// run.
func (b *Backend) dispatchRun(ws *Workspace, msg proto.AgentMessage, channel string) error {
	coord := ws.Coordinator()
	if coord == nil {
		return ErrAgentNotInitialized
	}

	if err := agent.ValidateCall(agent.SessionAgentCall{
		SessionID:   msg.SessionID,
		Prompt:      msg.Prompt,
		Attachments: proto.AttachmentsToMessage(msg.Attachments),
	}); err != nil {
		return err
	}

	accept := coord.BeginAccepted(msg.SessionID)

	done, err := ws.beginRun(b)
	if err != nil {
		accept.Close()
		return err
	}
	// Not every client says which session it views. An editor that speaks ACP
	// has many open, and its user is in the one that they write to.
	if _, reported := b.ClientCurrentSession(ws.ID, msg.ClientID); channel == "" && !reported {
		ws.setCurrentSession(msg.SessionID)
	}
	go b.runAgent(ws, coord, msg, channel, accept, done)
	return nil
}

// beginRun registers a run that [Workspace.Shutdown] waits for, or fails with [Backend.workspaceClosingErr] once teardown has begun.
func (w *Workspace) beginRun(b *Backend) (done func(), err error) {
	w.runMu.Lock()
	defer w.runMu.Unlock()
	if w.closing {
		return nil, b.workspaceClosingErr()
	}
	w.runWG.Add(1)
	return w.runWG.Done, nil
}

// runAgent executes an accepted agent run for the workspace on coord, the
// coordinator that accepted it. It owns the accept reservation (releasing
// it on return) and the run registration's done. The run is bound
// to the workspace context so its lifetime is independent of any client's
// HTTP request.
//
// On a non-cancel error it surfaces the failure to observers via a
// notify.TypeAgentError notification (lossy, best-effort). That alone is
// not a reliable terminal signal: the agent-event fan-in uses lossy
// subscribers, so a `crush run` caller blocking on its RunID could hang
// if the event is dropped. To guarantee termination, when msg.RunID is
// non-empty and the coordinator did not already publish the run's
// authoritative terminal RunComplete (e.g. the error was returned before
// sessionAgent.Run executed, such as a readyWg or UpdateModels failure),
// runAgent emits an errored RunComplete on the must-deliver
// runCompletions broker so the waiter observes a deterministic terminal
// event. context.Canceled is expected (sessionAgent.Run already
// publishes the cancelled terminal marker) and produces no error
// terminal event. Nor is it an error when a plugin holds the prompt back:
// everyone hears that as a RunComplete, with a RunID or without.
//
// When msg.RunID is non-empty it is attached to the context via
// agent.WithRunID so the coordinator can stamp the terminal
// notify.RunComplete event with that correlator. A run-complete marker
// is also attached so the coordinator can report whether it published
// the terminal event, letting runAgent avoid a duplicate fallback.
func (b *Backend) runAgent(ws *Workspace, coord agent.Coordinator, msg proto.AgentMessage, channel string, accept *agent.AcceptedRun, done func()) {
	defer done()
	defer accept.Close()

	ctx := ws.ctx
	if msg.HiddenUserMessage {
		ctx = message.WithHiddenUserMessage(ctx)
	}
	if msg.RunID != "" {
		ctx = agent.WithRunID(ctx, msg.RunID)
	}
	if msg.ClientID != "" {
		ctx = agent.WithClientID(ctx, msg.ClientID)
	}
	ctx = agent.WithRunCompleteMarker(ctx)

	if channel != "" {
		ctx = agent.WithChannel(ctx, channel)
	}
	_, err := coord.RunAccepted(ctx, accept, msg.SessionID, msg.Prompt, proto.AttachmentsToMessage(msg.Attachments)...)
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	if denied, ok := errors.AsType[*agent.PromptDeniedError](err); ok {
		// Whoever hears that it is over may ask right away if it is.
		accept.Close()
		if rc := ws.RunCompletions(); rc != nil {
			rc.PublishMustDeliver(ctx, pubsub.UpdatedEvent, notify.RunComplete{
				SessionID: msg.SessionID,
				RunID:     msg.RunID,
				Error:     denied.Reason,
				Denied:    &notify.DeniedPrompt{ClientID: msg.ClientID, Prompt: denied.Prompt},
			})
		}
		return
	}

	// The turn that failed may be one queued behind msg's. The agent reports
	// those with a RunID itself, as soon as they fail.
	runID := msg.RunID
	if turn, ok := errors.AsType[*agent.TurnError](err); ok {
		if turn.RunID != "" {
			return
		}
		runID = ""
	}
	ws.AgentNotifications().Publish(pubsub.CreatedEvent, notify.Notification{
		SessionID: msg.SessionID,
		RunID:     runID,
		Type:      notify.TypeAgentError,
		Message:   err.Error(),
	})

	// Reliable terminal fallback. Only needed when a RunID waiter
	// exists and the coordinator has not already emitted the run's
	// terminal RunComplete; otherwise this would be a duplicate.
	if msg.RunID == "" || agent.RunCompletePublished(ctx) {
		return
	}
	if rc := ws.RunCompletions(); rc != nil {
		rc.PublishMustDeliver(ctx, pubsub.UpdatedEvent, notify.RunComplete{
			SessionID: msg.SessionID,
			RunID:     msg.RunID,
			Error:     err.Error(),
		})
	}
}

// GetAgentInfo returns the agent's model, busy status, and active agent.
func (b *Backend) GetAgentInfo(workspaceID string) (proto.AgentInfo, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return proto.AgentInfo{}, err
	}

	var agentInfo proto.AgentInfo
	if coord := ws.Coordinator(); coord != nil {
		m := coord.Model()
		agentInfo = proto.AgentInfo{
			Model:     m.CatwalkCfg,
			ModelCfg:  m.ModelCfg,
			IsBusy:    coord.IsBusy(),
			IsReady:   true,
			MainAgent: coord.MainAgent(),
		}
	}
	return agentInfo, nil
}

// Coordinator returns the workspace's agent coordinator, or nil when it
// has not been created yet.
func (w *Workspace) Coordinator() agent.Coordinator {
	if w.App == nil {
		return nil
	}
	return w.Agent()
}

// initAgent creates the workspace's coder agent coordinator when it does
// not exist yet and reports whether this call created it. An existing
// coordinator is never replaced: every client of the workspace shares it,
// and a new one would not know the runs, queues and cancels of the old one.
// An interactive client gives one that was built headlessly the tools it
// lacks. Creating it is refused once the workspace is closing, so every write
// of the coordinator happens before [Workspace.Shutdown] reads it.
func (w *Workspace) initAgent(ctx context.Context, b *Backend, interactive, askQuestions bool) (bool, error) {
	w.agentMu.Lock()
	defer w.agentMu.Unlock()
	if w.Coordinator() != nil {
		if interactive {
			return false, w.InitCoderAgent(ctx)
		}
		return false, nil
	}
	done, err := w.beginRun(b)
	if err != nil {
		return false, err
	}
	defer done()
	if interactive {
		return true, w.InitCoderAgent(ctx)
	}
	if askQuestions {
		return true, w.InitCoderAgentAsking(ctx)
	}
	return true, w.InitCoderAgentNonInteractive(ctx)
}

// InitAgent makes the workspace's coder agent ready for a client that is
// attaching. The agent is created, with the interactivity the client asks
// for, only when the workspace has none yet. Otherwise the shared agent is
// kept, made interactive if this client is, and its models and tools are
// refreshed from the current config. A non-interactive client (`crush run`)
// gets one shot at the tool palette, so for it the refresh first waits,
// within the usual budget, for MCP initialization, as a non-interactive
// agent's run would.
func (b *Backend) InitAgent(ctx context.Context, workspaceID string, interactive bool) error {
	return b.initAgent(ctx, workspaceID, interactive, false)
}

// InitAskingAgent is [Backend.InitAgent] for a non-interactive client that
// can still answer the agent's questions, such as an ACP client with
// elicitation: a new agent also gets the question tool.
func (b *Backend) InitAskingAgent(ctx context.Context, workspaceID string) error {
	return b.initAgent(ctx, workspaceID, false, true)
}

func (b *Backend) initAgent(ctx context.Context, workspaceID string, interactive, askQuestions bool) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	created, err := ws.initAgent(ctx, b, interactive, askQuestions)
	if err != nil || created {
		return err
	}
	if !interactive {
		if err := ws.MCPManager.WaitForInitBudget(ctx, mcptools.InitWaitBudget); err != nil {
			return err
		}
	}
	return ws.Coordinator().UpdateModels(ctx)
}

// UpdateAgent reloads the agent model configuration.
func (b *Backend) UpdateAgent(ctx context.Context, workspaceID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	coord := ws.Coordinator()
	if coord == nil {
		return errors.New("agent configuration is missing")
	}
	return coord.UpdateModels(ctx)
}

// SetSessionModel pins a session to a model selection, applying from its
// next turn. The default other sessions run on is untouched.
func (b *Backend) SetSessionModel(ctx context.Context, workspaceID, sessionID string, model config.SelectedModel) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	coord := ws.Coordinator()
	if coord == nil {
		return errors.New("agent configuration is missing")
	}
	if err := ws.requireSession(ctx, sessionID); err != nil {
		return err
	}
	if err := coord.SetSessionModel(ctx, sessionID, model); err != nil {
		return err
	}
	// Other clients showing the session hear of its new model.
	announceConfigChanged(ws)
	return nil
}

// SetSessionSmallModel pins the model a session uses for titles and web pages.
func (b *Backend) SetSessionSmallModel(ctx context.Context, workspaceID, sessionID string, model config.SelectedModel) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	coord := ws.Coordinator()
	if coord == nil {
		return errors.New("agent configuration is missing")
	}
	if err := ws.requireSession(ctx, sessionID); err != nil {
		return err
	}
	return coord.SetSessionSmallModel(ctx, sessionID, model)
}

// SetMainAgent switches the workspace's active agent (coder or plan). It
// is rejected while the agent is running so a switch can never strand a
// run's queued prompts on the previous agent — the same protection the
// TUI gives itself with its busy check before toggling input mode.
func (b *Backend) SetMainAgent(workspaceID, agentID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	coord := ws.Coordinator()
	if coord == nil {
		return ErrAgentNotInitialized
	}

	if coord.IsBusy() {
		return ErrAgentBusy
	}

	return coord.SetMainAgent(agentID)
}

// CancelSession cancels an ongoing agent operation for the given
// session.
func (b *Backend) CancelSession(workspaceID, sessionID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	if coord := ws.Coordinator(); coord != nil {
		coord.Cancel(sessionID)
	}
	return nil
}

// CancelClientRuns cancels only what clientID started in the session.
func (b *Backend) CancelClientRuns(workspaceID, sessionID, clientID string) error {
	if _, err := validateClientID(clientID); err != nil {
		return err
	}
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if coord := ws.Coordinator(); coord != nil {
		coord.CancelClient(sessionID, clientID)
	}
	return nil
}

// SummarizeSession triggers a session summarization.
func (b *Backend) SummarizeSession(ctx context.Context, workspaceID, sessionID, instructions string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	coord := ws.Coordinator()
	if coord == nil {
		return ErrAgentNotInitialized
	}

	return coord.Summarize(ctx, sessionID, instructions)
}

// RestoreSummarizeSession undoes a session's most recent compaction.
func (b *Backend) RestoreSummarizeSession(ctx context.Context, workspaceID, sessionID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	coord := ws.Coordinator()
	if coord == nil {
		return ErrAgentNotInitialized
	}

	return coord.RestoreSummarize(ctx, sessionID)
}

// SummarizePreviewSession writes a checkpoint for a session without adopting
// it.
func (b *Backend) SummarizePreviewSession(ctx context.Context, workspaceID, sessionID, instructions string) (compaction.Preview, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return compaction.Preview{}, err
	}
	coord := ws.Coordinator()
	if coord == nil {
		return compaction.Preview{}, ErrAgentNotInitialized
	}
	return coord.SummarizePreview(ctx, sessionID, instructions)
}

// ConfirmSummarizeSession adopts a previewed checkpoint.
func (b *Backend) ConfirmSummarizeSession(ctx context.Context, workspaceID, sessionID string, preview compaction.Preview) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	coord := ws.Coordinator()
	if coord == nil {
		return ErrAgentNotInitialized
	}
	return coord.ConfirmSummarize(ctx, sessionID, preview)
}

// DiscardSummarizeSession throws away a previewed checkpoint.
func (b *Backend) DiscardSummarizeSession(ctx context.Context, workspaceID, sessionID, checkpointID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	coord := ws.Coordinator()
	if coord == nil {
		return ErrAgentNotInitialized
	}
	return coord.DiscardSummarize(ctx, sessionID, checkpointID)
}

// QueuedPrompts returns the number of queued prompts for the session.
func (b *Backend) QueuedPrompts(workspaceID, sessionID string) (int, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return 0, err
	}

	coord := ws.Coordinator()
	if coord == nil {
		return 0, nil
	}

	return coord.QueuedPrompts(sessionID), nil
}

// RunningBackgroundJobs returns the number of background shells the agent
// has running for the session's tree.
func (b *Backend) RunningBackgroundJobs(ctx context.Context, workspaceID, sessionID string) (int, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return 0, err
	}
	if ws.App == nil {
		return 0, nil
	}
	return ws.RunningBackgroundJobs(ctx, sessionID), nil
}

// ClearQueue clears the prompt queue for the session.
func (b *Backend) ClearQueue(workspaceID, sessionID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	if coord := ws.Coordinator(); coord != nil {
		coord.ClearQueue(sessionID)
	}
	return nil
}

// CancelQueuedPrompt takes one prompt the user queued out of the session's
// queue: the nth, counting from zero, of those that read prompt. It reports
// whether the prompt was still queued.
func (b *Backend) CancelQueuedPrompt(workspaceID, sessionID, prompt string, nth int) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}

	coord := ws.Coordinator()
	if coord == nil {
		return false, nil
	}
	return coord.CancelQueuedPrompt(sessionID, prompt, nth), nil
}

// AddNote keeps text for the session's next prompt. It does not start a run.
func (b *Backend) AddNote(ctx context.Context, workspaceID, sessionID, text string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	coord := ws.Coordinator()
	if coord == nil {
		return ErrAgentNotInitialized
	}
	if err := ws.requireSession(ctx, sessionID); err != nil {
		return err
	}
	coord.AddNote(sessionID, text)
	return nil
}

// QueuedPromptsList returns the list of queued prompt strings for a
// session.
func (b *Backend) QueuedPromptsList(workspaceID, sessionID string) ([]string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	coord := ws.Coordinator()
	if coord == nil {
		return nil, nil
	}

	return coord.QueuedPromptsList(sessionID), nil
}

// GetDefaultSmallModel returns the default small model for a provider.
func (b *Backend) GetDefaultSmallModel(workspaceID, providerID string) (config.SelectedModel, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return config.SelectedModel{}, err
	}

	return ws.GetDefaultSmallModel(providerID), nil
}

// publishShellProgress sends the viewers of a shell command's session what it
// has printed so far, read from output. Nothing more is sent once end returns.
func (w *Workspace) publishShellProgress(ctx context.Context, req proto.ShellCommandRequest, output *shell.CappedBuffer) (end func()) {
	if req.SessionID == "" {
		return func() {}
	}
	progress := proto.ShellProgress{SessionID: req.SessionID, RunID: req.RunID, Command: redact.Hide(ctx, req.Command)}
	ctx, cancel := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		tools.WatchOutput(ctx, output, func(tail string) {
			progress.Output = tail
			w.SendEvent(pubsub.Event[proto.ShellProgress]{Type: pubsub.UpdatedEvent, Payload: progress})
		})
	}()
	return func() {
		cancel()
		<-ended
	}
}

// RunShellCommand runs a shell command in the workspace directory and
// persists the command + output as a user message in the session. When
// the command started the session, the session is titled after it.
// Like an agent run, teardown cancels it and waits for its output to be recorded.
func (b *Backend) RunShellCommand(ctx context.Context, workspaceID string, req proto.ShellCommandRequest) (proto.ShellCommandResponse, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return proto.ShellCommandResponse{}, err
	}

	done, err := ws.beginRun(b)
	if err != nil {
		return proto.ShellCommandResponse{}, err
	}
	defer done()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(ws.ctx, cancel)()

	// Oversized output spills into the workspace data directory. Tests
	// build workspaces without a config store; those fall back to the
	// system temp directory.
	var dataDir string
	if ws.Cfg != nil {
		opts := ws.Cfg.Config().Options
		dataDir = opts.DataDirectory
		ctx = redact.WithEnabled(ctx, opts.SecretsRedacted())
	}

	live := shell.NewCappedBuffer()
	endProgress := ws.publishShellProgress(ctx, req, live)
	defer endProgress()

	// Checked once the command has exited, so one that finished before teardown began keeps its result.
	var cutShort bool
	persist := func(cmd, output string, exitCode int) error {
		// No progress may follow the message that replaces it.
		endProgress()
		cutShort = ctx.Err() != nil && ws.ctx.Err() != nil
		// Record the output even of a cancelled command; the database stays open until this returns.
		return shell.PersistOutput(context.WithoutCancel(ctx), ws.Messages, req.SessionID, cmd, output, exitCode, dataDir)
	}

	// Tag the command so its ssh and gpg prompts reach this workspace.
	if ws.App != nil {
		ctx = shell.WithEnv(ctx, ws.ShellEnv()...)
	}
	// The creating client's environment (its SSH_AUTH_SOCK, say) sits under the config's env block.
	result, err := shell.RunAndPersist(ctx, shell.RunOptions{
		Command:   req.Command,
		Cwd:       ws.Path,
		Env:       ws.Cfg.EnvOn(append(os.Environ(), ws.Env...)),
		TermWidth: req.TermWidth,
		Coreutils: wsCoreutils(ws),
		Live:      live,
	}, persist)
	if err != nil {
		return proto.ShellCommandResponse{}, err
	}
	if cutShort {
		return proto.ShellCommandResponse{}, b.workspaceClosingErr()
	}

	if req.IsFirstMessage && req.SessionID != "" {
		if coord := ws.Coordinator(); coord != nil {
			// In the background, so the output is not held back for the
			// title, and bound to the workspace rather than the request: a
			// client hanging up must not cut the title short, teardown must.
			go coord.GenerateTitle(ws.ctx, req.SessionID, "$ "+req.Command)
		}
	}

	return proto.ShellCommandResponse{
		Output:   result.Output,
		ExitCode: result.ExitCode,
	}, nil
}

// workspaceClosingErr reports why a workspace is being torn down: the
// whole server is shutting down, which a client answers by retrying
// against a replacement, or just this workspace is going away.
func (b *Backend) workspaceClosingErr() error {
	if b.Closing() {
		return ErrServerShuttingDown
	}
	return ErrWorkspaceClosing
}

// wsCoreutils returns the workspace's coreutils mode, or the shell default
// for the test workspaces built without a config store.
func wsCoreutils(ws *Workspace) shell.CoreutilsMode {
	if ws == nil || ws.Cfg == nil {
		return shell.CoreutilsTurtle
	}
	return ws.Cfg.Config().Options.GetCoreutils()
}

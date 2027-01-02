package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"charm.land/log/v2"
	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/format"
	"github.com/charmbracelet/crush/internal/herdr"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/stringext"
	"github.com/charmbracelet/crush/internal/ui/common"
	"github.com/charmbracelet/crush/internal/workspace"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

var runCmd = &cobra.Command{
	Aliases: []string{"r"},
	Use:     "run [prompt...]",
	Short:   "Run a single non-interactive prompt",
	Long: `Run a single prompt in non-interactive mode and exit.
The prompt can be provided as arguments or piped from stdin.`,
	Example: `
# Run a simple prompt
crush run "Guess my 5 favorite Pokémon"

# Pipe input from stdin
curl https://charm.land | crush run "Summarize this website"

# Read from a file
crush run "What is this code doing?" <<< prrr.go

# Redirect output to a file
crush run "Generate a hot README for this project" > MY_HOT_README.md

# Run in quiet mode (hide the spinner)
crush run --quiet "Generate a README for this project"

# Run in verbose mode (show logs)
crush run --verbose "Generate a README for this project"

# Use a specific reasoning effort
# Levels depend on the model, unsupported values are rejected
# with the accepted values listed
crush run --reasoning-effort high "What is the meaning of life?"

# Continue a previous session
crush run --session {session-id} "Follow up on your last response"

# Continue the most recent session
crush run --continue "Follow up on your last response"

  `,
	RunE: func(cmd *cobra.Command, args []string) error {
		var (
			quiet, _           = cmd.Flags().GetBool("quiet")
			verbose, _         = cmd.Flags().GetBool("verbose")
			largeModel, _      = cmd.Flags().GetString("model")
			smallModel, _      = cmd.Flags().GetString("small-model")
			reasoningEffort, _ = cmd.Flags().GetString("reasoning-effort")
			sessionID, _       = cmd.Flags().GetString("session")
			useLast, _         = cmd.Flags().GetBool("continue")
		)

		// Stop on Ctrl+C, SIGTERM and SIGHUP: Execute cancels the command's
		// context on each of them (see terminationSignals).
		ctx := cmd.Context()

		prompt := strings.Join(args, " ")

		prompt, err := MaybePrependStdin(ctx, prompt)
		if err != nil {
			slog.Error("Failed to read from stdin", "error", err)
			return err
		}

		if prompt == "" {
			return fmt.Errorf("no prompt provided")
		}

		event.SetNonInteractive(true)

		switch {
		case sessionID != "":
			event.SetContinueBySessionID(true)
		case useLast:
			event.SetContinueLastSession(true)
		}

		clientServer, store, err := clientServerMode(cmd)
		if err != nil {
			return err
		}

		// Only attach to a server that is already running; a one-shot
		// run should not leave a detached server behind.
		running, err := useRunningServer(ctx, clientServer)
		if err != nil {
			return err
		}
		if running {
			c, ws, cleanup, err := connectToServer(cmd)
			if err != nil {
				return err
			}
			defer cleanup()

			if warn := workspace.ServerVersionWarning(ws.Version, ws.ProtocolVersion); warn != "" {
				fmt.Fprintf(os.Stderr, "warn: %s\n", stringext.Printable(warn))
			}

			event.AppInitialized()

			if !ws.Config.IsConfigured() {
				return fmt.Errorf("no providers configured - please run 'crush' to set up a provider interactively")
			}

			if err := refuseUnresolvedLarge(largeModel, ws.Config); err != nil {
				return err
			}

			clientWs := workspace.NewClientWorkspace(c, *ws)
			if err := clientWs.InitCoderAgentNonInteractive(ctx); err != nil {
				return fmt.Errorf("failed to initialize agent: %w", err)
			}
			restore, err := useCoderAgent(ctx, c, ws.ID)
			if err != nil {
				return err
			}
			defer restore()

			if sessionID != "" {
				sess, err := resolveSessionByID(ctx, c, ws.ID, sessionID)
				if err != nil {
					return err
				}
				sessionID = sess.ID
			}

			if verbose {
				slog.SetDefault(slog.New(verboseLogger(os.Stderr)))
			}

			return runNonInteractive(ctx, c, ws, prompt, largeModel, smallModel, reasoningEffort, quiet || verbose, sessionID, useLast)
		}

		ws, cleanup, err := setupLocalWorkspace(cmd, store)
		if err != nil {
			return err
		}
		defer cleanup()

		event.AppInitialized()

		if !ws.Config().IsConfigured() {
			return fmt.Errorf("no providers configured - please run 'crush' to set up a provider interactively")
		}

		if err := refuseUnresolvedLarge(largeModel, ws.Config()); err != nil {
			return err
		}

		if verbose {
			slog.SetDefault(slog.New(verboseLogger(os.Stderr)))
		}

		appWs := ws.(*workspace.AppWorkspace)

		if sessionID != "" {
			sess, err := resolveSessionID(ctx, appWs, sessionID)
			if err != nil {
				return err
			}
			sessionID = sess.ID
		}

		return appWs.App().RunNonInteractive(ctx, os.Stdout, prompt, largeModel, smallModel, reasoningEffort, quiet || verbose, sessionID, useLast)
	},
}

func init() {
	runCmd.Flags().BoolP("quiet", "q", false, "Hide spinner")
	runCmd.Flags().BoolP("verbose", "v", false, "Show logs")
	runCmd.Flags().StringP("model", "m", "", "Model to use. Accepts 'model' or 'provider/model' to disambiguate models with the same name across providers")
	runCmd.Flags().String("small-model", "", "Small model to use. If not provided, uses the default small model for the provider")
	runCmd.Flags().String("reasoning-effort", "", "Reasoning effort for the model (e.g. low, medium, high). Levels depend on the model; unsupported values are rejected with the accepted values listed")
	runCmd.Flags().StringP("session", "s", "", "Continue a previous session by ID")
	runCmd.Flags().BoolP("continue", "C", false, "Continue the most recent session")
	runCmd.MarkFlagsMutuallyExclusive("session", "continue")
}

// useCoderAgent makes sure a headless run codes. The server shares one agent
// between every client of a project, and an interactive client may have it
// in plan mode (options.default_mode, or a toggle), which would make the run
// plan with nobody there to hand the plan over. The returned func puts plan
// mode back for that client once the run is over.
func useCoderAgent(ctx context.Context, c *client.Client, workspaceID string) (func(), error) {
	info, err := c.GetAgentInfo(ctx, workspaceID)
	if err != nil || info.MainAgent != config.AgentPlan {
		return func() {}, nil
	}
	if err := c.SetMainAgent(ctx, workspaceID, config.AgentCoder); err != nil {
		return nil, fmt.Errorf("the project is in plan mode on the server and could not switch to code mode: %w", err)
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := c.SetMainAgent(ctx, workspaceID, config.AgentPlan); err != nil {
			slog.Warn("Failed to switch the project back to plan mode", "error", err)
		}
	}, nil
}

// runNonInteractive executes the agent via the server and streams output
// to stdout.
func runNonInteractive(
	ctx context.Context,
	c *client.Client,
	ws *proto.Workspace,
	prompt, largeModel, smallModel, reasoningEffort string,
	hideSpinner bool,
	continueSessionID string,
	useLast bool,
) error {
	slog.Info("Running in non-interactive mode")

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var largeOverride, smallOverride *config.SelectedModel
	if largeModel != "" || smallModel != "" {
		var err error
		if largeOverride, smallOverride, err = overrideModels(ctx, c, ws, largeModel, smallModel); err != nil {
			return fmt.Errorf("failed to override models: %w", err)
		}
	}

	fmt.Fprintln(os.Stderr, resolvedLargeLine(ws.Config, largeOverride))

	var (
		spinner   *format.Spinner
		stderrTTY bool
		progress  bool
	)

	stderrTTY = term.IsTerminal(os.Stderr.Fd())
	progress = ws.Config.Options.Progress == nil || *ws.Config.Options.Progress

	if !hideSpinner && stderrTTY {
		t := common.ThemeStylesFromConfig(ws.Config)
		spinner = format.NewSpinner(ctx, cancel, &t)
		spinner.Start()
	}

	stopSpinner := func() {
		if !hideSpinner && spinner != nil {
			spinner.Stop()
			spinner = nil
		}
	}

	// Wait for the agent to become ready (MCP init, etc).
	if err := waitForAgent(ctx, c, ws.ID); err != nil {
		stopSpinner()
		return fmt.Errorf("agent not ready: %w", err)
	}

	// Force-update agent models so MCP tools are loaded.
	if err := c.UpdateAgent(ctx, ws.ID); err != nil {
		slog.Warn("Failed to update agent", "error", err)
	}

	defer stopSpinner()

	sess, err := resolveSession(ctx, c, ws.ID, continueSessionID, useLast)
	if err != nil {
		return fmt.Errorf("failed to resolve session: %w", err)
	}
	if continueSessionID != "" || useLast {
		slog.Info("Continuing session for non-interactive run", "session_id", sess.ID)
	} else {
		slog.Info("Created session for non-interactive run", "session_id", sess.ID)
	}

	// An explicit --model outranks the model a continued session last
	// replied with.
	if largeOverride != nil {
		if err := c.SetSessionModel(ctx, ws.ID, sess.ID, *largeOverride); err != nil {
			return fmt.Errorf("failed to set session model: %w", err)
		}
	}
	if smallOverride != nil {
		err := c.SetSessionSmallModel(ctx, ws.ID, sess.ID, *smallOverride)
		// A server that predates the endpoint keeps the default. That only
		// matters to someone who asked for a small model by name.
		if err != nil && (smallModel != "" || !errors.Is(err, client.ErrNotFound)) {
			return fmt.Errorf("failed to set small model: %w", err)
		}
	}
	if reasoningEffort != "" {
		if err := overrideReasoningEffort(ctx, c, ws.ID, sess.ID, reasoningEffort); err != nil {
			return err
		}
	}

	// Automatically approve all permission requests for this
	// non-interactive session, as local mode does: nothing here answers a
	// prompt, so the run would wait on the first one forever. A server
	// that predates the endpoint answers 404; carry on regardless, since
	// runs that need no permission still work there.
	if err := c.AutoApproveSession(ctx, ws.ID, sess.ID); err != nil {
		if !errors.Is(err, client.ErrNotFound) {
			return err
		}
		slog.Warn("Server cannot auto-approve permissions; tool calls that need permission will wait for approval",
			"session_id", sess.ID, "error", err)
	}

	events, err := c.SubscribeEvents(ctx, ws.ID, client.ViewingSession(sess.ID))
	if err != nil {
		return fmt.Errorf("failed to subscribe to events: %w", err)
	}

	// Report the session as viewed, so the server does not cancel this
	// run when another client viewing it leaves. It needs the event
	// stream above to be attached. Older servers only read it from here.
	if err := c.SetCurrentSession(ctx, ws.ID, sess.ID); err != nil {
		slog.Warn("Failed to report current session", "session_id", sess.ID, "error", err)
	}

	// The server runs the prompt for the workspace, not for this request,
	// so returning on an interrupt would leave the run going for as long
	// as another client holds the workspace. Cancel it on the way out,
	// also when the interrupt lands while the prompt is still in flight.
	defer func() {
		if ctx.Err() == nil {
			return
		}
		cancelCtx, cancelDone := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancelDone()
		if err := c.CancelAgentSession(cancelCtx, ws.ID, sess.ID); err != nil {
			slog.Warn("Failed to cancel the interrupted run", "session_id", sess.ID, "error", err)
		}
	}()

	// Mint a per-call RunID so we can correlate the terminal
	// RunComplete with *this* SendMessage even if the session was
	// busy and another turn finished first. Without it the stream
	// loop would exit on whichever RunComplete arrived first for
	// the same session and drop the queued prompt's output.
	runID := uuid.New().String()
	if err := c.SendMessage(message.WithHeadless(ctx), ws.ID, sess.ID, runID, prompt); err != nil {
		return fmt.Errorf("failed to send message: %w", err)
	}

	stream := &runStream{
		sessionID: sess.ID,
		runID:     runID,
		out:       stringext.PrintableWriter(os.Stdout),
		seen:      make(map[string]string),
	}

	// Start herdr integration when running inside a herdr pane.
	hc := herdr.Init()
	hc.SetSessionID(sess.ID)
	defer hc.Close()

	defer func() {
		if progress && stderrTTY {
			_, _ = fmt.Fprintf(os.Stderr, ansi.ResetProgressBar)
		}
		_, _ = fmt.Fprintln(os.Stdout)
	}()

	for {
		if progress && stderrTTY {
			_, _ = fmt.Fprintf(os.Stderr, ansi.SetIndeterminateProgressBar)
		}

		select {
		case ev, ok := <-events:
			if !ok {
				stopSpinner()
				// The stream also ends when ctx is canceled, which is
				// the caller giving up rather than the server going away.
				if err := ctx.Err(); err != nil {
					return err
				}
				// Otherwise the server died or ended the stream before
				// our RunComplete, so the run cannot pass as finished.
				return fmt.Errorf("lost connection to the crush server before the run completed")
			}

			// Forward events to herdr if running inside a herdr pane.
			if hev := herdr.Translate(ev); hev != nil {
				hc.HandleEvent(hev)
			}

			cancelOwnQuestion(ctx, c, ws.ID, sess.ID, ev)

			done, err := stream.handle(ev, stopSpinner)
			if err != nil {
				return err
			}
			if done {
				// With ctx still live the cancel did not come from us
				// but from the server shutting down, the workspace
				// being torn down or another client, and the output is
				// cut short.
				if stream.cancelled && ctx.Err() == nil {
					return fmt.Errorf("agent run was cancelled on the server before it completed")
				}
				return nil
			}

		case <-ctx.Done():
			stopSpinner()
			return ctx.Err()
		}
	}
}

// cancelOwnQuestion cancels ev when it is a question batch the agent raised
// in this run's session. The workspace's agent is shared with interactive
// clients, so it can offer this run the question tool too, but nobody is
// here to answer: a pending question would stall the run forever.
// Cancelling it ends the agent's turn.
func cancelOwnQuestion(ctx context.Context, c *client.Client, wsID, sessionID string, ev any) {
	q, ok := ev.(pubsub.Event[proto.QuestionRequest])
	if !ok || q.Payload.SessionID != sessionID {
		return
	}
	slog.Warn("Cancelling a question from the agent: a non-interactive run cannot answer it", "session_id", sessionID)
	if _, err := c.CancelQuestionBatch(ctx, wsID, q.Payload.ID); err != nil {
		slog.Error("Failed to cancel the agent's question", "error", err)
	}
}

// runStream tracks the per-message stdout cursor and the
// reconciliation state used by [runNonInteractive] to translate
// streaming SSE events into a final, complete stdout for `crush run`.
// It is split out so the state machine can be exercised in unit tests
// without spinning up the full server/client harness.
//
// runID, when non-empty, is the authoritative correlator for the
// terminal RunComplete event: the stream suppresses live message
// events and only exits on a RunComplete whose RunID matches, so a
// turn that finishes first on the same session (e.g. when our prompt
// was queued behind a busy session) cannot contaminate stdout or
// terminate us prematurely. When empty (older servers, tests that
// don't supply one) the stream falls back to SessionID-only matching
// and live message streaming, which is still correct for the
// single-turn case.
type runStream struct {
	sessionID string
	runID     string
	out       io.Writer
	seen      map[string]string // text of each message as last seen, by ID
	printed   bool
	cancelled bool // the terminal RunComplete reported a cancelled run
}

// handle processes one SSE event. Returns done=true when the run
// loop should exit (RunComplete observed); returns an error only
// when the agent run failed (not on context cancel — that path is
// handled by the caller's select). stopSpinner is called on the
// first observable assistant output and on completion; passing nil
// is safe for tests.
//
// A cancelled run is not an error here either: it sets s.cancelled
// and the caller, which knows whether it asked for the cancel,
// decides.
func (s *runStream) handle(ev any, stopSpinner func()) (done bool, err error) {
	stop := func() {
		if stopSpinner != nil {
			stopSpinner()
		}
	}
	switch e := ev.(type) {
	case pubsub.Event[proto.Message]:
		msg := e.Payload
		if msg.SessionID != s.sessionID || msg.Role != proto.Assistant || len(msg.Parts) == 0 {
			return false, nil
		}
		// A compaction summary is not part of the answer.
		if msg.IsSummaryMessage {
			return false, nil
		}
		if s.runID != "" {
			return false, nil
		}
		stop()
		s.write(msg.ID, msg.Content().String())
		return false, nil

	case pubsub.Event[proto.RunComplete]:
		// RunComplete is the authoritative end-of-run signal. We
		// exit on it instead of guessing from message finish parts,
		// which fire on every tool-call step too and were the
		// source of the regression where `crush run` exited
		// mid-turn on finish.reason == tool_use.
		//
		// Correlation:
		//   - if we minted a RunID for this SendMessage, only the
		//     event whose RunID matches is ours; any other turn
		//     finishing first on the same session (busy-session
		//     queue path) must be ignored.
		//   - if we have no RunID (older server, tests), fall back
		//     to SessionID matching.
		if s.runID != "" {
			if e.Payload.RunID != s.runID {
				return false, nil
			}
		} else if e.Payload.SessionID != s.sessionID {
			return false, nil
		}
		stop()
		// Reconcile stdout against the authoritative final
		// assistant text carried in the event. The pubsub fan-in
		// does not serialize publishes across upstream brokers, so
		// the final message event may not have reached this loop
		// yet; the embedded Text field is the backstop that
		// guarantees the full final text always appears on stdout.
		if e.Payload.Text != "" {
			s.write(e.Payload.MessageID, e.Payload.Text)
		}
		if e.Payload.Error != "" && !e.Payload.Cancelled {
			return true, fmt.Errorf("agent run failed: %s", e.Payload.Error)
		}
		s.cancelled = e.Payload.Cancelled
		return true, nil

	case pubsub.Event[proto.AgentEvent]:
		if e.Payload.Error == nil {
			return false, nil
		}
		// Attribute the error to our run before treating it as
		// fatal. Async errors from an unrelated workspace run share
		// this channel, so a foreign failure must not abort us:
		//   - if the event carries a RunID, it is the authoritative
		//     correlator: it must match our run exactly, otherwise it
		//     belongs to a different request and we ignore it.
		//   - if the event carries no RunID (older server), fall back
		//     to SessionID: it must be present and match our session,
		//     otherwise we ignore it.
		if e.Payload.RunID != "" {
			if e.Payload.RunID != s.runID {
				return false, nil
			}
		} else if e.Payload.SessionID == "" || e.Payload.SessionID != s.sessionID {
			return false, nil
		}
		stop()
		return true, fmt.Errorf("agent error: %w", e.Payload.Error)
	}
	return false, nil
}

// write prints the text that content adds to what has been seen of the
// message with the given ID. A message's text normally only grows. Text
// that is a prefix of what was seen is an out-of-date update and adds
// nothing. Text that no longer starts with what was seen has been
// replaced, which happens when a provider request is retried after part
// of the reply has streamed. The new text is then printed in full, on a
// new line if the old text was not blank.
func (s *runStream) write(id, content string) {
	if s.seen == nil {
		s.seen = make(map[string]string)
	}
	old := s.seen[id]
	part, ok := strings.CutPrefix(content, old)
	switch {
	case ok:
		// The text grew or is unchanged, and part is what is new.
	case strings.HasPrefix(old, content):
		return
	default:
		// Non-blank old text was printed, so start a new line.
		if strings.TrimSpace(old) != "" {
			fmt.Fprintln(s.out)
		}
		part, old = content, ""
	}

	// Trim leading whitespace. Sometimes the LLM includes leading
	// formatting and indentation, which we don't want here. Until
	// something has been printed, leading newlines are trimmed too.
	switch {
	case !s.printed:
		part = strings.TrimLeft(part, " \t\r\n")
	case strings.TrimLeft(old, " \t") == "":
		part = strings.TrimLeft(part, " \t")
	}
	// Ignore initial whitespace-only messages.
	if s.printed || strings.TrimSpace(part) != "" {
		s.printed = true
		fmt.Fprint(s.out, part)
	}
	s.seen[id] = content
}

// waitForAgent polls GetAgentInfo until the agent is ready, with a
// timeout.
func waitForAgent(ctx context.Context, c *client.Client, wsID string) error {
	timeout := time.After(30 * time.Second)
	for {
		info, err := c.GetAgentInfo(ctx, wsID)
		if err == nil && info.IsReady {
			return nil
		}
		select {
		case <-timeout:
			if err != nil {
				return fmt.Errorf("timeout waiting for agent: %w", err)
			}
			return fmt.Errorf("timeout waiting for agent readiness")
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// refuseUnresolvedLarge fails crush run when models.large was set and
// did not resolve. -m / --model wins and skips this check. Interactive
// TUI is not gated here.
func refuseUnresolvedLarge(cliLarge string, cfg *config.Config) error {
	if cliLarge != "" || cfg == nil || !cfg.LargeFallback {
		return nil
	}
	requested := cfg.LargeConfigured
	id := requested.Model
	if requested.Provider != "" && requested.Model != "" {
		id = requested.Provider + "/" + requested.Model
	}
	return fmt.Errorf("models.large %s does not resolve; crush run refusing to start (pass -m provider/model to override)", id)
}

// resolvedLargeLine is the default-verbosity model pin for headless runs.
// When -m / --model pins the session directly (without mutating ws.Config),
// override wins so stderr reports the model that will actually run.
func resolvedLargeLine(cfg *config.Config, override *config.SelectedModel) string {
	if override != nil && override.Provider != "" && override.Model != "" {
		return fmt.Sprintf("crush run: %s/%s", override.Provider, override.Model)
	}
	return cfg.ResolvedLargeLine()
}

// overrideModels resolves model strings for the caller to pin on its own
// session, since the workspace's defaults are shared with other clients and
// saved to the project's config. A large model given alone brings its
// provider's small one, so the prompt does not go to the default provider.
func overrideModels(
	ctx context.Context,
	c *client.Client,
	ws *proto.Workspace,
	largeModel, smallModel string,
) (large, small *config.SelectedModel, err error) {
	cfg, err := c.GetConfig(ctx, ws.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get config: %w", err)
	}

	largeMatches, smallMatches := findModelMatches(cfg.Providers.Copy(), largeModel, smallModel)

	if largeModel != "" {
		found, err := validateModelMatches(largeMatches, largeModel, "large")
		if err != nil {
			return nil, nil, err
		}
		slog.Info("Overriding large model", "provider", found.provider, "model", found.modelID)
		large = &config.SelectedModel{Provider: found.provider, Model: found.modelID}
	}

	if smallModel != "" {
		found, err := validateModelMatches(smallMatches, smallModel, "small")
		if err != nil {
			return nil, nil, err
		}
		slog.Info("Overriding small model", "provider", found.provider, "model", found.modelID)
		return large, &config.SelectedModel{Provider: found.provider, Model: found.modelID}, nil
	}
	small, err = c.GetDefaultSmallModel(ctx, ws.ID, large.Provider)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get the small model: %w", err)
	}
	if small.Provider != large.Provider {
		small = large // The provider has no small model of its own.
	}
	return large, small, nil
}

// overrideReasoningEffort validates the requested reasoning effort against
// the model the session runs on and applies it to that session.
func overrideReasoningEffort(ctx context.Context, c *client.Client, wsID, sessionID, reasoningEffort string) error {
	cfg, err := c.GetConfig(ctx, wsID)
	if err != nil {
		return fmt.Errorf("failed to get config: %w", err)
	}
	info, err := c.GetAgentSessionInfo(ctx, wsID, sessionID)
	if err != nil {
		return fmt.Errorf("failed to get the session's model: %w", err)
	}
	selected := info.ModelCfg
	if selected.Model == "" {
		return fmt.Errorf("no large model selected; set one with the --model flag or 'model large'")
	}
	if err := cfg.ValidateReasoningEffort(selected.Provider, selected.Model, reasoningEffort); err != nil {
		return err
	}
	selected.ReasoningEffort = reasoningEffort
	slog.Info("Overriding reasoning effort for non-interactive run",
		"provider", selected.Provider,
		"model", selected.Model,
		"reasoning_effort", reasoningEffort)
	return c.SetSessionModel(ctx, wsID, sessionID, selected)
}

type modelMatch struct {
	provider string
	modelID  string
}

// findModelMatches searches providers for matching large/small model
// strings.
func findModelMatches(providers map[string]config.ProviderConfig, largeModel, smallModel string) ([]modelMatch, []modelMatch) {
	largeFilter, largeID := parseModelString(largeModel)
	smallFilter, smallID := parseModelString(smallModel)

	var largeMatches, smallMatches []modelMatch
	for name, provider := range providers {
		if provider.Disable {
			continue
		}
		for _, m := range provider.Models {
			if matchesModel(largeID, largeFilter, m.ID, name) {
				largeMatches = append(largeMatches, modelMatch{provider: name, modelID: m.ID})
			}
			if matchesModel(smallID, smallFilter, m.ID, name) {
				smallMatches = append(smallMatches, modelMatch{provider: name, modelID: m.ID})
			}
		}
	}
	return largeMatches, smallMatches
}

// parseModelString splits "provider/model" into (provider, model) or
// ("", model).
func parseModelString(s string) (string, string) {
	if s == "" {
		return "", ""
	}
	if idx := strings.Index(s, "/"); idx >= 0 {
		return s[:idx], s[idx+1:]
	}
	return "", s
}

// matchesModel returns true if the model ID matches the filter
// criteria.
func matchesModel(wantID, wantProvider, modelID, providerName string) bool {
	if wantID == "" {
		return false
	}
	if wantProvider != "" && wantProvider != providerName {
		return false
	}
	return strings.EqualFold(modelID, wantID)
}

// validateModelMatches ensures exactly one match exists.
func validateModelMatches(matches []modelMatch, modelID, label string) (modelMatch, error) {
	switch {
	case len(matches) == 0:
		return modelMatch{}, fmt.Errorf("%s model %q not found", label, modelID)
	case len(matches) > 1:
		names := make([]string, len(matches))
		for i, m := range matches {
			names[i] = m.provider
		}
		return modelMatch{}, fmt.Errorf(
			"%s model: model %q found in multiple providers: %s. Please specify provider using 'provider/model' format",
			label, modelID, strings.Join(names, ", "),
		)
	}
	return matches[0], nil
}

// resolveSession returns the session to use for a non-interactive run.
// If continueSessionID is set it fetches that session; if useLast is set it
// returns the most recently updated top-level session; otherwise it creates a
// new one.
func resolveSession(ctx context.Context, c *client.Client, wsID, continueSessionID string, useLast bool) (*proto.Session, error) {
	switch {
	case continueSessionID != "":
		sess, err := c.GetSession(ctx, wsID, continueSessionID)
		if err != nil {
			return nil, fmt.Errorf("session not found: %s", continueSessionID)
		}
		if sess.ParentSessionID != "" {
			return nil, fmt.Errorf("cannot continue a child session: %s", continueSessionID)
		}
		return sess, nil

	case useLast:
		sessions, err := c.ListSessions(ctx, wsID)
		if err != nil || len(sessions) == 0 {
			return nil, fmt.Errorf("no sessions found to continue")
		}
		last := sessions[0]
		for _, s := range sessions[1:] {
			if s.UpdatedAt > last.UpdatedAt && s.ParentSessionID == "" {
				last = s
			}
		}
		return &last, nil

	default:
		return c.CreateSession(ctx, wsID, "non-interactive")
	}
}

// resolveSessionByID resolves a session ID that may be a full UUID or a hash
// prefix returned by crush session list.
func resolveSessionByID(ctx context.Context, c *client.Client, wsID, id string) (*proto.Session, error) {
	if sess, err := c.GetSession(ctx, wsID, id); err == nil {
		return sess, nil
	}

	sessions, err := c.ListSessions(ctx, wsID)
	if err != nil {
		return nil, err
	}

	var matches []proto.Session
	for _, s := range sessions {
		hash := session.HashID(s.ID)
		if hash == id || strings.HasPrefix(hash, id) {
			matches = append(matches, s)
		}
	}

	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("session %q not found", id)
	case 1:
		return &matches[0], nil
	default:
		return nil, fmt.Errorf("session ID %q is ambiguous (%d matches)", id, len(matches))
	}
}

// verboseLogger returns a logger to w that keeps terminal commands out of it.
// Messages and keys are logged as they are, and can come from a model or a
// tool.
func verboseLogger(w io.Writer) *log.Logger {
	logger := log.New(w) // It detects the colors that w supports.
	logger.SetOutput(stringext.PrintableStyledWriter(w))
	return logger
}

// Package app wires together services, coordinates agents, and manages
// application lifecycle.
package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/clipboard"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/format"
	"github.com/charmbracelet/crush/internal/herdr"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/ledger"
	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	"github.com/charmbracelet/crush/internal/terminal"
	"github.com/charmbracelet/crush/internal/ui/styles"
	"github.com/charmbracelet/crush/internal/update"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/google/uuid"
)

// UpdateAvailableMsg is sent when a new version is available.
type UpdateAvailableMsg struct {
	CurrentVersion string
	LatestVersion  string
	IsDevelopment  bool
}

// CatalogsRefreshedMsg is sent when a provider catalog fetched after
// startup changed the known models.
type CatalogsRefreshedMsg struct{}

type App struct {
	Sessions    session.Service
	Messages    message.Service
	Ledger      ledger.Service
	History     history.Service
	Permissions permission.Service
	Questions   question.Service
	Terminal    terminal.Service
	FileTracker filetracker.Service
	Pinentry    *pinentry.Service

	// SSHPrompts and PinentryPrompts get the prompts of only this app's commands.
	SSHPrompts      *sshaskpass.Prompts
	PinentryPrompts *pinentry.Prompts

	// SessionRoots resolves subagent sessions to the top-level session
	// they serve, remembering each answer.
	SessionRoots *session.Roots

	AgentCoordinator agent.Coordinator

	LSPManager *lsp.Manager

	// MCPManager owns this app's MCP clients. Each app has its own, so a
	// server hosting one app per workspace keeps their MCP servers apart.
	MCPManager *mcp.Manager

	Skills *skills.Manager

	// Plugins runs the project's Lua plugins; nil if there can be none.
	Plugins       *lua.Manager
	pluginPrompts pluginPrompts
	// pluginSession is held to start a session for one, so that two don't
	// start two.
	pluginSession sync.Mutex
	// headless is set for crush run, and closing once the app shuts down.
	headless, closing atomic.Bool

	config *config.ConfigStore

	followMu sync.Mutex // held by followConfig

	serviceEventsWG *sync.WaitGroup
	eventsCtx       context.Context
	events          *pubsub.Broker[tea.Msg]
	tuiWG           *sync.WaitGroup
	// hostsTUI is set once a TUI in this process subscribes; its terminals
	// are then all this process's.
	hostsTUI atomic.Bool

	// global context and cleanup functions
	globalCtx          context.Context
	cleanupFuncs       []func(context.Context) error
	agentNotifications *pubsub.Broker[notify.Notification]
	// runCompletions is the authoritative per-run completion signal,
	// emitted once per top-level agent turn after all message
	// updates have been flushed. Bridged into app.events so SSE
	// subscribers (notably `crush run` in client/server mode) can
	// drive their exit on a deterministic, payload-bearing event
	// instead of guessing from message finish parts.
	runCompletions *pubsub.Broker[notify.RunComplete]
	toolProgress   *pubsub.Broker[tools.ToolProgress]
	queueChanges   *pubsub.Broker[notify.QueueChanged]

	// herdrClient reports agent state to herdr when running inside
	// a herdr-managed pane. Nil when not in a herdr environment.
	herdrClient *herdr.Client

	// hookRunner runs user hooks for every event; it reads the config
	// store on each event so reloads need no extra wiring.
	hookRunner *hooks.Runner

	// shellEnv tags every command the app runs with its prompt scope.
	shellEnv []string

	// currentSessionID is the session the user is working in, reported
	// by the TUI, the clients of a server and the non-interactive runner,
	// for SessionEnd.
	currentSessionID atomic.Value

	// agentInitMu guards AgentCoordinator creation so concurrent
	// initializers (a client attaching while the server-side channel
	// injection initializes a headless workspace) cannot build two
	// coordinators for one workspace.
	agentInitMu sync.Mutex
}

// New initializes a new application instance. skillsMgr carries the
// per-workspace skill discovery results computed by the caller; the
// caller is responsible for constructing it (typically via
// skills.NewManager + skills.DiscoverFromConfig). The app takes over the
// caller's pooled database reference, which App.Shutdown releases. The
// coder agent is not built here: only the caller knows whether the app is
// interactive, so it calls InitCoderAgent or InitCoderAgentNonInteractive.
// For the same reason it starts the Lua plugins, if they are of use.
func New(ctx context.Context, conn *sql.DB, store *config.ConfigStore, skillsMgr *skills.Manager) *App {
	q := db.New(conn)
	sessions := session.NewService(q, conn)
	messages := message.NewService(q)
	files := history.NewService(q, conn)
	cfg := store.Config()

	promptScope := uuid.NewString()
	shellEnv := promptShellEnv(promptScope)

	hookRunner := hooks.NewRunner(func() map[string][]config.HookConfig {
		return store.Config().Hooks
	}, store.WorkingDir(), store.WorkingDir(), hooks.WithCoreutils(func() shell.CoreutilsMode {
		return store.Config().Options.GetCoreutils()
	}), hooks.WithShellEnv(shellEnv...), hooks.WithBaseEnv(store.Env))

	permSvc := permission.NewPermissionService(store.WorkingDir(), allowedTools(cfg), permissionHooks{hookRunner, store.Plugins()})
	if store.Overrides().PermissionMode != permission.PermissionModeNormal {
		permSvc.SetPermissionMode(store.Overrides().PermissionMode)
	}

	app := &App{
		Sessions:    sessions,
		Messages:    messages,
		Ledger:      ledger.NewService(q),
		History:     files,
		Permissions: permSvc,
		Questions:   question.NewService(),
		Terminal:    terminal.NewService(),
		FileTracker: filetracker.NewService(q, store.WorkingDir()),
		Pinentry:    pinentry.DefaultService(),
		LSPManager:  lsp.NewManager(store),
		MCPManager:  mcp.NewManager(store),
		Skills:      skillsMgr,
		Plugins:     store.Plugins(),

		SessionRoots: new(session.Roots),

		globalCtx:  ctx,
		hookRunner: hookRunner,

		config: store,

		events:             pubsub.NewCoalescingBroker(eventCoalesceKey),
		serviceEventsWG:    &sync.WaitGroup{},
		tuiWG:              &sync.WaitGroup{},
		agentNotifications: pubsub.NewBroker[notify.Notification](),
		runCompletions:     pubsub.NewBroker[notify.RunComplete](),
		toolProgress:       pubsub.NewCoalescingBroker(toolProgressCoalesceKey),
		queueChanges:       pubsub.NewCoalescingBroker(queueCoalesceKey),
	}

	app.scopePrompts(promptScope)
	store.SetShellEnv(app.shellEnv)
	app.setupEvents()

	// Start the pinentry watcher so terminal-based GPG passphrase prompts
	// (pinentry-curses/pinentry-tty) get exclusive terminal access while a
	// shell command runs. It only polls while commands are executing, and
	// stops with the events pipeline.
	app.Pinentry.Start(app.eventsCtx)

	// Enable the integrated pinentry: GPG passphrase/PIN prompts are
	// rendered as native dialogs (loopback pinentry) for Crush-spawned
	// processes without touching GPG or git configuration. The
	// terminal-handover watcher above remains the fallback.
	if cfg.Options.GetPinentryIntegrated() {
		if executable, err := os.Executable(); err != nil {
			slog.Warn("Integrated pinentry unavailable", "error", err)
		} else if cleanup, err := pinentry.StartIntegration(ctx, executable, cfg.Options.GetPinentryCacheTimeout()); err != nil {
			slog.Warn("Integrated pinentry unavailable", "error", err)
		} else {
			app.cleanupFuncs = append(app.cleanupFuncs, func(context.Context) error {
				cleanup()
				return nil
			})
		}
	}

	// Enable the integrated ssh askpass: OpenSSH credential and
	// confirmation prompts (passwords, key passphrases, security key
	// touches) for Crush-spawned commands are rendered as native
	// dialogs. The redirect is environment-scoped; no ssh configuration
	// or files are modified.
	if executable, err := os.Executable(); err != nil {
		slog.Warn("Integrated ssh prompts unavailable", "error", err)
	} else if cleanup, err := sshaskpass.StartIntegration(ctx, executable); err != nil {
		slog.Warn("Integrated ssh prompts unavailable", "error", err)
	} else {
		app.cleanupFuncs = append(app.cleanupFuncs, func(context.Context) error {
			cleanup()
			return nil
		})
	}

	// Initialize clipboard support. This is best-effort; if it fails
	// (e.g., headless environment), clipboard operations will return nil.
	if err := clipboard.Init(); err != nil {
		slog.Warn("Clipboard initialization failed", "error", err)
	}

	// Check for updates in the background.
	go app.checkForUpdates(ctx)

	// Start herdr integration when running inside a herdr pane.
	app.herdrClient = herdr.Init()
	herdr.BridgeLocal(ctx, app.herdrClient, herdr.BridgeSources{
		PermRequests:      app.Permissions,
		PermNotifications: app.Permissions,
		RunCompletions:    app.runCompletions,
		Messages:          app.Messages,
	})

	// Release the shared database connection on shutdown. The pool
	// closes the underlying *sql.DB when the last reference is released.
	dataDir := cfg.Options.DataDirectory
	app.cleanupFuncs = append(
		app.cleanupFuncs,
		func(context.Context) error { return db.Release(dataDir) },
		func(ctx context.Context) error { return app.MCPManager.Close(ctx) },
	)

	app.Plugins.AttachHost(pluginHost{app})
	app.watchPluginProviders()
	styles.UsePluginThemes(app.Plugins.Themes)
	store.OnPluginChange(func(before *config.Config) { go app.followConfig(before) })

	// TODO: remove the concept of agent config, most likely. A provider
	// that is configured but waiting on a sign-in has no credential to
	// build a client with, so the agent starts once the sign-in lands.
	if !cfg.IsConfigured() || !cfg.HasUsableSelection() {
		slog.Warn("No agent configuration found")
		return app
	}

	go app.LSPManager.TrackConfigured(ctx)

	return app
}

// refreshCatalogs updates cached catalogs; taking coordinator avoids racing InitCoderAgent.
func (app *App) refreshCatalogs(ctx context.Context, coordinator agent.Coordinator) {
	defer log.RecoverPanic("app.refreshCatalogs", nil)
	reloaded, err := app.config.RefreshCatalogs(ctx)
	if err != nil {
		slog.Warn("Failed to apply refreshed provider catalogs", "error", err)
	}
	if !reloaded {
		return
	}
	if err := coordinator.UpdateModels(ctx); err != nil {
		slog.Warn("Failed to update agent models after discovery", "error", err)
	}
	app.SendEvent(CatalogsRefreshedMsg{})
}

// Config returns the pure-data configuration.
func (app *App) Config() *config.Config {
	return app.config.Config()
}

// Store returns the config store.
func (app *App) Store() *config.ConfigStore {
	return app.config
}

// Events returns a per-caller subscription channel for application events.
// Each caller receives its own channel; all callers receive every event.
func (app *App) Events(ctx context.Context) <-chan pubsub.Event[tea.Msg] {
	return app.events.Subscribe(ctx)
}

// EventsWithOverflow is like [App.Events], but also returns a channel that
// is closed the first time an event is dropped for this caller because it
// fell behind. See [pubsub.Broker.SubscribeWithOverflow].
func (app *App) EventsWithOverflow(ctx context.Context) (<-chan pubsub.Event[tea.Msg], <-chan struct{}) {
	return app.events.SubscribeWithOverflow(ctx)
}

// SendEvent publishes a message to all event subscribers.
func (app *App) SendEvent(msg tea.Msg) {
	app.events.Publish(pubsub.UpdatedEvent, msg)
}

// AgentNotifications returns the broker for agent notification events.
func (app *App) AgentNotifications() *pubsub.Broker[notify.Notification] {
	return app.agentNotifications
}

// RunCompletions returns the broker for the authoritative per-run
// terminal RunComplete events. The dispatcher (backend.runAgent) uses
// it to emit a reliable terminal event when a run fails before the
// coordinator could publish one of its own.
func (app *App) RunCompletions() *pubsub.Broker[notify.RunComplete] {
	return app.runCompletions
}

// ReportCurrentSession tells the Lua plugins, and herdr, which session the
// user is now viewing; herdr persists a resumable reference for the pane.
// Safe to call when not running inside a herdr pane; the underlying client
// is nil-safe. Call this whenever the active session changes (load,
// new, or select).
func (app *App) ReportCurrentSession(sessionID string) {
	app.herdrClient.SetSessionID(sessionID)
	app.SetCurrentSession(sessionID)
}

// SetCurrentSession is [App.ReportCurrentSession] without herdr, for a
// server: it may be in the pane of one of its clients, and those report
// their sessions themselves.
func (app *App) SetCurrentSession(sessionID string) {
	app.currentSessionID.Store(sessionID)
	app.Plugins.SetSession(sessionID)
	if coord := app.Agent(); coord != nil {
		agent.PostModel(app.globalCtx, app.Plugins, coord)
	}
}

// RunNonInteractive runs the application in non-interactive mode with the
// given prompt, printing to stdout.
func (app *App) RunNonInteractive(ctx context.Context, output io.Writer, prompt, largeModel, smallModel, reasoningEffort string, hideSpinner bool, continueSessionID string, useLast bool) error {
	slog.Info("Running in non-interactive mode")
	app.headless.Store(true)

	// No dialog can answer an integrated pinentry prompt here, so GPG
	// would wait forever: let the agent's own pinentry ask instead.
	pinentry.DisableIntegration()

	// No dialog can answer an ssh prompt here, so ssh would wait forever:
	// let it fail instead.
	sshaskpass.DisableIntegration()

	// Initialize the coder agent without interactive-only tools.
	if err := app.InitCoderAgentNonInteractive(ctx); err != nil {
		return fmt.Errorf("failed to initialize agent for non-interactive mode: %w", err)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if largeModel != "" || smallModel != "" {
		if err := app.overrideModelsForNonInteractive(ctx, largeModel, smallModel); err != nil {
			return fmt.Errorf("failed to override models: %w", err)
		}
	}

	var (
		spinner   *format.Spinner
		stderrTTY bool
		progress  bool
	)

	stderrTTY = term.IsTerminal(os.Stderr.Fd())
	progress = app.config.Config().Options.Progress == nil || *app.config.Config().Options.Progress

	if !hideSpinner && stderrTTY {
		activeTheme := ""
		if cfg := app.config.Config(); cfg != nil && cfg.Options != nil && cfg.Options.TUI != nil {
			activeTheme = cfg.Options.TUI.ActiveTheme
		}
		t := styles.ThemeFromConfig(activeTheme)
		spinner = format.NewSpinner(ctx, cancel, &t)
		spinner.Start()
	}

	// Helper function to stop spinner once.
	stopSpinner := func() {
		if !hideSpinner && spinner != nil {
			spinner.Stop()
			spinner = nil
		}
	}

	// Non-interactive runs get a single shot at the tool palette, so wait for
	// MCP initialization to settle before reading MCP tools. The coordinator
	// waits again for the same reason (it is the gate the client/server path
	// goes through); doing it here too surfaces the failure before we create a
	// session, and lets the UpdateModels below see every MCP tool. The wait is
	// bounded so a server wedged mid-handshake cannot stall the one-shot run
	// for its full connect timeout; past the budget the run proceeds without
	// the unfinished servers' tools.
	if err := app.MCPManager.WaitForInitBudget(ctx, mcp.InitWaitBudget); err != nil {
		return fmt.Errorf("failed to wait for MCP initialization: %w", err)
	}

	// force update of agent models before running so mcp tools are loaded
	app.Agent().UpdateModels(ctx)

	defer stopSpinner()

	if largeModel == "" && continueSessionID == "" && !useLast {
		// Before there is a session, or --continue would find an empty one.
		if err := app.awaitModel(ctx, ""); err != nil {
			return err
		}
	}
	sess, err := app.resolveSession(ctx, continueSessionID, useLast)
	if err != nil {
		return fmt.Errorf("failed to create session for non-interactive mode: %w", err)
	}

	if continueSessionID != "" || useLast {
		slog.Info("Continuing session for non-interactive run", "session_id", sess.ID)
	} else {
		slog.Info("Created session for non-interactive run", "session_id", sess.ID)
	}

	// An explicit --model outranks the model a continued session last
	// replied with.
	if largeModel != "" {
		if err := app.Agent().SetSessionModel(ctx, sess.ID, app.config.Config().Models[config.SelectedModelTypeLarge]); err != nil {
			return fmt.Errorf("failed to set session model: %w", err)
		}
	} else if err := app.awaitModel(ctx, sess.ID); err != nil {
		return err
	}
	if reasoningEffort != "" {
		if err := app.overrideReasoningEffort(ctx, sess.ID, reasoningEffort); err != nil {
			return err
		}
	}

	// Automatically approve all permission requests for this non-interactive
	// session.
	app.Permissions.AutoApproveSession(sess.ID)

	// Report session identity to herdr.
	app.ReportCurrentSession(sess.ID)

	answer, err := newAnswerPrinter(ctx, output, sess.ID, app.Messages, continueSessionID != "" || useLast)
	if err != nil {
		return err
	}

	// Subscribe before the agent starts, so no update is published before
	// anyone listens.
	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()
	messageEvents := app.Messages.Subscribe(subCtx)

	done := make(chan error, 1)
	coord := app.Agent()
	go func(ctx context.Context, sessionID, prompt string) {
		_, err := coord.Run(ctx, sessionID, prompt)
		if denied, ok := errors.AsType[*agent.PromptDeniedError](err); ok && denied.Reason == "" {
			err = nil // a plugin saw to it
		}
		if err := cmp.Or(err, app.pluginPrompts.wait(ctx)); err != nil {
			done <- fmt.Errorf("failed to start agent processing stream: %w", err)
			return
		}
		done <- nil
	}(ctx, sess.ID, prompt)

	defer func() {
		if progress && stderrTTY {
			_, _ = fmt.Fprintf(os.Stderr, ansi.ResetProgressBar)
		}

		// Always print a newline at the end. If output is a TTY this will
		// prevent the prompt from overwriting the last line of output.
		_, _ = fmt.Fprintln(output)
	}()

	beforeWait := func() {
		if progress && stderrTTY {
			// HACK: Reinitialize the terminal progress bar on every iteration
			// so it doesn't get hidden by the terminal due to inactivity.
			_, _ = fmt.Fprintf(os.Stderr, ansi.SetIndeterminateProgressBar)
		}
	}
	err = answer.printUntilDone(ctx, messageEvents, done, app.Messages, beforeWait, stopSpinner)
	if denied, ok := errors.AsType[*agent.PromptDeniedError](err); ok {
		return denied
	}
	return err
}

func (app *App) UpdateAgentModel(ctx context.Context) error {
	coord := app.Agent()
	if coord == nil {
		return fmt.Errorf("agent configuration is missing")
	}
	return coord.UpdateModels(ctx)
}

// overrideModelsForNonInteractive parses the model strings and temporarily
// overrides the model configurations, then rebuilds the agent.
// Format: "model-name" (searches all providers) or "provider/model-name".
// Model matching is case-insensitive.
// If largeModel is provided but smallModel is not, the small model defaults to
// the provider's default small model.
func (app *App) overrideModelsForNonInteractive(ctx context.Context, largeModel, smallModel string) error {
	var largeMatches, smallMatches []modelMatch
	var err error
	app.awaitPlugins(ctx, func() bool {
		providers := app.config.Config().Providers.Copy()
		largeMatches, smallMatches, err = findModels(providers, largeModel, smallModel)
		return err == nil && (largeModel == "" || len(largeMatches) > 0) && (smallModel == "" || len(smallMatches) > 0)
	})
	if err := cmp.Or(ctx.Err(), err); err != nil {
		return err
	}

	var largeProviderID string

	// Override large model.
	if largeModel != "" {
		found, err := validateMatches(largeMatches, largeModel, "large")
		if err != nil {
			return err
		}
		largeProviderID = found.provider
		slog.Info("Overriding large model for non-interactive run", "provider", found.provider, "model", found.modelID)
		app.config.OverridePreferredModel(config.SelectedModelTypeLarge, config.SelectedModel{
			Provider: found.provider,
			Model:    found.modelID,
		})
	}

	// Override small model.
	switch {
	case smallModel != "":
		found, err := validateMatches(smallMatches, smallModel, "small")
		if err != nil {
			return err
		}
		slog.Info("Overriding small model for non-interactive run", "provider", found.provider, "model", found.modelID)
		app.config.OverridePreferredModel(config.SelectedModelTypeSmall, config.SelectedModel{
			Provider: found.provider,
			Model:    found.modelID,
		})

	case largeModel != "":
		// No small model specified, but large model was - use provider's default.
		smallCfg := app.GetDefaultSmallModel(largeProviderID)
		app.config.OverridePreferredModel(config.SelectedModelTypeSmall, smallCfg)
	}

	return app.Agent().UpdateModels(ctx)
}

// overrideReasoningEffort validates the requested reasoning effort against
// the model the session runs on and applies it to that session.
func (app *App) overrideReasoningEffort(ctx context.Context, sessionID, reasoningEffort string) error {
	model, err := app.Agent().SessionModel(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("no large model to apply the reasoning effort to: %w", err)
	}
	selected := model.ModelCfg
	if err := app.config.Config().ValidateReasoningEffort(selected.Provider, selected.Model, reasoningEffort); err != nil {
		return err
	}
	selected.ReasoningEffort = reasoningEffort
	slog.Info("Overriding reasoning effort for non-interactive run",
		"provider", selected.Provider,
		"model", selected.Model,
		"reasoning_effort", reasoningEffort)
	return app.Agent().SetSessionModel(ctx, sessionID, selected)
}

// GetDefaultSmallModel returns the default small model for the given
// provider. Falls back to the large model if no default is found.
func (app *App) GetDefaultSmallModel(providerID string) config.SelectedModel {
	cfg := app.config.Config()
	largeModelCfg := cfg.Models[config.SelectedModelTypeLarge]

	// Find the provider in the known providers list to get its default small model.
	knownProviders, _ := config.Providers(cfg)
	var knownProvider *catwalk.Provider
	for _, p := range knownProviders {
		if string(p.ID) == providerID {
			knownProvider = &p
			break
		}
	}

	// For unknown/local providers, use the large model as small.
	if knownProvider == nil {
		slog.Warn("Using large model as small model for unknown provider", "provider", providerID, "model", largeModelCfg.Model)
		return largeModelCfg
	}

	defaultSmallModelID := knownProvider.DefaultSmallModelID
	model := cfg.GetModel(providerID, defaultSmallModelID)
	if model == nil {
		slog.Warn("Default small model not found, using large model", "provider", providerID, "model", largeModelCfg.Model)
		return largeModelCfg
	}

	// A subscription-authenticated provider only serves the models its
	// subscription grants, so the default small model must come from that
	// catalog as well. This applies to ChatGPT-authenticated OpenAI and
	// Grok-authenticated xAI alike.
	if largeModelCfg.Provider == providerID {
		var pick func(config.ProviderConfig) *catwalk.Model
		switch providerID {
		case string(catwalk.InferenceProviderOpenAI):
			pick = chatGPTSmallModel
		case string(catwalk.InferenceProviderXAI):
			pick = grokSmallModel
		}
		if pick != nil {
			if pc, ok := cfg.Providers.Get(providerID); ok && pc.OAuthToken != nil {
				if small := pick(pc); small != nil {
					return config.SelectedModel{
						Provider:        providerID,
						Model:           small.ID,
						MaxTokens:       small.DefaultMaxTokens,
						ReasoningEffort: small.Reasoning.DefaultEffortLevel,
					}
				}
				return largeModelCfg
			}
		}
	}

	slog.Info("Using provider default small model", "provider", providerID, "model", defaultSmallModelID)
	return config.SelectedModel{
		Provider:        providerID,
		Model:           defaultSmallModelID,
		MaxTokens:       model.DefaultMaxTokens,
		ReasoningEffort: model.Reasoning.DefaultEffortLevel,
	}
}

// chatGPTSmallModel picks a lightweight model from the ChatGPT catalog,
// preferring a "mini" variant and falling back to the last entry (the
// catalog lists heavier models first). Returns nil when the catalog is
// empty.
func chatGPTSmallModel(pc config.ProviderConfig) *catwalk.Model {
	for i := range pc.ChatGPTModels {
		if strings.Contains(pc.ChatGPTModels[i].ID, "mini") {
			return &pc.ChatGPTModels[i]
		}
	}
	if len(pc.ChatGPTModels) > 0 {
		return &pc.ChatGPTModels[len(pc.ChatGPTModels)-1]
	}
	return nil
}

// grokSmallModel picks a lightweight model from the Grok catalog,
// preferring a "fast" or "mini" variant and falling back to the last
// entry (the catalog lists heavier models first). Returns nil when the
// catalog is empty.
func grokSmallModel(pc config.ProviderConfig) *catwalk.Model {
	for _, marker := range []string{"fast", "mini"} {
		for i := range pc.GrokModels {
			if strings.Contains(pc.GrokModels[i].ID, marker) {
				return &pc.GrokModels[i]
			}
		}
	}
	if len(pc.GrokModels) > 0 {
		return &pc.GrokModels[len(pc.GrokModels)-1]
	}
	return nil
}

func (app *App) setupEvents() {
	ctx, cancel := context.WithCancel(app.globalCtx)
	app.eventsCtx = ctx
	app.subscribe(ctx, "sessions", app.Sessions.Subscribe)
	app.subscribe(ctx, "messages", app.Messages.Subscribe)
	app.subscribeMustDeliver(ctx, "permissions", app.Permissions.Subscribe)
	app.subscribeMustDeliver(ctx, "permissions-notifications", app.Permissions.SubscribeNotifications)
	app.subscribeMustDeliver(ctx, "question-batches", app.Questions.Subscribe)
	app.subscribeMustDeliver(ctx, "question-notifications", app.Questions.SubscribeNotifications)
	// SSH credential prompts hang a running ssh command if lost, so
	// the fan-in must not drop them.
	app.subscribeMustDeliver(ctx, "ssh-prompts", app.SSHPrompts.Subscribe)
	app.subscribeMustDeliver(ctx, "ssh-notifications", app.SSHPrompts.SubscribeNotifications)
	app.subscribeMustDeliver(ctx, "permissions-mode", app.Permissions.SubscribeModeChanges)
	app.tellPluginsMode(ctx)
	app.subscribeMustDeliver(ctx, "terminal-sessions", app.Terminal.Subscribe)
	// Terminal calls forwarded to a client stall the agent if lost.
	app.subscribeMustDeliver(ctx, "terminal-calls", app.Terminal.SubscribeCalls)
	app.subscribe(ctx, "history", app.History.Subscribe)
	app.subscribe(ctx, "agent-notifications", app.agentNotifications.Subscribe)
	// Pinentry transitions are rare and drive the terminal handover, so
	// they must not be dropped: a lost release/restore would leave the
	// terminal in the wrong state. The same goes for integrated pinentry
	// credential prompts, which hang a GPG command if lost.
	app.subscribeMustDeliver(ctx, "pinentry", app.Pinentry.Subscribe)
	app.subscribeMustDeliver(ctx, "pinentry-prompts", app.PinentryPrompts.Subscribe)
	app.subscribeMustDeliver(ctx, "pinentry-notifications", app.PinentryPrompts.SubscribeNotifications)
	app.subscribeMustDeliver(ctx, "run-completions", app.runCompletions.Subscribe)
	app.subscribe(ctx, "mcp", app.MCPManager.SubscribeEvents)
	app.subscribe(ctx, "mcp-channels", app.ChannelEvents)
	app.subscribe(ctx, "lsp", app.LSPManager.SubscribeEvents)
	app.subscribe(ctx, "tool-progress", app.toolProgress.Subscribe)
	app.subscribe(ctx, "prompt-queues", app.queueChanges.Subscribe)
	if app.Skills != nil {
		app.subscribe(ctx, "skills", app.Skills.SubscribeEvents)
	}
	cleanupFunc := func(context.Context) error {
		cancel()
		app.serviceEventsWG.Wait()
		app.events.Shutdown()
		return nil
	}
	app.cleanupFuncs = append(app.cleanupFuncs, cleanupFunc)
}

// StartMCP starts this app's MCP servers in the background. Callers that
// consume ChannelEvents subscribe first so no early push is dropped.
func (app *App) StartMCP(ctx context.Context) {
	// Arm synchronously so WaitForInit blocks for the in-flight init.
	app.MCPManager.ArmInit()
	// Config-disabled servers the user enabled via Toggle MCPs have a
	// repository-scoped enabled override; force-start them so the toggle
	// survives restarts. A read failure only means the override is skipped.
	var forceStart []string
	if enabled, err := app.Sessions.MCPServersEnabled(ctx); err != nil {
		slog.Warn("Failed to list enabled MCP overrides; config-disabled servers stay disabled", "error", err)
	} else {
		for _, name := range enabled {
			if m, ok := app.config.Config().MCP[name]; ok && m.Disabled {
				forceStart = append(forceStart, name)
			}
		}
	}
	// Servers disabled for this repository via Toggle MCPs are not started.
	localDisabled, err := app.Sessions.MCPDisabledServers(ctx)
	if err != nil {
		slog.Warn("Failed to list disabled MCP overrides; starting them anyway", "error", err)
	}
	go app.MCPManager.Initialize(ctx, forceStart, localDisabled)
}

// ChannelEvents streams channel pushes from servers this app both declares
// and opted in (see mcp.ChannelOptIn).
func (app *App) ChannelEvents(ctx context.Context) <-chan pubsub.Event[mcp.Event] {
	raw := app.MCPManager.SubscribeChannelEvents(ctx)
	scoped := make(chan pubsub.Event[mcp.Event], 64)
	go func() {
		defer close(scoped)
		for ev := range raw {
			if !channelRoutable(app.config, ev.Payload.Name) {
				continue
			}
			select {
			case scoped <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return scoped
}

// channelRoutable reports whether cfg declares server name and opted it in as a channel.
func channelRoutable(cfg *config.ConfigStore, name string) bool {
	m, declared := cfg.Config().MCP[name]
	return declared && mcp.ChannelOptIn(m, cfg.Overrides().EnabledChannels, name)
}

// eventCoalesceKey keeps at most one pending message, tool or shell progress,
// or prompt queue update per item for each slow app.events subscriber.
func eventCoalesceKey(ev pubsub.Event[tea.Msg]) string {
	switch e := ev.Payload.(type) {
	case pubsub.Event[message.Message]:
		if k := message.CoalesceKey(e); k != "" {
			return "msg:" + k
		}
	case pubsub.Event[tools.ToolProgress]:
		if k := toolProgressCoalesceKey(e); k != "" {
			return "tool-progress:" + k
		}
	case pubsub.Event[proto.ShellProgress]:
		p := e.Payload
		return "shell-progress:" + p.SessionID + "\x00" + p.RunID + "\x00" + p.Command
	case pubsub.Event[notify.QueueChanged]:
		if k := queueCoalesceKey(e); k != "" {
			return "prompt-queue:" + k
		}
	}
	return ""
}

func toolProgressCoalesceKey(ev pubsub.Event[tools.ToolProgress]) string {
	return ev.Payload.ToolCallID
}

func queueCoalesceKey(ev pubsub.Event[notify.QueueChanged]) string {
	return ev.Payload.SessionID
}

// subscribe fans a service's event stream into the shared app.events
// broker on app.serviceEventsWG, re-publishing each upstream event as a
// tea.Msg. Upstream must-deliver events stay must-deliver. The goroutine
// exits when ctx is cancelled or the upstream channel closes. It is a
// generic method (Go 1.27) so it can live in the App namespace while still
// inferring the upstream event type T.
func (app *App) subscribe[T any](
	ctx context.Context,
	name string,
	subscriber func(context.Context) <-chan pubsub.Event[T],
) {
	// Subscribe before returning: a subscription made on the goroutine
	// can start after the service has published, losing that event.
	subCh := subscriber(ctx)
	app.serviceEventsWG.Go(func() {
		for {
			select {
			case event, ok := <-subCh:
				if !ok {
					slog.Debug("Subscription channel closed", "name", name)
					return
				}
				if event.MustDeliver {
					app.events.PublishMustDeliver(ctx, pubsub.UpdatedEvent, tea.Msg(event))
				} else {
					app.events.Publish(pubsub.UpdatedEvent, tea.Msg(event))
				}
			case <-ctx.Done():
				slog.Debug("Subscription cancelled", "name", name)
				return
			}
		}
	})
}

// subscribeMustDeliver is the bounded-blocking fan-in variant of
// [App.subscribe]: it re-publishes upstream events onto the shared
// app.events broker using PublishMustDeliver instead of Publish. Use
// this for terminal events that subscribers cannot tolerate losing —
// notably RunComplete, which is the authoritative end-of-run signal
// for `crush run`. A lossy fan-in here can drop the only terminal
// event and hang non-interactive clients waiting on it.
func (app *App) subscribeMustDeliver[T any](
	ctx context.Context,
	name string,
	subscriber func(context.Context) <-chan pubsub.Event[T],
) {
	// Subscribe before returning: a subscription made on the goroutine
	// can start after the service has published, losing that event.
	subCh := subscriber(ctx)
	app.serviceEventsWG.Go(func() {
		for {
			select {
			case event, ok := <-subCh:
				if !ok {
					slog.Debug("Subscription channel closed", "name", name)
					return
				}
				app.events.PublishMustDeliver(ctx, pubsub.UpdatedEvent, tea.Msg(event))
			case <-ctx.Done():
				slog.Debug("Subscription cancelled", "name", name)
				return
			}
		}
	})
}

func (app *App) InitCoderAgent(ctx context.Context) error {
	return app.initCoderAgent(ctx, true)
}

// InitCoderAgentNonInteractive initializes the coder agent without
// interactive-only tools (e.g. question).
func (app *App) InitCoderAgentNonInteractive(ctx context.Context) error {
	return app.initCoderAgent(ctx, false)
}

// InitCoderAgentAsking initializes a non-interactive coder agent that can
// still ask the user questions, for a front end that shows them but hosts
// none of the other interactive tools.
func (app *App) InitCoderAgentAsking(ctx context.Context) error {
	return app.initCoderAgentWith(ctx, false, true)
}

func (app *App) initCoderAgent(ctx context.Context, interactive bool) error {
	return app.initCoderAgentWith(ctx, interactive, false)
}

// initCoderAgentWith builds the workspace's coder coordinator, offering a
// headless one the question tool when askQuestions is set. It is
// create-only: once a coordinator exists the call is a no-op, so a
// channel push initializing the agent headlessly cannot race a client
// attach into building a second coordinator. The one refinement is an
// upgrade: an interactive initializer gives a coordinator that was built
// headlessly the interactive-only tools it lacks. It stays the same
// coordinator, which holds the runs, the queues, and what clients set on
// the agent.
func (app *App) initCoderAgentWith(ctx context.Context, interactive, askQuestions bool) error {
	app.agentInitMu.Lock()
	defer app.agentInitMu.Unlock()
	if app.AgentCoordinator != nil {
		if interactive {
			app.AgentCoordinator.SetInteractive()
		}
		return nil
	}
	coderAgentCfg := app.config.Config().Agents[config.AgentCoder]
	if coderAgentCfg.ID == "" {
		return fmt.Errorf("coder agent configuration is missing")
	}
	coord, err := agent.NewCoordinator(ctx, agent.CoordinatorOptions{
		Config:       app.config,
		Sessions:     app.Sessions,
		Messages:     app.Messages,
		Permissions:  app.Permissions,
		Questions:    app.Questions,
		Terminal:     app.Terminal,
		History:      app.History,
		FileTracker:  app.FileTracker,
		LSPManager:   app.LSPManager,
		MCP:          app.MCPManager,
		Notify:       app.agentNotifications,
		RunComplete:  app.runCompletions,
		ToolProgress: app.toolProgress,
		QueueChanged: app.queueChanges,
		Skills:       app.Skills,
		HookRunner:   app.hookRunner,
		Plugins:      app.Plugins,
		Interactive:  interactive,
		AskQuestions: askQuestions,
		ShellOwner:   app,
		Ledger:       app.Ledger,
		SessionRoots: app.SessionRoots,
		ShellEnv:     app.shellEnv,
	})
	if err != nil {
		slog.Error("Failed to create coder agent", "err", err)
		return err
	}
	// An interactive session opens in the configured default mode. A
	// headless coordinator starts on the coder, since nobody is there to
	// hand a plan over. A headless run that joins a coordinator an
	// interactive client built finds it in whatever mode that client chose,
	// so `crush run` switches it to the coder itself.
	if interactive && app.config.Config().Options.StartsInPlanMode() {
		if err := coord.SetMainAgent(config.AgentPlan); err != nil {
			slog.Warn("Failed to start in plan mode", "error", err)
		}
	}
	app.AgentCoordinator = coord
	go app.refreshCatalogs(app.globalCtx, coord)
	return nil
}

// Agent returns the coder coordinator under the init lock, or nil when it
// has not been built yet. Every reader of the AgentCoordinator field goes
// through here, so none races its creation.
func (app *App) Agent() agent.Coordinator {
	app.agentInitMu.Lock()
	defer app.agentInitMu.Unlock()
	return app.AgentCoordinator
}

// RunningBackgroundJobs reports how many background shells the agent has
// running for the session tree sessionID belongs to, or 0 when that tree
// cannot be resolved.
func (app *App) RunningBackgroundJobs(ctx context.Context, sessionID string) int {
	root, err := app.SessionRoots.Resolve(ctx, app.Sessions, sessionID)
	if err != nil || root == "" {
		return 0
	}
	return shell.GetBackgroundShellManager().Running(shell.JobScope{Owner: app, Session: root})
}

// Subscribe sends events to the TUI as tea.Msgs.
func (app *App) Subscribe(program *tea.Program) {
	defer log.RecoverPanic("app.Subscribe", func() {
		slog.Info("TUI subscription panic: attempting graceful shutdown")
		program.Quit()
	})

	app.tuiWG.Add(1)
	tuiCtx, tuiCancel := context.WithCancel(app.globalCtx)
	app.cleanupFuncs = append(app.cleanupFuncs, func(context.Context) error {
		slog.Debug("Cancelling TUI message handler")
		tuiCancel()
		app.tuiWG.Wait()
		return nil
	})
	defer app.tuiWG.Done()

	// An interactive UI is attached: interactive terminal sessions can now
	// be driven by a person instead of failing fast.
	app.hostsTUI.Store(true)
	if app.Terminal != nil {
		app.Terminal.SetAvailable(true)
	}

	events := app.events.Subscribe(tuiCtx)
	// Plugins may have changed the config since the TUI first read it.
	program.Send(pluginsChangedConfig)
	for {
		select {
		case <-tuiCtx.Done():
			slog.Debug("TUI message handler shutting down")
			return
		case ev, ok := <-events:
			if !ok {
				slog.Debug("TUI message channel closed")
				return
			}
			program.Send(ev.Payload)
		}
	}
}

// Shutdown performs a graceful shutdown of the application.
func (app *App) Shutdown() {
	start := time.Now()
	defer func() { slog.Debug("Shutdown took " + time.Since(start).String()) }()
	app.closing.Store(true)

	// First, cancel all agents and wait for them to finish. This must complete
	// before closing the DB so agents can finish writing their state.
	if coord := app.Agent(); coord != nil {
		coord.CancelAll()
	}
	app.fireSessionEnd()
	app.Plugins.Close()

	// Shared shutdown context for all timeout-bounded cleanup.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Drain any debounced message updates before the DB-close cleanup
	// runs in the parallel block below. message.Service buffers
	// streaming deltas (see internal/message/message.go) and we must
	// land them while the connection is still open.
	if app.Messages != nil {
		if err := app.Messages.FlushAll(shutdownCtx); err != nil {
			slog.Error("Failed to flush pending message updates on shutdown", "error", err)
		}
	}

	// Stop reclaiming space after deleted sessions while the connection is
	// still open.
	if app.Sessions != nil {
		app.Sessions.Close()
	}

	// Now run remaining cleanup tasks in parallel.
	var wg sync.WaitGroup

	// Send exit event
	wg.Go(func() {
		event.AppExited()
	})

	// Kill the background shells this app started. The shell manager is
	// shared by the whole process, and the server hosts one app per
	// workspace, so other workspaces' shells must keep running.
	wg.Go(func() {
		shell.GetBackgroundShellManager().KillOwned(shutdownCtx, app)
	})

	// Kill the interactive terminal sessions. A TUI in this process owns
	// every one of them; a server hosts one app per workspace, so other
	// workspaces' terminals must keep running.
	wg.Go(func() {
		if app.hostsTUI.Load() {
			shell.GetInteractiveSessionManager().KillAll()
		} else if app.Terminal != nil {
			app.Terminal.KillShown()
		}
	})

	// Close herdr client to stop its background writer.
	app.herdrClient.Close()

	// Shutdown all LSP clients.
	wg.Go(func() {
		app.LSPManager.KillAll(shutdownCtx)
	})

	// Call all cleanup functions.
	for _, cleanup := range app.cleanupFuncs {
		if cleanup != nil {
			wg.Go(func() {
				if err := cleanup(shutdownCtx); err != nil {
					slog.Error("Failed to cleanup app properly on shutdown", "error", err)
				}
			})
		}
	}
	wg.Wait()
}

// checkForUpdates checks for available updates.
func (app *App) checkForUpdates(ctx context.Context) {
	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	info, err := update.Check(checkCtx, version.Version, update.Default)
	if err != nil || !info.Available() {
		return
	}
	app.events.Publish(pubsub.UpdatedEvent, UpdateAvailableMsg{
		CurrentVersion: info.Current,
		LatestVersion:  info.Latest,
		IsDevelopment:  info.IsDevelopment(),
	})
}

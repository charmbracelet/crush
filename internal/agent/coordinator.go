package agent

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	fantasyagent "charm.land/fantasy/v2/agent"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/ledger"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/terminal"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"charm.land/fantasy/v2"
	"charm.land/fantasy/v2/adapters/openrouter"
	"charm.land/fantasy/v2/modelcatalog"
)

// Coordinator errors.
var (
	errCoderAgentNotConfigured    = errors.New("coder agent not configured")
	errPlanAgentNotConfigured     = errors.New("plan agent not configured")
	ErrMainAgentNotFound          = errors.New("main agent not found")
	errModelProviderNotConfigured = errors.New("model provider not configured")
	errModelNotSelected           = errors.New("model not selected")
	errModelNotFound              = errors.New("model not found in provider config")
)

// aheadRefreshTimeout bounds an OAuth renewal that runs ahead of expiry.
// It is detached from the turn, so nothing else would ever stop it.
const aheadRefreshTimeout = 2 * time.Minute

// backgroundRefreshShutdownWait bounds how long shutdown waits for an
// ahead-of-time OAuth renewal to save its result. Shutdown cancels a
// renewal that has not reached the provider yet, so the wait only matters
// for one whose exchange is already in flight, and it has to cover that
// exchange plus the write to disk.
const backgroundRefreshShutdownWait = config.TokenExchangeTimeout + 5*time.Second

// servingProvider returns the fantasy provider package that serves the
// given provider and model. Providers with bespoke SDKs (Bedrock, Azure,
// Google, Vertex AI, OpenRouter, Vercel, Hyper) are selected by ID;
// everything else, gateways like Copilot and OpenCode included, is
// determined by the catwalk type, which describes the API endpoint
// format the model speaks and so the key its provider options are read
// from.
func servingProvider(providerCfg config.ProviderConfig, model catwalk.Model) string {
	switch providerCfg.ID {
	case string(catwalk.InferenceProviderBedrock), string(catwalk.InferenceProviderBedrockEurope):
		return apiBedrock
	case string(catwalk.InferenceProviderAzure):
		return apiAzure
	case string(catwalk.InferenceProviderGemini), string(catwalk.InferenceProviderVertexAI):
		return apiGoogle
	case string(catwalk.InferenceProviderOpenRouter):
		return apiOpenRouter
	case string(catwalk.InferenceProviderVercel):
		return apiVercel
	case hyper.Name:
		return apiHyper
	}

	switch model.EffectiveType(providerCfg.Type) {
	case catwalk.TypeResponses:
		return apiOpenAI
	case catwalk.TypeMessages:
		return apiAnthropic
	case catwalk.TypeCompletions:
		return apiOpenAICompat
	default:
		// Custom provider types (litellm, ollama, lmstudio, ...) are
		// handled by the caller through IsKnownCustomProvider.
		return string(providerCfg.Type)
	}
}

type Coordinator interface {
	SetMainAgent(agentName string) error
	// MainAgent names the current main agent, as last set by SetMainAgent.
	MainAgent() string
	// SetInteractive gives the agents of a coordinator built headlessly the
	// interactive-only tools they lack. A headless run in flight keeps the
	// tools it has, so while one is, this waits for a prompt that finds the
	// agent idle.
	SetInteractive()
	Run(ctx context.Context, sessionID, prompt string, attachments ...message.Attachment) (*RunResult, error)
	// RunAccepted runs a call that was already accepted via
	// BeginAccepted on the fire-and-forget dispatch path. The handle is
	// the only carrier of accept-state across the backend.runAgent /
	// Coordinator / sessionAgent.Run layers: it reaches
	// sessionAgent.Run as SessionAgentCall.Accepted, where it is
	// consumed under dispatchMu once the accepted -> (cancel-on-entry |
	// queued | active) transition is chosen.
	RunAccepted(ctx context.Context, accept *AcceptedRun, sessionID, prompt string, attachments ...message.Attachment) (*RunResult, error)
	BeginAccepted(sessionID string) *AcceptedRun
	Cancel(sessionID string)
	// CancelClient cancels only what one client, named with WithClientID,
	// started in the session.
	CancelClient(sessionID, clientID string)
	CancelAll()
	// StopSession cancels everything working on a session that is about to
	// be deleted, detached subagents included, and waits for it to stop. It
	// fails with ctx's error if that takes too long.
	StopSession(ctx context.Context, sessionID string) error
	IsSessionBusy(sessionID string) bool
	IsBusy() bool
	// ListSettledMessages reads a session's transcript, first settling any
	// tool calls a dead process left without a reply.
	ListSettledMessages(ctx context.Context, sessionID string) ([]message.Message, error)
	QueuedPrompts(sessionID string) int
	QueuedPromptsList(sessionID string) []message.QueuedPrompt
	ClearQueue(sessionID string)
	AddNote(sessionID, text string)
	Summarize(context.Context, string, string) error
	RestoreSummarize(context.Context, string) error
	SummarizePreview(context.Context, string, string) (compaction.Preview, error)
	ConfirmSummarize(context.Context, string, compaction.Preview) error
	DiscardSummarize(context.Context, string, string) error
	Model() Model
	UpdateModels(ctx context.Context) error
	// SetSessionModel pins a session's model from its next turn on.
	SetSessionModel(ctx context.Context, sessionID string, model config.SelectedModel) error
	// SetSessionSmallModel pins the model a session uses for titles and web
	// pages, which otherwise is the default small model.
	SetSessionSmallModel(ctx context.Context, sessionID string, model config.SelectedModel) error
	// SessionModel reports the model a session runs on.
	SessionModel(ctx context.Context, sessionID string) (Model, error)
	GenerateTitle(ctx context.Context, sessionID, prompt string)
	// SetHostContext records what the host application has in view;
	// each run from then on tells the model about it.
	SetHostContext(hc proto.HostContext)
	HostContext() proto.HostContext
}

type coordinator struct {
	cfg          *config.ConfigStore
	sessions     session.Service
	messages     message.Service
	permissions  permission.Service
	questions    question.Service
	terminal     terminal.Service
	history      history.Service
	filetracker  filetracker.Service
	lspManager   *lsp.Manager
	mcp          *mcp.Manager
	notify       pubsub.Publisher[notify.Notification]
	runComplete  pubsub.Publisher[notify.RunComplete]
	planComplete pubsub.Publisher[notify.RunComplete]
	toolProgress pubsub.Publisher[tools.ToolProgress]
	queueChanged pubsub.Publisher[notify.QueueChanged]
	interactive  bool
	askQuestions bool
	shellOwner   any
	shellEnv     []string
	roots        *session.Roots
	ledger       ledger.Service

	// agentMu guards mainAgent and mainAgentName: SetMainAgent runs on
	// HTTP handler goroutines while runs, cancels, and probes read the
	// current agent from their own goroutines.
	agentMu       sync.RWMutex
	mainAgent     SessionAgent
	mainAgentName string
	agents        map[string]SessionAgent
	hookRunner    *hooks.Runner

	// upgradeWanted records a SetInteractive on a headless coordinator, and
	// upgraded that it took effect.
	upgradeWanted atomic.Bool
	upgraded      atomic.Bool

	// awsRefresh shares one AWS SSO login among requests that need it.
	awsRefresh singleflight.Group
	// modelsGen counts rebuilds; shared builds refresh when it moves.
	modelsGen atomic.Uint64
	// builds shares provider clients across every agent and session.
	buildsMu sync.Mutex
	builds   map[buildKey]*sharedBuild

	// sessionModels is the selection each session is pinned to.
	sessionModelsMu sync.Mutex
	sessionModels   map[string]config.SelectedModel
	// sessionSmallModels is the same for the small model, for sessions that
	// do not use the default. Guarded by sessionModelsMu.
	sessionSmallModels map[string]config.SelectedModel

	// dispatched tracks detached subagents by parent session and label.
	dispatched *csync.Map[string, *dispatchedAgent]
	reports    reportsUnderway
	// dispatchMu makes checking a label and registering it one step.
	dispatchMu sync.Mutex
	// dispatchRuns counts subagent run goroutines. They outlive settling
	// to record or deliver a report, so shutdown waits on this rather than
	// on the entries for their last database write.
	dispatchRuns inFlight
	// names hands each new subagent its first name.
	names subagentNamer
	// backgroundAfter is how long a blocking subagent runs before it is
	// moved to the background. It mirrors the bash tool's threshold and is
	// a field only so tests can shorten it.
	backgroundAfter time.Duration
	// instance identifies this process on the work it starts; may be empty.
	instance string
	// subSessions counts the runs in flight on each subagent session, so
	// the busy check sees subagents the main agent is not running itself.
	subSessionsMu sync.Mutex
	subSessions   map[string]int
	// settleMu serializes transcript repairs so two readers cannot both
	// settle one orphaned call.
	settleMu sync.Mutex

	// Skills discovery results (session-start snapshot).
	// skillsMgr holds the discovered skills and the physical skills roots
	// pinned when the workspace loaded.
	skillsMgr    *skills.Manager
	skillTracker *skills.Tracker

	// prompts holds each main agent's prompt template, and skillKeys the
	// skill toggle state its system prompt was last built with, so a
	// toggle rebuilds the prompt on the next turn. Guarded by skillKeysMu.
	prompts     map[string]*prompt.Prompt
	skillKeys   map[string]string
	skillKeysMu sync.Mutex

	// promptTexts is every prompt's text, read once at startup.
	promptTexts map[string]string

	readyWg errgroup.Group

	hostContext csync.Value[proto.HostContext]

	// titles is shared by every agent built here, sub-agents included, so
	// CancelAll on the current agent drains all title generation.
	titles titleTracker

	// bgRefreshMu guards bgRefreshClosed and bgRefreshInFlight, and makes
	// checking them and registering with bgRefreshes one step, so shutdown
	// cannot miss a renewal that starts just as it begins.
	bgRefreshMu       sync.Mutex
	bgRefreshClosed   bool
	bgRefreshCtx      context.Context // cancelled when shutdown begins
	bgRefreshCancel   context.CancelFunc
	bgRefreshInFlight map[string]bool // provider ID -> ahead-of-time renewal running
	bgRefreshes       sync.WaitGroup
	// refreshAhead performs an ahead-of-time renewal. Nil means the
	// config store's RefreshOAuthToken; tests substitute their own.
	refreshAhead func(ctx context.Context, providerID string) error
}

// CoordinatorOptions holds the dependencies for NewCoordinator. Using a
// struct keeps the constructor self-documenting and avoids a long
// positional parameter list.
type CoordinatorOptions struct {
	Config      *config.ConfigStore
	Sessions    session.Service
	Messages    message.Service
	Permissions permission.Service
	Questions   question.Service
	Terminal    terminal.Service
	History     history.Service
	FileTracker filetracker.Service
	LSPManager  *lsp.Manager
	// MCP is the app's MCP manager, whose servers the agents call; required.
	MCP          *mcp.Manager
	Notify       pubsub.Publisher[notify.Notification]
	RunComplete  pubsub.Publisher[notify.RunComplete]
	ToolProgress pubsub.Publisher[tools.ToolProgress]
	QueueChanged pubsub.Publisher[notify.QueueChanged]
	Skills       *skills.Manager
	HookRunner   *hooks.Runner
	Interactive  bool
	// AskQuestions offers the question tool to a non-interactive agent, for
	// a front end that can ask the user but hosts none of the other
	// interactive tools.
	AskQuestions bool
	// ShellOwner tags the background shells the bash tool starts, so the
	// owner can stop its own shells without touching anyone else's.
	ShellOwner any
	// Instance is the ID of the running [Instance].
	Instance string
	// SessionRoots resolves subagent sessions to their top-level session,
	// so a subagent's background jobs belong to the session it serves.
	// Nil gives the coordinator its own.
	SessionRoots *session.Roots
	// Ledger persists session memory. Nil disables observation and leaves
	// compaction summarizing with a model, which is the default.
	Ledger ledger.Service
	// ShellEnv overrides the environment of every command the agents' tools run.
	ShellEnv []string
}

func NewCoordinator(ctx context.Context, opts CoordinatorOptions) (Coordinator, error) {
	// Skills are pre-discovered by the caller (see app.New /
	// backend.CreateWorkspace) and passed in via the manager. If no
	// manager was provided (legacy callers), fall back to an in-line
	// discovery so the coordinator still works.
	skillsMgr := opts.Skills
	if skillsMgr == nil {
		skillsMgr = discoverSkills(opts.Config)
	}
	skillTracker := skillsMgr.NewTracker()

	c := &coordinator{
		cfg:             opts.Config,
		sessions:        opts.Sessions,
		messages:        opts.Messages,
		permissions:     opts.Permissions,
		questions:       opts.Questions,
		terminal:        opts.Terminal,
		history:         opts.History,
		filetracker:     opts.FileTracker,
		lspManager:      opts.LSPManager,
		mcp:             opts.MCP,
		notify:          opts.Notify,
		runComplete:     opts.RunComplete,
		toolProgress:    opts.ToolProgress,
		queueChanged:    opts.QueueChanged,
		agents:          make(map[string]SessionAgent),
		skillsMgr:       skillsMgr,
		skillTracker:    skillTracker,
		interactive:     opts.Interactive,
		askQuestions:    opts.AskQuestions,
		hookRunner:      opts.HookRunner,
		shellOwner:      opts.ShellOwner,
		instance:        opts.Instance,
		shellEnv:        opts.ShellEnv,
		roots:           cmp.Or(opts.SessionRoots, new(session.Roots)),
		dispatched:      csync.NewMap[string, *dispatchedAgent](),
		backgroundAfter: subAgentBackgroundAfter,
		ledger:          opts.Ledger,
	}
	if c.runComplete != nil {
		c.planComplete = &planRunCompletePublisher{
			workingDir: c.cfg.WorkingDir(),
			downstream: c.runComplete,
			enabled:    func() bool { return c.cfg.Config().Options.GetSavePlans() },
		}
	}

	agentCfg, ok := opts.Config.Config().Agents[config.AgentCoder]
	if !ok {
		return nil, errCoderAgentNotConfigured
	}

	promptTexts, err := loadPromptTexts(c.cfg)
	if err != nil {
		return nil, err
	}
	c.promptTexts = promptTexts

	coderPrompt, err := c.mainPrompt(agentCfg)
	if err != nil {
		return nil, err
	}

	agent, err := c.buildAgent(ctx, &c.readyWg, coderPrompt, agentCfg, false)
	if err != nil {
		return nil, err
	}
	c.agents[config.AgentCoder] = agent

	planCfg, ok := c.cfg.Config().Agents[config.AgentPlan]
	if !ok {
		return nil, errPlanAgentNotConfigured
	}

	planSystemPrompt, err := c.mainPrompt(planCfg)
	if err != nil {
		return nil, err
	}

	planAgent, err := c.buildAgent(ctx, &c.readyWg, planSystemPrompt, planCfg, false)
	if err != nil {
		return nil, err
	}
	c.agents[config.AgentPlan] = planAgent

	c.prompts = map[string]*prompt.Prompt{
		config.AgentCoder: coderPrompt,
		config.AgentPlan:  planSystemPrompt,
	}
	key := c.skillToggleKey(ctx)
	c.skillKeys = map[string]string{
		config.AgentCoder: key,
		config.AgentPlan:  key,
	}

	c.mainAgent = agent
	c.mainAgentName = config.AgentCoder
	return c, nil
}

// activeAgent returns the coordinator's current main agent and its config
// name as one snapshot. Callers use the snapshot for the whole operation,
// so a SetMainAgent racing mid-flight never splits a run, model refresh, or
// summarize across two agents.
func (c *coordinator) activeAgent() (SessionAgent, string) {
	c.agentMu.RLock()
	defer c.agentMu.RUnlock()
	return c.mainAgent, c.mainAgentName
}

// currentAgent returns the current main agent.
func (c *coordinator) currentAgent() SessionAgent {
	agent, _ := c.activeAgent()
	return agent
}

func (c *coordinator) SetMainAgent(agentName string) error {
	c.agentMu.Lock()
	defer c.agentMu.Unlock()
	agent, ok := c.agents[agentName]
	if !ok {
		return fmt.Errorf("%w: %s", ErrMainAgentNotFound, agentName)
	}
	c.mainAgent = agent
	c.mainAgentName = agentName
	return nil
}

// MainAgent implements Coordinator.
func (c *coordinator) MainAgent() string {
	_, name := c.activeAgent()
	return name
}

// SetInteractive implements Coordinator.
func (c *coordinator) SetInteractive() {
	c.upgradeWanted.Store(true)
	c.upgradeIfIdle()
}

// isInteractive reports whether a user is there for the agents to ask, and to
// report to in a later turn.
func (c *coordinator) isInteractive() bool {
	return c.interactive || c.upgraded.Load()
}

// upgradeIfIdle carries out a SetInteractive unless a run is in flight. A run
// reads its tools anew at every step, so it would be handed some that nobody
// is there to answer.
func (c *coordinator) upgradeIfIdle() {
	if !c.upgradeWanted.Load() || c.isInteractive() || c.IsBusy() {
		return
	}
	// Every run rebuilds its tools, but not the system prompt that names
	// them. A run that finds the new tools waits here for the new prompt.
	c.skillKeysMu.Lock()
	defer c.skillKeysMu.Unlock()
	c.upgraded.Store(true)
	for name := range c.prompts {
		p, err := c.mainPrompt(c.cfg.Config().Agents[name])
		if err != nil {
			slog.Error("Failed to rebuild system prompt for interactive use", "agent", name, "error", err)
			continue
		}
		c.prompts[name] = p
		delete(c.skillKeys, name)
	}
}

// Run implements Coordinator.
func (c *coordinator) Run(ctx context.Context, sessionID string, prompt string, attachments ...message.Attachment) (*RunResult, error) {
	return c.run(ctx, nil, nil, sessionID, prompt, attachments...)
}

// RunAccepted implements Coordinator.
func (c *coordinator) RunAccepted(ctx context.Context, accept *AcceptedRun, sessionID string, prompt string, attachments ...message.Attachment) (*RunResult, error) {
	return c.run(ctx, accept, nil, sessionID, prompt, attachments...)
}

// runReport delivers a subagent or job report: it folds into a turn in
// progress, or starts one.
func (c *coordinator) runReport(ctx context.Context, sessionID string, report reportDelivery) (*RunResult, error) {
	return c.run(ctx, nil, &report, sessionID, report.PromptText())
}

// run is the shared implementation behind Run and RunAccepted. When
// accept is non-nil it is threaded onto the SessionAgentCall as
// Accepted so sessionAgent.Run can consume the accept reservation under
// dispatchMu; when nil (the in-process/local path) no accept tracking
// applies.
func (c *coordinator) run(ctx context.Context, accept *AcceptedRun, report *reportDelivery, sessionID string, prompt string, attachments ...message.Attachment) (*RunResult, error) {
	if err := c.readyWg.Wait(); err != nil {
		return nil, err
	}

	// MCP servers connect asynchronously (see mcp.Initialize).
	//
	// Interactive runs never wait for that to finish: the tool list below
	// is built from whatever is registered right now, servers still
	// connecting are simply absent from this run's palette, and they are
	// picked up by later runs once they register and publish
	// EventToolsListChanged. Blocking here froze the TUI for the duration
	// of the slowest server's connect timeout whenever a prompt was sent
	// before initialization finished — most visibly on the first message.
	//
	// Non-interactive runs get a single shot at the tool palette, so they
	// do wait for initialization to settle — but bounded by InitWaitBudget
	// rather than each server's connect timeout, so a server wedged
	// mid-handshake cannot stall a headless run for minutes. Past the
	// budget the turn proceeds without the stragglers; their tools simply
	// stay absent from this run.
	if !c.isInteractive() {
		if err := c.mcp.WaitForInitBudget(ctx, mcp.InitWaitBudget); err != nil {
			return nil, fmt.Errorf("failed to wait for MCP initialization: %w", err)
		}
	}

	// refresh models before each run. Snapshot the agent first: the run,
	// its model settings, and the model refresh below must all target the
	// same agent even if SetMainAgent swaps the main agent mid-flight.
	agent, agentName := c.activeAgent()
	model, err := c.modelForSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := c.updateAgentModels(ctx, agent, agentName, model); err != nil {
		return nil, fmt.Errorf("failed to update models: %w", err)
	}
	if err := c.refreshSkillPrompt(ctx, agent, agentName); err != nil {
		slog.Error("Failed to rebuild system prompt after skill toggle", "error", err)
	}
	maxTokens := model.CatwalkCfg.DefaultMaxTokens
	if model.ModelCfg.MaxTokens != 0 {
		maxTokens = model.ModelCfg.MaxTokens
	}

	providerCfg, ok := c.cfg.Config().Providers.Get(model.ModelCfg.Provider)
	if !ok {
		return nil, errModelProviderNotConfigured
	}

	mergedOptions, temp, topP, topK, freqPenalty, presPenalty := mergeCallOptions(model, providerCfg)

	// Inject session_id for OpenRouter sticky routing (no-op for other providers).
	injectOpenrouterSessionID(&mergedOptions, providerCfg, sessionID)

	if err := c.refreshTokenIfExpired(ctx, providerCfg); err != nil {
		// NOTE(@andreynering): We don't return here because the event handling to ask the user to reauthenticate
		// depends on the flow below. If refresh fails, proceed with the token we have.
		slog.Error("Failed to refresh OAuth2 token. Proceeding with existing token.", "error", err)
	}

	// Report the end of this turn when it ends: agent.Run returns only after
	// the turns queued behind it too. The mark keeps the dispatcher
	// (backend.runAgent) from publishing a duplicate for the error it gets.
	completions := c.completionPublisher(agentName)
	onComplete := func(rc notify.RunComplete) {
		if completions != nil {
			completions.PublishMustDeliver(ctx, pubsub.UpdatedEvent, rc)
			MarkRunCompletePublished(ctx)
		}
	}
	var storePrompt func(context.Context, func(*message.Recovery) error) error
	if c.recoversWork(ctx, report) {
		storePrompt = func(ctx context.Context, store func(*message.Recovery) error) error {
			return c.storeWithRecovery(ctx, agentName, sessionID, store)
		}
	}

	// Propagate the caller-supplied RunID (set via agent.WithRunID
	// at the HTTP boundary in backend.SendMessage) onto the
	// SessionAgentCall so the terminal RunComplete event echoes it
	// back.
	runID := RunIDFromContext(ctx)
	channel := ChannelFromContext(ctx)
	c.syncSessionChannel(ctx, sessionID, channel)
	run := func() (*RunResult, error) {
		call := SessionAgentCall{
			SessionID:         sessionID,
			RunID:             runID,
			ClientID:          clientIDFromContext(ctx),
			Channel:           channel,
			Prompt:            prompt,
			HostContext:       c.hostContext.Get(),
			storePrompt:       storePrompt,
			HiddenUserMessage: message.HiddenUserMessage(ctx),
			Attachments:       attachments,
			Model:             model,
			MaxOutputTokens:   maxTokens,
			ProviderOptions:   mergedOptions,
			Temperature:       temp,
			TopP:              topP,
			TopK:              callTopK(providerCfg, topK),
			FrequencyPenalty:  freqPenalty,
			PresencePenalty:   presPenalty,
			OnComplete:        onComplete,
			Accepted:          accept,
			OnAuthRefresh:     c.makeAuthRefreshCallback(providerCfg),
		}
		if report != nil {
			call.Report, call.handedOver = &report.SubAgentReport, report.handedOver
		}
		return agent.Run(ctx, call)
	}
	accept.awaitTurn(ctx)
	beforeLoaded := c.skillTracker.LoadedNames()
	result, originalErr := run()
	logTurnSkillUsage(sessionID, prompt, c.skillsMgr.ActiveSkills(), c.skillTracker, beforeLoaded)

	c.askToSignInAgain(originalErr, model)
	return result, originalErr
}

// syncSessionChannel reconciles the session's persisted channel binding with
// the origin of the turn about to run. A channel-originated turn (re)binds
// the session to that channel — the newest push wins — and a local turn
// clears a stale binding, since the session is no longer channel-driven once
// the user takes it over directly. This is the binding's whole lifecycle:
// it is only ever a reflection of the most recent turn's origin, and the
// column is dropped with the session row when the session is deleted, so
// there is no separate state to reap.
//
// Failures are logged and the turn proceeds: the binding is provenance for
// reply routing, not a precondition for running.
func (c *coordinator) syncSessionChannel(ctx context.Context, sessionID, channel string) {
	sess, err := c.sessions.Get(ctx, sessionID)
	if err != nil {
		// A missing session is expected (it may be created later in the
		// run), but a real database failure would otherwise be silent.
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("Failed to load session for channel binding sync",
				"session", sessionID, "channel", channel, "error", err)
		}
		return
	}
	if sess.Channel == channel {
		return
	}
	if _, err := c.sessions.SetChannel(ctx, sessionID, channel); err != nil {
		slog.Warn("Failed to sync session channel binding",
			"session", sessionID, "channel", channel, "error", err)
	}
}

// effectiveReasoningEffort returns the reasoning effort to apply for provider
// calls: the user's selection when the model lists it, otherwise the model's
// catalog default.
func effectiveReasoningEffort(model Model) (fantasy.Effort, bool) {
	if model.CatwalkCfg.CanReason() {
		if effort := model.ModelCfg.ReasoningEffort; effort != "" &&
			slices.Contains(model.CatwalkCfg.ReasoningEffortLevels(), effort) {
			if e, ok := parseEffort(effort); ok {
				return e, true
			}
		}
	}
	return modelcatalog.DefaultEffort(model.CatwalkCfg)
}

func getProviderOptions(model Model, providerCfg config.ProviderConfig) ProviderOptions {
	return buildProviderOptions(model, providerCfg, true)
}

// userProviderOptions returns only the provider_options the user configured
// on the model and its provider, without catwalk's provider_options or any
// reasoning settings derived from the model.
func userProviderOptions(model Model, providerCfg config.ProviderConfig) ProviderOptions {
	return buildProviderOptions(model, providerCfg, false)
}

// injectOpenrouterSessionID adds session_id to OpenRouter requests for sticky
// routing and upstream session grouping. Other providers reject the field.
func injectOpenrouterSessionID(opts *ProviderOptions, providerCfg config.ProviderConfig, sessionID string) {
	if providerCfg.ID != string(catwalk.InferenceProviderOpenRouter) {
		return
	}
	if _, exists := opts.Extra["session_id"]; !exists {
		opts.setExtra("session_id", session.HashID(sessionID))
	}
}

func mergeCallOptions(model Model, cfg config.ProviderConfig) (ProviderOptions, *float64, *float64, *int64, *float64, *float64) {
	modelOptions := getProviderOptions(model, cfg)
	temp := cmp.Or(model.ModelCfg.Temperature, model.CatwalkCfg.Options.Temperature)
	topP := cmp.Or(model.ModelCfg.TopP, model.CatwalkCfg.Options.TopP)
	topK := cmp.Or(model.ModelCfg.TopK, model.CatwalkCfg.Options.TopK)
	freqPenalty := cmp.Or(model.ModelCfg.FrequencyPenalty, model.CatwalkCfg.Options.FrequencyPenalty)
	presPenalty := cmp.Or(model.ModelCfg.PresencePenalty, model.CatwalkCfg.Options.PresencePenalty)
	return modelOptions, temp, topP, topK, freqPenalty, presPenalty
}

// skillOverrideOptions returns the prompt options carrying the
// repository-scoped skill toggle overrides. They read the DB at Build
// time, the same point where the config's disabled list is applied;
// refreshSkillPrompt rebuilds on the next turn after a toggle.
func (c *coordinator) skillOverrideOptions() []prompt.Option {
	disabled := func(ctx context.Context) []string {
		names, err := c.sessions.SkillsDisabled(ctx)
		if err != nil {
			slog.Error("Failed to list disabled skills for prompt", "error", err)
			return nil
		}
		return names
	}
	enabled := func(ctx context.Context) []string {
		names, err := c.sessions.SkillsEnabled(ctx)
		if err != nil {
			slog.Error("Failed to list enabled skills for prompt", "error", err)
			return nil
		}
		return names
	}
	return []prompt.Option{
		prompt.WithWorkingDir(c.cfg.WorkingDir()),
		prompt.WithSkillOverrides(disabled, enabled),
	}
}

// mainPrompt returns a main agent's system prompt template, which names the
// tools the agent has.
func (c *coordinator) mainPrompt(agentCfg config.Agent) (*prompt.Prompt, error) {
	return c.newPrompt(agentCfg.ID, append(
		c.skillOverrideOptions(),
		prompt.WithToolNames(c.effectiveToolNames(agentCfg, false)),
	)...)
}

// skillToggleKey fingerprints everything that decides which skills the
// system prompt lists: the config's disabled list and the repository
// overrides.
func (c *coordinator) skillToggleKey(ctx context.Context) string {
	var configDisabled []string
	if opts := c.cfg.Config().Options; opts != nil {
		configDisabled = opts.DisabledSkills
	}
	repoDisabled, _ := c.sessions.SkillsDisabled(ctx)
	repoEnabled, _ := c.sessions.SkillsEnabled(ctx)
	return fmt.Sprint(configDisabled, repoDisabled, repoEnabled)
}

// refreshSkillPrompt rebuilds the agent's system prompt when the skill
// toggles changed since it was last built, so a toggle applies from the
// next turn. Otherwise the prompt is left alone, keeping the provider's
// prompt cache warm.
func (c *coordinator) refreshSkillPrompt(ctx context.Context, agent SessionAgent, name string) error {
	key := c.skillToggleKey(ctx)

	c.skillKeysMu.Lock()
	defer c.skillKeysMu.Unlock()
	p, ok := c.prompts[name]
	if !ok {
		return nil
	}
	if c.skillKeys[name] == key {
		return nil
	}
	model := agent.Model()
	systemPrompt, err := p.Build(ctx, model.ModelCfg.Provider, model.ModelCfg.Model, c.cfg, c.omittedTools(model)...)
	if err != nil {
		return err
	}
	agent.SetSystemPrompt(systemPrompt)
	c.skillKeys[name] = key
	return nil
}

func (c *coordinator) completionPublisher(agentID string) pubsub.Publisher[notify.RunComplete] {
	if agentID == config.AgentPlan {
		return c.planComplete
	}
	return c.runComplete
}

func (c *coordinator) buildAgent(ctx context.Context, ready *errgroup.Group, prompt *prompt.Prompt, agent config.Agent, isSubAgent bool) (SessionAgent, error) {
	return c.buildAgentWithModels(ctx, ready, prompt, agent, isSubAgent, nil)
}

// buildAgentWithModels builds an agent whose model set can be replaced.
// modelsFn nil keeps the coordinator's shared set: main models for the
// coder and plan agents, subagent models for subagents. A dispatch with
// a model override passes a function serving that override, so every
// per-turn model read picks it up.
func (c *coordinator) buildAgentWithModels(ctx context.Context, ready *errgroup.Group, prompt *prompt.Prompt, agent config.Agent, isSubAgent bool, modelsFn func() ModelSet) (SessionAgent, error) {
	models := c.mainModels
	if isSubAgent {
		models = c.subAgentModels
	}
	if modelsFn != nil {
		models = modelsFn
	}
	large := models().Large
	if large.Model == nil {
		// Surface why the configured model does not build.
		_, err := c.slotModel(config.SelectedModelTypeLarge, isSubAgent)
		return nil, cmp.Or(err, errModelNotFound)
	}
	// Clients can only list the prompts waiting for a main agent.
	queueChanged := c.queueChanged
	if isSubAgent {
		queueChanged = nil
	}

	sessionModels := func(sessionID string) ModelSet { return c.pinnedModels(sessionID, isSubAgent) }
	if modelsFn != nil {
		sessionModels = nil
	}

	result := NewSessionAgent(SessionAgentOptions{
		Models:                 models,
		SessionModels:          sessionModels,
		SystemPrompt:           "",
		IsSubAgent:             isSubAgent,
		DisableAutoSummarize:   c.cfg.Config().Options.DisableAutoSummarize,
		AutoSummarizeThreshold: c.cfg.Config().Options.GetAutoSummarizeThreshold(),
		Sessions:               c.sessions,
		Messages:               c.messages,
		Permissions:            c.permissions,
		Cfg:                    c.cfg,
		MCP:                    c.mcp,
		Prompts:                c.promptTexts,
		Tools:                  nil,
		Notify:                 c.notify,
		RunComplete:            c.completionPublisher(agent.ID),
		QueueChanged:           queueChanged,
		Hooks:                  c.hookRunner,
		ShellEnv:               c.shellEnv,
		BackgroundWork:         c.backgroundWork,
		titles:                 &c.titles,
		Ledger:                 c.ledger,
		ObserveMemory:          c.observesMemory(isSubAgent),
	})

	// The readiness goroutines below perform one-time setup — building the
	// system prompt and the initial tool list — whose results the
	// coordinator needs for its whole lifetime, so they must survive the
	// caller's context being canceled. Several entry points build an agent
	// from a short-lived HTTP request context: the server's
	// InitAgent/UpdateAgent handlers, and UpdateModels -> buildTools ->
	// agentTool -> buildAgent for the subagent. The tool-list build reads
	// the MCP registry as it stands; servers still connecting are picked up
	// by later runs. WithoutCancel drops cancellation while keeping context
	// values; the work is local and always completes.
	//
	// The goroutines join ready, which the caller owns. Only the coordinator
	// constructor may pass c.readyWg: runs Wait on it, and a WaitGroup must
	// not gain work while a Wait is in flight. Agents built mid-session, such
	// as the task subagents rebuilt on every turn, use a group of their own.
	initCtx := context.WithoutCancel(ctx)

	ready.Go(func() error {
		systemPrompt, err := prompt.Build(initCtx, large.ModelCfg.Provider, large.ModelCfg.Model, c.cfg, c.omittedTools(large)...)
		if err != nil {
			return err
		}
		result.SetSystemPrompt(systemPrompt)
		return nil
	})

	ready.Go(func() error {
		tools, err := c.buildTools(initCtx, agent, isSubAgent, large)
		if err != nil {
			return err
		}
		result.SetTools(tools)
		return nil
	})

	return result, nil
}

// effectiveToolNames narrows an agent's configured tool list to the tools
// this coordinator actually attaches. Run mode decides how delegation
// reports back: a TUI can receive a subagent's report as a later turn, a
// headless run exits before one could arrive, so delegation blocks there and
// detaches here. Subagents get neither, since they can neither fan out nor
// ask questions. LSP tools exist only while LSP is configured or automatic.
func (c *coordinator) effectiveToolNames(agentCfg config.Agent, isSubAgent bool) []string {
	return slices.DeleteFunc(slices.Clone(agentCfg.AllowedTools), func(name string) bool {
		switch name {
		case tools.DiagnosticsToolName, tools.ReferencesToolName, tools.LSPRestartToolName,
			tools.SymbolsToolName, tools.DefinitionToolName, tools.CallHierarchyToolName,
			tools.RenameToolName, tools.ReplaceSymbolToolName:
			return !c.lspEnabled()
		case tools.QuestionToolName:
			return isSubAgent || !c.isInteractive() && !c.askQuestions
		case tools.TerminalToolName:
			return isSubAgent || !c.isInteractive()
		case AgentToolName:
			return isSubAgent || c.isInteractive()
		case AgentDispatchToolName, AgentSendToolName, AgentStatusToolName, AgentStopToolName:
			return isSubAgent || !c.isInteractive()
		}
		return false
	})
}

// lspEnabled reports whether LSPs are configured or auto_lsp is on (nil or true).
func (c *coordinator) lspEnabled() bool {
	cfg := c.cfg.Config()
	return len(cfg.LSP) > 0 || cfg.Options.AutoLSP == nil || *cfg.Options.AutoLSP
}

// buildTools builds an agent's tools. The bash tool's attribution trailer
// names the supplied model, the one the agent runs on.
func (c *coordinator) buildTools(ctx context.Context, agent config.Agent, isSubAgent bool, model Model) ([]fantasyagent.Tool, error) {
	allowed := c.effectiveToolNames(agent, isSubAgent)
	omitted := c.omittedTools(model)

	var allTools []fantasyagent.Tool
	if slices.Contains(allowed, AgentToolName) {
		agentTool, err := c.agentTool(ctx, agent.ID)
		if err != nil {
			return nil, err
		}
		allTools = append(allTools, agentTool)
	}
	if slices.Contains(allowed, AgentDispatchToolName) {
		dispatchTool, err := c.agentDispatchTool(ctx, agent.ID)
		if err != nil {
			return nil, err
		}
		allTools = append(allTools, dispatchTool)
	}
	if slices.Contains(allowed, AgentSendToolName) {
		allTools = append(allTools, c.agentSendTool(agent.ID))
	}
	if slices.Contains(allowed, AgentStatusToolName) {
		allTools = append(allTools, c.agentStatusTool())
	}
	if slices.Contains(allowed, AgentStopToolName) {
		allTools = append(allTools, c.agentStopTool())
	}

	if slices.Contains(allowed, tools.AgenticFetchToolName) {
		agenticFetchTool, err := c.agenticFetchTool(ctx, nil, allowed)
		if err != nil {
			return nil, err
		}
		allTools = append(allTools, agenticFetchTool)
	}

	logFile := filepath.Join(c.cfg.Config().Options.DataDirectory, "logs", "crush.log")

	crushInfoSources := tools.CrushInfoSources{
		MCP:          c.mcp,
		LSP:          c.lspManager,
		Skills:       c.skillsMgr,
		SkillTracker: c.skillTracker,
		LogFile:      logFile,
	}
	if slices.Contains(allowed, AgentDispatchToolName) {
		crushInfoSources.ModelCatalog = func() string { return dispatchModelCatalog(c.cfg.Config()) }
	}
	jobs := tools.NewBackgroundJobs(c.shellOwner, c.sessions, c.roots).WithInstance(c.instance)
	if c.isInteractive() {
		jobs = jobs.WithReports(c.reportJob)
	}
	allTools = append(
		allTools,
		tools.NewBashTool(c.permissions, c.cfg.WorkingDir(), c.cfg.Config().Options.DataDirectory, c.cfg.Config().Options.Attribution, model.ModelCfg.Model, c.cfg.Config().Options.GetMaxBackgroundJobs(), c.cfg.Config().Options.GetCoreutils(), c.cfg.Config().Permissions, jobs, c.toolProgress, c.cfg.Env, func() []string { return c.cfg.EnvOn(nil) },
			slices.Contains(allowed, tools.TerminalToolName) && !slices.Contains(omitted, tools.TerminalToolName)),
		tools.NewCrushInfoTool(c.cfg, crushInfoSources),
		tools.NewJobOutputTool(c.cfg.Config().Options.DataDirectory, jobs, c.toolProgress),
		tools.NewJobKillTool(jobs),
		tools.NewEditTool(c.lspManager, c.permissions, c.history, c.filetracker, c.cfg.WorkingDir()),
		tools.NewFetchTool(c.permissions, c.cfg.WorkingDir(), nil),
		tools.NewLsTool(c.permissions, c.cfg.WorkingDir(), c.cfg.Config().Tools.Ls),
		tools.NewSourcegraphTool(nil),
		tools.NewTodosTool(c.sessions),
		tools.NewWriteTool(c.lspManager, c.permissions, c.history, c.filetracker, c.cfg.WorkingDir()),
	)
	allTools = append(allTools, c.readTools(c.cfg.WorkingDir(), true, model)...)

	// Memory recall is only offered where memory exists. A session that records
	// nothing has nothing to recall, and the tool's description would be prompt
	// weight paid on every request for no capability.
	if c.ledger != nil && c.observesMemory(isSubAgent) {
		allTools = append(allTools, tools.NewRecallTool(c.ledger, c.messages))
	}

	// Interactive-only, and never given to subagents; effectiveToolNames
	// is what decides both.
	if slices.Contains(allowed, tools.QuestionToolName) {
		allTools = append(allTools, tools.NewQuestionTool(c.questions))
	}
	if slices.Contains(allowed, tools.TerminalToolName) {
		allTools = append(allTools, tools.NewTerminalTool(c.permissions, c.terminal, c.cfg.WorkingDir(), c.cfg.Config().Options.DataDirectory, c.cfg.Config().Permissions, c.cfg.Env))
	}

	allTools = append(
		allTools,
		tools.NewDiagnosticsTool(c.lspManager),
		tools.NewReferencesTool(c.lspManager, c.cfg.WorkingDir()),
		tools.NewLSPRestartTool(c.lspManager),
		tools.NewSymbolsTool(c.lspManager),
		tools.NewDefinitionTool(c.lspManager, c.cfg.WorkingDir()),
		tools.NewCallHierarchyTool(c.lspManager, c.cfg.WorkingDir()),
		tools.NewRenameTool(c.lspManager, c.permissions, c.history, c.filetracker, c.cfg.WorkingDir()),
		tools.NewReplaceSymbolTool(c.lspManager, c.permissions, c.history, c.filetracker, c.cfg.WorkingDir()),
	)

	if len(c.cfg.Config().MCP) > 0 {
		allTools = append(
			allTools,
			tools.NewListMCPResourcesTool(c.mcp, c.permissions, c.cfg.WorkingDir()),
			tools.NewReadMCPResourceTool(c.mcp, c.permissions, c.cfg.WorkingDir(), c.cfg.Config().Options.DataDirectory),
		)
	}

	allTools = append(allTools, tools.GetCustomTools(c.permissions, c.cfg, c.cfg.WorkingDir(), c.cfg.Config().Options.DataDirectory)...)

	var filteredTools []fantasyagent.Tool
	for _, tool := range allTools {
		name := tool.Name
		if slices.Contains(omitted, name) {
			continue
		}
		if slices.Contains(allowed, name) {
			filteredTools = append(filteredTools, tool)
		}
	}

	for _, tool := range tools.GetMCPTools(c.mcp, c.permissions, c.cfg.WorkingDir()) {
		wrapped := tool.Tool
		if agent.AllowedMCP == nil {
			// No MCP restrictions
			filteredTools = append(filteredTools, wrapped)
			continue
		}
		if len(agent.AllowedMCP) == 0 {
			// No MCPs allowed
			slog.Debug("No MCPs allowed", "tool", tool.Name(), "agent", agent.Name)
			break
		}

		for mcp, allowedTools := range agent.AllowedMCP {
			if mcp != tool.MCP() {
				continue
			}
			if len(allowedTools) == 0 || slices.Contains(allowedTools, tool.MCPToolName()) {
				filteredTools = append(filteredTools, wrapped)
				break
			}
			slog.Debug("MCP not allowed", "tool", tool.Name(), "agent", agent.Name)
		}
	}
	slices.SortFunc(filteredTools, func(a, b fantasyagent.Tool) int {
		return strings.Compare(a.Name, b.Name)
	})

	// Wrap tools with hook interception for every agent, subagents
	// included, so a guard hook cannot be sidestepped by delegating.
	filteredTools = wrapToolsWithHooks(filteredTools, c.hookRunner)

	return filteredTools, nil
}

// readTools returns the glob, grep and view tools rooted at workingDir.
// withSkills lets view read the configured skills too.
// The view tool's default read is sized to model's context window.
func (c *coordinator) readTools(workingDir string, withSkills bool, model Model) []fantasyagent.Tool {
	tracker, skillsPaths := (*skills.Tracker)(nil), []string(nil)
	if withSkills {
		tracker, skillsPaths = c.skillTracker, c.skillsMgr.ResolvedPaths()
	}
	return []fantasyagent.Tool{
		tools.NewGlobTool(c.permissions, workingDir, c.cfg.Config().Tools.Glob),
		tools.NewGrepTool(c.permissions, workingDir, c.cfg.Config().Tools.Grep),
		tools.NewViewTool(c.lspManager, c.permissions, c.filetracker, tracker, workingDir, viewReadLimit(model), skillsPaths...),
	}
}

// observesMemory reports whether this agent should distill its turns into the
// memory ledger. Sub-agents never do: they are the compaction's own machinery
// and a memory of a memory is the erosion the ledger exists to prevent. The
// ledger service being absent also disables it, so a build without one keeps
// working unchanged. Recording is opt-in because it makes an extra small-model
// call after turns with enough new material.
func (c *coordinator) observesMemory(isSubAgent bool) bool {
	if isSubAgent || c.ledger == nil {
		return false
	}
	co := c.cfg.Config().Options.Compaction
	return co != nil && co.ObserveMemory != nil && *co.ObserveMemory
}

// buildModelFromSelection builds the model for an explicit selection,
// rather than one of the configured slots. A per-dispatch model override
// goes through here, so an override gets everything a configured model
// gets: provider construction, catalog resolution, request timeouts, and
// the provider-specific wrappers.
func (c *coordinator) buildModelFromSelection(ctx context.Context, modelCfg config.SelectedModel, isSubAgent bool) (Model, error) {
	providerCfg, ok := c.cfg.Config().Providers.Get(modelCfg.Provider)
	if !ok {
		return Model{}, fmt.Errorf("%s %w", modelCfg.Provider, errModelProviderNotConfigured)
	}
	// Resolve the selected model from the provider's whole catalog: an
	// API-key model, a ChatGPT subscription model, or a Grok one. The
	// subscription catalogs live outside Models, so looking only there
	// strands a Grok/ChatGPT model that catwalk doesn't also publish.
	catwalkModel := c.cfg.Config().GetModel(modelCfg.Provider, modelCfg.Model)
	if catwalkModel == nil {
		return Model{}, fmt.Errorf("%s %w", modelCfg.Model, errModelNotFound)
	}

	modelID := modelCfg.Model
	if modelCfg.Provider == openrouter.Name && isExactoSupported(modelID) {
		modelID += ":exacto"
	}
	selForBuild := modelCfg
	selForBuild.Model = modelID

	languageModel, err := c.buildProvider(ctx, providerCfg, selForBuild, isSubAgent, catwalkModel.EffectiveType(providerCfg.Type))
	if err != nil {
		return Model{}, err
	}

	// End each request when its turn is cancelled, and bound it with the
	// configured timeout so unreachable or hung providers fail instead of
	// blocking a session forever. Retries get a fresh budget each attempt.
	languageModel = newRequestGuardModel(languageModel, c.cfg.Config().Options.GetRequestTimeout())
	languageModel = newRefusalRetryModel(languageModel)
	languageModel = newThinkingReplayModel(languageModel)
	languageModel = newMediaFilterModel(languageModel)

	// Hyper completions no longer report the hypercredit balance, so wrap
	// the Hyper models to fetch it from /v1/credits on every request.
	if modelCfg.Provider == hyper.Name {
		languageModel = newHyperCreditsModel(languageModel, c.hyperAPIKey)
	}

	return Model{
		Model:          languageModel,
		RequestModelID: modelID,
		CatwalkCfg:     *catwalkModel,
		ModelCfg:       modelCfg,
		FlatRate:       providerCfg.FlatRate,
		OAuth:          providerCfg.OAuthToken != nil,
		ProviderName:   providerCfg.Name,

		SystemPromptPrefix:    providerCfg.SystemPromptPrefix,
		SessionAffinityHeader: providerCfg.SessionAffinityHeader,
	}, nil
}

// hyperAPIKey resolves the Hyper API key from the live config, so an
// OAuth token refreshed after the models were built is picked up by the
// next credits fetch.
func (c *coordinator) hyperAPIKey() string {
	return config.ResolveHyperAPIKey(c.cfg.Config())
}

func isExactoSupported(modelID string) bool {
	supportedModels := []string{
		"moonshotai/kimi-k2-0905",
		"deepseek/deepseek-v3.1-terminus",
		"z-ai/glm-4.6",
		"openai/gpt-oss-120b",
		"qwen/qwen3-coder",
	}
	return slices.Contains(supportedModels, modelID)
}

// BeginAccepted reserves an accept slot for sessionID on the active
// agent and returns the ownership handle. It is the fire-and-forget
// dispatch path's only way to mark a run as accepted-but-not-yet-active
// so a cancel arriving before the run registers in activeRequests is not
// lost.
func (c *coordinator) BeginAccepted(sessionID string) *AcceptedRun {
	c.upgradeIfIdle()
	return c.currentAgent().BeginAccepted(sessionID)
}

func (c *coordinator) Cancel(sessionID string) {
	// Detached subagents outlive the turn that started them, so cancelling
	// the parent's turn leaves them running; they report back when they
	// finish, like a background job. Cancelling a subagent's own session
	// stops that subagent.
	for _, entry := range c.dispatched.Seq2() {
		if entry.SessionID == sessionID {
			entry.stop("cancelled by the user")
		}
	}
	c.currentAgent().Cancel(sessionID)
}

func (c *coordinator) CancelClient(sessionID, clientID string) {
	c.currentAgent().CancelClient(sessionID, clientID)
}

// StopSession implements Coordinator. It keeps cancelling while it waits, so
// a prompt that arrives meanwhile does not hold it up.
func (c *coordinator) StopSession(ctx context.Context, sessionID string) error {
	for {
		c.Cancel(sessionID)
		busy := c.IsSessionBusy(sessionID)
		for _, entry := range c.dispatched.Seq2() {
			if entry.ParentSessionID == sessionID && entry.stop(stopForDelete) {
				busy = true
			}
		}
		if !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// CancelAll stops everything, detached subagents included. It is the
// shutdown path, so the subagents stop without reporting and the user's next
// prompt can resume them.
func (c *coordinator) CancelAll() {
	c.currentAgent().CancelAll()
	c.stopAllDispatched(stopForShutdown, 5*time.Second)
	c.stopBackgroundRefreshes(backgroundRefreshShutdownWait)
}

func (c *coordinator) ClearQueue(sessionID string) {
	c.currentAgent().ClearQueue(sessionID)
}

func (c *coordinator) AddNote(sessionID, text string) {
	c.currentAgent().AddNote(sessionID, text)
}

func (c *coordinator) IsBusy() bool {
	return c.currentAgent().IsBusy()
}

// IsSessionBusy reports whether anything is working on sessionID, subagents
// included. Readers use it to decide whether a half-written session is dead
// and safe to settle, so it must not miss a subagent running on an agent
// instance other than the main one.
func (c *coordinator) IsSessionBusy(sessionID string) bool {
	for _, agent := range c.agents {
		if agent.HasPendingWork(sessionID) {
			return true
		}
	}
	return c.subSessionBusy(sessionID)
}

func (c *coordinator) SetHostContext(hc proto.HostContext) { c.hostContext.Set(hc) }

func (c *coordinator) HostContext() proto.HostContext { return c.hostContext.Get() }

func (c *coordinator) Model() Model {
	return c.currentAgent().Model()
}

func (c *coordinator) UpdateModels(ctx context.Context) error {
	// A ChatGPT or Grok login without its model catalog — the fetch at
	// login failed, or the credentials predate it — would leave the
	// models dialog's subscription section empty. Fill it in lazily; the
	// guards make this a no-op once a catalog exists.
	c.cfg.RefetchOpenAIChatGPTModels(ctx)
	c.cfg.RefetchGrokModels(ctx)

	// Callers may have changed a credential in place.
	if err := c.rebuildModels(ctx); err != nil {
		return err
	}
	agent, name := c.activeAgent()
	model, err := c.slotModel(config.SelectedModelTypeLarge, false)
	if err != nil {
		return err
	}
	return c.updateAgentModels(ctx, agent, name, model)
}

// updateAgentModels rebuilds the given agent's tools from the current
// config, crediting model in the bash attribution trailer. The trailer is
// last-writer-wins on the shared tool list: a turn continued outside a
// run, such as a queued follow-up, reports whatever model was built last.
// crush_info reads the running call's selection and is unaffected.
func (c *coordinator) updateAgentModels(ctx context.Context, agent SessionAgent, name string, model Model) error {
	agentCfg, ok := c.cfg.Config().Agents[name]
	if !ok {
		return fmt.Errorf("%s agent not configured", name)
	}

	tools, err := c.buildTools(ctx, agentCfg, false, model)
	if err != nil {
		return err
	}
	agent.SetTools(tools)
	return nil
}

func (c *coordinator) QueuedPrompts(sessionID string) int {
	return c.currentAgent().QueuedPrompts(sessionID)
}

func (c *coordinator) QueuedPromptsList(sessionID string) []message.QueuedPrompt {
	return c.currentAgent().QueuedPromptsList(sessionID)
}

func (c *coordinator) Summarize(ctx context.Context, sessionID, instructions string) error {
	agent := c.currentAgent()
	model, err := c.modelForSession(ctx, sessionID)
	if err != nil {
		return err
	}
	providerCfg, ok := c.cfg.Config().Providers.Get(model.ModelCfg.Provider)
	if !ok {
		return errModelProviderNotConfigured
	}

	if err := c.refreshTokenIfExpired(ctx, providerCfg); err != nil {
		slog.Error("Failed to refresh OAuth2 token before summarize. Proceeding with existing token.", "error", err)
	}

	// Auth failures during summarize flow through fantasy's OnAuthRefresh,
	// the same path used by regular turns.
	opts := getProviderOptions(model, providerCfg)
	injectOpenrouterSessionID(&opts, providerCfg, sessionID)
	err = agent.Summarize(ctx, sessionID, model, instructions, opts, c.makeAuthRefreshCallback(providerCfg))
	c.askToSignInAgain(err, model)
	return err
}

// SummarizePreview writes a checkpoint for a session without adopting it,
// with the model Summarize would use, so the preview is the compaction.
func (c *coordinator) SummarizePreview(ctx context.Context, sessionID, instructions string) (compaction.Preview, error) {
	agent := c.currentAgent()
	model, err := c.modelForSession(ctx, sessionID)
	if err != nil {
		return compaction.Preview{}, err
	}
	providerCfg, ok := c.cfg.Config().Providers.Get(model.ModelCfg.Provider)
	if !ok {
		return compaction.Preview{}, errModelProviderNotConfigured
	}
	if err := c.refreshTokenIfExpired(ctx, providerCfg); err != nil {
		slog.Error("Failed to refresh OAuth2 token before summarize preview. Proceeding with existing token.", "error", err)
	}
	opts := getProviderOptions(model, providerCfg)
	injectOpenrouterSessionID(&opts, providerCfg, sessionID)
	preview, err := agent.SummarizePreview(ctx, sessionID, model, instructions, opts, c.makeAuthRefreshCallback(providerCfg))
	c.askToSignInAgain(err, model)
	return preview, err
}

// ConfirmSummarize adopts a previewed checkpoint.
func (c *coordinator) ConfirmSummarize(ctx context.Context, sessionID string, preview compaction.Preview) error {
	return c.currentAgent().ConfirmSummarize(ctx, sessionID, preview)
}

// DiscardSummarize throws away a previewed checkpoint.
func (c *coordinator) DiscardSummarize(ctx context.Context, sessionID, checkpointID string) error {
	return c.currentAgent().DiscardSummarize(ctx, sessionID, checkpointID)
}

// RestoreSummarize undoes the last compaction of a session. No model is
// involved, so no token refresh is either.
func (c *coordinator) RestoreSummarize(ctx context.Context, sessionID string) error {
	return c.currentAgent().RestoreSummarize(ctx, sessionID)
}

// GenerateTitle generates a session title using the current agent.
func (c *coordinator) GenerateTitle(ctx context.Context, sessionID, prompt string) {
	agent := c.currentAgent()
	if agent == nil {
		return
	}
	agent.GenerateTitle(ctx, sessionID, prompt)
}

// refreshTokenIfExpired brings the OAuth credential up to date before a
// turn uses it.
//
// It reconciles with disk first, then renews: early and in the background
// when the token is merely nearing its deadline, and inline only once it
// has crossed it.
//
// Every outcome is logged. A turn that should have refreshed and did not
// looks exactly like one that had nothing to do, so without the skip line
// there is no way to tell a broken expiry check from a healthy token.
func (c *coordinator) refreshTokenIfExpired(ctx context.Context, providerCfg config.ProviderConfig) error {
	if providerCfg.OAuthToken == nil {
		return nil
	}

	// Disk is the authority on which credential is current, since a peer
	// may have rotated ours away while this session sat idle. Reconcile
	// before judging expiry so the decision is made against the live
	// token rather than against a snapshot from hours ago.
	if adopted, err := c.cfg.AdoptNewerDiskToken(config.ScopeGlobal, providerCfg.ID); err != nil {
		slog.Warn("Failed to reconcile the OAuth token with disk",
			"provider", providerCfg.ID, "error", err)
	} else if adopted {
		if current, ok := c.cfg.Config().Providers.Get(providerCfg.ID); ok {
			providerCfg = current
		}
		if err := c.rebuildModels(ctx); err != nil {
			return err
		}
	}

	token := providerCfg.OAuthToken
	if token.IsExpired() {
		slog.Info("OAuth token expired, refreshing before the turn",
			"provider", providerCfg.ID,
			"refresh_token", token.Fingerprint(),
			"expires_in_s", token.ExpiresInSeconds())
		return c.refreshOAuth2Token(ctx, providerCfg)
	}

	if token.ShouldRefreshAhead() {
		c.refreshOAuth2TokenAhead(ctx, providerCfg)
		return nil
	}

	slog.Debug("OAuth token still valid, not refreshing",
		"provider", providerCfg.ID,
		"refresh_token", token.Fingerprint(),
		"expires_in_s", token.ExpiresInSeconds())
	return nil
}

// refreshOAuth2TokenAhead renews a credential that is nearing its deadline
// without making the turn wait for it. The current token is still good, so
// a failure here costs nothing: the turn proceeds, and if the renewal never
// lands the inline path picks it up once the token actually expires.
//
// The work is detached from the turn's context so that finishing or
// cancelling the turn does not abort an exchange already in flight, since
// abandoning one halfway is how a rotated token gets lost. At most one
// renewal per provider runs at a time, none start once shutdown has begun,
// and shutdown waits for the ones running to save their result.
func (c *coordinator) refreshOAuth2TokenAhead(ctx context.Context, providerCfg config.ProviderConfig) {
	c.bgRefreshMu.Lock()
	if c.bgRefreshClosed || c.bgRefreshInFlight[providerCfg.ID] {
		c.bgRefreshMu.Unlock()
		return
	}
	if c.bgRefreshInFlight == nil {
		c.bgRefreshInFlight = make(map[string]bool)
	}
	if c.bgRefreshCtx == nil {
		c.bgRefreshCtx, c.bgRefreshCancel = context.WithCancel(context.Background())
	}
	shutdownCtx := c.bgRefreshCtx
	c.bgRefreshInFlight[providerCfg.ID] = true
	c.bgRefreshes.Add(1)
	c.bgRefreshMu.Unlock()

	token := providerCfg.OAuthToken
	slog.Info("OAuth token nearing expiry, refreshing ahead of the turn",
		"provider", providerCfg.ID,
		"refresh_token", token.Fingerprint(),
		"expires_in_s", token.ExpiresInSeconds())

	// Detached from the turn, but cancelled when shutdown begins. The store
	// checks this context while waiting for the refresh lock and right
	// before the exchange; once an exchange has started it runs to
	// completion regardless, and shutdown waits for it.
	detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), aheadRefreshTimeout)
	stopOnShutdown := context.AfterFunc(shutdownCtx, cancel)
	go func() {
		defer func() {
			stopOnShutdown()
			cancel()
			c.bgRefreshMu.Lock()
			delete(c.bgRefreshInFlight, providerCfg.ID)
			c.bgRefreshMu.Unlock()
			c.bgRefreshes.Done()
		}()
		refresh := c.refreshAhead
		if refresh == nil {
			refresh = func(ctx context.Context, providerID string) error {
				return c.cfg.RefreshOAuthToken(ctx, config.ScopeGlobal, providerID)
			}
		}
		if err := refresh(detached, providerCfg.ID); err != nil {
			slog.Warn("Ahead-of-time OAuth refresh failed; continuing with the current token",
				"provider", providerCfg.ID, "error", err)
			return
		}
		// Rebuild only when the credential actually changed. A refresh
		// that found the token just issued leaves it as it was.
		if live, ok := c.cfg.Config().Providers.Get(providerCfg.ID); ok &&
			live.OAuthToken != nil && live.OAuthToken.AccessToken == token.AccessToken {
			return
		}
		if err := c.rebuildModels(detached); err != nil {
			slog.Warn("Failed to rebuild models after ahead-of-time OAuth refresh",
				"provider", providerCfg.ID, "error", err)
		}
	}()
}

// stopBackgroundRefreshes stops new ahead-of-time OAuth renewals from
// starting, cancels those that have not reached the provider yet, and
// waits up to timeout for those whose exchange is in flight. An exchange that
// has reached the provider has already retired the refresh token it
// spent, so exiting before its replacement is saved would leave the next
// start holding a credential the provider has forgotten.
func (c *coordinator) stopBackgroundRefreshes(timeout time.Duration) {
	c.bgRefreshMu.Lock()
	c.bgRefreshClosed = true
	if c.bgRefreshCancel != nil {
		c.bgRefreshCancel()
	}
	c.bgRefreshMu.Unlock()

	done := make(chan struct{})
	go func() {
		c.bgRefreshes.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		slog.Warn("Shutting down with an OAuth refresh still in flight", "waited", timeout)
	}
}

// retryAfterUnauthorized attempts to refresh credentials after an auth error
// and returns nil if the request should be retried. For OAuth providers whose
// refresh token is revoked, and for Bedrock providers whose AWS SSO session
// has expired, it triggers interactive re-authentication and blocks until the
// user completes it (or the context is cancelled).
//
// rejected is the OAuth token the refused request was sent with, if known.
func (c *coordinator) retryAfterUnauthorized(ctx context.Context, providerCfg config.ProviderConfig, rejected *oauth.Token) error {
	switch {
	case providerCfg.OAuthToken != nil:
		slog.Debug("Received 401. Refreshing token and retrying", "provider", providerCfg.ID)
		if err := c.refreshRejectedOAuth2Token(ctx, providerCfg, rejected); err != nil {
			// If the refresh token was revoked, trigger interactive
			// re-auth and wait for the user to complete it.
			var exchangeErr *oauth.TokenExchangeError
			if errors.As(err, &exchangeErr) && exchangeErr.IsRefreshTokenRevoked() {
				// A rejected exchange also happens when a peer rotated
				// the family and its replacement had not reached disk
				// yet, which is indistinguishable from revocation here.
				// Look once more before spending the user's attention.
				if adopted, adoptErr := c.cfg.AdoptPeerRefreshedToken(ctx, config.ScopeGlobal, providerCfg.ID); adoptErr != nil {
					slog.Warn("Failed to look for a token refreshed by another session",
						"provider", providerCfg.ID, "error", adoptErr)
				} else if adopted {
					return c.rebuildModels(ctx)
				}
				if c.notify != nil {
					slog.Info("Refresh token revoked, waiting for re-authentication", "provider", providerCfg.ID)
					c.notify.Publish(pubsub.CreatedEvent, notify.Notification{
						Type:       notify.TypeReAuthenticate,
						ProviderID: providerCfg.ID,
					})
					return c.waitForInteractiveReauth(ctx, providerCfg.ID)
				}
			}
			return err
		}
		return nil
	case providerCfg.AWSAuthRefresh != "":
		return c.refreshAWSCredentials(ctx, providerCfg)
	case strings.Contains(providerCfg.APIKeyTemplate, "$"):
		slog.Debug("Received 401. Refreshing API Key template and retrying", "provider", providerCfg.ID)
		return c.refreshApiKeyTemplate(ctx, providerCfg)
	default:
		return nil
	}
}

// errNoInteractiveAuth is returned by an OnAuthRefresh callback when a
// provider needs interactive re-authentication but no notifier is available
// to drive it (e.g. headless runs). Returning it surfaces the original auth
// error rather than retrying.
var errNoInteractiveAuth = errors.New("interactive authentication unavailable")

// waitForInteractiveReauth blocks until interactive re-authentication for the
// provider completes (signalled via SignalAuthComplete) or the context is
// cancelled, then rebuilds models so the next attempt picks up fresh
// credentials. Returns nil when the caller should retry.
func (c *coordinator) waitForInteractiveReauth(ctx context.Context, providerID string) error {
	// Use a detached context with a generous timeout so the wait survives
	// agent run cancellation. The user needs time to complete browser-based
	// authentication.
	waitCtx, waitCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer waitCancel()
	slog.Info("Blocking on WaitForTokenChange", "provider", providerID)
	if waitErr := c.cfg.WaitForTokenChange(waitCtx, providerID); waitErr != nil {
		slog.Info("WaitForTokenChange returned error", "provider", providerID, "error", waitErr)
		return waitErr
	}
	// If the original context was cancelled during the wait, fantasy's retry
	// would fail immediately, so surface the cancellation instead.
	if ctx.Err() != nil {
		slog.Warn("Original context cancelled during auth wait, cannot retry",
			"provider", providerID, "ctx_err", ctx.Err())
		return ctx.Err()
	}
	// Rebuild models so ModelProvider picks up the fresh credentials.
	if updateErr := c.rebuildModels(waitCtx); updateErr != nil {
		slog.Error("Failed to update models after re-authentication", "error", updateErr)
		return updateErr
	}
	slog.Info("Models updated, returning nil to retry", "provider", providerID)
	return nil
}

// isUnauthorized reports whether err is an HTTP 401 from a provider.
func isUnauthorized(err error) bool {
	var providerErr *fantasy.Error
	return errors.As(err, &providerErr) && providerErr.Status == http.StatusUnauthorized
}

// makeAuthRefreshCallback returns an OnAuthRefresh callback for fantasy that
// delegates to the coordinator's existing credential refresh logic. Returns
// nil if no refresh mechanism is configured for the provider.
func (c *coordinator) makeAuthRefreshCallback(providerCfg config.ProviderConfig) func(context.Context, *fantasy.Error) error {
	if providerCfg.OAuthToken == nil &&
		!strings.Contains(providerCfg.APIKeyTemplate, "$") &&
		providerCfg.AWSAuthRefresh == "" {
		return nil
	}
	// The callback is built just before the request goes out, so the live
	// token now is the one a 401 will have refused. Remembering it lets a
	// burst of refusals renew once instead of once each.
	var rejected *oauth.Token
	if live, ok := c.cfg.Config().Providers.Get(providerCfg.ID); ok {
		rejected = live.OAuthToken
	}
	return func(ctx context.Context, _ *fantasy.Error) error {
		return c.retryAfterUnauthorized(ctx, providerCfg, rejected)
	}
}

// refreshOAuth2Token renews an expired OAuth credential and rebuilds the
// models so the next request carries it.
func (c *coordinator) refreshOAuth2Token(ctx context.Context, providerCfg config.ProviderConfig) error {
	if err := c.cfg.RefreshOAuthToken(ctx, config.ScopeGlobal, providerCfg.ID); err != nil {
		slog.Error("Failed to refresh expired OAuth token", "provider", providerCfg.ID, "error", err)
		return err
	}
	return c.rebuildModels(ctx)
}

// refreshRejectedOAuth2Token renews an OAuth credential the provider just
// refused, unless it was already replaced since, and rebuilds the models.
func (c *coordinator) refreshRejectedOAuth2Token(ctx context.Context, providerCfg config.ProviderConfig, rejected *oauth.Token) error {
	if err := c.cfg.RefreshRejectedOAuthToken(ctx, config.ScopeGlobal, providerCfg.ID, rejected); err != nil {
		slog.Error("Failed to refresh OAuth token after 401 error", "provider", providerCfg.ID, "error", err)
		return err
	}
	return c.rebuildModels(ctx)
}

func (c *coordinator) refreshApiKeyTemplate(ctx context.Context, providerCfg config.ProviderConfig) error {
	newAPIKey, err := c.cfg.Resolve(providerCfg.APIKeyTemplate)
	if err != nil {
		slog.Error("Failed to re-resolve API key after 401 error", "provider", providerCfg.ID, "error", err)
		return err
	}

	providerCfg.APIKey = newAPIKey
	c.cfg.Config().Providers.Set(providerCfg.ID, providerCfg)
	return c.rebuildModels(ctx)
}

// askToSignInAgain asks the user to sign in again when an OAuth credential
// is still refused after the refresh-and-retry.
func (c *coordinator) askToSignInAgain(err error, model Model) {
	if err == nil || !isUnauthorized(err) || c.notify == nil || !model.OAuth {
		return
	}
	c.notify.Publish(pubsub.CreatedEvent, notify.Notification{
		Type:       notify.TypeReAuthenticate,
		ProviderID: model.ModelCfg.Provider,
	})
}

// discoverSkills is a thin fallback wrapper used only when no
// skills.Manager has been threaded through to the coordinator. All
// production call sites (backend.CreateWorkspace, setupLocalWorkspace)
// run discovery in advance and pass the results via the manager;
// reaching this path means a caller bypassed both. It deliberately does
// NOT publish to the package-level broker — there are no subscribers in
// that case, so doing so would be misleading without delivering the
// snapshot anywhere useful.
func discoverSkills(cfg *config.ConfigStore) *skills.Manager {
	opts := cfg.Config().Options
	var paths, disabled []string
	if opts != nil {
		paths = opts.SkillsPaths
		disabled = opts.DisabledSkills
	}
	var resolver func(string) (string, error)
	if r := cfg.Resolver(); r != nil {
		resolver = r.ResolveValue
	}
	mgr := skills.NewManagerFromConfig(skills.DiscoveryConfig{
		SkillsPaths:    paths,
		DisabledSkills: disabled,
		WorkingDir:     cfg.WorkingDir(),
		Resolver:       resolver,
	}, config.ProjectBoundary(cfg.WorkingDir()))
	logDiscoveryStats(mgr.States(), paths, mgr.AllSkills(), mgr.ActiveSkills(), disabled)
	return mgr
}

// logTurnSkillUsage emits a per-turn diagnostic line showing which skills
// (if any) were loaded during this turn and which looked relevant based on
// a cheap keyword match against the user prompt. The goal is to surface
// "should-have-loaded but didn't" situations for later analysis.
//
// Logged at Info level under component=skills; heavy fields are elided when
// there is nothing interesting to report.
func logTurnSkillUsage(
	sessionID string,
	prompt string,
	activeSkills []*skills.Skill,
	tracker *skills.Tracker,
	before []string,
) {
	if tracker == nil || len(activeSkills) == 0 {
		return
	}

	after := tracker.LoadedNames()

	beforeSet := make(map[string]bool, len(before))
	for _, n := range before {
		beforeSet[n] = true
	}
	var loadedThisTurn []string
	for _, n := range after {
		if !beforeSet[n] {
			loadedThisTurn = append(loadedThisTurn, n)
		}
	}

	slog.Info(
		"Skill turn summary",
		"component", "skills",
		"session_id", sessionID,
		"prompt_len", len(prompt),
		"active_total", len(activeSkills),
		"loaded_total", len(after),
		"loaded_this_turn", loadedThisTurn,
	)
}

// logDiscoveryStats emits a single structured log line summarising skill
// discovery for the current session. It is intentionally low-volume: one
// line per session start. Builtin vs user counts are derived from the
// SkillState.Path — builtin states use the "builtin/" embed prefix.
func logDiscoveryStats(
	states []*skills.SkillState,
	userPaths []string,
	allSkills, activeSkills []*skills.Skill,
	disabled []string,
) {
	var builtinOK, builtinErr, userOK, userErr int
	for _, s := range states {
		isBuiltin := strings.HasPrefix(s.Path, "builtin/")
		switch {
		case isBuiltin && s.State == skills.StateNormal:
			builtinOK++
		case isBuiltin && s.State == skills.StateError:
			builtinErr++
		case !isBuiltin && s.State == skills.StateNormal:
			userOK++
		case !isBuiltin && s.State == skills.StateError:
			userErr++
		}
	}

	activeNames := make([]string, 0, len(activeSkills))
	for _, s := range activeSkills {
		activeNames = append(activeNames, s.Name)
	}

	xml := skills.ToPromptXML(activeSkills)

	slog.Info(
		"Skill discovery complete",
		"component", "skills",
		"builtin_ok", builtinOK,
		"builtin_errors", builtinErr,
		"user_ok", userOK,
		"user_errors", userErr,
		"user_paths", len(userPaths),
		"deduped_total", len(allSkills),
		"active", len(activeSkills),
		"disabled", len(disabled),
		"prompt_bytes", len(xml),
		"prompt_tok_est", skills.ApproxTokenCount(xml),
		"active_names", activeNames,
	)
}

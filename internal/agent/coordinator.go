package agent

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/codemode"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/discover"
	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/skills"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

// Coordinator errors.
var (
	errCoderAgentNotConfigured    = errors.New("coder agent not configured")
	errPlanAgentNotConfigured     = errors.New("plan agent not configured")
	errMainAgentNotFound          = errors.New("main agent not found")
	errModelProviderNotConfigured = errors.New("model provider not configured")
	errModelNotSelected           = errors.New("model not selected")
	errModelNotFound              = errors.New("model not found in provider config")
)

type Coordinator interface {
	SetMainAgent(agentName string) error
	// MainAgent names the current main agent, as last set by SetMainAgent.
	MainAgent() string
	Run(ctx context.Context, sessionID, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error)
	// RunAccepted runs a call that was already accepted via
	// BeginAccepted on the fire-and-forget dispatch path. The handle is
	// the only carrier of accept-state across the backend.runAgent /
	// Coordinator / sessionAgent.Run layers: it reaches
	// sessionAgent.Run as SessionAgentCall.Accepted, where it is
	// consumed under dispatchMu once the accepted -> (cancel-on-entry |
	// queued | active) transition is chosen.
	RunAccepted(ctx context.Context, accept *AcceptedRun, sessionID, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error)
	BeginAccepted(sessionID string) *AcceptedRun
	Cancel(sessionID string)
	CancelAll()
	// BackgroundShell moves a running foreground shell tool call to a
	// background job. It reports whether a waiting call was found.
	BackgroundShell(toolCallID string) bool
	IsSessionBusy(sessionID string) bool
	IsBusy() bool
	// ListSettledMessages reads a session's transcript, first settling any
	// tool calls a dead process left without a reply.
	ListSettledMessages(ctx context.Context, sessionID string) ([]message.Message, error)
	QueuedPrompts(sessionID string) int
	QueuedPromptsList(sessionID string) []string
	ClearQueue(sessionID string)
	AddNote(sessionID, text string)
	Summarize(context.Context, string) error
	Model() Model
	UpdateModels(ctx context.Context) error
	GenerateTitle(ctx context.Context, sessionID, prompt string)
	// SetHostContext records what the host application has in view;
	// each run from then on tells the model about it.
	SetHostContext(hc proto.HostContext)
	HostContext() proto.HostContext
}

type coordinator struct {
	cfg          *config.ConfigStore
	workingDir   string
	sessions     session.Service
	messages     message.Service
	permissions  permission.Service
	questions    question.Service
	history      history.Service
	filetracker  filetracker.Service
	lspManager   *lsp.Manager
	notify       pubsub.Publisher[notify.Notification]
	runComplete  pubsub.Publisher[notify.RunComplete]
	toolProgress pubsub.Publisher[tools.ToolProgress]
	interactive  bool
	shellOwner   any

	// agentMu guards mainAgent and mainAgentName: SetMainAgent runs on
	// HTTP handler goroutines while runs, cancels, and probes read the
	// current agent from their own goroutines.
	agentMu       sync.RWMutex
	mainAgent     SessionAgent
	mainAgentName string
	agents        map[string]SessionAgent
	// lastReconciled snapshots the agent config the primaries were last
	// reconciled against, so an unchanged config skips the rebuild. Guarded
	// by agentMu.
	lastReconciled map[string]config.Agent
	// reconcileMu serializes reconciliations triggered by concurrent model
	// refreshes.
	reconcileMu sync.Mutex
	hookRunner  *hooks.Runner

	// models is shared by every agent; rebuildMu serializes rebuilds of it.
	models    csync.Value[coordinatorModels]
	rebuildMu sync.Mutex

	// awsRefresh shares one AWS SSO login among requests that need it.
	awsRefresh singleflight.Group
	// modelsGen counts rebuilds; override models rebuild when it moves.
	modelsGen atomic.Uint64
	// overrideModels shares builds of per-dispatch model overrides.
	overrideModelsMu sync.Mutex
	overrideModels   map[overrideModelKey]*overrideModel

	// dispatched tracks detached subagents by parent session and label.
	dispatched *csync.Map[string, *dispatchedAgent]
	// dispatchMu makes checking a label and registering it one step.
	dispatchMu sync.Mutex
	// names hands each new subagent its first name.
	names subagentNamer
	// backgroundAfter is how long a blocking subagent runs before it is
	// moved to the background. It mirrors the shell tool's threshold and is
	// a field only so tests can shorten it.
	backgroundAfter time.Duration
	// reconciled records parent sessions already checked for subagents a
	// previous process left unreported. Keys are session IDs.
	reconciled sync.Map
	// subSessions counts the runs in flight on each subagent session, so
	// the busy check sees subagents the main agent is not running itself.
	subSessionsMu sync.Mutex
	subSessions   map[string]int
	// settleMu serializes transcript repairs so two readers cannot both
	// settle one orphaned call.
	settleMu sync.Mutex

	// Skills discovery results (session-start snapshot).
	allSkills    []*skills.Skill // Pre-filter: all discovered after dedup.
	activeSkills []*skills.Skill // Post-filter: active skills only.
	skillTracker *skills.Tracker
	// skillPaths are the resolved directories searched for skill files, used
	// to let the read tool open skill content without a permission prompt.
	skillPaths []string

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
}

// CoordinatorOptions holds the dependencies for NewCoordinator. Using a
// struct keeps the constructor self-documenting and avoids a long
// positional parameter list.
type CoordinatorOptions struct {
	Config *config.ConfigStore
	// WorkingDir is the directory this coordinator's tools operate in. It
	// is explicit so a workspace can host several coordinators, one per
	// session location. Empty falls back to Config.WorkingDir().
	WorkingDir   string
	Sessions     session.Service
	Messages     message.Service
	Permissions  permission.Service
	Questions    question.Service
	History      history.Service
	FileTracker  filetracker.Service
	LSPManager   *lsp.Manager
	Notify       pubsub.Publisher[notify.Notification]
	RunComplete  pubsub.Publisher[notify.RunComplete]
	ToolProgress pubsub.Publisher[tools.ToolProgress]
	Skills       *skills.Manager
	HookRunner   *hooks.Runner
	Interactive  bool
	// ShellOwner tags the background shells the shell tool starts, so the
	// owner can stop its own shells without touching anyone else's.
	ShellOwner any
}

func NewCoordinator(ctx context.Context, opts CoordinatorOptions) (Coordinator, error) {
	// Skills are pre-discovered by the caller (see app.New /
	// backend.CreateWorkspace) and passed in via the manager. If no
	// manager was provided (legacy callers), fall back to an in-line
	// discovery so the coordinator still works.
	var allSkills, activeSkills []*skills.Skill
	if opts.Skills != nil {
		allSkills = opts.Skills.AllSkills()
		activeSkills = opts.Skills.ActiveSkills()
	} else {
		allSkills, activeSkills = discoverSkills(opts.Config)
	}
	skillTracker := skills.NewTracker(activeSkills)

	// The read tool may open any discovered skill without a permission
	// prompt, so prefer the manager's resolved paths. Fall back to the
	// configured paths for legacy callers without a manager.
	var skillPaths []string
	if opts.Skills != nil {
		skillPaths = opts.Skills.ResolvedPaths()
	}
	if len(skillPaths) == 0 {
		if options := opts.Config.Config().Options; options != nil {
			skillPaths = options.SkillsPaths
		}
	}

	c := &coordinator{
		cfg:             opts.Config,
		workingDir:      cmp.Or(opts.WorkingDir, opts.Config.WorkingDir()),
		sessions:        opts.Sessions,
		messages:        opts.Messages,
		permissions:     opts.Permissions,
		questions:       opts.Questions,
		history:         opts.History,
		filetracker:     opts.FileTracker,
		lspManager:      opts.LSPManager,
		notify:          opts.Notify,
		runComplete:     opts.RunComplete,
		toolProgress:    opts.ToolProgress,
		agents:          make(map[string]SessionAgent),
		allSkills:       allSkills,
		activeSkills:    activeSkills,
		skillTracker:    skillTracker,
		skillPaths:      skillPaths,
		interactive:     opts.Interactive,
		hookRunner:      opts.HookRunner,
		shellOwner:      opts.ShellOwner,
		dispatched:      csync.NewMap[string, *dispatchedAgent](),
		backgroundAfter: subAgentBackgroundAfter,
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

	coderPrompt, err := c.newPrompt("coder", c.skillOverrideOptions()...)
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

	planSystemPrompt, err := c.newPrompt("plan", append(
		c.skillOverrideOptions(),
		prompt.WithToolNames(c.toolNamesWithAliases(c.effectiveToolNames(planCfg, false), planCfg)),
	)...)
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

	// Custom primary agents are built here, in the constructor, so the
	// readyWg never gains work while a run is waiting on it. A build
	// failure is logged and skipped rather than failing startup.
	for id, agentCfg := range c.cfg.Config().Agents {
		if id == config.AgentCoder || id == config.AgentPlan || id == config.AgentTask {
			continue
		}
		if agentCfg.SourcePath == "" || agentCfg.Disabled {
			continue
		}
		if agentCfg.Mode != config.AgentModeAgent && agentCfg.Mode != config.AgentModeAll {
			continue
		}
		customPrompt, err := c.newAgentPrompt(agentCfg, c.skillOverrideOptions()...)
		if err != nil {
			slog.Warn("Failed to build custom primary agent prompt", "agent", id, "error", err)
			continue
		}
		customAgent, err := c.buildAgent(ctx, &c.readyWg, customPrompt, agentCfg, false)
		if err != nil {
			slog.Warn("Failed to build custom primary agent", "agent", id, "error", err)
			continue
		}
		c.agents[id] = customAgent
		c.prompts[id] = customPrompt
		c.skillKeys[id] = key
	}

	// Record the config snapshot the constructor reconciled against, so the
	// first UpdateModels does not rebuild the custom primaries again.
	c.lastReconciled = make(map[string]config.Agent, len(c.cfg.Config().Agents))
	for id, agentCfg := range c.cfg.Config().Agents {
		c.lastReconciled[id] = agentCfg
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
		return fmt.Errorf("%w: %s", errMainAgentNotFound, agentName)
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

// Run implements Coordinator.
func (c *coordinator) Run(ctx context.Context, sessionID string, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	return c.run(ctx, nil, nil, sessionID, prompt, attachments...)
}

// RunAccepted implements Coordinator.
func (c *coordinator) RunAccepted(ctx context.Context, accept *AcceptedRun, sessionID string, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	return c.run(ctx, accept, nil, sessionID, prompt, attachments...)
}

// run is the shared implementation behind Run and RunAccepted. When
// accept is non-nil it is threaded onto the SessionAgentCall as
// Accepted so sessionAgent.Run can consume the accept reservation under
// dispatchMu; when nil (the in-process/local path) no accept tracking
// applies.
// runReport delivers a subagent report: it folds into a turn in progress, or
// starts one.
func (c *coordinator) runReport(ctx context.Context, sessionID string, report message.SubAgentReport) (*fantasy.AgentResult, error) {
	return c.run(ctx, nil, &report, sessionID, report.PromptText())
}

func (c *coordinator) run(ctx context.Context, accept *AcceptedRun, report *message.SubAgentReport, sessionID string, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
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
	if !c.interactive {
		if err := mcp.WaitForInitBudget(ctx, mcp.InitWaitBudget); err != nil {
			return nil, fmt.Errorf("failed to wait for MCP initialization: %w", err)
		}
	}

	// refresh models before each run. Snapshot the agent first: the run,
	// its model settings, and the model refresh below must all target the
	// same agent even if SetMainAgent swaps the main agent mid-flight.
	agent, agentName := c.activeAgent()
	if err := c.updateAgentModels(ctx, agent, agentName); err != nil {
		return nil, fmt.Errorf("failed to update models: %w", err)
	}
	if err := c.refreshSkillPrompt(ctx, agent, agentName); err != nil {
		slog.Error("Failed to rebuild system prompt after skill toggle", "error", err)
	}

	model := agent.Model()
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
	injectOpenrouterSessionID(mergedOptions, sessionID)

	if err := c.refreshTokenIfExpired(ctx, providerCfg); err != nil {
		// NOTE(@andreynering): We don't return here because the event handling to ask the user to reauthenticate
		// depends on the flow below. If refresh fails, proceed with the token we have.
		slog.Error("Failed to refresh OAuth2 token. Proceeding with existing token.", "error", err)
	}

	// Coalesce per-attempt RunComplete payloads so only the final
	// outcome reaches subscribers. Without this, the first attempt's
	// failed RunComplete (unauthorized) would race ahead of the
	// retry's success, and `crush run` would exit on the stale error
	// before ever seeing the retry result. Each attempt's
	// SessionAgentCall.OnComplete hook overwrites latest; we publish
	// exactly once after retries resolve, via PublishMustDeliver, so
	// a momentarily-full subscriber buffer can't silently drop the
	// terminal event.
	var (
		latest    notify.RunComplete
		hasLatest bool
	)
	onComplete := func(rc notify.RunComplete) {
		latest = rc
		hasLatest = true
	}
	// Before the first turn on a session, tell it about any subagent a
	// previous process left without a report.
	c.reconcileDispatches(ctx, agent, sessionID)

	// Propagate the caller-supplied RunID (set via agent.WithRunID
	// at the HTTP boundary in backend.SendMessage) onto the
	// SessionAgentCall so the terminal RunComplete event echoes it
	// back. Both attempts in the retry chain reuse the same RunID;
	// the coalesce closure publishes the final outcome under that
	// same correlator.
	runID := RunIDFromContext(ctx)
	channel := ChannelFromContext(ctx)
	c.syncSessionChannel(ctx, sessionID, channel)
	run := func() (*fantasy.AgentResult, error) {
		return agent.Run(ctx, SessionAgentCall{
			SessionID:         sessionID,
			RunID:             runID,
			AgentName:         agentName,
			Channel:           channel,
			Prompt:            prompt,
			HostContext:       c.hostContext.Get(),
			Report:            report,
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
		})
	}
	beforeLoaded := c.skillTracker.LoadedNames()
	result, originalErr := run()
	logTurnSkillUsage(sessionID, prompt, c.activeSkills, c.skillTracker, beforeLoaded)

	c.askToSignInAgain(originalErr, model)

	if hasLatest && c.runComplete != nil {
		c.runComplete.PublishMustDeliver(ctx, pubsub.UpdatedEvent, latest)
		// Signal to the dispatcher (backend.runAgent) that the
		// authoritative terminal RunComplete for this run was already
		// emitted, so it does not publish a duplicate fallback for the
		// error it is about to receive.
		MarkRunCompletePublished(ctx)
	}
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

// effectiveReasoningEffort returns the reasoning effort to apply for provider calls.
// It prefers the user-selected effort when valid, otherwise the model default when
// valid, and finally falls back to the first configured reasoning level.
func effectiveReasoningEffort(model Model) string {
	if !model.CatwalkCfg.CanReason() {
		return ""
	}

	levels := model.CatwalkCfg.ReasoningEffortLevels()
	if effort := model.ModelCfg.ReasoningEffort; effort != "" && slices.Contains(levels, effort) {
		return effort
	}
	if effort := model.CatwalkCfg.Reasoning.DefaultEffortLevel; effort != "" && slices.Contains(levels, effort) {
		return effort
	}
	if len(levels) > 0 {
		return levels[0]
	}
	return ""
}

func mergeCallOptions(model Model, cfg config.ProviderConfig) (fantasy.ProviderOptions, *float64, *float64, *int64, *float64, *float64) {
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
		prompt.WithWorkingDir(c.workDir()),
		prompt.WithSkillOverrides(disabled, enabled),
	}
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
	model := agent.Model().Model
	systemPrompt, err := p.Build(ctx, model.Provider(), model.Model(), c.cfg)
	if err != nil {
		return err
	}
	agent.SetSystemPrompt(systemPrompt)
	c.skillKeys[name] = key
	return nil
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
	if c.models.Get().large.Model == nil {
		if err := c.rebuildModels(ctx); err != nil {
			return nil, err
		}
	}
	models := c.mainModels
	if isSubAgent {
		models = c.subAgentModels
	}
	if modelsFn != nil {
		models = modelsFn
	} else if agent.ModelSelection != nil {
		// A frontmatter model applies only when no caller override was
		// supplied. Only the Large slot is overridden; Small keeps the
		// shared model for the run mode.
		selection := *agent.ModelSelection
		if selection.ReasoningEffort == "" {
			selection.ReasoningEffort = agent.ModelEffort
		}
		selected, err := c.buildModelFromSelection(ctx, selection, isSubAgent)
		if err != nil {
			return nil, err
		}
		smallModels := c.mainModels
		if isSubAgent {
			smallModels = c.subAgentModels
		}
		models = func() ModelSet {
			return ModelSet{Large: selected, Small: smallModels().Small}
		}
	}
	large := models().Large

	largeProviderCfg, _ := c.cfg.Config().Providers.Get(large.ModelCfg.Provider)
	result := NewSessionAgent(SessionAgentOptions{
		Models:               models,
		SystemPromptPrefix:   largeProviderCfg.SystemPromptPrefix,
		SystemPrompt:         "",
		IsSubAgent:           isSubAgent,
		DisableAutoSummarize: c.cfg.Config().Options.DisableAutoSummarize,
		Sessions:             c.sessions,
		Messages:             c.messages,
		Permissions:          c.permissions,
		Cfg:                  c.cfg,
		Prompts:              c.promptTexts,
		Tools:                nil,
		Notify:               c.notify,
		RunComplete:          c.runComplete,
		Hooks:                c.hookRunner,
		titles:               &c.titles,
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
		systemPrompt, err := prompt.Build(initCtx, large.Model.Provider(), large.Model.Model(), c.cfg)
		if err != nil {
			return err
		}
		result.SetSystemPrompt(systemPrompt)
		return nil
	})

	ready.Go(func() error {
		tools, err := c.buildTools(initCtx, agent, isSubAgent, func() Model { return models().Large })
		if err != nil {
			return err
		}
		result.SetTools(tools)
		return nil
	})

	return result, nil
}

// toolAliasesFor returns the tool aliases configured for the provider that
// serves the given model. Aliases never leak between providers.
func (c *coordinator) toolAliasesFor(providerID string) map[string]string {
	if providerID == "" {
		return nil
	}
	providerCfg, ok := c.cfg.Config().Providers.Get(providerID)
	if !ok {
		return nil
	}
	return providerCfg.ToolAliases
}

// toolParamAliasesFor returns parameter remappings for a provider's tool
// aliases. Like the aliases themselves, they never leak between providers.
func (c *coordinator) toolParamAliasesFor(providerID string) map[string]map[string]string {
	if providerID == "" {
		return nil
	}
	providerCfg, ok := c.cfg.Config().Providers.Get(providerID)
	if !ok {
		return nil
	}
	return providerCfg.ToolParamAliases
}

// toolNamesWithAliases adds the aliases of the provider serving agent to a
// tool name list, so prompts describe the names the model can actually call.
func (c *coordinator) toolNamesWithAliases(names []string, agentCfg config.Agent) []string {
	providerID := ""
	if selected, ok := c.cfg.Config().Models[agentCfg.Model]; ok {
		providerID = selected.Provider
	}
	aliases := c.toolAliasesFor(providerID)
	if len(aliases) == 0 {
		return names
	}
	out := slices.Clone(names)
	for alias := range resolveToolAliases(names, aliases) {
		if !slices.Contains(out, alias) {
			out = append(out, alias)
		}
	}
	return out
}

// effectiveToolNames narrows an agent's configured tool list to the tools
// this coordinator actually attaches. Run mode decides how delegation
// reports back: a TUI can receive a subagent's report as a later turn, a
// headless run exits before one could arrive, so delegation blocks there and
// detaches here. Subagents get neither, since they can neither fan out nor
// ask questions.
func (c *coordinator) effectiveToolNames(agentCfg config.Agent, isSubAgent bool) []string {
	return slices.DeleteFunc(slices.Clone(agentCfg.AllowedTools), func(name string) bool {
		switch name {
		case tools.QuestionToolName:
			return isSubAgent || !c.interactive
		case SubagentToolName:
			return isSubAgent
		}
		return false
	})
}

// workDir returns the coordinator's working directory, falling back to the
// directory config was loaded from when the coordinator was built without an
// explicit one.
func (c *coordinator) workDir() string {
	return cmp.Or(c.workingDir, c.cfg.WorkingDir())
}

// buildTools builds an agent's tools. parentModel reports the model the
// agent runs on, which a dispatched subagent inherits.
func (c *coordinator) buildTools(ctx context.Context, agent config.Agent, isSubAgent bool, parentModel func() Model) ([]fantasy.AgentTool, error) {
	allowed := c.effectiveToolNames(agent, isSubAgent)

	var allTools []fantasy.AgentTool
	if slices.Contains(allowed, SubagentToolName) {
		subagentTool, err := c.agentTool(ctx, agent.ID)
		if err != nil {
			return nil, err
		}
		allTools = append(allTools, subagentTool)
	}
	// Get the model name for the agent
	modelID := ""
	if modelCfg, ok := c.cfg.Config().Models[agent.Model]; ok {
		if model := c.cfg.Config().GetModel(modelCfg.Provider, modelCfg.Model); model != nil {
			modelID = model.ID
		}
	}

	allTools = append(
		allTools,
		tools.NewShellTool(c.permissions, c.workDir(), c.cfg.Config().Options.DataDirectory, c.cfg.Config().Options.Attribution, modelID, c.cfg.Config().Options.GetMaxBackgroundJobs(), c.cfg.Config().Options.GetCoreutils(), c.cfg.Config().Permissions, c.shellOwner, c.toolProgress),
		tools.NewEditTool(c.lspManager, c.permissions, c.history, c.filetracker, c.workDir()),
		tools.NewGlobTool(c.workDir(), c.cfg.Config().Tools.Glob),
		tools.NewGrepTool(c.workDir(), c.cfg.Config().Tools.Grep),
		tools.NewReadTool(c.lspManager, c.permissions, c.filetracker, c.skillTracker, c.workDir(), c.skillPaths...),
		tools.NewWriteTool(c.lspManager, c.permissions, c.history, c.filetracker, c.workDir()),
		tools.NewSkillTool(c.activeSkills, c.skillTracker),
	)

	// Interactive-only, and never given to subagents; effectiveToolNames
	// is what decides both.
	if slices.Contains(allowed, tools.QuestionToolName) {
		allTools = append(allTools, tools.NewQuestionTool(c.questions))
	}

	if len(c.cfg.Config().MCP) > 0 {
		allTools = append(
			allTools,
			tools.NewListMCPResourcesTool(c.cfg, c.permissions),
			tools.NewReadMCPResourceTool(c.cfg, c.permissions),
		)
	}

	var filteredTools []fantasy.AgentTool
	for _, tool := range allTools {
		if slices.Contains(allowed, tool.Info().Name) {
			filteredTools = append(filteredTools, tool)
		}
	}

	for _, tool := range tools.GetMCPTools(c.permissions, c.cfg, c.workDir()) {
		if agent.AllowedMCP == nil {
			// No MCP restrictions
			filteredTools = append(filteredTools, tool)
			continue
		}
		if len(agent.AllowedMCP) == 0 {
			// No MCPs allowed
			slog.Debug("No MCPs allowed", "tool", tool.Name(), "agent", agent.Name)
			break
		}

		for mcp, tools := range agent.AllowedMCP {
			if mcp != tool.MCP() {
				continue
			}
			if len(tools) == 0 || slices.Contains(tools, tool.MCPToolName()) {
				filteredTools = append(filteredTools, tool)
				break
			}
			slog.Debug("MCP not allowed", "tool", tool.Name(), "agent", agent.Name)
		}
	}
	slices.SortFunc(filteredTools, func(a, b fantasy.AgentTool) int {
		return strings.Compare(a.Info().Name, b.Info().Name)
	})

	// Wrap tools with hook interception for the top-level agent only.
	// Subagents run
	// without hook interception to avoid firing the user's hook N times
	// per delegated turn. The top-level invocation of the subagent tool
	// itself is still wrapped from the coder's side.
	filteredTools = wrapToolsWithHooks(filteredTools, c.hookRunner, isSubAgent)

	// The execute tool runs JavaScript against the agent's other tools. Its
	// catalog is built lazily from the already hook-wrapped tools, so calls
	// made from inside a program still fire hooks and permission checks.
	// execute itself, subagents, and questions are never catalogued.
	if slices.Contains(allowed, tools.ExecuteToolName) {
		catalogTools := append([]fantasy.AgentTool(nil), filteredTools...)
		executeTool := tools.NewExecuteTool(
			func() codemode.Catalog { return tools.BuildExecuteCatalog(catalogTools) },
			codemode.Options{},
		)
		filteredTools = append(filteredTools, wrapToolsWithHooks(
			[]fantasy.AgentTool{executeTool}, c.hookRunner, isSubAgent,
		)...)
	}

	// Add provider-scoped aliases as the outermost wrappers, so hooks and
	// permissions keep seeing the canonical tool name while the model only
	// sees (and calls) the alias.
	parent := parentModel()
	providerID := parent.ModelCfg.Provider
	if providerID == "" {
		// A model override may not carry the provider id; fall back to the
		// provider serving this agent's configured model. Never borrow
		// aliases from another provider when one is explicitly known.
		if selected, ok := c.cfg.Config().Models[agent.Model]; ok {
			providerID = selected.Provider
		}
	}
	filteredTools = applyToolAliases(filteredTools, c.toolAliasesFor(providerID), c.toolParamAliasesFor(providerID))
	slices.SortFunc(filteredTools, func(a, b fantasy.AgentTool) int {
		return strings.Compare(a.Info().Name, b.Info().Name)
	})

	return filteredTools, nil
}

// buildModel builds the model selected for one slot from the live config.
// isSubAgent marks requests as agent-initiated for providers that bill on it.
func (c *coordinator) buildModel(ctx context.Context, slot config.SelectedModelType, isSubAgent bool) (Model, error) {
	modelCfg, ok := c.cfg.Config().Models[slot]
	if !ok {
		return Model{}, fmt.Errorf("%s %w", slot, errModelNotSelected)
	}
	return c.buildModelFromSelection(ctx, modelCfg, isSubAgent)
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

	provider, err := c.buildProvider(providerCfg, modelCfg, isSubAgent, catwalkModel.EffectiveType(providerCfg.Type))
	if err != nil {
		return Model{}, err
	}

	modelID := modelCfg.Model
	if modelCfg.Provider == "openrouter" && isExactoSupported(modelID) {
		modelID += ":exacto"
	}

	languageModel, err := provider.LanguageModel(ctx, modelID)
	if err != nil {
		return Model{}, err
	}

	// End each request when its turn is cancelled, and bound it with the
	// configured timeout so unreachable or hung providers fail instead of
	// blocking a session forever. Retries get a fresh budget each attempt.
	languageModel = newRequestGuardModel(languageModel, c.cfg.Config().Options.GetRequestTimeout())
	languageModel = newRefusalRetryModel(languageModel)

	// Hyper completions no longer report the hypercredit balance, so wrap
	// the Hyper models to fetch it from /v1/credits on every request.
	if modelCfg.Provider == hyper.Name {
		languageModel = newHyperCreditsModel(languageModel, c.hyperAPIKey)
	}

	// Own retries above every other wrapper so a request timeout or refusal
	// consumes the same retry budget as a provider failure. fantasy's own
	// retry is disabled at the call sites.
	options := c.cfg.Config().Options
	languageModel = newRetryModel(languageModel, newRetryPolicy(
		options.GetRetryMaxAttempts(),
		options.GetRetryInitialDelay(),
		options.GetRetryMaxDelay(),
	))

	return Model{
		Model:        languageModel,
		CatwalkCfg:   *catwalkModel,
		ModelCfg:     modelCfg,
		FlatRate:     providerCfg.FlatRate,
		OAuth:        providerCfg.OAuthToken != nil,
		ProviderName: providerCfg.Name,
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

// BackgroundShell moves a foreground shell tool call to a background job.
func (c *coordinator) BackgroundShell(toolCallID string) bool {
	return shell.GetBackgroundShellManager().RequestDetach(toolCallID)
}

// CancelAll stops everything, detached subagents included. It is the
// shutdown path, so the subagents are stopped without reporting: nobody is
// left to read a report, and the next run on each parent session reports
// them as interrupted instead.
func (c *coordinator) CancelAll() {
	c.currentAgent().CancelAll()
	c.stopAllDispatched(stopForShutdown, 5*time.Second)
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
	c.agentMu.RLock()
	for _, agent := range c.agents {
		if agent.HasPendingWork(sessionID) {
			c.agentMu.RUnlock()
			return true
		}
	}
	c.agentMu.RUnlock()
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

	c.reconcilePrimaries(ctx)

	agent, name := c.activeAgent()
	return c.updateAgentModels(ctx, agent, name)
}

// reconcilePrimaries rebuilds custom primary agents after a config change.
// The build runs outside the agent lock and uses local readiness groups, so a
// run waiting on the coordinator's readyWg is never disturbed. An unchanged
// agent config is a no-op. Failures are logged and keep the previous agent.
func (c *coordinator) reconcilePrimaries(ctx context.Context) {
	cfgAgents := c.cfg.Config().Agents

	c.agentMu.RLock()
	unchanged := reflect.DeepEqual(c.lastReconciled, cfgAgents)
	c.agentMu.RUnlock()
	if unchanged {
		return
	}

	c.reconcileMu.Lock()
	defer c.reconcileMu.Unlock()

	// Re-check under the serialization lock in case another reconcile just
	// finished while this one waited.
	c.agentMu.RLock()
	unchanged = reflect.DeepEqual(c.lastReconciled, cfgAgents)
	c.agentMu.RUnlock()
	if unchanged {
		return
	}

	desired := make(map[string]config.Agent)
	for id, agentCfg := range cfgAgents {
		if agentCfg.SourcePath == "" || agentCfg.Disabled {
			continue
		}
		if agentCfg.Mode != config.AgentModeAgent && agentCfg.Mode != config.AgentModeAll {
			continue
		}
		desired[id] = agentCfg
	}

	var (
		built   = make(map[string]SessionAgent, len(desired))
		prompts = make(map[string]*prompt.Prompt, len(desired))
		mu      sync.Mutex
		outer   errgroup.Group
	)
	for id, agentCfg := range desired {
		id, agentCfg := id, agentCfg
		outer.Go(func() error {
			pr, err := c.newAgentPrompt(agentCfg, c.skillOverrideOptions()...)
			if err != nil {
				slog.Warn("Failed to rebuild custom primary agent prompt", "agent", id, "error", err)
				return nil
			}
			var inner errgroup.Group
			builtAgent, err := c.buildAgent(ctx, &inner, pr, agentCfg, false)
			if err != nil {
				slog.Warn("Failed to rebuild custom primary agent", "agent", id, "error", err)
				return nil
			}
			if err := inner.Wait(); err != nil {
				slog.Warn("Failed to finish rebuilding custom primary agent", "agent", id, "error", err)
				return nil
			}
			mu.Lock()
			built[id] = builtAgent
			prompts[id] = pr
			mu.Unlock()
			return nil
		})
	}
	_ = outer.Wait()

	key := c.skillToggleKey(ctx)

	c.skillKeysMu.Lock()
	c.agentMu.Lock()

	// Drop custom primaries that no longer exist.
	for id := range c.agents {
		if id == config.AgentCoder || id == config.AgentPlan || id == config.AgentTask {
			continue
		}
		if _, ok := desired[id]; !ok {
			delete(c.agents, id)
			delete(c.prompts, id)
			delete(c.skillKeys, id)
		}
	}

	// Install the rebuilt agents.
	for id, builtAgent := range built {
		c.agents[id] = builtAgent
		if pr, ok := prompts[id]; ok {
			c.prompts[id] = pr
		}
		c.skillKeys[id] = key
	}

	// Re-point the active agent. A failed rebuild keeps the previous
	// instance; a removed custom active falls back to the coder.
	activeName := c.mainAgentName
	if _, ok := desired[activeName]; ok {
		if builtAgent, ok := built[activeName]; ok {
			c.mainAgent = builtAgent
		}
	} else if activeName != config.AgentCoder && activeName != config.AgentPlan && activeName != config.AgentTask {
		if coder, ok := c.agents[config.AgentCoder]; ok {
			c.mainAgent = coder
			c.mainAgentName = config.AgentCoder
		}
	}

	snapshot := make(map[string]config.Agent, len(cfgAgents))
	for id, agentCfg := range cfgAgents {
		snapshot[id] = agentCfg
	}
	c.lastReconciled = snapshot

	c.agentMu.Unlock()
	c.skillKeysMu.Unlock()
}

// updateAgentModels rebuilds the shared models and the given agent's tools
// from the current config.
func (c *coordinator) updateAgentModels(ctx context.Context, agent SessionAgent, name string) error {
	if err := c.rebuildModels(ctx); err != nil {
		return err
	}

	agentCfg, ok := c.cfg.Config().Agents[name]
	if !ok {
		return fmt.Errorf("%w: %s", errMainAgentNotFound, name)
	}

	tools, err := c.buildTools(ctx, agentCfg, false, agent.Model)
	if err != nil {
		return err
	}
	agent.SetTools(tools)
	return nil
}

func (c *coordinator) QueuedPrompts(sessionID string) int {
	return c.currentAgent().QueuedPrompts(sessionID)
}

func (c *coordinator) QueuedPromptsList(sessionID string) []string {
	return c.currentAgent().QueuedPromptsList(sessionID)
}

func (c *coordinator) Summarize(ctx context.Context, sessionID string) error {
	agent := c.currentAgent()
	model := agent.Model()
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
	injectOpenrouterSessionID(opts, sessionID)
	return agent.Summarize(ctx, sessionID, model, opts, c.makeAuthRefreshCallback(providerCfg))
}

// GenerateTitle generates a session title using the current agent.
func (c *coordinator) GenerateTitle(ctx context.Context, sessionID, prompt string) {
	agent := c.currentAgent()
	if agent == nil {
		return
	}
	agent.GenerateTitle(ctx, sessionID, prompt)
}

// refreshTokenIfExpired proactively refreshes the OAuth token if it has expired.
func (c *coordinator) refreshTokenIfExpired(ctx context.Context, providerCfg config.ProviderConfig) error {
	if providerCfg.OAuthToken == nil || !providerCfg.OAuthToken.IsExpired() {
		return nil
	}
	slog.Debug("Token needs to be refreshed", "provider", providerCfg.ID)
	return c.refreshOAuth2Token(ctx, providerCfg)
}

// retryAfterUnauthorized attempts to refresh credentials after an auth error
// and returns nil if the request should be retried. For OAuth providers whose
// refresh token is revoked, and for Bedrock providers whose AWS SSO session
// has expired, it triggers interactive re-authentication and blocks until the
// user completes it (or the context is cancelled).
func (c *coordinator) retryAfterUnauthorized(ctx context.Context, providerCfg config.ProviderConfig) error {
	switch {
	case providerCfg.OAuthToken != nil:
		slog.Debug("Received 401. Refreshing token and retrying", "provider", providerCfg.ID)
		if err := c.refreshOAuth2Token(ctx, providerCfg); err != nil {
			// If the refresh token was revoked, trigger interactive
			// re-auth and wait for the user to complete it.
			var exchangeErr *oauth.TokenExchangeError
			if c.notify != nil && errors.As(err, &exchangeErr) && exchangeErr.IsRefreshTokenRevoked() {
				slog.Info("Refresh token revoked, waiting for re-authentication", "provider", providerCfg.ID)
				c.notify.Publish(pubsub.CreatedEvent, notify.Notification{
					Type:       notify.TypeReAuthenticate,
					ProviderID: providerCfg.ID,
				})
				return c.waitForInteractiveReauth(ctx, providerCfg.ID)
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
	var providerErr *fantasy.ProviderError
	return errors.As(err, &providerErr) && providerErr.StatusCode == http.StatusUnauthorized
}

// makeAuthRefreshCallback returns an OnAuthRefresh callback for fantasy that
// delegates to the coordinator's existing credential refresh logic. Returns
// nil if no refresh mechanism is configured for the provider.
func (c *coordinator) makeAuthRefreshCallback(providerCfg config.ProviderConfig) func(context.Context, *fantasy.ProviderError) error {
	if providerCfg.OAuthToken == nil &&
		!strings.Contains(providerCfg.APIKeyTemplate, "$") &&
		providerCfg.AWSAuthRefresh == "" {
		return nil
	}
	return func(ctx context.Context, _ *fantasy.ProviderError) error {
		return c.retryAfterUnauthorized(ctx, providerCfg)
	}
}

func (c *coordinator) refreshOAuth2Token(ctx context.Context, providerCfg config.ProviderConfig) error {
	if err := c.cfg.RefreshOAuthToken(ctx, config.ScopeGlobal, providerCfg.ID); err != nil {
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

// subAgentParams holds the parameters for running a subagent.
type subAgentParams struct {
	Agent          SessionAgent
	SessionID      string
	AgentMessageID string
	ToolCallID     string
	Prompt         string
	SessionTitle   string
	// SessionSetup is an optional callback invoked after session creation
	// but before agent execution, for custom session configuration.
	SessionSetup func(sessionID string)
	// SkipCostRollup leaves billing the parent to the caller. Detached
	// subagents roll their cost up themselves after every run, including
	// runs that fail or are stopped part-way.
	SkipCostRollup bool
	// Background requests that the subagent be detached immediately
	// rather than after the normal auto-background threshold.
	Background bool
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
	injectOpenrouterSessionID(opts, sessionID)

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
		OnAuthRefresh:    c.makeAuthRefreshCallback(providerCfg),
	}, nil
}

// runSubAgent runs a subagent and handles session management and cost accumulation.
// It creates a sub-session, runs the agent with the given prompt, and propagates
// the cost to the parent session.
func (c *coordinator) runSubAgent(ctx context.Context, params subAgentParams) (fantasy.ToolResponse, error) {
	// Create sub-session
	agentToolSessionID := c.sessions.CreateAgentToolSessionID(params.AgentMessageID, params.ToolCallID)
	session, err := c.sessions.CreateTaskSession(ctx, agentToolSessionID, params.SessionID, params.SessionTitle)
	if err != nil {
		return fantasy.ToolResponse{}, fmt.Errorf("create session: %w", err)
	}

	// A subagent works on its parent's behalf, so it inherits the parent's
	// automatic approval. crush run approves its own session that way, and
	// nobody would be there to answer the subagent's prompts otherwise.
	c.permissions.InheritAutoApproval(params.SessionID, session.ID)

	// Call session setup function if provided
	if params.SessionSetup != nil {
		params.SessionSetup(session.ID)
	}

	call, err := c.subAgentCall(params.Agent, session.ID, params.Prompt)
	if err != nil {
		return fantasy.ToolResponse{}, err
	}

	done := c.trackSubSession(session.ID)
	result, err := params.Agent.Run(ctx, call)
	done()
	c.askToSignInAgain(err, call.Model)
	if err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to generate response: %s", err)), nil
	}

	// Update parent session cost on a best-effort basis. A failure here must
	// not discard the subagent output that was already produced.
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

	return subAgentResponse(result), nil
}

const (
	subAgentNoOutput  = "Subagent completed but produced no text output."
	subAgentRefused   = "Subagent stopped early: the provider's safety classifier refused its response, so it never finished the task. The same task on the same model will likely be refused again; rephrase it or dispatch a new subagent on a different model."
	subAgentTruncated = "Subagent stopped early: it ran out of output tokens mid-response, so it never finished the task. Ask it to continue in smaller steps."
)

// subAgentResponse turns a finished subagent run into the parent's tool
// result. The run's last step decides: fantasy falls back to an earlier
// step's text when the last one has none, which after a cut-short step is
// narration, not a report.
func subAgentResponse(result *fantasy.AgentResult) fantasy.ToolResponse {
	if result == nil {
		return fantasy.NewTextErrorResponse(subAgentNoOutput)
	}
	var last fantasy.StepResult
	if n := len(result.Steps); n > 0 {
		last = result.Steps[n-1]
	}
	switch last.FinishReason {
	case fantasy.FinishReasonContentFilter:
		return fantasy.NewTextErrorResponse(withLastWords(subAgentRefused, last))
	case fantasy.FinishReasonLength:
		return fantasy.NewTextErrorResponse(withLastWords(subAgentTruncated, last))
	}
	if output := result.Response.Content.Text(); output != "" {
		return fantasy.NewTextResponse(output)
	}
	return fantasy.NewTextErrorResponse(subAgentNoOutput)
}

// withLastWords appends whatever text the cut-short step did produce.
func withLastWords(reason string, step fantasy.StepResult) string {
	text := strings.TrimSpace(step.Content.Text())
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

	parentSession, err := c.sessions.Get(ctx, parentSessionID)
	if err != nil {
		return fmt.Errorf("get parent session: %w", err)
	}

	parentSession.Cost += childSession.Cost

	if _, err := c.sessions.Save(ctx, parentSession); err != nil {
		return fmt.Errorf("save parent session: %w", err)
	}

	return nil
}

// discoverSkills is a thin fallback wrapper used only when no
// skills.Manager has been threaded through to the coordinator. All
// production call sites (backend.CreateWorkspace, setupLocalWorkspace)
// run discovery in advance and pass the results via the manager;
// reaching this path means a caller bypassed both. It deliberately does
// NOT publish to the package-level broker — there are no subscribers in
// that case, so doing so would be misleading without delivering the
// snapshot anywhere useful.
func discoverSkills(cfg *config.ConfigStore) (allSkills, activeSkills []*skills.Skill) {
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
	allSkills, activeSkills, states := skills.DiscoverFromConfig(skills.DiscoveryConfig{
		SkillsPaths:    paths,
		DisabledSkills: disabled,
		Resolver:       resolver,
	})
	logDiscoveryStats(states, paths, allSkills, activeSkills, disabled)
	return allSkills, activeSkills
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

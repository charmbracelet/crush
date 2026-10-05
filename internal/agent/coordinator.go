package agent

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/fantasy"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/prompt"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/discover"
	"github.com/charmbracelet/crush/internal/event"
	"github.com/charmbracelet/crush/internal/filetracker"
	"github.com/charmbracelet/crush/internal/gateway"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/hooks"
	"github.com/charmbracelet/crush/internal/httpx"
	"github.com/charmbracelet/crush/internal/ledger"
	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/oauth/copilot"
	openaioauth "github.com/charmbracelet/crush/internal/oauth/openai"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/scheduler"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/terminal"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"charm.land/fantasy/providers/anthropic"
	"charm.land/fantasy/providers/azure"
	"charm.land/fantasy/providers/bedrock"
	"charm.land/fantasy/providers/google"
	"charm.land/fantasy/providers/openai"
	"charm.land/fantasy/providers/openaicompat"
	"charm.land/fantasy/providers/openrouter"
	"charm.land/fantasy/providers/vercel"
	openaisdk "github.com/charmbracelet/openai-go/option"
	"github.com/qjebbs/go-jsons"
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
		return bedrock.Name
	case string(catwalk.InferenceProviderAzure):
		return azure.Name
	case string(catwalk.InferenceProviderGemini), string(catwalk.InferenceProviderVertexAI):
		return google.Name
	case string(catwalk.InferenceProviderOpenRouter):
		return openrouter.Name
	case string(catwalk.InferenceProviderVercel):
		return vercel.Name
	case hyper.Name:
		return hyper.Name
	}

	switch model.EffectiveType(providerCfg.Type) {
	case catwalk.TypeResponses:
		return openai.Name
	case catwalk.TypeMessages:
		return anthropic.Name
	case catwalk.TypeCompletions:
		return openaicompat.Name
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
	IsSessionBusy(sessionID string) bool
	IsBusy() bool
	// ListSettledMessages reads a session's transcript, first settling any
	// tool calls a dead process left without a reply.
	ListSettledMessages(ctx context.Context, sessionID string) ([]message.Message, error)
	QueuedPrompts(sessionID string) int
	QueuedPromptsList(sessionID string) []string
	ClearQueue(sessionID string)
	AddNote(sessionID, text string)
	Summarize(context.Context, string, string) error
	RestoreSummarize(context.Context, string) error
	SummarizePreview(context.Context, string, string) (compaction.Preview, error)
	ConfirmSummarize(context.Context, string, compaction.Preview) error
	DiscardSummarize(context.Context, string, string) error
	ListCronTasks(sessionID string) []scheduler.Task
	Model() Model
	UpdateModels(ctx context.Context) error
	// SetSessionModel pins a session's model from its next turn on.
	SetSessionModel(ctx context.Context, sessionID string, model config.SelectedModel) error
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
	interactive  bool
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

	// dispatched tracks detached subagents by parent session and label.
	dispatched *csync.Map[string, *dispatchedAgent]
	// dispatchMu makes checking a label and registering it one step.
	dispatchMu sync.Mutex
	// names hands each new subagent its first name.
	names subagentNamer
	// backgroundAfter is how long a blocking subagent runs before it is
	// moved to the background. It mirrors the bash tool's threshold and is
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

	cronStore *scheduler.Store // nil when the scheduler is disabled (headless runs)

	// schedCancel and schedDone stop and join the cron scheduler
	// goroutine, so Close can release the cron store's ownership lock
	// deterministically instead of relying on process exit. Both are nil
	// when the scheduler never started.
	schedCancel context.CancelFunc
	schedDone   chan struct{}

	// fireWg tracks in-flight runs started by fireScheduledTask, so
	// Close can cancel them (they carry the scheduler's context) and
	// wait for them before releasing the cron store.
	fireWg sync.WaitGroup

	// servedMu guards servedSessions: the set of sessions this process
	// is actively serving, used to decide where a durable task may fire
	// (see fireScheduledTask).
	servedMu       sync.Mutex
	servedSessions map[string]bool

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
	Skills       *skills.Manager
	HookRunner   *hooks.Runner
	Interactive  bool
	// ShellOwner tags the background shells the bash tool starts, so the
	// owner can stop its own shells without touching anyone else's.
	ShellOwner any
	// SessionRoots resolves subagent sessions to their top-level session,
	// so a subagent's background jobs belong to the session it serves.
	// Nil gives the coordinator its own.
	SessionRoots *session.Roots
	// Ledger persists session memory. Nil disables observation and leaves
	// compaction summarizing with a model, which is the default.
	Ledger ledger.Service
	// ShellEnv overrides the environment of every command the agents' tools run.
	ShellEnv []string
	// EnableScheduler starts the scheduled-tasks scheduler loop and
	// takes the ownership lock for durable tasks. Only long-lived
	// interactive surfaces (the TUI and the server) set it: a short-lived
	// headless `crush run` must not take the ownership lock and start
	// firing other sessions' durable tasks — with --yolo that would
	// auto-approve every prompt they run. When false the cron tools are
	// still registered but report that scheduled tasks are unavailable.
	EnableScheduler bool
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

	var cronStore *scheduler.Store
	if opts.EnableScheduler {
		cronStore = scheduler.NewStore(filepath.Join(opts.Config.Config().Options.DataDirectory, "scheduled_tasks.json"))
		if err := cronStore.Load(); err != nil {
			slog.Error("Failed to load scheduled tasks", "error", err)
		}
	}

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
		agents:          make(map[string]SessionAgent),
		skillsMgr:       skillsMgr,
		skillTracker:    skillTracker,
		interactive:     opts.Interactive,
		hookRunner:      opts.HookRunner,
		shellOwner:      opts.ShellOwner,
		shellEnv:        opts.ShellEnv,
		roots:           cmp.Or(opts.SessionRoots, new(session.Roots)),
		dispatched:      csync.NewMap[string, *dispatchedAgent](),
		backgroundAfter: subAgentBackgroundAfter,
		ledger:          opts.Ledger,
		cronStore:       cronStore,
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

	coderPrompt, err := c.newPrompt("coder", append(
		c.skillOverrideOptions(),
		prompt.WithToolNames(c.effectiveToolNames(agentCfg, false)),
	)...)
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
		prompt.WithToolNames(c.effectiveToolNames(planCfg, false)),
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

	c.mainAgent = agent
	c.mainAgentName = config.AgentCoder

	if cronStore != nil {
		cronScheduler := scheduler.NewScheduler(c.cronStore, c.fireScheduledTask)
		schedCtx, schedCancel := context.WithCancel(ctx)
		c.schedCancel = schedCancel
		c.schedDone = make(chan struct{})
		go func() {
			defer close(c.schedDone)
			cronScheduler.Run(schedCtx)
		}()
	}

	return c, nil
}

// Close stops the cron scheduler, waits for in-flight fired runs (they
// carry the scheduler's context, so they are asked to abort first), and
// releases the cron store's ownership lock, so an explicit shutdown (or
// a test's TempDir cleanup, which runs before process exit) does not
// leave a lock file handle behind. It is an optional capability outside
// the Coordinator interface: callers that need it type-assert to
// interface{ Close() }.
func (c *coordinator) Close() {
	if c.schedCancel != nil {
		c.schedCancel()
		<-c.schedDone
	}
	c.fireWg.Wait()
	if c.cronStore != nil {
		c.cronStore.Close()
	}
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

// transientFireRetryDelay is how long a task waits after a transient
// fire failure (database hiccup, canceled context) before retrying.
const transientFireRetryDelay = 30 * time.Second

// unservedSessionRetryDelay is how long a durable task whose session is
// not served by any process waits before its fire is retried.
const unservedSessionRetryDelay = time.Minute

// fireScheduledTask runs a due scheduled task's prompt against its
// session. The prompt is injected as a normal user turn so it respects
// the session's busy queue: it fires between turns, never mid-response,
// matching Claude Code's scheduler semantics.
func (c *coordinator) fireScheduledTask(ctx context.Context, task scheduler.Task) error {
	// A canceled context (shutdown) must never be mistaken for a dead
	// session: the lookup below would fail with anything, and dropping
	// durable tasks on exit would lose them.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return &scheduler.TransientError{Err: ctxErr, RetryIn: transientFireRetryDelay}
	}
	if _, err := c.sessions.Get(ctx, task.SessionID); err != nil {
		// Only a session that is genuinely gone retires its tasks:
		// leaving them behind means the scheduler retries a dead session
		// on every fire, forever. Any other lookup failure (a brief
		// database hiccup, a canceled context) is transient, so the task
		// is retried instead of dropped.
		if errors.Is(err, sql.ErrNoRows) {
			c.cronStore.DropSession(task.SessionID)
			return fmt.Errorf("session %s for scheduled task %s no longer exists", task.SessionID, task.ID)
		}
		return &scheduler.TransientError{Err: err, RetryIn: transientFireRetryDelay}
	}

	// Durable tasks are visible to every process sharing the tasks file,
	// but only the ownership-lock holder is offered them, and that holder
	// may not be the process showing the session. A session is "served"
	// here from the moment the TUI loads it (ListCronTasks) or a user
	// turn runs in it (Run/RunAccepted). Firing into an unserved session
	// would run a prompt with nobody watching, and any permission request
	// it raises would hang until someone answers it. So the fire is
	// deferred instead: a TransientError keeps the task, skips this fire,
	// and records no failure; it retries until some process serves the
	// session again. When nobody ever does, the task simply waits.
	if !c.sessionServed(task.SessionID) {
		return &scheduler.TransientError{
			Err:     fmt.Errorf("session %s is not open in a process that can run it", task.SessionID),
			RetryIn: unservedSessionRetryDelay,
		}
	}

	prompt := task.Prompt
	// The run is dispatched in the background and tracked on fireWg so a
	// slow or permission-blocked run can never stall the scheduler loop
	// or other tasks: the fire returns immediately, MarkFired advances
	// the schedule, and the run's own outcome is recorded afterwards via
	// SetLastError. A permission request nobody answers blocks only this
	// goroutine, and only until its context (the scheduler's) is canceled
	// on Close.
	c.fireWg.Add(1)
	go func() {
		defer c.fireWg.Done()
		if _, err := c.run(ctx, nil, nil, task.SessionID, prompt); err != nil {
			slog.Error("Scheduled task run failed", "id", task.ID, "session_id", task.SessionID, "error", err)
			c.cronStore.SetLastError(task.ID, err)
		}
	}()
	return nil
}

// markSessionServed records that this process is actively serving
// sessionID, making it eligible to fire that session's scheduled tasks.
func (c *coordinator) markSessionServed(sessionID string) {
	c.servedMu.Lock()
	defer c.servedMu.Unlock()
	if c.servedSessions == nil {
		c.servedSessions = make(map[string]bool)
	}
	c.servedSessions[sessionID] = true
}

// sessionServed reports whether this process is actively serving
// sessionID.
func (c *coordinator) sessionServed(sessionID string) bool {
	c.servedMu.Lock()
	defer c.servedMu.Unlock()
	return c.servedSessions[sessionID]
}

// Run implements Coordinator.
func (c *coordinator) Run(ctx context.Context, sessionID string, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	c.markSessionServed(sessionID)
	return c.run(ctx, nil, nil, sessionID, prompt, attachments...)
}

// RunAccepted implements Coordinator.
func (c *coordinator) RunAccepted(ctx context.Context, accept *AcceptedRun, sessionID string, prompt string, attachments ...message.Attachment) (*fantasy.AgentResult, error) {
	c.markSessionServed(sessionID)
	return c.run(ctx, accept, nil, sessionID, prompt, attachments...)
}

// run is the shared implementation behind Run and RunAccepted. When
// accept is non-nil it is threaded onto the SessionAgentCall as
// Accepted so sessionAgent.Run can consume the accept reservation under
// dispatchMu; when nil (the in-process/local path) no accept tracking
// applies.
// runReport delivers a subagent or job report: it folds into a turn in progress, or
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
	logTurnSkillUsage(sessionID, prompt, c.skillsMgr.ActiveSkills(), c.skillTracker, beforeLoaded)

	c.askToSignInAgain(originalErr, model)

	completionPublisher := c.completionPublisher(agentName)
	if hasLatest && completionPublisher != nil {
		completionPublisher.PublishMustDeliver(ctx, pubsub.UpdatedEvent, latest)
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

func getProviderOptions(model Model, providerCfg config.ProviderConfig) fantasy.ProviderOptions {
	return buildProviderOptions(model, providerCfg, true)
}

// userProviderOptions returns only the provider_options the user configured
// on the model and its provider, without catwalk's provider_options or any
// reasoning settings derived from the model.
func userProviderOptions(model Model, providerCfg config.ProviderConfig) fantasy.ProviderOptions {
	return buildProviderOptions(model, providerCfg, false)
}

func buildProviderOptions(model Model, providerCfg config.ProviderConfig, withDefaults bool) fantasy.ProviderOptions {
	options := fantasy.ProviderOptions{}

	cfgOpts := []byte("{}")
	providerCfgOpts := []byte("{}")
	catwalkOpts := []byte("{}")

	if model.ModelCfg.ProviderOptions != nil {
		data, err := json.Marshal(model.ModelCfg.ProviderOptions)
		if err == nil {
			cfgOpts = data
		}
	}

	if providerCfg.ProviderOptions != nil {
		data, err := json.Marshal(providerCfg.ProviderOptions)
		if err == nil {
			providerCfgOpts = data
		}
	}

	if withDefaults && model.CatwalkCfg.Options.ProviderOptions != nil {
		data, err := json.Marshal(model.CatwalkCfg.Options.ProviderOptions)
		if err == nil {
			catwalkOpts = data
		}
	}

	readers := []io.Reader{
		bytes.NewReader(catwalkOpts),
		bytes.NewReader(providerCfgOpts),
		bytes.NewReader(cfgOpts),
	}

	got, err := jsons.Merge(readers)
	if err != nil {
		slog.Error("Could not merge call config", "err", err)
		return options
	}

	mergedOptions := make(map[string]any)

	err = json.Unmarshal([]byte(got), &mergedOptions)
	if err != nil {
		slog.Error("Could not create config for call", "err", err)
		return options
	}

	reasoningEffort := effectiveReasoningEffort(model)
	levels := model.CatwalkCfg.ReasoningEffortLevels()
	shouldSetEffort := withDefaults && model.CatwalkCfg.CanReason() &&
		reasoningEffort != "" &&
		slices.Contains(levels, reasoningEffort)

	switch servingProvider(providerCfg, model.CatwalkCfg) {
	case openai.Name:
		_, hasReasoningEffort := mergedOptions["reasoning_effort"]
		if !hasReasoningEffort && shouldSetEffort {
			mergedOptions["reasoning_effort"] = reasoningEffort
		}
		if model.CatwalkCfg.EffectiveType(providerCfg.Type) == catwalk.TypeResponses {
			if withDefaults && openai.IsResponsesReasoningModel(model.CatwalkCfg.ID) {
				mergedOptions["reasoning_summary"] = "auto"
				mergedOptions["include"] = []openai.IncludeType{openai.IncludeReasoningEncryptedContent}
			}
			parsed, err := openai.ParseResponsesOptions(mergedOptions)
			if err == nil {
				options[openai.Name] = parsed
			}
		} else {
			parsed, err := openai.ParseOptions(mergedOptions)
			if err == nil {
				options[openai.Name] = parsed
			}
		}

	case azure.Name:
		// The Azure SDK picks the responses API per model with its own
		// heuristic, so options parsing follows the same heuristic to stay
		// in sync with the requests it sends.
		_, hasReasoningEffort := mergedOptions["reasoning_effort"]
		if !hasReasoningEffort && shouldSetEffort {
			mergedOptions["reasoning_effort"] = reasoningEffort
		}
		if openai.IsResponsesModel(model.CatwalkCfg.ID) {
			if withDefaults && openai.IsResponsesReasoningModel(model.CatwalkCfg.ID) {
				mergedOptions["reasoning_summary"] = "auto"
				mergedOptions["include"] = []openai.IncludeType{openai.IncludeReasoningEncryptedContent}
			}
			parsed, err := openai.ParseResponsesOptions(mergedOptions)
			if err == nil {
				options[azure.Name] = parsed
			}
		} else {
			parsed, err := openai.ParseOptions(mergedOptions)
			if err == nil {
				options[azure.Name] = parsed
			}
		}

	case anthropic.Name, bedrock.Name:
		var (
			_, hasEffort = mergedOptions["effort"]
			_, hasThink  = mergedOptions["thinking"]
			extraBody    = make(map[string]any)
		)

		switch {
		case !withDefaults:
		case providerCfg.ID == string(catwalk.InferenceProviderAlibabaSingapore),
			providerCfg.ID == string(catwalk.InferenceProviderAlibabaUS):
			switch {
			case !hasEffort && shouldSetEffort:
				extraBody["reasoning_effort"] = reasoningEffort
			case !hasThink && model.CatwalkCfg.CanReason():
				if model.ModelCfg.Think {
					extraBody["thinking"] = map[string]any{"type": "enabled"}
				} else {
					extraBody["thinking"] = map[string]any{"type": "disabled"}
				}
			}
			mergedOptions["extra_body"] = extraBody

		default:
			switch {
			case !hasEffort && shouldSetEffort:
				mergedOptions["effort"] = reasoningEffort
			case !hasThink && model.ModelCfg.Think:
				mergedOptions["thinking"] = map[string]any{"budget_tokens": 2000}
			}
		}

		parsed, err := anthropic.ParseOptions(mergedOptions)
		if err == nil {
			options[anthropic.Name] = parsed
		}

	case openrouter.Name:
		_, hasReasoning := mergedOptions["reasoning"]
		if !hasReasoning && shouldSetEffort {
			mergedOptions["reasoning"] = map[string]any{
				"enabled": true,
				"effort":  reasoningEffort,
			}
		}
		parsed, err := openrouter.ParseOptions(mergedOptions)
		if err == nil {
			options[openrouter.Name] = parsed
		}

	case vercel.Name:
		_, hasReasoning := mergedOptions["reasoning"]
		if !hasReasoning && shouldSetEffort {
			mergedOptions["reasoning"] = map[string]any{
				"enabled": true,
				"effort":  reasoningEffort,
			}
		}
		parsed, err := vercel.ParseOptions(mergedOptions)
		if err == nil {
			options[vercel.Name] = parsed
		}

	case google.Name:
		_, hasReasoning := mergedOptions["thinking_config"]
		if withDefaults && !hasReasoning {
			if strings.HasPrefix(model.CatwalkCfg.ID, "gemini-2") {
				mergedOptions["thinking_config"] = map[string]any{
					"thinking_budget":  2000,
					"include_thoughts": true,
				}
			} else {
				mergedOptions["thinking_config"] = map[string]any{
					"thinking_level":   reasoningEffort,
					"include_thoughts": true,
				}
			}
		}
		parsed, err := google.ParseOptions(mergedOptions)
		if err == nil {
			options[google.Name] = parsed
		}

	case openaicompat.Name, hyper.Name:
		extraBody := make(map[string]any)

		_, hasReasoningEffort := mergedOptions["reasoning_effort"]
		if !hasReasoningEffort && shouldSetEffort {
			switch providerCfg.ID {
			case string(catwalk.InferenceProviderIoNet):
				extraBody["reasoning"] = map[string]string{"effort": reasoningEffort}
			case string(catwalk.InferenceProviderOpenCodeGo), string(catwalk.InferenceProviderOpenCodeZen):
				// MiniMax models use the "thinking" parameter instead of
				// "reasoning_effort". Other models on these providers still
				// use the standard field.
				if !strings.HasPrefix(strings.ToLower(model.CatwalkCfg.ID), "minimax") {
					mergedOptions["reasoning_effort"] = reasoningEffort
				}
			default:
				mergedOptions["reasoning_effort"] = reasoningEffort
			}
		}

		// "reasoning effort" is a standard OpenAI field, but "thinking" is not.
		// Setting it in the right way for each provider.
		// TODO: Abstract this in Fantasy somehow?
		// TODO: Allow custom providers to specify how to set this?
		switch providerCfg.ID {
		case hyper.Name:
			extraBody["thinking"] = model.ModelCfg.Think
		case string(catwalk.InferenceProviderIoNet):
			if _, ok := extraBody["reasoning"]; !ok && model.CatwalkCfg.CanReason() {
				if model.ModelCfg.Think {
					extraBody["reasoning"] = map[string]string{"effort": "medium"}
				} else {
					extraBody["reasoning"] = map[string]string{"effort": "none"}
				}
			}

		case string(catwalk.InferenceProviderZAI), string(catwalk.InferenceProviderDeepSeek), string(catwalk.InferenceProviderXiaomiMimo):
			if model.ModelCfg.Think || reasoningEffort != "" {
				extraBody["thinking"] = map[string]any{"type": "enabled"}
			} else {
				extraBody["thinking"] = map[string]any{"type": "disabled"}
			}

		case string(catwalk.InferenceProviderFireworks):
			// NOTE: Fireworks break if we set both `reasoning_effort` and `thinking`.
			if reasoningEffort == "" {
				if model.ModelCfg.Think {
					extraBody["thinking"] = map[string]any{"type": "enabled"}
				} else {
					extraBody["thinking"] = map[string]any{"type": "disabled"}
				}
			}

		case string(catwalk.InferenceProviderBaseten):
			extraBody["chat_template_args"] = map[string]any{
				"enable_thinking": model.ModelCfg.Think || reasoningEffort != "" && reasoningEffort != "none",
			}

		case string(catwalk.InferenceProviderOpenCodeGo), string(catwalk.InferenceProviderOpenCodeZen):
			// MiniMax M3 uses the "thinking" parameter to control reasoning.
			// "reasoning_split" must be true so thinking content is returned
			// in the "reasoning_content" field instead of inline in "content".
			if strings.HasPrefix(strings.ToLower(model.CatwalkCfg.ID), "minimax") {
				if model.CatwalkCfg.CanReason() && (model.ModelCfg.Think || reasoningEffort != "") {
					extraBody["thinking"] = map[string]any{"type": "adaptive"}
					extraBody["reasoning_split"] = true
				} else {
					extraBody["thinking"] = map[string]any{"type": "disabled"}
				}
			}

		case string(catwalk.InferenceProviderAlibabaSingapore), string(catwalk.InferenceProviderAlibabaUS):
			if model.CatwalkCfg.CanReason() && !shouldSetEffort {
				extraBody["enable_thinking"] = model.ModelCfg.Think
			}
		}

		// Without defaults the user's own extra_body is sent as is.
		if withDefaults {
			mergedOptions["extra_body"] = extraBody
		}

		parsed, err := openaicompat.ParseOptions(mergedOptions)
		if err == nil {
			options[openaicompat.Name] = parsed
		}

	default:
		// Known custom providers (litellm, llamacpp, lmstudio, ollama,
		// omlx) are openai-compat under the hood.
		if discover.IsKnownCustomProvider(string(providerCfg.Type)) {
			// Set "top_k" under "extra_body", as it is not part of the OpenAI protocol
			// and will be explicitly omitted by Fantasy downstream.
			topK := cmp.Or(model.ModelCfg.TopK, model.CatwalkCfg.Options.TopK)
			if topK != nil {
				extraBody, hasExtraBody := mergedOptions["extra_body"].(map[string]any)
				if !hasExtraBody {
					extraBody = make(map[string]any)
					mergedOptions["extra_body"] = extraBody
				}
				if _, hasTopK := extraBody["top_k"]; !hasTopK {
					extraBody["top_k"] = *topK
				}
			}

			_, hasReasoningEffort := mergedOptions["reasoning_effort"]
			if !hasReasoningEffort && shouldSetEffort {
				mergedOptions["reasoning_effort"] = reasoningEffort
			}

			parsed, err := openaicompat.ParseOptions(mergedOptions)
			if err == nil {
				options[openaicompat.Name] = parsed
			} else {
				if topK != nil {
					slog.Warn(
						"Failed to parse provider_options, falling back to top_k only",
						"provider", providerCfg.ID,
						"error", err,
					)

					fallbackMergeOptions := map[string]any{
						"extra_body": map[string]any{"top_k": *topK},
					}
					parsed, err := openaicompat.ParseOptions(fallbackMergeOptions)
					if err == nil {
						options[openaicompat.Name] = parsed
					} else {
						slog.Warn(
							"Failed to parse fallback provider options, this should never happen",
							"provider", providerCfg.ID,
							"error", err,
						)
					}
				}
			}
		}
	}

	return options
}

// injectOpenrouterSessionID adds session_id to OpenRouter ProviderOptions
// ExtraBody for sticky routing and upstream session grouping.
func injectOpenrouterSessionID(opts fantasy.ProviderOptions, sessionID string) {
	if o, ok := opts[openrouter.Name].(*openrouter.ProviderOptions); ok {
		if o.ExtraBody == nil {
			o.ExtraBody = make(map[string]any)
		}
		if _, exists := o.ExtraBody["session_id"]; !exists {
			o.ExtraBody["session_id"] = session.HashID(sessionID)
		}
	}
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
		prompt.WithWorkingDir(c.cfg.WorkingDir()),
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
	p, ok := c.prompts[name]
	if !ok {
		return nil
	}
	key := c.skillToggleKey(ctx)

	c.skillKeysMu.Lock()
	defer c.skillKeysMu.Unlock()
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

	result := NewSessionAgent(SessionAgentOptions{
		Models:                 models,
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
		Hooks:                  c.hookRunner,
		ShellEnv:               c.shellEnv,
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
		systemPrompt, err := prompt.Build(initCtx, large.Model.Provider(), large.Model.Model(), c.cfg)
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
		case tools.QuestionToolName, tools.TerminalToolName:
			return isSubAgent || !c.interactive
		case AgentToolName:
			return isSubAgent || c.interactive
		case AgentDispatchToolName, AgentSendToolName, AgentStatusToolName, AgentStopToolName:
			return isSubAgent || !c.interactive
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
func (c *coordinator) buildTools(ctx context.Context, agent config.Agent, isSubAgent bool, model Model) ([]fantasy.AgentTool, error) {
	allowed := c.effectiveToolNames(agent, isSubAgent)

	var allTools []fantasy.AgentTool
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

	jobs := tools.NewBackgroundJobs(c.shellOwner, c.sessions, c.roots)
	if c.interactive && !isSubAgent {
		jobs = jobs.WithReports(c.reportJob)
	}
	allTools = append(
		allTools,
		tools.NewBashTool(c.permissions, c.cfg.WorkingDir(), c.cfg.Config().Options.DataDirectory, c.cfg.Config().Options.Attribution, model.ModelCfg.Model, c.cfg.Config().Options.GetMaxBackgroundJobs(), c.cfg.Config().Options.GetCoreutils(), c.cfg.Config().Permissions, jobs, c.toolProgress, c.cfg.Env),
		tools.NewCrushInfoTool(c.cfg, c.mcp, c.lspManager, c.skillsMgr, c.skillTracker),
		tools.NewCrushLogsTool(logFile),
		tools.NewCronCreateTool(c.cronStore, c.permissions),
		tools.NewCronListTool(c.cronStore),
		tools.NewCronDeleteTool(c.cronStore),
		tools.NewJobOutputTool(c.cfg.Config().Options.DataDirectory, jobs, c.toolProgress),
		tools.NewJobKillTool(jobs),
		tools.NewJobListTool(jobs),
		tools.NewDownloadTool(c.permissions, c.cfg.WorkingDir(), nil),
		tools.NewEditTool(c.lspManager, c.permissions, c.history, c.filetracker, c.cfg.WorkingDir()),
		tools.NewMultiEditTool(c.lspManager, c.permissions, c.history, c.filetracker, c.cfg.WorkingDir()),
		tools.NewFetchTool(c.permissions, c.cfg.WorkingDir(), nil),
		tools.NewLsTool(c.permissions, c.cfg.WorkingDir(), c.cfg.Config().Tools.Ls),
		tools.NewSourcegraphTool(nil),
		tools.NewTodosTool(c.sessions),
		tools.NewWriteTool(c.lspManager, c.permissions, c.history, c.filetracker, c.cfg.WorkingDir()),
	)
	allTools = append(allTools, c.readTools(c.cfg.WorkingDir(), true)...)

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
		allTools = append(allTools, tools.NewTerminalTool(c.permissions, c.terminal, c.cfg.WorkingDir(), c.cfg.Config().Options.DataDirectory, c.cfg.Config().Permissions))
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

	var filteredTools []fantasy.AgentTool
	for _, tool := range allTools {
		if slices.Contains(allowed, tool.Info().Name) {
			filteredTools = append(filteredTools, tool)
		}
	}

	for _, tool := range tools.GetMCPTools(c.mcp, c.permissions, c.cfg.WorkingDir()) {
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

	// Wrap tools with hook interception for every agent, subagents
	// included, so a guard hook cannot be sidestepped by delegating.
	filteredTools = wrapToolsWithHooks(filteredTools, c.hookRunner)

	return filteredTools, nil
}

// readTools returns the glob, grep and view tools rooted at workingDir.
// withSkills lets view read the configured skills too.
func (c *coordinator) readTools(workingDir string, withSkills bool) []fantasy.AgentTool {
	tracker, skillsPaths := (*skills.Tracker)(nil), []string(nil)
	if withSkills {
		tracker, skillsPaths = c.skillTracker, c.skillsMgr.ResolvedPaths()
	}
	return []fantasy.AgentTool{
		tools.NewGlobTool(c.permissions, workingDir, c.cfg.Config().Tools.Glob),
		tools.NewGrepTool(c.permissions, workingDir, c.cfg.Config().Tools.Grep),
		tools.NewViewTool(c.lspManager, c.permissions, c.filetracker, tracker, workingDir, skillsPaths...),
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

	provider, err := c.buildProvider(providerCfg, modelCfg, isSubAgent, catwalkModel.EffectiveType(providerCfg.Type))
	if err != nil {
		return Model{}, err
	}

	modelID := modelCfg.Model
	if modelCfg.Provider == openrouter.Name && isExactoSupported(modelID) {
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
	languageModel = newThinkingReplayModel(languageModel)
	languageModel = newToolCallFinishModel(languageModel)

	// Hyper completions no longer report the hypercredit balance, so wrap
	// the Hyper models to fetch it from /v1/credits on every request.
	if modelCfg.Provider == hyper.Name {
		languageModel = newHyperCreditsModel(languageModel, c.hyperAPIKey)
	}

	return Model{
		Model:        languageModel,
		CatwalkCfg:   *catwalkModel,
		ModelCfg:     modelCfg,
		FlatRate:     providerCfg.FlatRate,
		OAuth:        providerCfg.OAuthToken != nil,
		ProviderName: providerCfg.Name,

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

func (c *coordinator) buildAnthropicProvider(baseURL, apiKey string, headers map[string]string, providerID string, isSubAgent bool, token *oauth.Token, gw *oauth.GatewaySpec) (fantasy.Provider, error) {
	var opts []anthropic.Option
	var httpClient *http.Client
	var bearer string

	switch {
	case providerID == string(catwalk.InferenceProviderCopilot):
		// Copilot's Messages endpoint authenticates with a bearer token and
		// derives billing from the X-Initiator header, which the Copilot
		// client sets.
		bearer = "Bearer " + apiKey
		httpClient = copilot.NewClient(isSubAgent, c.cfg.Config().Options.Debug)
	case token != nil:
		// A subscription login: the OAuth access token is the credential,
		// carried as a bearer header, with no API key at all. Sending
		// x-api-key too would make the API answer 401.
		bearer = "Bearer " + token.AccessToken
	case strings.HasPrefix(apiKey, "Bearer "):
		bearer = apiKey
	case providerID == string(catwalk.InferenceProviderMiniMax) || providerID == string(catwalk.InferenceProviderMiniMaxChina):
		bearer = "Bearer " + apiKey
	case apiKey != "":
		// X-Api-Key header
		opts = append(opts, anthropic.WithAPIKey(apiKey))
	}
	if bearer != "" {
		headers["Authorization"] = bearer
	}

	if len(headers) > 0 {
		opts = append(opts, anthropic.WithHeaders(headers))
	}

	if baseURL != "" {
		opts = append(opts, anthropic.WithBaseURL(baseURL))
	}

	if httpClient == nil && c.cfg.Config().Options.Debug {
		httpClient = log.NewHTTPClient()
	}
	if gw != nil {
		gatewayToken := apiKey
		if token != nil {
			gatewayToken = token.AccessToken
		}
		adapter, err := gatewayTransport(gw, gatewayToken, c.cfg.Config().Options.Debug)
		if err != nil {
			return nil, fmt.Errorf("gateway adapter for provider %s: %w", providerID, err)
		}
		httpClient = &http.Client{Transport: adapter}
	}
	// The SDK reads ANTHROPIC_API_KEY from env; strip x-api-key per client for bearer auth.
	if bearer != "" {
		if httpClient == nil {
			httpClient = &http.Client{}
		}
		httpClient.Transport = stripAPIKeyTransport{base: httpClient.Transport}
	}
	if httpClient != nil {
		opts = append(opts, anthropic.WithHTTPClient(httpClient))
	}
	return anthropic.New(opts...)
}

type stripAPIKeyTransport struct {
	base http.RoundTripper
}

func (t stripAPIKeyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Del("X-Api-Key")
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func (c *coordinator) buildOpenaiProvider(baseURL, apiKey string, headers map[string]string, token *oauth.Token, wireType catwalk.Type) (fantasy.Provider, error) {
	opts := []openai.Option{
		openai.WithAPIKey(apiKey),
		openai.WithUseResponsesAPI(),
		// Whether a model speaks the Responses API comes from catwalk's
		// model type, not from a model ID heuristic.
		openai.WithResponsesAPIFunc(func(string) bool {
			return wireType == catwalk.TypeResponses
		}),
	}
	var httpClient *http.Client
	if c.cfg.Config().Options.Debug {
		httpClient = log.NewHTTPClient()
	}
	if token != nil {
		// ChatGPT OAuth: requests go through the Codex backend, which
		// expects account headers and rejects some request fields, so
		// they pass through the Codex transport.
		if httpClient == nil {
			httpClient = &http.Client{}
		}
		httpClient.Transport = &openaioauth.Transport{
			Base:  httpClient.Transport,
			Token: token,
		}
	}
	if httpClient != nil {
		opts = append(opts, openai.WithHTTPClient(httpClient))
	}
	if len(headers) > 0 {
		opts = append(opts, openai.WithHeaders(headers))
	}
	if baseURL != "" {
		opts = append(opts, openai.WithBaseURL(baseURL))
	}
	return openai.New(opts...)
}

func (c *coordinator) buildOpenrouterProvider(_, apiKey string, headers map[string]string) (fantasy.Provider, error) {
	if headers == nil {
		headers = make(map[string]string)
	}
	if _, ok := headers["HTTP-Referer"]; !ok {
		headers["HTTP-Referer"] = "https://charm.land/crush"
	}
	if _, ok := headers["X-Title"]; !ok {
		headers["X-Title"] = "Crush"
	}
	opts := []openrouter.Option{
		openrouter.WithAPIKey(apiKey),
	}
	if c.cfg.Config().Options.Debug {
		httpClient := log.NewHTTPClient()
		opts = append(opts, openrouter.WithHTTPClient(httpClient))
	}
	if len(headers) > 0 {
		opts = append(opts, openrouter.WithHeaders(headers))
	}
	return openrouter.New(opts...)
}

func (c *coordinator) buildVercelProvider(_, apiKey string, headers map[string]string) (fantasy.Provider, error) {
	opts := []vercel.Option{
		vercel.WithAPIKey(apiKey),
	}
	if c.cfg.Config().Options.Debug {
		httpClient := log.NewHTTPClient()
		opts = append(opts, vercel.WithHTTPClient(httpClient))
	}
	if len(headers) > 0 {
		opts = append(opts, vercel.WithHeaders(headers))
	}
	return vercel.New(opts...)
}

func (c *coordinator) buildOpenaiCompatProvider(baseURL, apiKey string, headers map[string]string, extraBody map[string]any, providerID string, isSubAgent bool, wireType catwalk.Type) (fantasy.Provider, error) {
	opts := []openaicompat.Option{
		openaicompat.WithBaseURL(baseURL),
		openaicompat.WithAPIKey(apiKey),
	}

	// Set HTTP client based on provider and debug mode.
	var httpClient *http.Client
	// Gateway providers route per model between chat completions and the
	// responses API based on the model's catwalk type.
	responsesFunc := func(string) bool { return wireType == catwalk.TypeResponses }
	switch providerID {
	case string(catwalk.InferenceProviderCopilot):
		opts = append(
			opts,
			openaicompat.WithUseResponsesAPI(),
			openaicompat.WithResponsesAPIFunc(responsesFunc),
		)
		httpClient = copilot.NewClient(isSubAgent, c.cfg.Config().Options.Debug)

	case string(catwalk.InferenceProviderOpenCodeGo), string(catwalk.InferenceProviderOpenCodeZen):
		opts = append(
			opts,
			openaicompat.WithUseResponsesAPI(),
			openaicompat.WithResponsesAPIFunc(responsesFunc),
		)

	case hyper.Name:
		// Hyper may route requests through a Prism model; capture the
		// router headers so the UI can show which model answered.
		opts = append(
			opts,
			openaicompat.WithLanguageModelOptions(
				openai.WithLanguageModelHeaderFunc(hyper.HeaderFunc),
			),
			// Hyper supports both Brotli and GZip for compressed requests.
			openaicompat.WithRequestCompression(
				openaicompat.EncodingBrotli,
				openaicompat.EncodingGzip,
			),
		)
	}
	if httpClient == nil && c.cfg.Config().Options.Debug {
		httpClient = log.NewHTTPClient()
	}
	if httpClient != nil {
		opts = append(opts, openaicompat.WithHTTPClient(httpClient))
	}

	if len(headers) > 0 {
		opts = append(opts, openaicompat.WithHeaders(headers))
	}

	for extraKey, extraValue := range extraBody {
		opts = append(opts, openaicompat.WithSDKOptions(openaisdk.WithJSONSet(extraKey, extraValue)))
	}

	return openaicompat.New(opts...)
}

func (c *coordinator) buildAzureProvider(baseURL, apiKey string, headers map[string]string, options map[string]string) (fantasy.Provider, error) {
	opts := []azure.Option{
		azure.WithBaseURL(baseURL),
		azure.WithAPIKey(apiKey),
		azure.WithUseResponsesAPI(),
	}
	if c.cfg.Config().Options.Debug {
		httpClient := log.NewHTTPClient()
		opts = append(opts, azure.WithHTTPClient(httpClient))
	}
	if options == nil {
		options = make(map[string]string)
	}
	if apiVersion, ok := options["apiVersion"]; ok {
		opts = append(opts, azure.WithAPIVersion(apiVersion))
	}
	if len(headers) > 0 {
		opts = append(opts, azure.WithHeaders(headers))
	}

	return azure.New(opts...)
}

func (c *coordinator) buildBedrockProvider(apiKey string, headers map[string]string, providerID string) (fantasy.Provider, error) {
	var opts []bedrock.Option
	if c.cfg.Config().Options.Debug {
		httpClient := log.NewHTTPClient()
		opts = append(opts, bedrock.WithHTTPClient(httpClient))
	}
	if len(headers) > 0 {
		opts = append(opts, bedrock.WithHeaders(headers))
	}

	// Without a key, which configureProviders fills from
	// AWS_BEARER_TOKEN_BEDROCK, the SDK authenticates.
	if apiKey != "" {
		opts = append(opts, bedrock.WithAPIKey(apiKey))
	}

	switch providerID {
	case string(catwalk.InferenceProviderBedrockEurope):
		opts = append(opts, bedrock.WithRegion("eu-west-1"))
	default:
		opts = append(opts, bedrock.WithRegion("us-east-1"))
	}

	return bedrock.New(opts...)
}

func (c *coordinator) buildGoogleProvider(baseURL, apiKey string, headers map[string]string, providerCfg config.ProviderConfig) (fantasy.Provider, error) {
	opts := []google.Option{
		google.WithBaseURL(baseURL),
		google.WithGeminiAPIKey(apiKey),
	}
	var httpClient *http.Client
	if c.cfg.Config().Options.Debug {
		httpClient = log.NewHTTPClient()
	}
	if providerCfg.Gateway != nil {
		token := apiKey
		if providerCfg.OAuthToken != nil {
			token = providerCfg.OAuthToken.AccessToken
		}
		adapter, err := gatewayTransport(providerCfg.Gateway, token, c.cfg.Config().Options.Debug)
		if err != nil {
			return nil, fmt.Errorf("gateway adapter for provider %s: %w", providerCfg.ID, err)
		}
		httpClient = &http.Client{Transport: adapter}
	}
	if httpClient != nil {
		opts = append(opts, google.WithHTTPClient(httpClient))
	}
	if len(headers) > 0 {
		opts = append(opts, google.WithHeaders(headers))
	}
	return google.New(opts...)
}

func (c *coordinator) buildGoogleVertexProvider(headers map[string]string, options map[string]string) (fantasy.Provider, error) {
	opts := []google.Option{}
	if c.cfg.Config().Options.Debug {
		httpClient := log.NewHTTPClient()
		opts = append(opts, google.WithHTTPClient(httpClient))
	}
	if len(headers) > 0 {
		opts = append(opts, google.WithHeaders(headers))
	}

	project := options["project"]
	location := options["location"]

	opts = append(opts, google.WithVertex(project, location))

	return google.New(opts...)
}

// gatewayTransport puts the adapter under the SDK client so it sees the
// requests the SDK built, on an HTTP/1.1 base when the gateway pins it.
func gatewayTransport(gw *oauth.GatewaySpec, token string, debug bool) (*gateway.Adapter, error) {
	base := http.DefaultTransport
	if gw.HTTP1 {
		base = httpx.HTTP1Transport()
	}
	if debug {
		base = &log.HTTPRoundTripLogger{Transport: base}
	}
	return gateway.New(gw, token, base)
}

func (c *coordinator) isAnthropicThinking(model config.SelectedModel) bool {
	if model.Think {
		return true
	}
	opts, err := anthropic.ParseOptions(model.ProviderOptions)
	return err == nil && opts.Thinking != nil
}

func (c *coordinator) buildProvider(providerCfg config.ProviderConfig, model config.SelectedModel, isSubAgent bool, wireType catwalk.Type) (fantasy.Provider, error) {
	wireType = config.NormalizeProviderType(wireType)
	headers := maps.Clone(providerCfg.ExtraHeaders)
	if headers == nil {
		headers = make(map[string]string)
	}

	// handle special headers for anthropic
	if wireType == catwalk.TypeMessages && c.isAnthropicThinking(model) {
		if v, ok := headers["anthropic-beta"]; ok {
			headers["anthropic-beta"] = v + ",interleaved-thinking-2025-05-14"
		} else {
			headers["anthropic-beta"] = "interleaved-thinking-2025-05-14"
		}
	}

	apiKey, _ := c.cfg.Resolve(providerCfg.APIKey)
	baseURL, _ := c.cfg.Resolve(providerCfg.BaseURL)

	switch providerCfg.ID {
	case string(catwalk.InferenceProviderBedrock), string(catwalk.InferenceProviderBedrockEurope):
		return c.buildBedrockProvider(apiKey, headers, providerCfg.ID)
	case string(catwalk.InferenceProviderAzure):
		return c.buildAzureProvider(baseURL, apiKey, headers, providerCfg.ExtraParams)
	case string(catwalk.InferenceProviderVertexAI):
		return c.buildGoogleVertexProvider(headers, providerCfg.ExtraParams)
	case string(catwalk.InferenceProviderGemini):
		return c.buildGoogleProvider(baseURL, apiKey, headers, providerCfg)
	case string(catwalk.InferenceProviderOpenRouter):
		return c.buildOpenrouterProvider(baseURL, apiKey, headers)
	case string(catwalk.InferenceProviderVercel):
		return c.buildVercelProvider(baseURL, apiKey, headers)
	case string(catwalk.InferenceProviderCopilot),
		string(catwalk.InferenceProviderOpenCodeGo), string(catwalk.InferenceProviderOpenCodeZen):
		// Messages models on the OpenCode gateways are served by the
		// Anthropic Messages API at the endpoint root, without the /v1
		// prefix the chat completions and responses endpoints use.
		if wireType == catwalk.TypeMessages {
			baseURL = strings.TrimSuffix(baseURL, "/v1")
			return c.buildAnthropicProvider(baseURL, apiKey, headers, providerCfg.ID, isSubAgent, nil, providerCfg.Gateway)
		}
		return c.buildOpenaiCompatProvider(baseURL, apiKey, headers, providerCfg.ExtraBody, providerCfg.ID, isSubAgent, wireType)
	case string(catwalk.InferenceProviderOpenAI):
		// A ChatGPT login is the provider's single credential: every
		// request goes through the Codex backend with the OAuth token.
		token := providerCfg.OAuthToken
		if token != nil {
			baseURL = openaioauth.CodexBaseURL
			apiKey = token.AccessToken
			headers["originator"] = "crush"
			if token.AccountID != "" {
				headers["chatgpt-account-id"] = token.AccountID
			}
		}
		return c.buildOpenaiProvider(baseURL, apiKey, headers, token, wireType)
	}

	switch wireType {
	case catwalk.TypeMessages:
		// A provider that declares its own OAuth flow authenticates with the
		// login's bearer token rather than an API key; Claude Pro and Max
		// subscriptions work this way.
		var token *oauth.Token
		if providerCfg.UsesOAuth() {
			token = providerCfg.OAuthToken
		}
		return c.buildAnthropicProvider(baseURL, apiKey, headers, providerCfg.ID, isSubAgent, token, providerCfg.Gateway)
	case catwalk.TypeResponses:
		return c.buildOpenaiProvider(baseURL, apiKey, headers, providerCfg.OAuthToken, wireType)
	case catwalk.TypeCompletions, catwalk.Type(hyper.Name):
		// Hyper's provider advertises its own type rather than a wire
		// type; it speaks chat completions.
		switch providerCfg.ID {
		case hyper.Name:
			baseURL = hyper.BaseURL() + "/v1"
			headers["x-crush-id"] = event.GetID()
		case string(catwalk.InferenceProviderZAI):
			if providerCfg.ExtraBody == nil {
				providerCfg.ExtraBody = map[string]any{}
			}
			providerCfg.ExtraBody["tool_stream"] = true
		}
		return c.buildOpenaiCompatProvider(baseURL, apiKey, headers, providerCfg.ExtraBody, providerCfg.ID, isSubAgent, wireType)
	default:
		// Known custom providers (litellm, llamacpp, lmstudio, ollama,
		// omlx) are openai-compat under the hood.
		if discover.IsKnownCustomProvider(string(providerCfg.Type)) {
			return c.buildOpenaiCompatProvider(baseURL, apiKey, headers, providerCfg.ExtraBody, providerCfg.ID, isSubAgent, wireType)
		}
		return nil, fmt.Errorf("provider type not supported: %q", providerCfg.Type)
	}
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

// CancelAll stops everything, detached subagents included. It is the
// shutdown path, so the subagents are stopped without reporting: nobody is
// left to read a report, and the next run on each parent session reports
// them as interrupted instead.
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

// ListCronTasks returns the scheduled tasks belonging to sessionID.
// The TUI calls it when a session loads, which also marks the session as
// served in this process, making it eligible to fire its durable tasks.
func (c *coordinator) ListCronTasks(sessionID string) []scheduler.Task {
	c.markSessionServed(sessionID)
	if c.cronStore == nil {
		return nil
	}
	return c.cronStore.List(sessionID)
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
		return fmt.Errorf("%w: %s", errMainAgentNotFound, name)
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

func (c *coordinator) QueuedPromptsList(sessionID string) []string {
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
	injectOpenrouterSessionID(opts, sessionID)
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
	injectOpenrouterSessionID(opts, sessionID)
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
	// The callback is built just before the request goes out, so the live
	// token now is the one a 401 will have refused. Remembering it lets a
	// burst of refusals renew once instead of once each.
	var rejected *oauth.Token
	if live, ok := c.cfg.Config().Providers.Get(providerCfg.ID); ok {
		rejected = live.OAuthToken
	}
	return func(ctx context.Context, _ *fantasy.ProviderError) error {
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
		MaxSteps:         subAgentMaxSteps,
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

// subAgentMaxSteps bounds how many model steps a subagent turn may take, so
// a subagent that ignores its prompt and keeps calling tools still ends and
// reports back.
const subAgentMaxSteps = 100

const (
	subAgentNoOutput   = "Subagent completed but produced no text output."
	subAgentUnfinished = "Subagent stopped early: it hit its step limit or kept repeating the same tool calls, so it never finished the task. It cannot be continued; dispatch a new subagent with a narrower task."
	subAgentHalted     = "Subagent stopped early: a tool call was denied or a hook halted its turn, so it never finished the task. Do not retry the denied action without asking the user."
	subAgentRefused    = "Subagent stopped early: the provider's safety classifier refused its response, so it never finished the task. The same task on the same model will likely be refused again; rephrase it or dispatch a new subagent on a different model."
	subAgentTruncated  = "Subagent stopped early: it ran out of output tokens mid-response, so it never finished the task. Ask it to continue in smaller steps."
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
	case fantasy.FinishReasonToolCalls:
		for _, tr := range last.Content.ToolResults() {
			if tr.StopTurn {
				return fantasy.NewTextErrorResponse(withLastWords(subAgentHalted, last))
			}
		}
		return fantasy.NewTextErrorResponse(withLastWords(subAgentUnfinished, last))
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

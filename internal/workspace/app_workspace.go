package workspace

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent"
	"github.com/charmbracelet/crush/internal/agent/hyper"
	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/gitutil"
	"github.com/charmbracelet/crush/internal/goal"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/redact"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/usage"
)

// AppWorkspace implements the Workspace interface by delegating
// directly to an in-process [app.App] instance. This is the default
// mode when the client/server architecture is not enabled.
type AppWorkspace struct {
	app   *app.App
	store *config.ConfigStore
}

// NewAppWorkspace creates a new AppWorkspace wrapping the given app
// and config store.
func NewAppWorkspace(a *app.App, store *config.ConfigStore) *AppWorkspace {
	return &AppWorkspace{
		app:   a,
		store: store,
	}
}

// -- Sessions --

func (w *AppWorkspace) CreateSession(ctx context.Context, title string) (session.Session, error) {
	return w.app.CreateSession(ctx, title)
}

func (w *AppWorkspace) GetSession(ctx context.Context, sessionID string) (session.Session, error) {
	return w.app.Sessions.Get(ctx, sessionID)
}

func (w *AppWorkspace) ListSessions(ctx context.Context) ([]session.Session, error) {
	return w.app.Sessions.List(ctx)
}

func (w *AppWorkspace) RenameSession(ctx context.Context, sessionID, title string) (session.Session, error) {
	return w.app.Sessions.Rename(ctx, sessionID, title)
}

func (w *AppWorkspace) DeleteSession(ctx context.Context, sessionID string) error {
	return w.app.DeleteSession(ctx, sessionID)
}

func (w *AppWorkspace) CreateAgentToolSessionID(messageID, toolCallID string) string {
	return w.app.Sessions.CreateAgentToolSessionID(messageID, toolCallID)
}

func (w *AppWorkspace) ParseAgentToolSessionID(sessionID string) (string, string, bool) {
	return w.app.Sessions.ParseAgentToolSessionID(sessionID)
}

// SetCurrentSession reports the active session to herdr so the pane
// can persist a resumable reference. Multi-client presence tracking
// is irrelevant in single-client local mode, but herdr still needs
// to know which session is live to support agent resume.
func (w *AppWorkspace) SetCurrentSession(ctx context.Context, sessionID string) error {
	w.app.ReportCurrentSession(sessionID)
	return nil
}

// RoutesChannelEvents reports false: in-process mode has no server to
// route channel events, so the frontend injects them itself.
func (w *AppWorkspace) RoutesChannelEvents() bool { return false }

// -- Messages --

func (w *AppWorkspace) ListMessages(ctx context.Context, sessionID string) ([]message.Message, error) {
	if coord := w.app.Agent(); coord != nil {
		return coord.ListSettledMessages(ctx, sessionID)
	}
	if err := w.app.Messages.FlushAll(ctx); err != nil {
		return nil, err
	}
	return w.app.Messages.List(ctx, sessionID)
}

func (w *AppWorkspace) ListUserMessages(ctx context.Context, sessionID string) ([]message.Message, error) {
	return w.app.Messages.ListUserMessages(ctx, sessionID)
}

func (w *AppWorkspace) ListAllUserMessages(ctx context.Context) ([]message.Message, error) {
	return w.app.Messages.ListAllUserMessages(ctx)
}

// -- Agent --

func (w *AppWorkspace) AgentRun(ctx context.Context, sessionID, prompt string, attachments ...message.Attachment) error {
	if w.app.Agent() == nil {
		return errors.New("agent coordinator not initialized")
	}
	_, err := w.app.Agent().Run(ctx, sessionID, prompt, attachments...)
	return err
}

func (w *AppWorkspace) AgentRunChannel(ctx context.Context, channel, sessionID, prompt string, attachments ...message.Attachment) error {
	if w.app.Agent() == nil {
		return errors.New("agent coordinator not initialized")
	}
	_, err := w.app.Agent().Run(agent.WithChannel(ctx, channel), sessionID, prompt, attachments...)
	return err
}

func (w *AppWorkspace) AgentRunShellCommand(ctx context.Context, sessionID, command string, termWidth int, onProgress func(output string, replace bool), isFirstMessage bool) (proto.ShellCommandResponse, error) {
	var persist shell.PersistFunc
	if sessionID != "" {
		persist = func(cmd, output string, exitCode int) error {
			opts := w.store.Config().Options
			ctx := redact.WithEnabled(ctx, opts.SecretsRedacted())
			return shell.PersistOutput(ctx, w.app.Messages, sessionID, cmd, output, exitCode, opts.DataDirectory)
		}
	}

	ctx = shell.WithEnv(ctx, w.app.ShellEnv()...)
	opts := shell.RunOptions{
		Command:   command,
		Cwd:       w.store.WorkingDir(),
		Env:       w.store.Env(),
		TermWidth: termWidth,
		Coreutils: w.store.Config().Options.GetCoreutils(),
	}

	var result shell.CaptureResult
	var err error

	if onProgress != nil {
		result, err = shell.RunAndCaptureStream(ctx, opts, func(chunk string) { onProgress(chunk, false) })
	} else {
		result, err = shell.RunAndPersist(ctx, opts, persist)
	}

	if err != nil && onProgress == nil {
		return proto.ShellCommandResponse{}, err
	}

	// Persist if we used the streaming path (persist wasn't called by RunAndPersist).
	if onProgress != nil && persist != nil {
		if persistErr := persist(command, result.Output, result.ExitCode); persistErr != nil {
			slog.Error("Failed to persist shell command output", "error", persistErr, "command", command)
		}
	}

	// Generate a title from the shell command if it was the first message.
	if isFirstMessage && w.app.Agent() != nil {
		titleCtx := context.WithoutCancel(ctx)
		w.app.Agent().GenerateTitle(titleCtx, sessionID, "$ "+command)
	}

	return proto.ShellCommandResponse{
		Output:   result.Output,
		ExitCode: result.ExitCode,
	}, nil
}

func (w *AppWorkspace) AgentCancel(sessionID string) {
	if w.app.Agent() != nil {
		w.app.Agent().Cancel(sessionID)
	}
}

func (w *AppWorkspace) AgentIsBusy() bool {
	if w.app.Agent() == nil {
		return false
	}
	return w.app.Agent().IsBusy()
}

func (w *AppWorkspace) AgentIsSessionBusy(sessionID string) bool {
	if w.app.Agent() == nil {
		return false
	}
	return w.app.Agent().IsSessionBusy(sessionID)
}

func (w *AppWorkspace) AgentModel() AgentModel {
	if w.app.Agent() == nil {
		return AgentModel{}
	}
	m := w.app.Agent().Model()
	return AgentModel{
		Agent:      w.app.Agent().MainAgent(),
		CatwalkCfg: m.CatwalkCfg,
		ModelCfg:   m.ModelCfg,
	}
}

func (w *AppWorkspace) AgentIsReady() bool {
	return w.app.Agent() != nil
}

func (w *AppWorkspace) AgentReadyErr() error {
	if w.app.Agent() == nil {
		return ErrAgentNotInitialized
	}
	return nil
}

func (w *AppWorkspace) AgentQueuedPrompts(sessionID string) int {
	if w.app.Agent() == nil {
		return 0
	}
	return w.app.Agent().QueuedPrompts(sessionID)
}

func (w *AppWorkspace) AgentRunningBackgroundJobs(sessionID string) int {
	return w.app.RunningBackgroundJobs(context.Background(), sessionID)
}

func (w *AppWorkspace) AgentQueuedPromptsList(sessionID string) []string {
	if w.app.Agent() == nil {
		return nil
	}
	return w.app.Agent().QueuedPromptsList(sessionID)
}

func (w *AppWorkspace) AgentClearQueue(sessionID string) {
	if w.app.Agent() != nil {
		w.app.Agent().ClearQueue(sessionID)
	}
}

func (w *AppWorkspace) AgentSetMain(agentID string) error {
	if w.app.Agent() == nil {
		return errors.New("agent coordinator not initialized")
	}
	return w.app.Agent().SetMainAgent(agentID)
}

func (w *AppWorkspace) AgentSummarizePreview(ctx context.Context, sessionID, instructions string) (compaction.Preview, error) {
	if w.app.Agent() == nil {
		return compaction.Preview{}, errors.New("agent coordinator not initialized")
	}
	return w.app.Agent().SummarizePreview(ctx, sessionID, instructions)
}

func (w *AppWorkspace) AgentConfirmSummarize(ctx context.Context, sessionID string, preview compaction.Preview) error {
	if w.app.Agent() == nil {
		return errors.New("agent coordinator not initialized")
	}
	return w.app.Agent().ConfirmSummarize(ctx, sessionID, preview)
}

func (w *AppWorkspace) AgentDiscardSummarize(ctx context.Context, sessionID, checkpointID string) error {
	if w.app.Agent() == nil {
		return errors.New("agent coordinator not initialized")
	}
	return w.app.Agent().DiscardSummarize(ctx, sessionID, checkpointID)
}

func (w *AppWorkspace) AgentRestoreSummarize(ctx context.Context, sessionID string) error {
	if w.app.Agent() == nil {
		return errors.New("agent coordinator not initialized")
	}
	return w.app.Agent().RestoreSummarize(ctx, sessionID)
}

func (w *AppWorkspace) AgentSummarize(ctx context.Context, sessionID, instructions string) error {
	if w.app.Agent() == nil {
		return errors.New("agent coordinator not initialized")
	}
	return w.app.Agent().Summarize(ctx, sessionID, instructions)
}

func (w *AppWorkspace) UpdateAgentModel(ctx context.Context) error {
	return w.app.UpdateAgentModel(ctx)
}

func (w *AppWorkspace) SetSessionModel(ctx context.Context, sessionID string, model config.SelectedModel) error {
	coord := w.app.Agent()
	if coord == nil {
		return errors.New("agent coordinator not initialized")
	}
	return coord.SetSessionModel(ctx, sessionID, model)
}

func (w *AppWorkspace) AgentSessionStatus(sessionID string) (busy bool, model AgentModel) {
	coord := w.app.Agent()
	if coord == nil {
		return false, AgentModel{}
	}
	m, _ := coord.SessionModel(context.Background(), sessionID)
	return coord.IsSessionBusy(sessionID), AgentModel{CatwalkCfg: m.CatwalkCfg, ModelCfg: m.ModelCfg}
}

func (w *AppWorkspace) InitCoderAgent(ctx context.Context) error {
	return w.app.InitCoderAgent(ctx)
}

func (w *AppWorkspace) InitCoderAgentNonInteractive(ctx context.Context) error {
	return w.app.InitCoderAgentNonInteractive(ctx)
}

func (w *AppWorkspace) GetDefaultSmallModel(providerID string) config.SelectedModel {
	return w.app.GetDefaultSmallModel(providerID)
}

// -- Goals --

func (w *AppWorkspace) GoalGet(ctx context.Context, sessionID string) (*goal.Goal, error) {
	return w.app.GoalService.Get(ctx, sessionID)
}

func (w *AppWorkspace) GoalSet(ctx context.Context, sessionID, objective string) (*goal.Goal, error) {
	g, err := w.app.GoalService.Create(ctx, sessionID, objective)
	if err != nil {
		return nil, err
	}
	go func() {
		if err := w.app.GoalRuntime.MaybeContinue(context.Background(), sessionID); err != nil {
			slog.Error("Goal continuation failed after set", "session_id", sessionID, "error", err)
		}
	}()
	return g, nil
}

func (w *AppWorkspace) GoalPause(ctx context.Context, sessionID string) (*goal.Goal, error) {
	g, err := w.app.GoalService.Get(ctx, sessionID)
	if err != nil || g == nil {
		return nil, err
	}
	return w.app.GoalService.UpdateStatus(ctx, sessionID, g.GoalID, goal.GoalPaused)
}

func (w *AppWorkspace) GoalResume(ctx context.Context, sessionID string) (*goal.Goal, error) {
	g, err := w.app.GoalService.Get(ctx, sessionID)
	if err != nil || g == nil {
		return nil, err
	}
	updated, err := w.app.GoalService.UpdateStatus(ctx, sessionID, g.GoalID, goal.GoalActive)
	if err != nil {
		return nil, err
	}
	go func() {
		if err := w.app.GoalRuntime.MaybeContinue(context.Background(), sessionID); err != nil {
			slog.Error("Goal continuation failed after resume", "session_id", sessionID, "error", err)
		}
	}()
	return updated, nil
}

func (w *AppWorkspace) GoalStart(ctx context.Context, sessionID string) error {
	go func() {
		if err := w.app.GoalRuntime.MaybeContinue(context.Background(), sessionID); err != nil {
			slog.Error("Goal continuation failed on start", "session_id", sessionID, "error", err)
		}
	}()
	return nil
}

func (w *AppWorkspace) GoalClear(ctx context.Context, sessionID string) (*goal.Goal, error) {
	return w.app.GoalService.Clear(ctx, sessionID)
}

// -- Permissions --

func (w *AppWorkspace) PermissionGrant(perm permission.PermissionRequest) bool {
	return w.app.Permissions.Grant(perm)
}

func (w *AppWorkspace) PermissionGrantPersistent(perm permission.PermissionRequest) bool {
	return w.app.Permissions.GrantPersistent(perm)
}

func (w *AppWorkspace) PermissionDeny(perm permission.PermissionRequest) bool {
	return w.app.Permissions.Deny(perm)
}

func (w *AppWorkspace) PermissionMode() permission.PermissionMode {
	return w.app.Permissions.PermissionMode()
}

func (w *AppWorkspace) PermissionSetMode(mode permission.PermissionMode) {
	w.app.Permissions.SetPermissionMode(mode)
}

// -- Host context --

func (w *AppWorkspace) HostContext(_ context.Context) (proto.HostContext, error) {
	coord := w.app.Agent()
	if coord == nil {
		return proto.HostContext{}, nil
	}
	return coord.HostContext(), nil
}

// -- Questions --

func (w *AppWorkspace) QuestionAnswer(batchID string, responses []question.Answer) bool {
	return w.app.Questions.Answer(batchID, responses)
}

func (w *AppWorkspace) QuestionCancel(batchID string) bool {
	return w.app.Questions.Cancel(batchID)
}

// -- Pinentry --

func (w *AppWorkspace) PinentryRespond(id, secret string) bool {
	return w.app.PinentryPrompts.Respond(id, secret)
}

func (w *AppWorkspace) PinentryCancel(id string) bool {
	return w.app.PinentryPrompts.Cancel(id)
}

// -- SSH prompts --

func (w *AppWorkspace) SSHRespond(id, secret string) bool {
	return w.app.SSHPrompts.Respond(id, secret)
}

func (w *AppWorkspace) SSHCancel(id string) bool {
	return w.app.SSHPrompts.Cancel(id)
}

// -- Terminal --

func (w *AppWorkspace) PersistShellCommand(ctx context.Context, sessionID, command, output string, exitCode int) error {
	opts := w.store.Config().Options
	ctx = redact.WithEnabled(ctx, opts.SecretsRedacted())
	return shell.PersistOutput(ctx, w.app.Messages, sessionID, command, output, exitCode, opts.DataDirectory)
}

// -- FileTracker --

func (w *AppWorkspace) FileTrackerRecordRead(ctx context.Context, sessionID, path string) {
	w.app.FileTracker.RecordRead(ctx, sessionID, path)
}

func (w *AppWorkspace) FileTrackerLastReadTime(ctx context.Context, sessionID, path string) time.Time {
	return w.app.FileTracker.LastReadTime(ctx, sessionID, path)
}

func (w *AppWorkspace) FileTrackerListReadFiles(ctx context.Context, sessionID string) ([]string, error) {
	return w.app.FileTracker.ListReadFiles(ctx, sessionID)
}

// -- History --

func (w *AppWorkspace) ListSessionHistory(ctx context.Context, sessionID string) ([]history.File, error) {
	return w.app.History.ListBySession(ctx, sessionID)
}

// -- LSP --

func (w *AppWorkspace) LSPStart(ctx context.Context, path string) {
	w.app.LSPManager.Start(ctx, path)
}

func (w *AppWorkspace) LSPStopAll(ctx context.Context) {
	w.app.LSPManager.StopAll(ctx)
}

func (w *AppWorkspace) LSPGetStates() map[string]LSPClientInfo {
	states := w.app.LSPManager.States()
	result := make(map[string]LSPClientInfo, len(states))
	for k, v := range states {
		result[k] = LSPClientInfo{
			Name:        v.Name,
			State:       v.State,
			Error:       v.Error,
			ConnectedAt: v.ConnectedAt,
		}
	}
	return result
}

func (w *AppWorkspace) LSPGetDiagnosticCounts(name string) lsp.DiagnosticCounts {
	// Only running servers count: a stopped client stays in the states with
	// its last diagnostics. The server does the same for client mode.
	client, _ := w.app.LSPManager.Clients().Get(name)
	return client.GetDiagnosticCounts()
}

// -- Config (read-only) --

func (w *AppWorkspace) Config() *config.Config {
	return w.store.Config()
}

func (w *AppWorkspace) ShouldOnboard() bool {
	return w.store.ShouldOnboard()
}

func (w *AppWorkspace) WorkingDir() string {
	return w.store.WorkingDir()
}

func (w *AppWorkspace) HasLocalFiles() bool { return true }

func (w *AppWorkspace) ListFiles(context.Context) ([]string, error) {
	return listLocalFiles(w)
}

// listLocalFiles lists the files of a workspace that has them on this
// machine.
func listLocalFiles(w Workspace) ([]string, error) {
	depth, limit := w.Config().Options.TUI.Completions.Limits()
	return fsext.ListFiles(w.WorkingDir(), depth, limit)
}

func (w *AppWorkspace) GitBranch(context.Context) (string, error) {
	return gitutil.CurrentBranch(w.store.WorkingDir()), nil
}

func (w *AppWorkspace) Resolver() config.VariableResolver {
	return w.store.Resolver()
}

// -- Config mutations --

func (w *AppWorkspace) UpdatePreferredModel(scope config.Scope, modelType config.SelectedModelType, model config.SelectedModel) error {
	return w.store.UpdatePreferredModel(scope, modelType, model)
}

func (w *AppWorkspace) SetCompactMode(scope config.Scope, enabled bool) error {
	return w.store.SetCompactMode(scope, enabled)
}

func (w *AppWorkspace) SetProviderAPIKey(scope config.Scope, providerID string, apiKey any) error {
	if err := w.store.SetProviderAPIKey(scope, providerID, apiKey); err != nil {
		return err
	}
	w.store.SignalAuthComplete(providerID)
	return nil
}

func (w *AppWorkspace) SetConfigField(scope config.Scope, key string, value any) error {
	return w.store.SetConfigField(scope, key, value)
}

func (w *AppWorkspace) SetConfigFields(scope config.Scope, fields map[string]any) error {
	return w.store.SetConfigFields(scope, fields)
}

func (w *AppWorkspace) RemoveConfigField(scope config.Scope, key string) error {
	return w.store.RemoveConfigField(scope, key)
}

func (w *AppWorkspace) ImportCopilot() bool {
	_, ok := w.store.ImportCopilot()
	return ok
}

func (w *AppWorkspace) RefreshOAuthToken(ctx context.Context, scope config.Scope, providerID string) error {
	return w.store.RefreshOAuthToken(ctx, scope, providerID)
}

func (w *AppWorkspace) ProviderUsage(ctx context.Context, providerID string) ([]usage.Meter, error) {
	meters, _, err := w.store.ProviderUsage(ctx, providerID)
	return meters, err
}

func (w *AppWorkspace) HyperCredits(ctx context.Context) (*int, bool, error) {
	credits, ok, _, err := w.store.HyperCredits(ctx)
	return credits, ok, err
}

func (w *AppWorkspace) HyperBalance() *int {
	return hyper.Balance()
}

func (w *AppWorkspace) KnownProviders() ([]catwalk.Provider, error) {
	return config.Providers(w.store.Config())
}

// -- Project lifecycle --

func (w *AppWorkspace) ProjectNeedsInitialization() (bool, error) {
	return config.ProjectNeedsInitialization(w.store)
}

func (w *AppWorkspace) MarkProjectInitialized() error {
	return config.MarkProjectInitialized(w.store)
}

func (w *AppWorkspace) InitializePrompt() (string, error) {
	return agent.InitializePrompt(w.store)
}

func (w *AppWorkspace) ListCustomCommands(context.Context) ([]commands.CustomCommand, error) {
	return commands.LoadCustomCommands(w.store.Config())
}

func (w *AppWorkspace) ListSkills(_ context.Context) ([]skills.CatalogEntry, error) {
	mgr := w.app.Skills
	return skills.Catalog(mgr.ActiveSkills(), mgr.ResolvedPaths(), mgr.WorkingDir()), nil
}

func (w *AppWorkspace) ReadSkill(_ context.Context, skillID string) ([]byte, skills.SkillReadResult, error) {
	mgr := w.app.Skills
	return skills.ReadContent(mgr.ActiveSkills(), mgr.ResolvedPaths(), mgr.WorkingDir(), skillID)
}

// -- MCP operations --

func (w *AppWorkspace) MCPGetStates() map[string]mcptools.ClientInfo {
	return w.app.MCPManager.GetStates()
}

func (w *AppWorkspace) MCPResources() map[string][]*mcptools.Resource {
	return maps.Collect(w.app.MCPManager.Resources())
}

func (w *AppWorkspace) MCPRefreshPrompts(ctx context.Context, name string) error {
	return w.app.MCPManager.RefreshPrompts(ctx, name)
}

func (w *AppWorkspace) MCPRefreshResources(ctx context.Context, name string) error {
	return w.app.MCPManager.RefreshResources(ctx, name)
}

func (w *AppWorkspace) RefreshMCPTools(ctx context.Context, name string) error {
	return w.app.MCPManager.RefreshTools(ctx, name)
}

func (w *AppWorkspace) ReadMCPResource(ctx context.Context, name, uri string) ([]MCPResourceContents, error) {
	contents, err := w.app.MCPManager.ReadResource(ctx, name, uri)
	if err != nil {
		return nil, err
	}
	result := make([]MCPResourceContents, len(contents))
	for i, c := range contents {
		result[i] = MCPResourceContents{
			URI:      c.URI,
			MIMEType: c.MIMEType,
			Text:     c.Text,
			Blob:     c.Blob,
		}
	}
	return result, nil
}

func (w *AppWorkspace) ListMCPPrompts(context.Context) ([]commands.MCPPrompt, error) {
	return commands.LoadMCPPrompts(w.app.MCPManager)
}

func (w *AppWorkspace) GetMCPPrompt(clientID, promptID string, args map[string]string) (string, error) {
	return commands.GetMCPPrompt(w.app.MCPManager, clientID, promptID, args)
}

func (w *AppWorkspace) EnableDockerMCP(ctx context.Context) error {
	mcpConfig, err := w.store.PrepareDockerMCPConfig()
	if err != nil {
		return err
	}

	if err := w.app.MCPManager.InitializeSingle(ctx, config.DockerMCPName); err != nil {
		disableErr := w.app.MCPManager.DisableSingle(config.DockerMCPName)
		w.store.RemoveDockerMCPInMemory()
		return fmt.Errorf("failed to start docker MCP: %w", errors.Join(err, disableErr))
	}

	if err := w.store.PersistDockerMCPConfig(mcpConfig); err != nil {
		disableErr := w.app.MCPManager.DisableSingle(config.DockerMCPName)
		w.store.RemoveDockerMCPInMemory()
		return fmt.Errorf("docker MCP started but failed to persist configuration: %w", errors.Join(err, disableErr))
	}

	return nil
}

func (w *AppWorkspace) DisableDockerMCP() error {
	if err := w.app.MCPManager.DisableSingle(config.DockerMCPName); err != nil {
		return fmt.Errorf("failed to disable docker MCP: %w", err)
	}
	return w.store.DisableDockerMCP()
}

// MCPServersDisabled returns the MCP servers disabled for this
// repository. The override set is shared by every session, including
// subagent sessions.
func (w *AppWorkspace) MCPServersDisabled(ctx context.Context) ([]string, error) {
	return w.app.Sessions.MCPDisabledServers(ctx)
}

// MCPServersEnabled returns the MCP servers with a repository-scoped
// enabled override: config-disabled servers the user enabled here. Startup
// force-starts them so the toggle survives restarts.
func (w *AppWorkspace) MCPServersEnabled(ctx context.Context) ([]string, error) {
	return w.app.Sessions.MCPServersEnabled(ctx)
}

// MCPSetServerDisabled adds or removes a repository-scoped MCP override
// and applies it to the running client. Config files are never touched.
func (w *AppWorkspace) MCPSetServerDisabled(ctx context.Context, name string, disabled bool) error {
	if err := w.app.Sessions.SetMCPServerDisabled(ctx, name, disabled); err != nil {
		return err
	}
	return w.app.MCPManager.SetLocalDisabled(ctx, name, disabled)
}

// MCPSetServerConfigDisabled toggles an MCP server's disabled flag in the
// global config and applies the change to the running client unless a
// repository-scoped override takes precedence.
func (w *AppWorkspace) MCPSetServerConfigDisabled(ctx context.Context, name string, disabled bool) error {
	override, err := session.HasMCPOverride(ctx, w.app.Sessions, name)
	if err != nil {
		return err
	}
	return w.app.MCPManager.SetConfigDisabled(ctx, config.ScopeGlobal, name, disabled, override)
}

// MCPStartServer starts the named MCP server even when its config entry is
// disabled. The repository-scoped enabled override recorded by
// MCPSetServerDisabled makes the start survive restarts. Config files are
// never touched.
func (w *AppWorkspace) MCPStartServer(ctx context.Context, name string) error {
	return w.app.MCPManager.InitializeSingleForced(ctx, name)
}

// SkillsDisabled returns the skills disabled for this repository.
func (w *AppWorkspace) SkillsDisabled(ctx context.Context) ([]string, error) {
	return w.app.Sessions.SkillsDisabled(ctx)
}

// SkillsEnabled returns the skills with a repository-scoped enabled
// override (config-disabled skills re-enabled here).
func (w *AppWorkspace) SkillsEnabled(ctx context.Context) ([]string, error) {
	return w.app.Sessions.SkillsEnabled(ctx)
}

// SkillSetDisabled adds or removes a repository-scoped skill override.
func (w *AppWorkspace) SkillSetDisabled(ctx context.Context, name string, disabled bool) error {
	if err := w.app.Sessions.SetSkillDisabled(ctx, name, disabled, w.store.SkillConfigDisabled(name)); err != nil {
		return err
	}
	return w.app.RefreshSkills(ctx)
}

// SkillSetConfigDisabled toggles a skill's disabled flag in the global
// config's options.disabled_skills list.
func (w *AppWorkspace) SkillSetConfigDisabled(ctx context.Context, name string, disabled bool) error {
	if err := w.store.SetSkillDisabledConfig(config.ScopeGlobal, name, disabled); err != nil {
		return err
	}
	return w.app.RefreshSkills(ctx)
}

func (w *AppWorkspace) MCPAuthenticate(ctx context.Context, name string) error {
	return w.app.MCPManager.AuthenticateMCP(ctx, name)
}

func (w *AppWorkspace) MCPPendingAuth() []mcptools.PendingAuthServer {
	return w.app.MCPManager.PendingAuthMCPs()
}

func (w *AppWorkspace) MCPAuthURL(name string) string {
	return w.app.MCPManager.MCPAuthURL(name)
}

// -- Lifecycle --

func (w *AppWorkspace) Subscribe(program *tea.Program) {
	w.app.Subscribe(program)
}

func (w *AppWorkspace) Shutdown() {
	w.app.Shutdown()
}

// App returns the underlying app.App instance.
func (w *AppWorkspace) App() *app.App {
	return w.app
}

// Store returns the underlying config store.
func (w *AppWorkspace) Store() *config.ConfigStore {
	return w.store
}

// Compile-time check that AppWorkspace implements Workspace.
var _ Workspace = (*AppWorkspace)(nil)

package workspace

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/agent/notify"
	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/compaction"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/herdr"
	"github.com/charmbracelet/crush/internal/history"
	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/server"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/shell"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/sshaskpass"
	"github.com/charmbracelet/crush/internal/terminal"
	"github.com/charmbracelet/crush/internal/ui/util"
	"github.com/charmbracelet/crush/internal/usage"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/google/uuid"
	"github.com/pkg/browser"
)

// ClientWorkspace implements the Workspace interface by delegating all
// operations to a remote server via the client SDK. It caches the
// proto.Workspace returned at creation time and refreshes it after
// config-mutating operations.
type ClientWorkspace struct {
	client *client.Client

	mu     sync.RWMutex
	ws     proto.Workspace
	skills *skills.Manager
	// lastSession is the most recent session ID reported via
	// SetCurrentSession, "" for the landing screen. The subscription loop
	// reports it every time the event stream attaches: the server only
	// accepts a report from an attached client, and its presence entry (or
	// the whole workspace) may have been re-created in the meantime.
	lastSession string
	// presenceMu serializes session reports, so a report the subscription
	// loop read before a newer SetCurrentSession can never reach the
	// server after it.
	presenceMu sync.Mutex
	// mainAgent is the agent this client last made the main agent (empty
	// until it switches). Recovery restores it.
	mainAgent string
	// unsentMode is a permission mode set while disconnected, empty when there
	// is none. The subscription loop sends it once reconnected, so turning
	// YOLO off meanwhile is not undone. It is never a looser mode, which must
	// not come on later by itself.
	unsentMode proto.WorkspacePermissionMode
	// attached is the last prompt that was sent with attachments. If a plugin
	// on the server holds it back, it returns without them.
	attached struct {
		sessionID, prompt string
		attachments       []message.Attachment
	}
	// connected is set while the event stream is attached.
	connected bool
	// hyperBalance is the hypercredit balance HyperCredits last fetched.
	hyperBalance *int
	// usageMeters holds each provider's last fetched quota, kept when an older server lacks the route.
	usageMeters map[string][]usage.Meter
	// usageSkewLogged and creditsSkewLogged make an older server's missing quota routes log once.
	usageSkewLogged, creditsSkewLogged atomic.Bool

	// subCtx bounds the lifetime of the event subscription (and its
	// reconnect loop). Shutdown cancels it so Subscribe stops
	// reconnecting instead of racing the teardown.
	subCtx    context.Context
	subCancel context.CancelFunc
	// subStarted reports whether the subscription loop ever ran, and
	// subDone is closed when it returns. Shutdown uses them to let an
	// in-flight workspace recovery finish before it says goodbye to the
	// server, so the workspace it releases is the one recovery just
	// minted.
	subStarted atomic.Bool
	subDone    chan struct{}

	// herdrClient reports agent state to herdr when running inside
	// a herdr-managed pane. Nil when not in a herdr environment.
	herdrClient *herdr.Client
	// terminals shows the interactive terminals this client runs for the
	// agent to the TUI, and terminalCalls cancels the calls in flight by
	// call ID. Terminals open here, on the user's machine, not on the
	// server's.
	terminals     terminal.Service
	terminalCalls *csync.Map[string, context.CancelFunc]
	// respawnServer brings a server back on the client's address after the
	// previous one died. Nil leaves the loop retrying the address.
	respawnServer func(context.Context) error
	// initAgent readies the agent of a workspace recovery re-created. Nil
	// readies the interactive agent the TUI runs.
	initAgent func(ctx context.Context) error
	// everySession reports that the client follows every session, not
	// one it shows: it never reports a current session.
	everySession bool

	// shellRuns gets the output of the '!' commands this client is running,
	// by run ID, from the event stream. shellRunsMu is held during the call.
	shellRunsMu sync.Mutex
	shellRuns   map[string]func(output string, replace bool)
}

// ClientWorkspaceOption configures a ClientWorkspace at construction time.
type ClientWorkspaceOption func(*ClientWorkspace)

// WithServerRespawn sets the hook the subscription loop calls when the
// server is gone, that is, nothing listens on its address any more. The
// hook should start a server there; the loop then finds that the new server
// does not know this workspace and re-registers it. The hook runs on the
// subscription goroutine with the subscription context, which Shutdown
// cancels, and the loop stops calling it once that happens. Its failures
// count toward the loop's escalation to a stuck connection.
func WithServerRespawn(respawn func(ctx context.Context) error) ClientWorkspaceOption {
	return func(w *ClientWorkspace) {
		w.respawnServer = respawn
	}
}

// WithAgentInit sets how the agent of a workspace that recovery re-created
// is made ready, for a client that does not run the TUI's interactive
// agent.
func WithAgentInit(init func(ctx context.Context) error) ClientWorkspaceOption {
	return func(w *ClientWorkspace) {
		w.initAgent = init
	}
}

// WithEverySession makes a client that follows every session of the
// workspace, rather than the one session the TUI shows, such as an editor
// running several threads. It never reports a current session, so the
// server hands it every session's permission prompts and questions.
func WithEverySession() ClientWorkspaceOption {
	return func(w *ClientWorkspace) {
		w.everySession = true
	}
}

// SSE reconnect backoff bounds for the workspace event stream. Declared
// as vars (not consts) so tests can shrink the delays.
var (
	sseReconnectInitialBackoff = 250 * time.Millisecond
	sseReconnectMaxBackoff     = 10 * time.Second
)

// NewClientWorkspace creates a new ClientWorkspace that proxies all
// operations through the given client SDK. The ws parameter is the
// proto.Workspace snapshot returned by the server at creation time. The
// snapshot's Skills field seeds a process-local skills.Manager so the
// TUI sees discovery state before the first SSE event arrives. The
// manager is constructed with WithGlobalMirror because the client
// process represents exactly one workspace and the TUI reads
// skills.GetLatestStates directly at construction time.
func NewClientWorkspace(c *client.Client, ws proto.Workspace, opts ...ClientWorkspaceOption) *ClientWorkspace {
	normalizeWorkspace(&ws)
	states := protoToSkillStates(ws.Skills)
	mgr := skills.NewManager(nil, nil, states, skills.WithGlobalMirror())
	subCtx, subCancel := context.WithCancel(context.Background())
	w := &ClientWorkspace{
		client:        c,
		ws:            ws,
		skills:        mgr,
		subCtx:        subCtx,
		subCancel:     subCancel,
		subDone:       make(chan struct{}),
		herdrClient:   herdr.Init(),
		terminals:     terminal.NewService(),
		terminalCalls: csync.NewMap[string, context.CancelFunc](),
		shellRuns:     make(map[string]func(string, bool)),
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// refreshWorkspace re-fetches the workspace from the server, updating
// the cached snapshot. Called after config-mutating operations.
func (w *ClientWorkspace) refreshWorkspace() {
	if err := w.fetchWorkspace(context.Background()); err != nil {
		slog.Error("Failed to refresh workspace", "error", err)
	}
}

// fetchWorkspace re-fetches the workspace from the server and adopts it.
func (w *ClientWorkspace) fetchWorkspace(ctx context.Context) error {
	updated, err := w.client.GetWorkspace(ctx, w.workspaceID())
	if err != nil {
		return err
	}
	w.adopt(*updated)
	return nil
}

// adopt normalizes ws, makes it the cached snapshot and returns the previous ID.
func (w *ClientWorkspace) adopt(ws proto.Workspace) (oldID string) {
	normalizeWorkspace(&ws)
	w.mu.Lock()
	defer w.mu.Unlock()
	oldID = w.ws.ID
	w.ws = ws
	return oldID
}

// normalizeWorkspace prepares a server snapshot's config for client use.
func normalizeWorkspace(ws *proto.Workspace) {
	if ws.Config != nil {
		ws.Config.SetupAgents()
		ws.Config.NormalizeOptions()
	}
}

// cached returns a snapshot of the cached workspace.
func (w *ClientWorkspace) cached() proto.Workspace {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.ws
}

// workspaceID returns the cached workspace ID.
func (w *ClientWorkspace) workspaceID() string {
	return w.cached().ID
}

// ID returns the workspace's ID on the server, which changes when recovery
// re-creates the workspace.
func (w *ClientWorkspace) ID() string {
	return w.workspaceID()
}

// Watch follows the workspace's events until Shutdown, handing send each
// one as the TUI gets it, translated to Crush's own types, along with a
// [ConnectionEvent] whenever the stream goes down or comes back. Events
// sent while the stream was down are lost. Unlike [ClientWorkspace.Subscribe]
// it does not offer to host the agent's interactive terminals.
func (w *ClientWorkspace) Watch(send func(tea.Msg)) {
	w.runSubscription(send)
}

// -- Sessions --

func (w *ClientWorkspace) CreateSession(ctx context.Context, title string) (session.Session, error) {
	sess, err := w.client.CreateSession(ctx, w.workspaceID(), title)
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*sess), nil
}

func (w *ClientWorkspace) GetSession(ctx context.Context, sessionID string) (session.Session, error) {
	sess, err := w.client.GetSession(ctx, w.workspaceID(), sessionID)
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*sess), nil
}

func (w *ClientWorkspace) ListSessions(ctx context.Context) ([]session.Session, error) {
	protoSessions, err := w.client.ListSessions(ctx, w.workspaceID())
	if err != nil {
		return nil, err
	}
	sessions := make([]session.Session, len(protoSessions))
	for i, s := range protoSessions {
		sessions[i] = protoToSession(s)
	}
	return sessions, nil
}

func (w *ClientWorkspace) RenameSession(ctx context.Context, sessionID, title string) (session.Session, error) {
	ws := w.cached()
	if ws.ProtocolVersion >= 1 {
		saved, err := w.client.RenameSession(ctx, ws.ID, sessionID, title)
		if err != nil {
			return session.Session{}, err
		}
		return protoToSession(*saved), nil
	}
	// Older servers overwrite every field, so send back their current copy.
	sess, err := w.client.GetSession(ctx, ws.ID, sessionID)
	if err != nil {
		return session.Session{}, err
	}
	sess.Title = title
	saved, err := w.client.SaveSession(ctx, ws.ID, *sess)
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*saved), nil
}

func (w *ClientWorkspace) DeleteSession(ctx context.Context, sessionID string) error {
	return w.client.DeleteSession(ctx, w.workspaceID(), sessionID)
}

func (w *ClientWorkspace) CreateAgentToolSessionID(messageID, toolCallID string) string {
	return fmt.Sprintf("%s$$%s", messageID, toolCallID)
}

func (w *ClientWorkspace) ParseAgentToolSessionID(sessionID string) (string, string, bool) {
	parts := strings.Split(sessionID, "$$")
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// SetCurrentSession reports the session this client is currently
// viewing to the server. Empty sessionID clears the entry. The report
// scopes the client's event stream: permission and question prompts
// are only delivered to clients viewing the session that raised them.
// Errors are propagated to the caller; the TUI logs and ignores them
// since the presence record is best-effort, not correctness-critical
// state.
func (w *ClientWorkspace) SetCurrentSession(ctx context.Context, sessionID string) error {
	w.herdrClient.SetSessionID(sessionID)
	w.presenceMu.Lock()
	defer w.presenceMu.Unlock()
	w.mu.Lock()
	w.lastSession = sessionID
	w.mu.Unlock()
	return w.sendCurrentSession(ctx, sessionID)
}

// presenceReportTimeout bounds a session report, so a wedged server cannot
// hold up the reports that follow it.
const presenceReportTimeout = 5 * time.Second

// sendCurrentSession sends a session report. Callers hold presenceMu.
func (w *ClientWorkspace) sendCurrentSession(ctx context.Context, sessionID string) error {
	ctx, cancel := context.WithTimeout(ctx, presenceReportTimeout)
	defer cancel()
	return w.client.SetCurrentSession(ctx, w.workspaceID(), sessionID)
}

// reportCurrentSession tells the server which session this client views
// once its event stream has attached. The request for the stream names it
// already, but it may have changed since, and older servers do not read it
// there. The server sends a client that never reported every session's
// permission and question prompts, and rejects a report made before the
// stream attached, so without either a window on the landing screen, or one
// whose first report lost that race, would pop up prompts for sessions it
// does not show.
func (w *ClientWorkspace) reportCurrentSession() {
	w.presenceMu.Lock()
	defer w.presenceMu.Unlock()
	if err := w.sendCurrentSession(w.subCtx, w.viewedSession()); err != nil && w.subCtx.Err() == nil {
		slog.Warn("Failed to report the current session", "error", err)
	}
}

// viewedSession returns the session this client views, "" for the landing
// screen.
func (w *ClientWorkspace) viewedSession() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.lastSession
}

// RoutesChannelEvents reports true: the server backend injects each
// channel event exactly once (see backend.startChannelRouter), so this
// client must not inject on EventChannelMessage — with several clients
// attached, per-client injection would run the same event multiple
// times, and it would never run with zero clients attached.
func (w *ClientWorkspace) RoutesChannelEvents() bool { return true }

// -- Messages --

func (w *ClientWorkspace) ListMessages(ctx context.Context, sessionID string) ([]message.Message, error) {
	msgs, err := w.client.ListMessages(ctx, w.workspaceID(), sessionID)
	if err != nil {
		return nil, err
	}
	return protoToMessages(msgs), nil
}

func (w *ClientWorkspace) ListUserMessages(ctx context.Context, sessionID string) ([]message.Message, error) {
	msgs, err := w.client.ListUserMessages(ctx, w.workspaceID(), sessionID)
	if err != nil {
		return nil, err
	}
	return protoToMessages(msgs), nil
}

func (w *ClientWorkspace) ListAllUserMessages(ctx context.Context) ([]message.Message, error) {
	msgs, err := w.client.ListAllUserMessages(ctx, w.workspaceID())
	if err != nil {
		return nil, err
	}
	return protoToMessages(msgs), nil
}

// -- Agent --

func (w *ClientWorkspace) AgentRun(ctx context.Context, sessionID, prompt string, attachments ...message.Attachment) error {
	if len(attachments) > 0 {
		w.mu.Lock()
		w.attached.sessionID, w.attached.prompt, w.attached.attachments = sessionID, prompt, attachments
		w.mu.Unlock()
	}
	// The interactive TUI matches notify.RunComplete by session, not
	// RunID, so passing an empty RunID is correct here: it skips the
	// correlator stamping path without functional consequences.
	return w.client.SendMessage(ctx, w.workspaceID(), sessionID, "", prompt, attachments...)
}

// AgentRunChannel is unreachable in client/server mode: the TUI skips
// local injection when the workspace routes channel events itself, so
// the server's injection path owns every channel-originated turn.
// Returning an error rather than sending the channel over the wire
// keeps the channel binding of a run server-side only — a client must
// not be able to mark its own turn as channel-originated.
func (w *ClientWorkspace) AgentRunChannel(ctx context.Context, channel, sessionID, prompt string, attachments ...message.Attachment) error {
	return errors.New("channel-originated runs are injected server-side in client/server mode")
}

func (w *ClientWorkspace) AgentRunShellCommand(ctx context.Context, sessionID, command string, termWidth int, onProgress func(output string, replace bool), isFirstMessage bool) (proto.ShellCommandResponse, error) {
	var runID string
	if onProgress != nil {
		runID = uuid.NewString()
		w.watchShellRun(runID, onProgress)
		defer w.watchShellRun(runID, nil)
	}
	return w.client.RunShellCommand(ctx, w.workspaceID(), sessionID, runID, command, termWidth, isFirstMessage)
}

// watchShellRun has onProgress called with the output of the '!' command that
// runID names. A nil one ends that: once it is set, no call is made any more.
func (w *ClientWorkspace) watchShellRun(runID string, onProgress func(output string, replace bool)) {
	w.shellRunsMu.Lock()
	defer w.shellRunsMu.Unlock()
	if onProgress == nil {
		delete(w.shellRuns, runID)
		return
	}
	w.shellRuns[runID] = onProgress
}

func (w *ClientWorkspace) handleShellProgress(p proto.ShellProgress) {
	w.shellRunsMu.Lock()
	defer w.shellRunsMu.Unlock()
	if onProgress := w.shellRuns[p.RunID]; onProgress != nil {
		onProgress(p.Output, true)
	}
}

func (w *ClientWorkspace) AgentCancel(sessionID string) {
	_ = w.client.CancelAgentSession(context.Background(), w.workspaceID(), sessionID)
}

func (w *ClientWorkspace) AgentIsBusy() bool {
	info, err := w.client.GetAgentInfo(context.Background(), w.workspaceID())
	if err != nil {
		return false
	}
	return info.IsBusy
}

func (w *ClientWorkspace) AgentIsSessionBusy(sessionID string) bool {
	info, err := w.client.GetAgentSessionInfo(context.Background(), w.workspaceID(), sessionID)
	if err != nil {
		return false
	}
	return info.IsBusy
}

func (w *ClientWorkspace) AgentModel() AgentModel {
	info, err := w.client.GetAgentInfo(context.Background(), w.workspaceID())
	if err != nil {
		return AgentModel{}
	}
	return agentInfoModel(info)
}

func (w *ClientWorkspace) AgentIsReady() bool {
	return w.AgentReadyErr() == nil
}

func (w *ClientWorkspace) AgentReadyErr() error {
	info, err := w.client.GetAgentInfo(context.Background(), w.workspaceID())
	return agentInfoReadyErr(info, err)
}

// AgentStatus answers AgentReadyErr, AgentIsBusy and AgentModel from a
// single agent info request, so a caller that needs all three makes one
// round trip instead of three.
func (w *ClientWorkspace) AgentStatus() AgentStatus {
	info, err := w.client.GetAgentInfo(context.Background(), w.workspaceID())
	if err := agentInfoReadyErr(info, err); err != nil {
		return AgentStatus{ReadyErr: err}
	}
	return AgentStatus{Busy: info.IsBusy, Model: agentInfoModel(info)}
}

// agentInfoReadyErr maps the result of an agent info request to the error
// AgentReadyErr reports.
func agentInfoReadyErr(info *proto.AgentInfo, err error) error {
	if err != nil {
		if errors.Is(err, client.ErrNotFound) {
			// The server answered, it just does not know this workspace
			// any more. The subscription loop is already re-registering;
			// saying "lost connection" here would be plainly wrong.
			return ErrWorkspaceGone
		}
		// The workspace/server could not be reached. This is distinct
		// from an initialized-but-not-ready agent: the server may have
		// torn the workspace down or restarted underneath us.
		return fmt.Errorf("%w: %v", ErrServerUnreachable, err)
	}
	if !info.IsReady {
		return ErrAgentNotInitialized
	}
	return nil
}

func agentInfoModel(info *proto.AgentInfo) AgentModel {
	return AgentModel{
		Agent:      info.MainAgent,
		CatwalkCfg: info.Model,
		ModelCfg:   info.ModelCfg,
	}
}

func (w *ClientWorkspace) AgentQueuedPrompts(sessionID string) int {
	count, err := w.client.GetAgentSessionQueuedPrompts(context.Background(), w.workspaceID(), sessionID)
	if err != nil {
		return 0
	}
	return count
}

func (w *ClientWorkspace) AgentRunningBackgroundJobs(sessionID string) int {
	count, err := w.client.GetAgentSessionRunningJobs(context.Background(), w.workspaceID(), sessionID)
	if err != nil {
		return 0
	}
	return count
}

func (w *ClientWorkspace) AgentQueuedPromptsList(sessionID string) []string {
	prompts, err := w.client.GetAgentSessionQueuedPromptsList(context.Background(), w.workspaceID(), sessionID)
	if err != nil {
		return nil
	}
	return prompts
}

func (w *ClientWorkspace) AgentClearQueue(sessionID string) {
	_ = w.client.ClearAgentSessionQueuedPrompts(context.Background(), w.workspaceID(), sessionID)
}

func (w *ClientWorkspace) AgentCancelQueuedPrompt(sessionID, prompt string, nth int) bool {
	canceled, err := w.client.CancelAgentSessionQueuedPrompt(context.Background(), w.workspaceID(), sessionID, prompt, nth)
	return err == nil && canceled
}

func (w *ClientWorkspace) AgentSetMain(agentID string) error {
	if err := w.client.SetMainAgent(context.Background(), w.workspaceID(), agentID); err != nil {
		return err
	}
	w.mu.Lock()
	w.mainAgent = agentID
	w.mu.Unlock()
	return nil
}

func (w *ClientWorkspace) AgentSummarizePreview(ctx context.Context, sessionID, instructions string) (compaction.Preview, error) {
	preview, err := w.client.AgentSummarizePreviewSession(ctx, w.workspaceID(), sessionID, instructions)
	if err != nil {
		return compaction.Preview{}, err
	}
	return preview.Compaction(), nil
}

func (w *ClientWorkspace) AgentConfirmSummarize(ctx context.Context, sessionID string, preview compaction.Preview) error {
	return w.client.AgentConfirmSummarizeSession(ctx, w.workspaceID(), sessionID, proto.SummarizePreviewFromCompaction(preview))
}

func (w *ClientWorkspace) AgentDiscardSummarize(ctx context.Context, sessionID, checkpointID string) error {
	return w.client.AgentDiscardSummarizeSession(ctx, w.workspaceID(), sessionID, checkpointID)
}

func (w *ClientWorkspace) AgentRestoreSummarize(ctx context.Context, sessionID string) error {
	return w.client.AgentRestoreSummarizeSession(ctx, w.workspaceID(), sessionID)
}

func (w *ClientWorkspace) AgentSummarize(ctx context.Context, sessionID, instructions string) error {
	return w.client.AgentSummarizeSession(ctx, w.workspaceID(), sessionID, instructions)
}

func (w *ClientWorkspace) UpdateAgentModel(ctx context.Context) error {
	return w.client.UpdateAgent(ctx, w.workspaceID())
}

// SetSessionModel pins a session to a model selection on the server,
// applying from its next turn.
func (w *ClientWorkspace) SetSessionModel(ctx context.Context, sessionID string, model config.SelectedModel) error {
	return w.client.SetSessionModel(ctx, w.workspaceID(), sessionID, model)
}

// AgentSessionStatus answers from a single request.
func (w *ClientWorkspace) AgentSessionStatus(sessionID string) (busy bool, model AgentModel) {
	info, err := w.client.GetAgentSessionInfo(context.Background(), w.workspaceID(), sessionID)
	if err != nil {
		return false, AgentModel{}
	}
	return info.IsBusy, AgentModel{CatwalkCfg: info.Model, ModelCfg: info.ModelCfg}
}

func (w *ClientWorkspace) InitCoderAgent(ctx context.Context) error {
	return w.client.InitiateAgentProcessing(ctx, w.workspaceID(), true)
}

func (w *ClientWorkspace) InitCoderAgentNonInteractive(ctx context.Context) error {
	return w.client.InitiateAgentProcessing(ctx, w.workspaceID(), false)
}

func (w *ClientWorkspace) GetDefaultSmallModel(providerID string) config.SelectedModel {
	model, err := w.client.GetDefaultSmallModel(context.Background(), w.workspaceID(), providerID)
	if err != nil {
		return config.SelectedModel{}
	}
	return *model
}

// -- Permissions --

// PermissionGrant grants a permission request once. Like the other
// answers, it leaves the params out of the request it sends back: the
// server resolves a request by its ID and never reads them, and older
// servers reject an MCP tool's params, which are a JSON string, so
// sending them would lose the answer.
func (w *ClientWorkspace) PermissionGrant(perm permission.PermissionRequest) bool {
	resolved, _ := w.client.GrantPermission(context.Background(), w.workspaceID(), proto.PermissionGrant{
		Permission: proto.PermissionRequest{
			ID:          perm.ID,
			SessionID:   perm.SessionID,
			ToolCallID:  perm.ToolCallID,
			ToolName:    perm.ToolName,
			Description: perm.Description,
			Action:      perm.Action,
			Path:        perm.Path,
		},
		Action: proto.PermissionAllow,
	})
	return resolved
}

func (w *ClientWorkspace) PermissionGrantPersistent(perm permission.PermissionRequest) bool {
	resolved, _ := w.client.GrantPermission(context.Background(), w.workspaceID(), proto.PermissionGrant{
		Permission: proto.PermissionRequest{
			ID:          perm.ID,
			SessionID:   perm.SessionID,
			ToolCallID:  perm.ToolCallID,
			ToolName:    perm.ToolName,
			Description: perm.Description,
			Action:      perm.Action,
			Path:        perm.Path,
		},
		Action: proto.PermissionAllowForSession,
	})
	return resolved
}

func (w *ClientWorkspace) PermissionDeny(perm permission.PermissionRequest) bool {
	resolved, _ := w.client.GrantPermission(context.Background(), w.workspaceID(), proto.PermissionGrant{
		Permission: proto.PermissionRequest{
			ID:          perm.ID,
			SessionID:   perm.SessionID,
			ToolCallID:  perm.ToolCallID,
			ToolName:    perm.ToolName,
			Description: perm.Description,
			Action:      perm.Action,
			Path:        perm.Path,
		},
		Action: proto.PermissionDeny,
	})
	return resolved
}

func (w *ClientWorkspace) PermissionMode() permission.PermissionMode {
	mode, _ := proto.ProtoModeToPermission(w.cached().PermissionMode)
	return mode
}

func (w *ClientWorkspace) PermissionSetMode(mode permission.PermissionMode) {
	want := proto.PermissionModeToProto(mode)
	err := w.client.SetPermissionMode(context.Background(), w.workspaceID(), want)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.unsentMode = ""
	if err == nil {
		return // The server's event updates the cached mode.
	}
	slog.Error("Failed to set permission mode", "mode", want, "error", err)
	if current, _ := proto.ProtoModeToPermission(w.ws.PermissionMode); !w.connected && mode < current {
		w.ws.PermissionMode, w.unsentMode = want, want
	}
}

func (w *ClientWorkspace) setConnected(connected bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.connected = connected
}

// sendUnsentMode sends the permission mode an earlier PermissionSetMode
// could not deliver, if any.
func (w *ClientWorkspace) sendUnsentMode(ctx context.Context) {
	w.mu.RLock()
	mode := w.unsentMode
	w.mu.RUnlock()
	if mode == "" {
		return
	}
	if err := w.client.SetPermissionMode(ctx, w.workspaceID(), mode); err != nil {
		slog.Error("Failed to restore permission mode after reconnect", "mode", mode, "error", err)
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.unsentMode == mode {
		w.unsentMode = ""
	}
}

// -- Host context --

func (w *ClientWorkspace) HostContext(ctx context.Context) (proto.HostContext, error) {
	return w.client.GetHostContext(ctx, w.workspaceID())
}

// -- Questions --

// QuestionAnswer submits answers for a question via the client SDK.
func (w *ClientWorkspace) QuestionAnswer(batchID string, responses []question.Answer) bool {
	protoResp := proto.QuestionAnswer{
		BatchRequestID: batchID,
		Responses:      make([]proto.QuestionResponse, len(responses)),
	}
	for i, r := range responses {
		protoResp.Responses[i] = proto.QuestionResponse{
			QuestionID:  r.QuestionID,
			SelectedIDs: r.SelectedIDs,
			FillInText:  r.FillInText,
			Yes:         r.Yes,
			Notes:       r.Notes,
		}
	}
	resolved, err := w.client.AnswerQuestionBatch(context.Background(), w.workspaceID(), protoResp)
	if err != nil {
		slog.Error("Failed to answer question", "error", err)
		return false
	}
	return resolved
}

// QuestionCancel cancels the pending question via the client SDK.
func (w *ClientWorkspace) QuestionCancel(batchID string) bool {
	cancelled, err := w.client.CancelQuestionBatch(context.Background(), w.workspaceID(), batchID)
	if err != nil {
		slog.Error("Failed to cancel question", "error", err)
		return false
	}
	return cancelled
}

// -- Pinentry --

// PinentryRespond submits the secret for a pending integrated pinentry
// prompt via the client SDK.
func (w *ClientWorkspace) PinentryRespond(id, secret string) bool {
	resolved, err := w.client.AnswerPinentry(context.Background(), w.workspaceID(), proto.PinentryAnswer{
		RequestID: id,
		Secret:    secret,
	})
	if err != nil {
		slog.Error("Failed to answer pinentry prompt", "error", err)
		return false
	}
	return resolved
}

// PinentryCancel dismisses a pending integrated pinentry prompt via the
// client SDK.
func (w *ClientWorkspace) PinentryCancel(id string) bool {
	cancelled, err := w.client.CancelPinentry(context.Background(), w.workspaceID(), proto.PinentryCancel{
		RequestID: id,
	})
	if err != nil {
		slog.Error("Failed to cancel pinentry prompt", "error", err)
		return false
	}
	return cancelled
}

// -- SSH prompts --

// SSHRespond submits the secret for a pending integrated SSH prompt via
// the client SDK. Confirmations answer "yes".
func (w *ClientWorkspace) SSHRespond(id, secret string) bool {
	resolved, err := w.client.AnswerSSH(context.Background(), w.workspaceID(), proto.SSHAnswer{
		RequestID: id,
		Secret:    secret,
	})
	if err != nil {
		slog.Error("Failed to answer ssh prompt", "error", err)
		return false
	}
	return resolved
}

// SSHCancel dismisses a pending integrated SSH prompt via the client
// SDK.
func (w *ClientWorkspace) SSHCancel(id string) bool {
	cancelled, err := w.client.CancelSSH(context.Background(), w.workspaceID(), proto.SSHCancel{
		RequestID: id,
	})
	if err != nil {
		slog.Error("Failed to cancel ssh prompt", "error", err)
		return false
	}
	return cancelled
}

// -- Terminal --

// PersistShellCommand stores a shell command the user ran on this machine
// as a message in the session, which lives on the server.
func (w *ClientWorkspace) PersistShellCommand(ctx context.Context, sessionID, command, output string, exitCode int) error {
	return w.client.RecordShellCommand(ctx, w.workspaceID(), sessionID, proto.ShellCommandRecord{
		Command:  command,
		Output:   output,
		ExitCode: exitCode,
	})
}

// handleTerminalCall runs a terminal call the agent forwarded to this
// client, so the terminal opens on the user's machine, and sends the
// result back. A cancel call stops the call it names; the server has
// stopped waiting for it.
func (w *ClientWorkspace) handleTerminalCall(call proto.TerminalCall) {
	if call.Op == terminal.OpCancel {
		if cancel, ok := w.terminalCalls.Take(call.ID); ok {
			cancel()
		}
		return
	}

	ctx, cancel := context.WithCancel(w.subCtx)
	w.terminalCalls.Set(call.ID, cancel)
	go func() {
		defer cancel()
		defer w.terminalCalls.Del(call.ID)

		result, err := tools.ExecTerminal(ctx, w.terminals, w.WorkingDir(), nil, terminal.Call{
			ID:         call.ID,
			ClientID:   call.ClientID,
			SessionID:  call.SessionID,
			ToolCallID: call.ToolCallID,
			Op:         call.Op,
			Params:     call.Params,
		})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			result = terminal.Result{Content: err.Error(), IsError: true}
		}

		if _, err := w.client.RespondTerminal(ctx, w.workspaceID(), proto.TerminalResult{
			CallID:   call.ID,
			Content:  result.Content,
			Metadata: result.Metadata,
			IsError:  result.IsError,
		}); err != nil {
			slog.Error("Failed to answer terminal call", "op", call.Op, "error", err)
		}
	}()
}

// forwardTerminals shows the terminals this client opens for the agent in
// the TUI.
func (w *ClientWorkspace) forwardTerminals(send func(tea.Msg)) {
	for ev := range w.terminals.Subscribe(w.subCtx) {
		send(ev)
	}
}

// -- FileTracker --

func (w *ClientWorkspace) FileTrackerRecordRead(ctx context.Context, sessionID, path string) {
	_ = w.client.FileTrackerRecordRead(ctx, w.workspaceID(), sessionID, path)
}

func (w *ClientWorkspace) FileTrackerLastReadTime(ctx context.Context, sessionID, path string) time.Time {
	t, err := w.client.FileTrackerLastReadTime(ctx, w.workspaceID(), sessionID, path)
	if err != nil {
		return time.Time{}
	}
	return t
}

func (w *ClientWorkspace) FileTrackerListReadFiles(ctx context.Context, sessionID string) ([]string, error) {
	return w.client.FileTrackerListReadFiles(ctx, w.workspaceID(), sessionID)
}

// -- History --

func (w *ClientWorkspace) ListSessionHistory(ctx context.Context, sessionID string) ([]history.File, error) {
	files, err := w.client.ListSessionHistoryFiles(ctx, w.workspaceID(), sessionID)
	if err != nil {
		return nil, err
	}
	return protoToFiles(files), nil
}

// -- LSP --

func (w *ClientWorkspace) LSPStart(ctx context.Context, path string) {
	_ = w.client.LSPStart(ctx, w.workspaceID(), path)
}

func (w *ClientWorkspace) LSPStopAll(ctx context.Context) {
	_ = w.client.LSPStopAll(ctx, w.workspaceID())
}

func (w *ClientWorkspace) LSPGetStates() map[string]LSPClientInfo {
	states, err := w.client.GetLSPs(context.Background(), w.workspaceID())
	if err != nil {
		return nil
	}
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

// LSPGetDiagnosticCounts asks the server for the counts it keeps cached,
// rather than fetching every diagnostic only to count them here.
func (w *ClientWorkspace) LSPGetDiagnosticCounts(name string) lsp.DiagnosticCounts {
	c, err := w.client.GetLSPDiagnosticCounts(context.Background(), w.workspaceID(), name)
	if err == nil {
		return lsp.DiagnosticCounts{
			Error:       c.Error,
			Warning:     c.Warning,
			Information: c.Information,
			Hint:        c.Hint,
		}
	}
	if !errors.Is(err, client.ErrNotFound) {
		return lsp.DiagnosticCounts{}
	}
	// A server predating the counts endpoint answers 404; count its full
	// diagnostics instead.
	diags, err := w.client.GetLSPDiagnostics(context.Background(), w.workspaceID(), name)
	if err != nil {
		return lsp.DiagnosticCounts{}
	}
	var counts lsp.DiagnosticCounts
	for _, fileDiags := range diags {
		counts.Add(fileDiags, 1)
	}
	return counts
}

// -- Config (read-only) --

func (w *ClientWorkspace) Config() *config.Config {
	return w.cached().Config
}

func (w *ClientWorkspace) ShouldOnboard() bool {
	return w.cached().ShouldOnboard
}

func (w *ClientWorkspace) WorkingDir() string {
	return w.cached().Path
}

func (w *ClientWorkspace) HasLocalFiles() bool { return !w.client.Remote() }

// ListFiles asks the server only when the project is on its machine, not
// this one, since the server caps how many files it sends.
func (w *ClientWorkspace) ListFiles(ctx context.Context) ([]string, error) {
	if w.HasLocalFiles() {
		return listLocalFiles(w)
	}
	return w.client.ListFiles(ctx, w.workspaceID(), "", proto.MaxListedFiles)
}

// GitBranch asks the server for the branch checked out in the workspace's
// working directory. Callers keep this off the render path; the TUI polls it
// on a ticker and renders from its own state.
func (w *ClientWorkspace) GitBranch(ctx context.Context) (string, error) {
	return w.client.GitBranch(ctx, w.workspaceID())
}

func (w *ClientWorkspace) Resolver() config.VariableResolver {
	return config.IdentityResolver()
}

// -- Config mutations --

func (w *ClientWorkspace) UpdatePreferredModel(scope config.Scope, modelType config.SelectedModelType, model config.SelectedModel) error {
	err := w.client.UpdatePreferredModel(context.Background(), w.workspaceID(), scope, modelType, model)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) SetCompactMode(scope config.Scope, enabled bool) error {
	err := w.client.SetCompactMode(context.Background(), w.workspaceID(), scope, enabled)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) SetActiveRouter(scope config.Scope, name string) error {
	err := w.client.SetActiveRouter(context.Background(), w.workspaceID(), scope, name)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) SetProviderAPIKey(scope config.Scope, providerID string, apiKey any) error {
	err := w.client.SetProviderAPIKey(context.Background(), w.workspaceID(), scope, providerID, apiKey)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) SetConfigField(scope config.Scope, key string, value any) error {
	err := w.client.SetConfigField(context.Background(), w.workspaceID(), scope, key, value)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) SetConfigFields(scope config.Scope, fields map[string]any) error {
	for key, value := range fields {
		if err := w.SetConfigField(scope, key, value); err != nil {
			return err
		}
	}
	return nil
}

func (w *ClientWorkspace) RemoveConfigField(scope config.Scope, key string) error {
	err := w.client.RemoveConfigField(context.Background(), w.workspaceID(), scope, key)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) ImportCopilot() bool {
	ok, err := w.client.ImportCopilot(context.Background(), w.workspaceID())
	if err != nil {
		return false
	}
	if ok {
		w.refreshWorkspace()
	}
	return ok
}

func (w *ClientWorkspace) RefreshOAuthToken(ctx context.Context, scope config.Scope, providerID string) error {
	err := w.client.RefreshOAuthToken(ctx, w.workspaceID(), scope, providerID)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) ProviderUsage(ctx context.Context, providerID string) ([]usage.Meter, error) {
	meters, err := w.client.ProviderUsage(ctx, w.workspaceID(), providerID)
	w.mu.Lock()
	defer w.mu.Unlock()
	if errors.Is(err, client.ErrUnsupported) {
		if !w.usageSkewLogged.Swap(true) {
			slog.Debug("Server predates the provider usage route; keeping the last figure", "error", err)
		}
		return w.usageMeters[providerID], nil
	}
	if err == nil {
		if w.usageMeters == nil {
			w.usageMeters = make(map[string][]usage.Meter)
		}
		w.usageMeters[providerID] = meters
	}
	return meters, err
}

func (w *ClientWorkspace) HyperCredits(ctx context.Context) (*int, bool, error) {
	credits, ok, err := w.client.HyperCredits(ctx, w.workspaceID())
	if errors.Is(err, client.ErrUnsupported) {
		if !w.creditsSkewLogged.Swap(true) {
			slog.Debug("Server predates the Hyper credits route; keeping the last balance", "error", err)
		}
		return nil, false, nil
	}
	if err == nil && ok {
		w.mu.Lock()
		w.hyperBalance = credits
		w.mu.Unlock()
	}
	return credits, ok, err
}

// HyperBalance returns the balance HyperCredits last fetched.
func (w *ClientWorkspace) HyperBalance() *int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.hyperBalance
}

func (w *ClientWorkspace) KnownProviders() ([]catwalk.Provider, error) {
	return w.client.GetProviders(context.Background(), w.workspaceID())
}

// -- Project lifecycle --

func (w *ClientWorkspace) ProjectNeedsInitialization() (bool, error) {
	return w.client.ProjectNeedsInitialization(context.Background(), w.workspaceID())
}

func (w *ClientWorkspace) MarkProjectInitialized() error {
	return w.client.MarkProjectInitialized(context.Background(), w.workspaceID())
}

func (w *ClientWorkspace) InitializePrompt() (string, error) {
	return w.client.GetInitializePrompt(context.Background(), w.workspaceID())
}

func (w *ClientWorkspace) ListCustomCommands(ctx context.Context) ([]commands.CustomCommand, error) {
	listed, err := w.client.ListCustomCommands(ctx, w.workspaceID())
	if errors.Is(err, client.ErrUnsupported) {
		// Clients of an older server read the files themselves, which finds
		// the right ones as long as it runs on this machine.
		return commands.LoadCustomCommands(w.Config())
	}
	if err != nil {
		return nil, err
	}
	result := make([]commands.CustomCommand, len(listed))
	for i, command := range listed {
		result[i] = commands.CustomCommand{ID: command.ID, Name: command.ID, Content: command.Content}
		for _, argument := range command.Arguments {
			result[i].Arguments = append(result[i].Arguments, commands.Argument(argument))
		}
	}
	return result, nil
}

func (w *ClientWorkspace) ListSkills(ctx context.Context) ([]skills.CatalogEntry, error) {
	entries, err := w.client.ListSkills(ctx, w.workspaceID())
	if err != nil {
		return nil, err
	}
	result := make([]skills.CatalogEntry, len(entries))
	for i, entry := range entries {
		result[i] = skills.CatalogEntry{
			ID:            entry.ID,
			Name:          entry.Name,
			Description:   entry.Description,
			Label:         entry.Label,
			Source:        skills.SourceType(entry.Source),
			UserInvocable: entry.UserInvocable,
		}
	}
	return result, nil
}

func (w *ClientWorkspace) ReadSkill(ctx context.Context, skillID string) ([]byte, skills.SkillReadResult, error) {
	resp, err := w.client.ReadSkill(ctx, w.workspaceID(), skillID)
	if err != nil {
		return nil, skills.SkillReadResult{}, err
	}
	return resp.Content, skills.SkillReadResult{
		Name:        resp.Result.Name,
		Description: resp.Result.Description,
		Source:      skills.SourceType(resp.Result.Source),
		Builtin:     resp.Result.Builtin,
	}, nil
}

// -- MCP operations --

// mcpStatesTimeout bounds a single MCP state probe. The client SDK sets no
// request timeout of its own, and the UI serializes refreshes behind an
// in-flight flag: without a deadline a hung request would wedge that flag
// forever, queueing every later refresh behind it and silently freezing the
// MCP sidebar. A var, not a const, so tests can shrink it.
var mcpStatesTimeout = 10 * time.Second

// MCPResources asks the server, where the MCP clients live, for what the
// session this client views can use. The completions wait for it before they
// show anything, so it gives up early.
func (w *ClientWorkspace) MCPResources() map[string][]*mcp.Resource {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	w.mu.RLock()
	sessionID := w.lastSession
	w.mu.RUnlock()
	listed, err := w.client.ListMCPResources(ctx, w.workspaceID(), sessionID)
	if err != nil {
		slog.Warn("Failed to fetch MCP resources", "error", err)
		return nil
	}
	result := make(map[string][]*mcp.Resource, len(listed))
	for name, resources := range listed {
		for _, r := range resources {
			result[name] = append(result[name], &mcp.Resource{
				URI:         r.URI,
				Name:        r.Name,
				Title:       r.Title,
				Description: r.Description,
				MIMEType:    r.MIMEType,
			})
		}
	}
	return result
}

func (w *ClientWorkspace) MCPGetStates() map[string]mcp.ClientInfo {
	ctx, cancel := context.WithTimeout(context.Background(), mcpStatesTimeout)
	defer cancel()
	states, err := w.client.MCPGetStates(ctx, w.workspaceID())
	if err != nil {
		slog.Warn("Failed to fetch MCP states", "error", err)
		return nil
	}
	result := make(map[string]mcp.ClientInfo, len(states))
	for k, v := range states {
		result[k] = mcp.ClientInfo{
			Name:  v.Name,
			State: mcp.State(v.State),
			Error: v.Error,
			Counts: mcp.Counts{
				Tools:     v.ToolCount,
				Prompts:   v.PromptCount,
				Resources: v.ResourceCount,
			},
			ConnectedAt:    v.ConnectedAt,
			Channel:        v.Channel,
			ChannelOptIn:   v.ChannelOptIn,
			ChannelCapable: v.ChannelCapable,
		}
	}
	return result
}

func (w *ClientWorkspace) MCPRefreshPrompts(ctx context.Context, name string) error {
	return w.client.MCPRefreshPrompts(ctx, w.workspaceID(), name)
}

func (w *ClientWorkspace) MCPRefreshResources(ctx context.Context, name string) error {
	return w.client.MCPRefreshResources(ctx, w.workspaceID(), name)
}

func (w *ClientWorkspace) RefreshMCPTools(ctx context.Context, name string) error {
	return w.client.RefreshMCPTools(ctx, w.workspaceID(), name)
}

func (w *ClientWorkspace) ReadMCPResource(ctx context.Context, name, uri string) ([]MCPResourceContents, error) {
	contents, err := w.client.ReadMCPResource(ctx, w.workspaceID(), name, uri)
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

func (w *ClientWorkspace) ListMCPPrompts(ctx context.Context) ([]commands.MCPPrompt, error) {
	prompts, err := w.client.ListMCPPrompts(ctx, w.workspaceID())
	if err != nil {
		return nil, err
	}
	result := make([]commands.MCPPrompt, len(prompts))
	for i, prompt := range prompts {
		arguments := make([]commands.Argument, len(prompt.Arguments))
		for j, argument := range prompt.Arguments {
			arguments[j] = commands.Argument{
				ID:          argument.ID,
				Title:       argument.Title,
				Description: argument.Description,
				Required:    argument.Required,
			}
		}
		result[i] = commands.MCPPrompt{
			ID:          prompt.ID,
			Title:       prompt.Title,
			Description: prompt.Description,
			PromptID:    prompt.PromptID,
			ClientID:    prompt.ClientID,
			Arguments:   arguments,
		}
	}
	return result, nil
}

func (w *ClientWorkspace) GetMCPPrompt(clientID, promptID string, args map[string]string) (string, error) {
	return w.client.GetMCPPrompt(context.Background(), w.workspaceID(), clientID, promptID, args)
}

func (w *ClientWorkspace) EnableDockerMCP(ctx context.Context) error {
	return w.client.EnableDockerMCP(ctx, w.workspaceID())
}

func (w *ClientWorkspace) DisableDockerMCP() error {
	return w.client.DisableDockerMCP(context.Background(), w.workspaceID())
}

func (w *ClientWorkspace) MCPServersDisabled(ctx context.Context) ([]string, error) {
	return w.client.MCPServersDisabled(ctx, w.workspaceID())
}

func (w *ClientWorkspace) MCPServersEnabled(ctx context.Context) ([]string, error) {
	return w.client.MCPServersEnabled(ctx, w.workspaceID())
}

func (w *ClientWorkspace) MCPSetServerDisabled(ctx context.Context, name string, disabled bool) error {
	return w.client.SetMCPServerDisabled(ctx, w.workspaceID(), name, disabled)
}

func (w *ClientWorkspace) MCPSetServerConfigDisabled(ctx context.Context, name string, disabled bool) error {
	err := w.client.SetMCPServerConfigDisabled(ctx, w.workspaceID(), name, disabled)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) SkillsDisabled(ctx context.Context) ([]string, error) {
	return w.client.SkillsDisabled(ctx, w.workspaceID())
}

func (w *ClientWorkspace) SkillSetDisabled(ctx context.Context, name string, disabled bool) error {
	return w.client.SetSkillDisabled(ctx, w.workspaceID(), name, disabled)
}

func (w *ClientWorkspace) SkillsEnabled(ctx context.Context) ([]string, error) {
	return w.client.SkillsEnabled(ctx, w.workspaceID())
}

func (w *ClientWorkspace) SkillSetConfigDisabled(ctx context.Context, name string, disabled bool) error {
	err := w.client.SetSkillConfigDisabled(ctx, w.workspaceID(), name, disabled)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) MCPStartServer(ctx context.Context, name string) error {
	return w.client.StartMCPServer(ctx, w.workspaceID(), name)
}

func (w *ClientWorkspace) MCPAuthenticate(ctx context.Context, name string) error {
	// The server suppresses its own browser open for this flow; the client
	// polls the auth URL and opens it locally so the user authorizes on
	// their own machine. The OAuth callback listener runs on the server
	// (localhost ports shared when server and client are co-located).
	authErr := make(chan error, 1)
	go func() {
		authErr <- w.client.MCPAuthenticate(ctx, w.workspaceID(), name)
	}()

	// Poll for the authorization URL so we can open it in the local
	// browser as soon as the flow generates one.
	var opened bool
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case err := <-authErr:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if opened {
				continue
			}
			if u := w.MCPAuthURL(name); u != "" {
				if err := browser.OpenURL(u); err != nil {
					slog.Warn("Failed to open MCP OAuth URL in browser", "error", err)
				}
				opened = true
			}
		}
	}
}

func (w *ClientWorkspace) MCPPendingAuth() []mcp.PendingAuthServer {
	pending, err := w.client.MCPPendingAuth(context.Background(), w.workspaceID())
	if err != nil {
		slog.Warn("Failed to fetch MCP pending auth", "error", err)
		return nil
	}
	result := make([]mcp.PendingAuthServer, len(pending))
	for i, p := range pending {
		result[i] = mcp.PendingAuthServer{Name: p.Name, URL: p.URL}
	}
	return result
}

func (w *ClientWorkspace) MCPAuthURL(name string) string {
	// The server's in-progress authorization URL is exposed through the
	// pending-auth list while the flow runs; a server in StateNeedsAuth
	// paired with an active flow reports its URL here. Poll the server
	// for the in-flight URL.
	u, err := w.client.MCPAuthURL(context.Background(), w.workspaceID(), name)
	if err != nil {
		return ""
	}
	return u
}

// -- Lifecycle --

func (w *ClientWorkspace) Subscribe(program *tea.Program) {
	defer log.RecoverPanic("ClientWorkspace.Subscribe", func() {
		slog.Info("TUI subscription panic: attempting graceful shutdown")
		program.Quit()
	})

	w.terminals.SetAvailable(true)
	go w.forwardTerminals(program.Send)
	w.runSubscription(program.Send)
}

// maxRecoveryEscalate is the number of consecutive failed recovery
// attempts (re-registering the workspace or restarting the server) after
// which the loop tells the UI the connection looks unrecoverable. It keeps
// retrying regardless: a hard stop would strand a user whose server comes
// back a minute later, and Shutdown can always cancel it.
const maxRecoveryEscalate = 20

// recoveryCreateTimeout bounds a single re-registration attempt. It is
// generous because workspace startup is slow (config, database, LSP, MCP);
// it exists only so an unresponsive server cannot pin the subscription
// goroutine indefinitely, and the loop simply retries when it trips.
// A var, not a const, so tests can shrink it.
var recoveryCreateTimeout = 30 * time.Second

// runSubscription subscribes to the workspace event stream and forwards
// translated events to send, reconnecting with capped exponential
// backoff whenever the stream drops. It returns only when the
// subscription context is cancelled (via Shutdown). Split out from
// Subscribe so it can be tested without a real *tea.Program.
//
// Some failures need more than a retry. A 404 means the server no longer
// knows this workspace, so resubscribing with the same ID can never
// succeed and the loop re-registers instead. When nothing listens on the
// server's address at all, the server died and no retry can reach it, so
// the loop has the respawn hook start a new one, which then answers with
// that 404. Every stream that attaches, the first one included, reports
// the session the client views. And any stream that closes loses whatever
// was published while the client was away, so every re-established stream
// — even one that reconnects on the first try — asks the UI to resync.
func (w *ClientWorkspace) runSubscription(send func(tea.Msg)) {
	w.subStarted.Store(true)
	defer close(w.subDone)

	backoff := sseReconnectInitialBackoff
	degraded := false
	recoveryFailures := 0
	// versionWarning is the server version warning last shown, so a
	// server is not reported again on every reconnect.
	versionWarning := ""
	markDegraded := func(err error, stuck bool) {
		if degraded && !stuck {
			return
		}
		degraded = true
		send(ConnectionEvent{State: ConnectionDegraded, Err: err, Stuck: stuck})
	}
	recoveryFailed := func(err error) {
		recoveryFailures++
		if recoveryFailures == maxRecoveryEscalate {
			markDegraded(err, true)
		}
	}

	// lastEventID is the last event seen of the workspace streamID, from which
	// a dropped stream resumes: some events, such as a request to run a
	// terminal, cannot be read back any other way.
	var streamID, lastEventID string

	for {
		if w.subCtx.Err() != nil {
			return
		}
		if id := w.workspaceID(); id != streamID {
			streamID, lastEventID = id, ""
		}

		var opts []client.EventsOption
		if !w.everySession {
			opts = append(opts, client.ViewingSession(w.viewedSession()))
		}
		if w.terminals.Available() {
			opts = append(opts, client.HostTerminals())
		}
		stream, err := w.client.SubscribeEventStream(w.subCtx, streamID, lastEventID, opts...)
		if err != nil {
			if w.subCtx.Err() != nil {
				return
			}
			markDegraded(err, false)
			if !errors.Is(err, client.ErrNotFound) {
				slog.Error("Failed to subscribe to workspace events; retrying",
					"error", err, "retry_in", backoff)
				if w.respawnServer != nil && server.IsStaleSocketErr(err) {
					// The server died: bring up the one the retry will reach.
					if err := w.respawnServer(w.subCtx); err != nil && w.subCtx.Err() == nil {
						slog.Error("Failed to restart the crush server", "error", err)
						recoveryFailed(fmt.Errorf("%w: %v", ErrServerUnreachable, err))
					}
				}
			} else if w.recoverWorkspace() == nil {
				// Re-registered: resubscribe immediately under the fresh
				// workspace ID.
				backoff = sseReconnectInitialBackoff
				continue
			} else if w.subCtx.Err() == nil {
				recoveryFailed(ErrWorkspaceGone)
			}
			if !w.sleepOrDone(backoff) {
				return
			}
			backoff = min(backoff*2, sseReconnectMaxBackoff)
			continue
		}

		if !w.everySession {
			w.reportCurrentSession()
		}
		if degraded {
			degraded = false
			recoveryFailures = 0
			w.afterReconnect(send)
		}
		// Recovery may have re-created the workspace on another server,
		// so check the version on every attach. It goes after the
		// reconnect notice so that notice does not replace it.
		cur := w.cached()
		if msg := ServerVersionWarning(cur.Version, cur.ProtocolVersion); msg != versionWarning {
			versionWarning = msg
			if msg != "" {
				send(util.InfoMsg{Type: util.InfoTypeWarn, Msg: msg, TTL: 10 * time.Second})
			}
		}
		backoff = sseReconnectInitialBackoff
		w.setConnected(true)
		if lastEventID == "" && !w.everySession {
			// Plugins may have changed the config since the server sent it.
			w.handleEvent(pubsub.Event[proto.ConfigChanged]{Payload: proto.ConfigChanged{Plugins: true}}, send)
		}
		for ev := range stream {
			// The state a resync asks to be read again was read on attaching.
			if _, ok := ev.Payload.(proto.Resync); !ok {
				w.handleEvent(ev.Payload, send)
			}
			if ev.ID != "" {
				lastEventID = ev.ID
			}
		}
		w.setConnected(false)

		// The event channel closed: the server restarted, the stream was
		// interrupted, or the workspace briefly went away. Reconnect
		// after a short delay instead of leaving the TUI permanently
		// orphaned, which is what surfaced as a stuck "coder agent is
		// offline".
		if w.subCtx.Err() != nil {
			return
		}
		markDegraded(ErrStreamClosed, false)
		slog.Warn("Workspace event stream closed; reconnecting", "retry_in", backoff)
		if !w.sleepOrDone(backoff) {
			return
		}
		backoff = min(backoff*2, sseReconnectMaxBackoff)
	}
}

// recoverWorkspace re-registers the workspace after the server reported it
// gone: it re-creates it from the cached snapshot (the server's own view of
// path, data dir, flags and env), adopts the new ID, and re-initializes the
// coder agent when the config is ready, mirroring the startup handshake,
// before switching it back to the main agent this client chose. The
// server's path dedupe means this either rejoins a live sibling workspace or
// mints a fresh one. It must only be called from the subscription goroutine,
// the only writer of the cached ID.
//
// The create deliberately runs detached from the subscription context: the
// server does not abandon a create when the requesting connection goes away,
// so cancelling would hide the outcome while the workspace got registered
// anyway. Riding it out means the ID is known by the time Shutdown looks,
// and retirement covers a lost response regardless. Its own timeout keeps a
// wedged server from pinning the subscription goroutine forever; the client
// SDK sets no request timeout of its own.
func (w *ClientWorkspace) recoverWorkspace() error {
	ctx, cancel := context.WithTimeout(
		context.WithoutCancel(w.subCtx), recoveryCreateTimeout,
	)
	defer cancel()
	created, err := w.client.CreateWorkspace(ctx, w.recreateArgs())
	if err != nil {
		slog.Error("Failed to re-register workspace; retrying", "error", err)
		return err
	}
	oldID := w.adopt(*created)
	slog.Info("Re-registered workspace after server-side loss",
		"old_id", oldID, "new_id", created.ID)

	init := w.InitCoderAgent
	if w.initAgent != nil {
		init = w.initAgent
	}
	if created.Config != nil && created.Config.IsConfigured() {
		if err := init(w.subCtx); err != nil {
			// Matches the startup handshake: agent init failure is
			// logged, not fatal, since the user can still pick a model.
			slog.Error("Failed to initialize coder agent after workspace recovery", "error", err)
		} else {
			w.restoreMainAgent()
		}
	}
	return nil
}

// restoreMainAgent switches a freshly initialized agent back to the main
// agent this client chose. The new coordinator starts in the configured
// default mode, so a client that switched away from it would otherwise run
// the wrong agent while its UI shows the mode it chose. A client that never
// switched needs nothing.
func (w *ClientWorkspace) restoreMainAgent() {
	w.mu.RLock()
	agentID := w.mainAgent
	w.mu.RUnlock()
	if agentID == "" {
		return
	}
	if err := w.client.SetMainAgent(w.subCtx, w.workspaceID(), agentID); err != nil {
		slog.Error("Failed to restore main agent after workspace recovery", "agent", agentID, "error", err)
	}
}

// recreateArgs derives the CreateWorkspace request used for recovery from
// the cached snapshot. The ID is dropped so the server can dedupe by
// path or mint a fresh workspace, and Version carries this client's
// version, matching the startup handshake. The permission mode is the one
// the client last saw change, so a mode switched since startup survives.
func (w *ClientWorkspace) recreateArgs() proto.Workspace {
	w.mu.RLock()
	ws := w.ws
	w.mu.RUnlock()
	return proto.Workspace{
		Path:           ws.Path,
		DataDir:        ws.DataDir,
		Debug:          ws.Debug,
		PermissionMode: ws.PermissionMode,
		Channels:       ws.Channels,
		Prompts:        ws.Prompts,
		Env:            os.Environ(),
		Version:        version.Version,
	}
}

// ServerVersionWarning returns the warning to show the user when the
// server, which reports its version in every workspace it returns, runs a
// different Crush version or a newer protocol than this client. It returns
// "" when the versions match or the server is too old to report its version.
func ServerVersionWarning(serverVersion string, serverProtocol int) string {
	if serverProtocol > proto.ProtocolVersion {
		return fmt.Sprintf(
			"Server %s speaks protocol v%d, newer than this client's v%d. "+
				"Upgrade this crush (%s); some features may not work.",
			serverVersion, serverProtocol, proto.ProtocolVersion, version.Version,
		)
	}
	if serverVersion == "" || serverVersion == version.Version {
		return ""
	}
	return fmt.Sprintf(
		"Server version %q differs from client version %q. Consider restarting the server.",
		serverVersion, version.Version,
	)
}

// afterReconnect runs once a degraded subscription is re-established. It
// re-reads the workspace and host theme and tells the UI to resync state
// published while detached.
func (w *ClientWorkspace) afterReconnect(send func(tea.Msg)) {
	// Bound the reads so a wedged server cannot pin the subscription goroutine.
	ctx, cancel := context.WithTimeout(w.subCtx, reconnectResyncTimeout)
	defer cancel()
	// Sent first, so the snapshot below carries it.
	w.sendUnsentMode(ctx)
	// Events lost while detached (e.g. permission mode) only reach a fresh snapshot.
	if err := w.fetchWorkspace(ctx); err != nil {
		slog.Warn("Failed to refresh workspace after reconnect", "error", err)
	}
	w.resyncHostTheme(ctx, send)
	// Sent last so the UI's re-probe sees the refreshed snapshot.
	send(ConnectionEvent{State: ConnectionRecovered})
}

// reconnectResyncTimeout bounds the reads afterReconnect makes.
const reconnectResyncTimeout = 5 * time.Second

// resyncHostTheme hands the UI the host theme the server holds after a
// reconnect. The attach replay only covers a theme that is set, so a clear
// published while the client was away, or a workspace re-created without
// one, would otherwise leave the TUI on the host's colors. The read runs
// after the new stream attached, so any later change still arrives as an
// event, and the UI ignores a theme equal to the last one it received.
func (w *ClientWorkspace) resyncHostTheme(ctx context.Context, send func(tea.Msg)) {
	st, err := w.client.GetHostTheme(ctx, w.workspaceID())
	if err != nil {
		// Servers that predate host themes have no such endpoint.
		slog.Debug("Failed to read host theme after reconnect", "error", err)
		return
	}
	send(HostThemeEvent{Theme: st.Theme})
}

// sleepOrDone waits for d or until the subscription context is
// cancelled. It reports false when the context was cancelled, signalling
// the caller to stop reconnecting.
func (w *ClientWorkspace) sleepOrDone(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-w.subCtx.Done():
		return false
	}
}

// handleEvent handles one event of the workspace's stream, handing send what
// the UI shows of it.
func (w *ClientWorkspace) handleEvent(ev any, send func(tea.Msg)) {
	// Forward events to herdr if running inside a herdr pane.
	if hev := herdr.Translate(ev); hev != nil {
		w.herdrClient.HandleEvent(hev)
	}

	if changed, ok := ev.(pubsub.Event[proto.ConfigChanged]); ok {
		w.refreshWorkspace()
		// A client following every session hears of it too, as what
		// it shows of each, such as its model, may have changed. Any UI
		// hears of what plugins changed, or it would not show it.
		if (w.everySession || changed.Payload.Plugins) && send != nil {
			send(ev)
		}
		return
	}
	if call, ok := ev.(pubsub.Event[proto.TerminalCall]); ok {
		w.handleTerminalCall(call.Payload)
		return
	}
	if progress, ok := ev.(pubsub.Event[proto.ShellProgress]); ok {
		w.handleShellProgress(progress.Payload)
		return
	}
	translated := w.translateEvent(ev)
	if translated != nil && send != nil {
		send(translated)
	}
}

// shutdownDrainTimeout bounds how long Shutdown waits for the subscription
// loop to stop. Exceeding it is not a correctness problem — retiring the
// client releases whatever a late recovery registers — it only makes the
// goodbye less tidy.
const shutdownDrainTimeout = 5 * time.Second

// shutdownRetireTimeout bounds Shutdown's goodbye to the server, the legacy
// fallback included. The client SDK sets no request timeout of its own, and
// by the time Shutdown runs the TUI is gone and the root signal handler
// swallows Ctrl+C, so a server that accepts the request and never answers
// (stopped in a debugger, suspended with Ctrl+Z) would hang the exit
// forever. Giving up is safe: the server releases a client that left without
// a goodbye once its detach or create grace runs out. A var, not a const, so
// tests can shrink it.
var shutdownRetireTimeout = 5 * time.Second

func (w *ClientWorkspace) Shutdown() {
	// Stop the reconnect/recovery loop first, then wait for it: cancelling
	// alone does not unwind a workspace recovery that is already in
	// flight, and we want to release the workspace that recovery ended up
	// with rather than one it is about to replace.
	if w.subCancel != nil {
		w.subCancel()
	}
	w.awaitSubscription()
	w.herdrClient.Close()

	// The interactive terminals run in this process; do not leave orphan
	// processes behind.
	shell.GetInteractiveSessionManager().KillAll()

	// Retiring the client releases every claim it holds, on every workspace,
	// and blocks any further create from this client ID. That is what makes
	// teardown exact even when a recovery create's response was lost: the
	// create either landed before this call, and its claim is released here,
	// or it arrives afterwards and registers nothing.
	ctx, cancel := context.WithTimeout(context.Background(), shutdownRetireTimeout)
	defer cancel()
	err := w.client.RetireClient(ctx)
	if err == nil {
		return
	}
	if !errors.Is(err, client.ErrUnsupported) {
		slog.Warn("Failed to retire client on the server", "error", err)
		return
	}
	// The server predates client retirement, so fall back to releasing
	// the workspace we know about. Nothing better is possible against an
	// older server.
	_ = w.client.DeleteWorkspace(ctx, w.workspaceID())
}

// awaitSubscription waits for the subscription loop to return. It returns
// immediately when the loop never started, which is the case for
// workspaces shut down before Subscribe runs.
func (w *ClientWorkspace) awaitSubscription() {
	if !w.subStarted.Load() || w.subDone == nil {
		return
	}
	t := time.NewTimer(shutdownDrainTimeout)
	defer t.Stop()
	select {
	case <-w.subDone:
	case <-t.C:
		slog.Warn("Timed out waiting for the workspace subscription to stop")
	}
}

// translateEvent converts proto-typed SSE events into the domain types
// that the TUI's Update() method expects. Skills events also update the
// process-local skills.Manager so callers reading
// skills.GetLatestStates see fresh data.
func (w *ClientWorkspace) translateEvent(ev any) tea.Msg {
	switch e := ev.(type) {
	case pubsub.Event[proto.ToolProgress]:
		return pubsub.Event[tools.ToolProgress]{
			Type:    e.Type,
			Payload: tools.ToolProgress(e.Payload),
		}
	case pubsub.Event[proto.LSPEvent]:
		return pubsub.Event[LSPEvent]{
			Type: e.Type,
			Payload: LSPEvent{
				Type:  LSPEventType(e.Payload.Type),
				Name:  e.Payload.Name,
				State: e.Payload.State,
				Error: e.Payload.Error,
			},
		}
	case pubsub.Event[proto.MCPEvent]:
		return pubsub.Event[mcp.Event]{
			Type: e.Type,
			Payload: mcp.Event{
				Type:  protoToMCPEventType(e.Payload.Type),
				Name:  e.Payload.Name,
				State: mcp.State(e.Payload.State),
				Error: e.Payload.Error,
				Counts: mcp.Counts{
					Tools:     e.Payload.ToolCount,
					Prompts:   e.Payload.PromptCount,
					Resources: e.Payload.ResourceCount,
				},
				ChannelMessage: e.Payload.ChannelMessage,
			},
		}
	case pubsub.Event[proto.PermissionRequest]:
		return pubsub.Event[permission.PermissionRequest]{
			Type: e.Type,
			Payload: permission.PermissionRequest{
				ID:          e.Payload.ID,
				SessionID:   e.Payload.SessionID,
				ToolCallID:  e.Payload.ToolCallID,
				ToolName:    e.Payload.ToolName,
				Description: e.Payload.Description,
				Action:      e.Payload.Action,
				Path:        e.Payload.Path,
				Params:      e.Payload.Params,
				Danger:      e.Payload.Danger,
			},
		}
	case pubsub.Event[proto.PermissionNotification]:
		return pubsub.Event[permission.PermissionNotification]{
			Type: e.Type,
			Payload: permission.PermissionNotification{
				RequestID:   e.Payload.RequestID,
				SessionID:   e.Payload.SessionID,
				ToolCallID:  e.Payload.ToolCallID,
				Granted:     e.Payload.Granted,
				Denied:      e.Payload.Denied,
				Cancelled:   e.Payload.Cancelled,
				Reason:      e.Payload.Reason,
				Classifying: e.Payload.Classifying,
			},
		}
	case pubsub.Event[proto.QuestionRequest]:
		return pubsub.Event[question.Request]{
			Type: e.Type,
			Payload: question.Request{
				ID:                 e.Payload.ID,
				SessionID:          e.Payload.SessionID,
				ToolCallID:         e.Payload.ToolCallID,
				Questions:          protoQuestionsToDomain(e.Payload.Questions),
				ConfirmTitle:       e.Payload.ConfirmTitle,
				ConfirmDescription: e.Payload.ConfirmDescription,
			},
		}
	case pubsub.Event[proto.QuestionNotification]:
		return pubsub.Event[question.Notification]{
			Type: e.Type,
			Payload: question.Notification{
				BatchID: e.Payload.BatchID,
			},
		}
	case pubsub.Event[proto.PinentryPromptRequest]:
		return pubsub.Event[pinentry.PromptRequest]{
			Type: e.Type,
			Payload: pinentry.PromptRequest{
				ID:     e.Payload.ID,
				Prompt: e.Payload.Prompt,
				Key: pinentry.Key{
					CardNumber:  e.Payload.Key.CardNumber,
					KeyID:       e.Payload.Key.KeyID,
					Fingerprint: e.Payload.Key.Fingerprint,
					Holder:      e.Payload.Key.Holder,
				},
				Kind:       pinentry.Kind(e.Payload.Kind),
				RetryCount: e.Payload.RetryCount,
				Error:      e.Payload.Error,
			},
		}
	case pubsub.Event[proto.PinentryNotification]:
		return pubsub.Event[pinentry.Notification]{
			Type: e.Type,
			Payload: pinentry.Notification{
				RequestID: e.Payload.RequestID,
			},
		}
	case pubsub.Event[proto.SSHPromptRequest]:
		return pubsub.Event[sshaskpass.PromptRequest]{
			Type: e.Type,
			Payload: sshaskpass.PromptRequest{
				ID:      e.Payload.ID,
				Prompt:  e.Payload.Prompt,
				KeyInfo: e.Payload.KeyInfo,
				Kind:    sshaskpass.Kind(e.Payload.Kind),
				Title:   e.Payload.Title,
				Message: e.Payload.Message,
			},
		}
	case pubsub.Event[proto.SSHNotification]:
		return pubsub.Event[sshaskpass.Notification]{
			Type: e.Type,
			Payload: sshaskpass.Notification{
				RequestID: e.Payload.RequestID,
			},
		}
	case pubsub.Event[proto.Message]:
		return pubsub.Event[message.Message]{
			Type:    e.Type,
			Payload: protoToMessage(e.Payload),
		}
	case pubsub.Event[proto.Session]:
		return pubsub.Event[session.Session]{
			Type:    e.Type,
			Payload: protoToSession(e.Payload),
		}
	case pubsub.Event[proto.File]:
		return pubsub.Event[history.File]{
			Type:    e.Type,
			Payload: protoToFile(e.Payload),
		}
	case pubsub.Event[proto.AgentEvent]:
		n := notify.Notification{
			SessionID:    e.Payload.SessionID,
			SessionTitle: e.Payload.SessionTitle,
			RunID:        e.Payload.RunID,
			Type:         notify.Type(e.Payload.Type),
			ProviderID:   e.Payload.ProviderID,
			AWSSOCommand: e.Payload.AWSSOCommand,
			AWSSOURL:     e.Payload.AWSSOURL,
			Progress:     e.Payload.Progress,
			Done:         e.Payload.Done,
		}
		if e.Payload.Error != nil {
			n.Message = e.Payload.Error.Error()
		}
		return pubsub.Event[notify.Notification]{
			Type:    e.Type,
			Payload: n,
		}
	case pubsub.Event[proto.RunComplete]:
		// Translate the wire-level proto.RunComplete back into the
		// agent's domain notify.RunComplete. The TUI ends its pending
		// turn and clears its busy probe on it.
		complete := notify.RunComplete{
			SessionID: e.Payload.SessionID,
			RunID:     e.Payload.RunID,
			MessageID: e.Payload.MessageID,
			Text:      e.Payload.Text,
			Error:     e.Payload.Error,
			Cancelled: e.Payload.Cancelled,
		}
		// A prompt that never ran goes back to whoever sent it.
		if denied := e.Payload.Denied; denied != nil && denied.ClientID == w.client.ClientID() {
			complete.Denied = &notify.DeniedPrompt{ClientID: denied.ClientID, Prompt: denied.Prompt}
			w.mu.RLock()
			if w.attached.sessionID == complete.SessionID && w.attached.prompt == denied.Prompt {
				complete.Denied.Attachments = w.attached.attachments
			}
			w.mu.RUnlock()
		}
		return pubsub.Event[notify.RunComplete]{Type: e.Type, Payload: complete}
	case pubsub.Event[proto.PluginNotice]:
		return pubsub.Event[lua.Notify]{
			Type: e.Type,
			Payload: lua.Notify{
				Plugin:  e.Payload.Plugin,
				Text:    e.Payload.Text,
				Level:   lua.Level(e.Payload.Level),
				TTL:     time.Duration(e.Payload.DurationMs) * time.Millisecond,
				Desktop: e.Payload.Desktop,
			},
		}
	case pubsub.Event[proto.SkillsEvent]:
		states := protoToSkillStates(e.Payload.States)
		if w.skills != nil {
			w.skills.SetLatestStates(states)
		}
		return pubsub.Event[skills.Event]{
			Type:    e.Type,
			Payload: skills.Event{States: states},
		}
	case pubsub.Event[proto.UpdateAvailable]:
		return app.UpdateAvailableMsg{
			CurrentVersion: e.Payload.CurrentVersion,
			LatestVersion:  e.Payload.LatestVersion,
			IsDevelopment:  e.Payload.IsDevelopment,
		}
	case pubsub.Event[proto.HostThemeState]:
		theme := e.Payload.Theme
		if e.Type == pubsub.DeletedEvent {
			theme = nil
		}
		return HostThemeEvent{Theme: theme}
	case pubsub.Event[proto.LSPHostState]:
		// Which application shares its language servers only matters to
		// the server: the servers' states arrive as LSP events.
		return nil
	case pubsub.Event[proto.PermissionModeEvent]:
		// Keep the cached workspace in sync so PermissionMode() never goes
		// stale when another client or the server changes the mode.
		w.mu.Lock()
		w.ws.PermissionMode = e.Payload.Mode
		w.unsentMode = ""
		w.mu.Unlock()
		mode, _ := proto.ProtoModeToPermission(e.Payload.Mode)
		return pubsub.Event[permission.ModeChangedEvent]{
			Type:    e.Type,
			Payload: permission.ModeChangedEvent{Mode: mode},
		}
	case pubsub.Event[proto.HostCall]:
		// For the client hosting the session's tools, which handles it.
		return e
	case pubsub.Event[proto.ClientSession]:
		// Which session each client views is for host applications; the
		// TUI does not show it.
		return nil
	case pubsub.Event[proto.PromptQueue]:
		// The TUI fetches the queue itself, as it does without a server.
		return nil
	case pubsub.Event[proto.Terminal]:
		// The server runs terminals for clients that cannot; the TUI shows
		// the ones it runs itself.
		return nil
	default:
		slog.Warn("Unknown event type in translateEvent", "type", fmt.Sprintf("%T", ev))
		return nil
	}
}

func protoToMCPEventType(t proto.MCPEventType) mcp.EventType {
	switch t {
	case proto.MCPEventStateChanged:
		return mcp.EventStateChanged
	case proto.MCPEventToolsListChanged:
		return mcp.EventToolsListChanged
	case proto.MCPEventPromptsListChanged:
		return mcp.EventPromptsListChanged
	case proto.MCPEventResourcesListChanged:
		return mcp.EventResourcesListChanged
	case proto.MCPEventChannelMessage:
		return mcp.EventChannelMessage
	default:
		return mcp.EventStateChanged
	}
}

// protoToSession converts a wire-level proto.Session into the domain
// session.Session. Fields that exist only on the wire (computed-on-read
// signals like IsBusy, and any future presence counters) are
// intentionally dropped here: session.Session models persisted state,
// not transient runtime signals. UI features that need those signals
// should either extend session.Session or read them from the proto
// payload directly before this conversion runs.
func protoToSession(s proto.Session) session.Session {
	return session.Session{
		ID:               s.ID,
		ParentSessionID:  s.ParentSessionID,
		Title:            s.Title,
		SummaryMessageID: s.SummaryMessageID,
		MessageCount:     s.MessageCount,
		PromptTokens:     s.PromptTokens,
		CompletionTokens: s.CompletionTokens,
		EstimatedUsage:   s.EstimatedUsage,
		Cost:             s.Cost,
		Todos:            protoToTodos(s.Todos),
		Channel:          s.Channel,
		CreatedAt:        s.CreatedAt,
		UpdatedAt:        s.UpdatedAt,
	}
}

func protoToTodos(todos []proto.Todo) []session.Todo {
	if len(todos) == 0 {
		return nil
	}
	out := make([]session.Todo, len(todos))
	for i, t := range todos {
		out[i] = session.Todo{
			Content:    t.Content,
			Status:     session.TodoStatus(t.Status),
			ActiveForm: t.ActiveForm,
		}
	}
	return out
}

func protoToFile(f proto.File) history.File {
	return history.File{
		ID:        f.ID,
		SessionID: f.SessionID,
		Path:      f.Path,
		Content:   f.Content,
		Version:   f.Version,
		CreatedAt: f.CreatedAt,
		UpdatedAt: f.UpdatedAt,
	}
}

func protoToMessage(m proto.Message) message.Message {
	msg := message.Message{
		ID:                      m.ID,
		SessionID:               m.SessionID,
		Role:                    message.MessageRole(m.Role),
		Model:                   m.Model,
		ModelName:               m.ModelName,
		Provider:                m.Provider,
		PrismModelID:            m.PrismModelID,
		PrismModelName:          m.PrismModelName,
		PrismModelEffortID:      m.PrismModelEffortID,
		PrismModelEffortName:    m.PrismModelEffortName,
		PrismHypercreditSavings: m.PrismHypercreditSavings,
		PrismDollarSavings:      m.PrismDollarSavings,
		RouterName:              m.RouterName,
		RouteName:               m.RouteName,
		CreatedAt:               m.CreatedAt,
		UpdatedAt:               m.UpdatedAt,
		IsSummaryMessage:        m.IsSummaryMessage,
	}

	for _, p := range m.Parts {
		switch v := p.(type) {
		case proto.TextContent:
			msg.Parts = append(msg.Parts, message.TextContent{Text: v.Text, Hidden: v.Hidden})
		case proto.ReasoningContent:
			msg.Parts = append(msg.Parts, message.ReasoningContent{
				Thinking:   v.Thinking,
				Signature:  v.Signature,
				StartedAt:  v.StartedAt,
				FinishedAt: v.FinishedAt,
			})
		case proto.ToolCall:
			msg.Parts = append(msg.Parts, message.ToolCall{
				ID:          v.ID,
				Name:        v.Name,
				Input:       v.Input,
				Finished:    v.Finished,
				StartedAtMs: v.StartedAtMs,
			})
		case proto.ToolResult:
			msg.Parts = append(msg.Parts, message.ToolResult{
				ToolCallID:   v.ToolCallID,
				Name:         v.Name,
				Content:      v.Content,
				Data:         v.Data,
				MIMEType:     v.MIMEType,
				Metadata:     v.Metadata,
				IsError:      v.IsError,
				Outcome:      message.ToolResultOutcome(v.Outcome),
				FinishedAtMs: v.FinishedAtMs,
			})
		case proto.Finish:
			msg.Parts = append(msg.Parts, message.Finish{
				Reason:  message.FinishReason(v.Reason),
				Time:    v.Time,
				Message: v.Message,
				Details: v.Details,
			})
		case proto.ImageURLContent:
			msg.Parts = append(msg.Parts, message.ImageURLContent{URL: v.URL, Detail: v.Detail})
		case proto.BinaryContent:
			msg.Parts = append(msg.Parts, message.BinaryContent{Path: v.Path, MIMEType: v.MIMEType, Data: v.Data})
		case proto.ShellCommand:
			msg.Parts = append(msg.Parts, message.ShellCommand{
				Command:  v.Command,
				Output:   v.Output,
				ExitCode: v.ExitCode,
			})
		case proto.SubAgentReport:
			msg.Parts = append(msg.Parts, message.SubAgentReport{
				Label:  v.Label,
				Output: v.Output,
				Failed: v.Failed,
				Model:  v.Model,
				Job:    v.Job,
			})
		case proto.Card:
			msg.Parts = append(msg.Parts, message.Card{Kind: v.Kind, Data: v.Data})
		}
	}

	return msg
}

func protoToMessages(msgs []proto.Message) []message.Message {
	out := make([]message.Message, len(msgs))
	for i, m := range msgs {
		out[i] = protoToMessage(m)
	}
	return out
}

func protoToFiles(files []proto.File) []history.File {
	out := make([]history.File, len(files))
	for i, f := range files {
		out[i] = protoToFile(f)
	}
	return out
}

// protoToSkillStates reconstructs internal skill state slices from
// their wire representation. Non-empty Error strings are turned into
// synthetic error values; the TUI never type-asserts on Err.
func protoToSkillStates(in []proto.SkillState) []*skills.SkillState {
	if len(in) == 0 {
		return nil
	}
	out := make([]*skills.SkillState, len(in))
	for i, s := range in {
		state := &skills.SkillState{
			Name:  s.Name,
			Path:  s.Path,
			State: skills.DiscoveryState(s.State),
		}
		if s.Error != "" {
			state.Err = errors.New(s.Error)
		}
		out[i] = state
	}
	return out
}

func protoQuestionsToDomain(qs []proto.QuestionItem) []question.Question {
	if len(qs) == 0 {
		return nil
	}
	out := make([]question.Question, len(qs))
	for i, q := range qs {
		choices := make([]question.Choice, len(q.Choices))
		for j, c := range q.Choices {
			choices[j] = question.Choice{
				ID:          c.ID,
				Label:       c.Label,
				Description: c.Description,
			}
		}
		out[i] = question.Question{
			ID:          q.ID,
			Type:        question.Type(q.Type),
			Label:       q.Label,
			Text:        q.Question,
			Description: q.Description,
			Choices:     choices,
		}
	}
	return out
}

// Plugins implements [Workspace]: they run on the server.
func (w *ClientWorkspace) Plugins() *lua.Manager { return nil }

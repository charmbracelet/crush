package backend

import (
	"context"
	"iter"
	"log/slog"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"

	mcptools "github.com/charmbracelet/crush/internal/agent/tools/mcp"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lsp"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/pinentry"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	"github.com/charmbracelet/crush/internal/sshaskpass"
)

// SubscribeClientSessions returns a per-caller channel of the session
// changes of the clients of a workspace.
func (b *Backend) SubscribeClientSessions(ctx context.Context, workspaceID string) (<-chan pubsub.Event[proto.ClientSession], error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	return ws.clientSessionBroker().Subscribe(ctx), nil
}

// SubscribeEvents returns a per-caller event channel for a workspace.
// Each caller receives all events; multiple callers do not compete.
func (b *Backend) SubscribeEvents(ctx context.Context, workspaceID string) (<-chan pubsub.Event[tea.Msg], error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return ws.Events(ctx), nil
}

// SubscribeEventsWithOverflow is like [Backend.SubscribeEvents], but also
// returns a channel that is closed the first time an event is dropped for
// this caller because it fell behind. Client event streams use it to end
// the stream rather than leave a gap.
func (b *Backend) SubscribeEventsWithOverflow(ctx context.Context, workspaceID string) (<-chan pubsub.Event[tea.Msg], <-chan struct{}, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, nil, err
	}

	events, overflow := ws.EventsWithOverflow(ctx)
	return events, overflow, nil
}

// RootSessionID resolves sessionID to its top-level session by walking
// the parent chain. Subagent sessions (created by the agent tool or
// agentic fetch) carry derived IDs; their interactive prompts are
// scoped to the top-level session a user can actually view. A session
// with no parent resolves to itself. The sessionID is returned
// unchanged alongside any error, so callers can fall back to the
// unresolved ID. Successful resolutions are memoized on the workspace:
// parentage is fixed at creation, so cached entries never go stale.
func (b *Backend) RootSessionID(ctx context.Context, workspaceID, sessionID string) (string, error) {
	if sessionID == "" {
		return sessionID, nil
	}
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return sessionID, err
	}
	return rootSessionID(ctx, ws, sessionID)
}

// rootSessionID is the workspace-resolved variant of
// [Backend.RootSessionID]. Workspaces without an app (synthetic test
// workspaces) treat every session as top-level.
func rootSessionID(ctx context.Context, ws *Workspace, sessionID string) (string, error) {
	if sessionID == "" || ws.App == nil {
		return sessionID, nil
	}
	return ws.roots.Resolve(ctx, ws.Sessions, sessionID)
}

// scopePermissionPrompts makes the workspace's permission requests wait
// only for earlier requests of the same top-level session, instead of
// every earlier request in the workspace. A prompt only reaches the
// clients viewing its top-level session, so one that nobody answers
// would otherwise hold back every other session's prompts, unseen by
// the clients waiting on them. Sub-agent prompts still wait for their
// top-level session's, since the same viewers answer them one at a
// time.
func scopePermissionPrompts(ws *Workspace) {
	if ws.App == nil || ws.Permissions == nil {
		return
	}
	ws.Permissions.SetSessionScope(func(ctx context.Context, sessionID string) string {
		root, _ := rootSessionID(ctx, ws, sessionID)
		return root
	})
}

// credentialPrompts returns the workspace's ssh and gpg prompt services, nil without an app.
func (ws *Workspace) credentialPrompts() (*sshaskpass.Prompts, *pinentry.Prompts) {
	if ws.App == nil {
		return nil, nil
	}
	return ws.SSHPrompts, ws.PinentryPrompts
}

// scopeCredentialPrompts makes the workspace's credential prompts fail fast unless a TUI is attached,
// and its MCP sign-in prompts unless a TUI or the calling session's host shows them.
func scopeCredentialPrompts(ws *Workspace) {
	ssh, gpg := ws.credentialPrompts()
	ssh.SetCanAnswer(ws.hasPromptClient)
	gpg.SetCanAnswer(ws.hasPromptClient)
	if ws.App != nil && ws.MCPManager != nil {
		ws.MCPManager.SetCanSignIn(ws.signInSession)
	}
}

// PendingPromptEvents returns the workspace's prompts that wait for an answer as events, for a newly attached client.
func (b *Backend) PendingPromptEvents(workspaceID string) ([]any, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	ssh, gpg := ws.credentialPrompts()
	var events []any
	for _, req := range ssh.Pending() {
		events = append(events, pubsub.Event[sshaskpass.PromptRequest]{Type: pubsub.CreatedEvent, Payload: req})
	}
	for _, req := range gpg.Pending() {
		events = append(events, pubsub.Event[pinentry.PromptRequest]{Type: pubsub.CreatedEvent, Payload: req})
	}
	for _, ev := range pendingSessionPrompts(ws) {
		events = append(events, ev)
	}
	return events, nil
}

// pendingSessionPrompts yields the permission requests and question batches
// that wait for an answer as events, with the session each belongs to.
func pendingSessionPrompts(ws *Workspace) iter.Seq2[string, any] {
	return func(yield func(string, any) bool) {
		if ws.App == nil {
			return
		}
		// The individual services are nil on workspaces with a stubbed app
		// (tests); treat those as having no pending prompts.
		if ws.Permissions != nil {
			for _, req := range ws.Permissions.ActiveRequests() {
				if !yield(req.SessionID, pubsub.Event[permission.PermissionRequest]{Type: pubsub.CreatedEvent, Payload: req}) {
					return
				}
			}
		}
		if ws.Questions != nil {
			for _, req := range ws.Questions.Pending() {
				if !yield(req.SessionID, pubsub.Event[question.Request]{Type: pubsub.CreatedEvent, Payload: req}) {
					return
				}
			}
		}
	}
}

// republishPendingPrompts re-publishes the workspace's pending
// permission requests and question batches when their session matches
// the one a client just switched to. Without this, a prompt raised while
// nobody viewed the session would remain invisible — and therefore
// unanswerable — until the run was cancelled. Delivery is still scoped
// by the per-client SSE filter, so only the session's viewers (re)see
// the prompt.
func (b *Backend) republishPendingPrompts(ctx context.Context, ws *Workspace, sessionID string) {
	for promptSessionID, ev := range pendingSessionPrompts(ws) {
		if b.sessionMatches(ctx, ws, promptSessionID, sessionID) {
			ws.SendEvent(ev)
		}
	}
}

// sessionMatches reports whether an event scoped to eventSessionID
// belongs to the given (top-level) session, either directly or through
// the event session's ancestry. Resolution failures fail closed here:
// the caller simply refrains from re-publishing.
func (b *Backend) sessionMatches(ctx context.Context, ws *Workspace, eventSessionID, sessionID string) bool {
	if eventSessionID == sessionID {
		return true
	}
	root, err := rootSessionID(ctx, ws, eventSessionID)
	if err != nil {
		slog.Debug("Failed to resolve root session", "session_id", eventSessionID, "error", err)
		return false
	}
	return root == sessionID
}

// GetLSPStates returns the state of all LSP clients.
func (b *Backend) GetLSPStates(workspaceID string) (map[string]lsp.ClientInfo, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return ws.LSPManager.States(), nil
}

// GetLSPDiagnostics returns diagnostics for a specific LSP client in
// the workspace.
func (b *Backend) GetLSPDiagnostics(workspaceID, lspName string) (any, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	for name, client := range ws.LSPManager.Clients().Seq2() {
		if name == lspName {
			return client.GetDiagnostics(), nil
		}
	}

	// GetLSPStates also lists servers that are no longer running (failed
	// init or stopped), so callers iterate over names this manager does
	// not hold. Report those as having no diagnostics, like the local
	// workspace does, instead of a 404.
	if _, ok := ws.LSPManager.State(lspName); ok {
		return map[protocol.DocumentURI][]protocol.Diagnostic{}, nil
	}

	return nil, ErrLSPClientNotFound
}

// GetLSPDiagnosticCounts returns the number of diagnostics a specific LSP
// client in the workspace reports, by severity. It answers from the
// client's cached counts, so callers that only show totals need not copy
// and transfer every diagnostic. Names are resolved like
// GetLSPDiagnostics.
func (b *Backend) GetLSPDiagnosticCounts(workspaceID, lspName string) (lsp.DiagnosticCounts, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return lsp.DiagnosticCounts{}, err
	}

	for name, client := range ws.LSPManager.Clients().Seq2() {
		if name == lspName {
			return client.GetDiagnosticCounts(), nil
		}
	}

	if _, ok := ws.LSPManager.State(lspName); ok {
		return lsp.DiagnosticCounts{}, nil
	}

	return lsp.DiagnosticCounts{}, ErrLSPClientNotFound
}

// GetWorkspaceConfig returns the workspace-level configuration with its secrets redacted for clients.
func (b *Backend) GetWorkspaceConfig(workspaceID string) (*config.Config, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return ws.Cfg.Config().Redacted(), nil
}

// GetWorkspaceProviders returns the configured providers for a
// workspace.
func (b *Backend) GetWorkspaceProviders(workspaceID string) (any, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	providers, _ := config.Providers(ws.Cfg.Config())
	return providers, nil
}

// LSPStart starts an LSP server for the given path.
func (b *Backend) LSPStart(ctx context.Context, workspaceID, path string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	if path == "" {
		return ErrPathRequired
	}

	ws.LSPManager.Start(ctx, path)
	return nil
}

// LSPStopAll stops all LSP servers for a workspace.
func (b *Backend) LSPStopAll(ctx context.Context, workspaceID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	ws.LSPManager.StopAll(ctx)
	return nil
}

// MCPGetStates returns the current state of a workspace's MCP clients.
func (b *Backend) MCPGetStates(workspaceID string) (map[string]mcptools.ClientInfo, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	return ws.MCPManager.GetStates(), nil
}

// MCPRefreshPrompts refreshes prompts for a workspace's named MCP client.
func (b *Backend) MCPRefreshPrompts(ctx context.Context, workspaceID, name string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	return ws.MCPManager.RefreshPrompts(ctx, name)
}

// MCPRefreshResources refreshes resources for a workspace's named MCP
// client.
func (b *Backend) MCPRefreshResources(ctx context.Context, workspaceID, name string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	return ws.MCPManager.RefreshResources(ctx, name)
}

// MCPPendingAuth returns the MCP servers awaiting OAuth authentication,
// for clients that need to prompt the user. workspaceID selects the
// workspace whose config provides the server URLs.
func (b *Backend) MCPPendingAuth(workspaceID string) ([]mcptools.PendingAuthServer, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	return ws.MCPManager.PendingAuthMCPs(), nil
}

// MCPAuthURL returns the current OAuth authorization URL for a
// workspace's named server, if a flow is in progress.
func (b *Backend) MCPAuthURL(workspaceID, name string) (string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return "", err
	}
	return ws.MCPManager.MCPAuthURL(name), nil
}

// MCPAuthenticate runs the OAuth flow for a named MCP server with the
// local browser suppressed: the authorization URL is exposed via
// MCPAuthURL/MCPPendingAuth for the calling client to open on the user's
// machine. The call blocks until the flow completes, fails, or ctx is
// cancelled. workspaceID selects the workspace whose config drives the
// flow.
func (b *Backend) MCPAuthenticate(ctx context.Context, workspaceID, name string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	finish, cancel, err := ws.MCPManager.BeginAuth(name)
	if err != nil {
		return err
	}
	defer cancel()
	return finish(ctx)
}

// MCPDeclineAuth tells a workspace's MCP server that the user will not sign
// in, so calls stop waiting for it, or leaves asking them to another client.
func (b *Backend) MCPDeclineAuth(workspaceID string, req proto.MCPDeclineAuthRequest) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if req.Release {
		ws.MCPManager.ReleaseAuth(req.Name, req.ID)
	} else {
		ws.MCPManager.DeclineAuth(req.Name, req.ID)
	}
	return nil
}

// MCPFinishAuth ends the OAuth flow that MCPAuthenticate runs for a named
// MCP server with the address the user's browser was sent to. A client calls
// it when that browser runs on another machine than this server.
func (b *Backend) MCPFinishAuth(workspaceID, name, address string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	return ws.MCPManager.FinishAuth(name, address)
}

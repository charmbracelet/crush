package acp

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/backend"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/lua"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/question"
	sess "github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
)

// crush is the Crush the client talks to: one in this process, or a
// Crush server shared with other front ends.
type crush interface {
	// Open opens, or joins, the project in the directory args names.
	Open(ctx context.Context, args proto.Workspace) (project, error)
	// Close lets go of everything Open opened.
	Close(ctx context.Context) error
}

// project is one project open in Crush, and everything ACP does with it.
type project interface {
	// ID identifies the project: two directories naming one project
	// give the same ID.
	ID() string
	Path() string
	// Shared reports that other front ends may answer the project's
	// permission prompts and questions.
	Shared() bool

	// Events follows the project's events, as pubsub.Event values of
	// Crush's own types. lost is closed once events were dropped; the
	// caller then calls Events again.
	Events(ctx context.Context) (events <-chan any, lost <-chan struct{}, err error)

	// OnReconnect has fn called when Crush may have lost what this client
	// set for its sessions, as after a server restart. It must be called
	// before Events.
	OnReconnect(fn func())

	Config() *config.Config
	// Configured reports that a model provider is configured, reading
	// the config again first when none is.
	Configured(ctx context.Context) bool
	// InitAgent makes the agent ready to take prompts. With
	// askQuestions, a new agent gets the question tool.
	InitAgent(ctx context.Context, askQuestions bool) error
	// RemoveGlobalConfig removes a key from the user's global config.
	RemoveGlobalConfig(ctx context.Context, key string) error
	PermissionMode() permission.PermissionMode
	SetPermissionMode(ctx context.Context, mode permission.PermissionMode) error

	CreateSession(ctx context.Context, title string) (sess.Session, error)
	// GetSession fails with errNoSession for a session that does not
	// exist.
	GetSession(ctx context.Context, id string) (sess.Session, error)
	ListSessions(ctx context.Context) ([]sess.Session, error)
	DeleteSession(ctx context.Context, id string) error
	ListMessages(ctx context.Context, sessionID string) ([]message.Message, error)
	ParseAgentToolSessionID(id string) (messageID, toolCallID string, ok bool)

	SendMessage(ctx context.Context, msg proto.AgentMessage) error
	CancelSession(ctx context.Context, sessionID string) error
	// CancelOwnRuns cancels only the runs this client started in a
	// session, not those of other front ends on it.
	CancelOwnRuns(ctx context.Context, sessionID string) error
	AgentSession(ctx context.Context, sessionID string) (proto.AgentSession, error)
	SetSessionModel(ctx context.Context, sessionID string, model config.SelectedModel) error

	// SetSessionMCP sets the MCP servers the client added for a session,
	// by the names it gave them. Sessions adding the same server share
	// one copy of it.
	SetSessionMCP(ctx context.Context, sessionID string, servers map[string]config.MCPConfig) error
	// SetSessionContext sets what the client set for a session beyond its
	// working directory and Crush's own instructions.
	SetSessionContext(ctx context.Context, sessionID string, sc config.SessionContext) error
	// SetSessionHost makes the client the host of a session's tools for
	// what it offered, or for nothing when h is nil.
	SetSessionHost(ctx context.Context, sessionID string, h *host) error
	// AnswerHost answers a host call Crush made over its server.
	AnswerHost(ctx context.Context, callID string, res proto.HostResult) error
	// HostOutput passes on the output of a command Crush asked to stream.
	HostOutput(ctx context.Context, callID, chunk string) error
	MCPPrompts(ctx context.Context, sessionID string) ([]proto.MCPPrompt, error)
	// MCPPendingAuth names the MCP servers waiting for the user to sign
	// in, MCPAuthenticate signs in to one without opening a browser, and
	// MCPAuthURL is the link of a sign-in under way.
	MCPPendingAuth(ctx context.Context) ([]string, error)
	MCPAuthenticate(ctx context.Context, name string) error
	MCPAuthURL(ctx context.Context, name string) string
	MCPPrompt(ctx context.Context, clientID, promptID string, args map[string]string) (string, error)
	Skills(ctx context.Context) ([]skills.CatalogEntry, error)
	// CustomCommands lists the user's and the project's custom commands.
	CustomCommands(ctx context.Context) ([]commands.CustomCommand, error)

	// PermissionPending reports whether the permission request is still
	// waiting for an answer.
	PermissionPending(id string) bool
	// AnswerPermission resolves a permission request.
	AnswerPermission(ctx context.Context, req permission.PermissionRequest, action proto.PermissionAction)
	QuestionPending(id string) bool
	AnswerQuestion(ctx context.Context, batchID string, answers []question.Answer)
	CancelQuestion(ctx context.Context, batchID string)
}

// errNoSession reports that a session does not exist.
var errNoSession = errors.New("no such session")

// local is a Crush in this process, which ACP alone uses.
type local struct {
	b        *backend.Backend
	clientID string
}

// newBackend makes the backend a local crush runs its projects on. Tests
// wrap it to reach the backends they start.
var newBackend = func(ctx context.Context, cfg *config.ConfigStore) *backend.Backend {
	// No address: this process holds its projects' data, not as a server.
	return backend.New(ctx, cfg, "", func() {})
}

func newLocal(ctx context.Context, cfg *config.ConfigStore, clientID string) *local {
	b := newBackend(ctx, cfg)
	b.DisableIdleShutdown()
	return &local{b: b, clientID: clientID}
}

func (l *local) Open(_ context.Context, args proto.Workspace) (project, error) {
	args.ClientID = l.clientID
	args.IdlePlugins = true // See [localProject.Events].
	ws, _, err := l.b.CreateWorkspace(args)
	if err != nil {
		return nil, err
	}
	// Attaching turns the creation hold into a stream, so the workspace
	// stays up until teardown.
	if err := l.b.AttachClient(ws.ID, l.clientID); err != nil {
		return nil, err
	}
	return &localProject{b: l.b, ws: ws}, nil
}

func (l *local) Close(ctx context.Context) error {
	return l.b.ShutdownWorkspaces(ctx)
}

// localProject is a project of a [local] Crush.
type localProject struct {
	b  *backend.Backend
	ws *backend.Workspace
}

func (p *localProject) ID() string   { return p.ws.ID }
func (p *localProject) Path() string { return p.ws.Path }
func (p *localProject) Shared() bool { return false }

func (p *localProject) Events(ctx context.Context) (<-chan any, <-chan struct{}, error) {
	events, lost, err := p.b.SubscribeEventsWithOverflow(ctx, p.ws.ID)
	if err != nil {
		return nil, nil, err
	}
	if !p.ws.Plugins.Started() {
		// Now that somebody hears what they say.
		p.ws.Plugins.Start()
		if n, failed := p.ws.Plugins.Failure(); failed {
			p.ws.SendEvent(pubsub.Event[lua.Notify]{Type: pubsub.CreatedEvent, Payload: n})
		}
	}
	out := make(chan any)
	go func() {
		defer close(out)
		for ev := range events {
			select {
			case out <- ev.Payload:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, lost, nil
}

// OnReconnect has nothing to do: Crush in this process is never lost.
func (p *localProject) OnReconnect(func()) {}

func (p *localProject) Config() *config.Config { return p.ws.Cfg.Config() }

func (p *localProject) Configured(ctx context.Context) bool {
	if signedIn(p.ws.Cfg.Config()) {
		return true
	}
	if err := p.ws.Cfg.ReloadFromDisk(ctx); err != nil {
		slog.Warn("Failed to reload config", "error", err)
	}
	return signedIn(p.ws.Cfg.Config())
}

func (p *localProject) InitAgent(ctx context.Context, askQuestions bool) error {
	if askQuestions {
		return p.b.InitAskingAgent(ctx, p.ws.ID)
	}
	return p.b.InitAgent(ctx, p.ws.ID, false)
}

func (p *localProject) RemoveGlobalConfig(_ context.Context, key string) error {
	return p.b.RemoveConfigField(p.ws.ID, config.ScopeGlobal, key)
}

func (p *localProject) PermissionMode() permission.PermissionMode {
	return p.ws.Permissions.PermissionMode()
}

func (p *localProject) SetPermissionMode(_ context.Context, mode permission.PermissionMode) error {
	return p.b.SetPermissionMode(p.ws.ID, mode)
}

func (p *localProject) CreateSession(ctx context.Context, title string) (sess.Session, error) {
	return p.b.CreateSession(ctx, p.ws.ID, title)
}

func (p *localProject) GetSession(ctx context.Context, id string) (sess.Session, error) {
	cs, err := p.b.GetSession(ctx, p.ws.ID, id)
	if errors.Is(err, sql.ErrNoRows) {
		return sess.Session{}, errNoSession
	}
	return cs, err
}

func (p *localProject) ListSessions(ctx context.Context) ([]sess.Session, error) {
	return p.b.ListSessions(ctx, p.ws.ID)
}

func (p *localProject) DeleteSession(ctx context.Context, id string) error {
	return p.b.DeleteSession(ctx, p.ws.ID, id)
}

func (p *localProject) ListMessages(ctx context.Context, sessionID string) ([]message.Message, error) {
	return p.b.ListSessionMessages(ctx, p.ws.ID, sessionID)
}

func (p *localProject) ParseAgentToolSessionID(id string) (string, string, bool) {
	return p.ws.Sessions.ParseAgentToolSessionID(id)
}

func (p *localProject) SendMessage(_ context.Context, msg proto.AgentMessage) error {
	return p.b.SendMessage(p.ws.ID, msg)
}

func (p *localProject) CancelSession(_ context.Context, sessionID string) error {
	return p.b.CancelSession(p.ws.ID, sessionID)
}

// CancelOwnRuns cancels the session's runs, which are all this client's.
func (p *localProject) CancelOwnRuns(ctx context.Context, sessionID string) error {
	return p.CancelSession(ctx, sessionID)
}

func (p *localProject) AgentSession(ctx context.Context, sessionID string) (proto.AgentSession, error) {
	return p.b.GetAgentSession(ctx, p.ws.ID, sessionID)
}

func (p *localProject) SetSessionModel(ctx context.Context, sessionID string, model config.SelectedModel) error {
	return p.b.SetSessionModel(ctx, p.ws.ID, sessionID, model)
}

func (p *localProject) SetSessionMCP(_ context.Context, sessionID string, servers map[string]config.MCPConfig) error {
	return p.b.SetSessionMCP(p.ws.ID, sessionID, servers)
}

func (p *localProject) SetSessionContext(_ context.Context, sessionID string, sc config.SessionContext) error {
	return p.b.SetSessionContext(p.ws.ID, sessionID, sc)
}

func (p *localProject) SetSessionHost(_ context.Context, sessionID string, h *host) error {
	if h == nil {
		tools.SetHost(sessionID, nil)
		return nil
	}
	tools.SetHost(sessionID, h)
	return nil
}

// AnswerHost has nothing to answer: Crush in this process calls the
// session's host directly.
func (p *localProject) AnswerHost(context.Context, string, proto.HostResult) error { return nil }

func (p *localProject) HostOutput(context.Context, string, string) error { return nil }

func (p *localProject) MCPPendingAuth(context.Context) ([]string, error) {
	pending, err := p.b.MCPPendingAuth(p.ws.ID)
	names := make([]string, 0, len(pending))
	for _, s := range pending {
		names = append(names, s.Name)
	}
	return names, err
}

func (p *localProject) MCPAuthenticate(ctx context.Context, name string) error {
	return p.b.MCPAuthenticate(ctx, p.ws.ID, name)
}

func (p *localProject) MCPAuthURL(_ context.Context, name string) string {
	link, err := p.b.MCPAuthURL(p.ws.ID, name)
	if err != nil {
		return ""
	}
	return link
}

func (p *localProject) MCPPrompts(_ context.Context, sessionID string) ([]proto.MCPPrompt, error) {
	return p.b.ListSessionMCPPrompts(p.ws.ID, sessionID)
}

func (p *localProject) MCPPrompt(_ context.Context, clientID, promptID string, args map[string]string) (string, error) {
	return p.b.GetMCPPrompt(p.ws.ID, clientID, promptID, args)
}

func (p *localProject) Skills(context.Context) ([]skills.CatalogEntry, error) {
	mgr := p.ws.Skills
	if mgr == nil {
		return nil, nil
	}
	return skills.Catalog(mgr.ActiveSkills(), mgr.ResolvedPaths(), mgr.WorkingDir()), nil
}

func (p *localProject) CustomCommands(context.Context) ([]commands.CustomCommand, error) {
	return commands.LoadCustomCommands(p.Config())
}

func (p *localProject) PermissionPending(id string) bool {
	return slices.ContainsFunc(p.ws.Permissions.ActiveRequests(), func(r permission.PermissionRequest) bool { return r.ID == id })
}

func (p *localProject) AnswerPermission(_ context.Context, req permission.PermissionRequest, action proto.PermissionAction) {
	switch action {
	case proto.PermissionAllow:
		p.ws.Permissions.Grant(req)
	case proto.PermissionAllowForSession:
		p.ws.Permissions.GrantPersistent(req)
	default:
		p.ws.Permissions.Deny(req)
	}
}

func (p *localProject) QuestionPending(id string) bool {
	return slices.ContainsFunc(p.ws.Questions.Pending(), func(r question.Request) bool { return r.ID == id })
}

func (p *localProject) AnswerQuestion(_ context.Context, batchID string, answers []question.Answer) {
	p.ws.Questions.Answer(batchID, answers)
}

func (p *localProject) CancelQuestion(_ context.Context, batchID string) {
	p.ws.Questions.Cancel(batchID)
}

// signedIn reports whether cfg has a provider that can serve a request:
// one with a credential, or one that needs none, such as a local model.
func signedIn(cfg *config.Config) bool {
	return len(cfg.UsableProviders()) > 0
}

package acp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/agent/tools/mcp"
	crushclient "github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/commands"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/message"
	"github.com/charmbracelet/crush/internal/permission"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/question"
	sess "github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/version"
	crushws "github.com/charmbracelet/crush/internal/workspace"
)

// remote is a Crush server, shared with the TUIs and other clients on it.
type remote struct {
	c       *crushclient.Client
	respawn func(context.Context) error

	mu       sync.Mutex
	projects []*remoteProject
}

func newRemote(c *crushclient.Client, respawn func(context.Context) error) *remote {
	return &remote{c: c, respawn: respawn}
}

func (r *remote) Open(ctx context.Context, args proto.Workspace) (project, error) {
	ws, err := r.c.CreateWorkspace(ctx, args)
	if err != nil {
		return nil, err
	}
	p := &remoteProject{c: r.c, path: ws.Path, reconnected: func() {}, events: make(chan any, 1024), lost: make(chan struct{}), done: make(chan struct{})}
	opts := []crushws.ClientWorkspaceOption{crushws.WithEverySession(), crushws.WithAgentInit(func(ctx context.Context) error {
		// The workspace was made anew. No prompt runs in it before its
		// agent is ready, so none runs without its session's setup.
		p.reconnected()
		return p.InitAgent(ctx, p.asking())
	})}
	if r.respawn != nil {
		opts = append(opts, crushws.WithServerRespawn(r.respawn))
	}
	p.ws = crushws.NewClientWorkspace(r.c, *ws, opts...)
	r.mu.Lock()
	r.projects = append(r.projects, p)
	r.mu.Unlock()
	return p, nil
}

// Close stops following the projects and tells the server this client is
// gone, which releases its hold on them. The projects stay open on the
// server for its other clients.
func (r *remote) Close(context.Context) error {
	r.mu.Lock()
	projects := r.projects
	r.mu.Unlock()
	for _, p := range projects {
		close(p.done)
		// This also retires the client, releasing its hold on every
		// project at once.
		p.ws.Shutdown()
	}
	return nil
}

// remoteProject is a project open on a [remote] Crush.
type remoteProject struct {
	c    *crushclient.Client
	ws   *crushws.ClientWorkspace
	path string
	// reconnected is called when the server may have lost what this
	// client set for its sessions.
	reconnected func()
	// done is closed once the project is closed.
	done chan struct{}

	mu sync.Mutex
	// watching is set once the events are followed.
	watching bool
	// askQuestions is how the agent was last made ready.
	askQuestions bool
	events       chan any
	// lost is closed when events were lost, and replaced by the next
	// call to Events.
	lost chan struct{}
	// down reports that the stream went down and lost has been closed
	// for it.
	down bool
}

func (p *remoteProject) ID() string   { return p.ws.ID() }
func (p *remoteProject) Path() string { return p.path }
func (p *remoteProject) Shared() bool { return true }

// Events follows the project's events, which the workspace reconnects to
// on its own: the stream going down loses the events published until it
// is back.
func (p *remoteProject) Events(ctx context.Context) (<-chan any, <-chan struct{}, error) {
	p.mu.Lock()
	if !p.watching {
		p.watching = true
		go p.ws.Watch(p.receive)
	}
	p.mu.Unlock()
	// A prompt sent sooner would run without its reply being seen. Watch
	// takes the lock when its first try fails, so it must be free here.
	if err := p.ws.AwaitWatch(ctx); err != nil {
		return nil, nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		p.lost = make(chan struct{})
		p.down = false
	}
	return p.events, p.lost, nil
}

// receive takes one event from the crushws. It blocks while the client
// falls behind, which makes the server close the stream once its buffer
// for this client is full: that is reported as lost events.
func (p *remoteProject) receive(msg tea.Msg) {
	if ev, ok := msg.(crushws.ConnectionEvent); ok {
		if ev.State == crushws.ConnectionRecovered {
			// The server lets go of a client that stays away, so this is
			// needed even when it did not restart.
			p.reconnected()
		}
		if ev.State == crushws.ConnectionDegraded {
			p.mu.Lock()
			if !p.down {
				p.down = true
				close(p.lost)
			}
			p.mu.Unlock()
		}
		return
	}
	select {
	case p.events <- msg:
	case <-p.done:
	}
}

func (p *remoteProject) OnReconnect(fn func()) { p.reconnected = fn }

func (p *remoteProject) asking() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.askQuestions
}

func (p *remoteProject) Config() *config.Config { return p.ws.Config() }

func (p *remoteProject) Configured(ctx context.Context) bool {
	if cfg := p.ws.Config(); cfg != nil && signedIn(cfg) {
		return true
	}
	ws, err := p.c.GetWorkspace(ctx, p.ID())
	return err == nil && ws.Config != nil && signedIn(ws.Config)
}

func (p *remoteProject) InitAgent(ctx context.Context, askQuestions bool) error {
	p.mu.Lock()
	p.askQuestions = askQuestions
	p.mu.Unlock()
	if askQuestions {
		return p.c.InitiateAskingAgent(ctx, p.ID())
	}
	return p.c.InitiateAgentProcessing(ctx, p.ID(), false)
}

func (p *remoteProject) RemoveGlobalConfig(_ context.Context, key string) error {
	return p.ws.RemoveConfigField(config.ScopeGlobal, key)
}

func (p *remoteProject) PermissionMode() permission.PermissionMode { return p.ws.PermissionMode() }

func (p *remoteProject) SetPermissionMode(ctx context.Context, mode permission.PermissionMode) error {
	return p.c.SetPermissionMode(ctx, p.ID(), proto.PermissionModeToProto(mode))
}

func (p *remoteProject) CreateSession(ctx context.Context, title string) (sess.Session, error) {
	return p.ws.CreateSession(ctx, title)
}

func (p *remoteProject) GetSession(ctx context.Context, id string) (sess.Session, error) {
	cs, err := p.ws.GetSession(ctx, id)
	if errors.Is(err, crushclient.ErrNotFound) {
		return sess.Session{}, errNoSession
	}
	return cs, err
}

func (p *remoteProject) ListSessions(ctx context.Context) ([]sess.Session, error) {
	return p.ws.ListSessions(ctx)
}

func (p *remoteProject) DeleteSession(ctx context.Context, id string) error {
	return p.ws.DeleteSession(ctx, id)
}

func (p *remoteProject) ListMessages(ctx context.Context, sessionID string) ([]message.Message, error) {
	return p.ws.ListMessages(ctx, sessionID)
}

func (p *remoteProject) ParseAgentToolSessionID(id string) (string, string, bool) {
	return p.ws.ParseAgentToolSessionID(id)
}

func (p *remoteProject) SendMessage(ctx context.Context, msg proto.AgentMessage) error {
	if msg.Headless {
		ctx = message.WithHeadless(ctx)
	}
	return p.c.SendMessage(ctx, p.ID(), msg.SessionID, msg.RunID, msg.Prompt, proto.AttachmentsToMessage(msg.Attachments)...)
}

func (p *remoteProject) CancelSession(ctx context.Context, sessionID string) error {
	return p.c.CancelAgentSession(ctx, p.ID(), sessionID)
}

func (p *remoteProject) CancelOwnRuns(ctx context.Context, sessionID string) error {
	return p.c.CancelOwnRuns(ctx, p.ID(), sessionID)
}

func (p *remoteProject) AgentSession(ctx context.Context, sessionID string) (proto.AgentSession, error) {
	info, err := p.c.GetAgentSessionInfo(ctx, p.ID(), sessionID)
	if err != nil {
		return proto.AgentSession{}, err
	}
	return *info, nil
}

func (p *remoteProject) SetSessionModel(ctx context.Context, sessionID string, model config.SelectedModel) error {
	return p.c.SetSessionModel(ctx, p.ID(), sessionID, model)
}

func (p *remoteProject) SetSessionMCP(ctx context.Context, sessionID string, servers map[string]config.MCPConfig) error {
	return p.supported(ctx, p.c.SetSessionMCP(ctx, p.ID(), sessionID, servers))
}

// supported explains an error from a server that predates what was asked
// of it.
func (p *remoteProject) supported(ctx context.Context, err error) error {
	if !errors.Is(err, crushclient.ErrUnsupported) {
		return err
	}
	server := "an older version"
	if info, verr := p.c.VersionInfo(ctx); verr == nil && info.Version != "" {
		server = info.Version
	}
	return fmt.Errorf("the running Crush server (%s) does not support this; restart it so it runs the same version as crush acp (%s)", server, version.Version)
}

func (p *remoteProject) SetSessionContext(ctx context.Context, sessionID string, sc config.SessionContext) error {
	return p.supported(ctx, p.c.SetSessionContext(ctx, p.ID(), sessionID, proto.SessionContextRequest{
		Roots:               sc.Roots,
		SystemPrompt:        sc.SystemPrompt,
		ReplaceSystemPrompt: sc.ReplaceSystemPrompt,
	}))
}

func (p *remoteProject) MCPPrompts(ctx context.Context, sessionID string) ([]proto.MCPPrompt, error) {
	return p.c.ListSessionMCPPrompts(ctx, p.ID(), sessionID)
}

func (p *remoteProject) MCPPrompt(ctx context.Context, clientID, promptID string, args map[string]string) (string, error) {
	return p.c.GetMCPPrompt(ctx, p.ID(), clientID, promptID, args)
}

func (p *remoteProject) Skills(ctx context.Context) ([]skills.CatalogEntry, error) {
	return p.ws.ListSkills(ctx)
}

func (p *remoteProject) CustomCommands(ctx context.Context) ([]commands.CustomCommand, error) {
	return p.ws.ListCustomCommands(ctx)
}

// PermissionPending asks the server, which may have resolved the request
// before the client heard of it. A server that cannot tell keeps it.
func (p *remoteProject) PermissionPending(id string) bool {
	pending, err := p.c.PendingPrompts(context.Background(), p.ID())
	return err != nil || slices.Contains(pending.Permissions, id)
}

func (p *remoteProject) AnswerPermission(ctx context.Context, req permission.PermissionRequest, action proto.PermissionAction) {
	_, _ = p.c.GrantPermission(ctx, p.ID(), proto.PermissionGrant{
		Permission: proto.PermissionRequest{
			ID:          req.ID,
			SessionID:   req.SessionID,
			ToolCallID:  req.ToolCallID,
			ToolName:    req.ToolName,
			Description: req.Description,
			Action:      req.Action,
			Path:        req.Path,
		},
		Action: action,
	})
}

// QuestionPending is [remoteProject.PermissionPending] for questions.
func (p *remoteProject) QuestionPending(id string) bool {
	pending, err := p.c.PendingPrompts(context.Background(), p.ID())
	return err != nil || slices.Contains(pending.Questions, id)
}

func (p *remoteProject) AnswerQuestion(_ context.Context, batchID string, answers []question.Answer) {
	p.ws.QuestionAnswer(batchID, answers)
}

func (p *remoteProject) CancelQuestion(_ context.Context, batchID string) {
	p.ws.QuestionCancel(batchID)
}

func (p *remoteProject) SetSessionHost(ctx context.Context, sessionID string, h *host) error {
	var ops []string
	if h != nil {
		for _, op := range h.ops() {
			ops = append(ops, string(op))
		}
	}
	err := p.c.SetSessionHost(ctx, p.ID(), sessionID, ops)
	works := func(op string) bool { return op != string(tools.HostSignIn) }
	if errors.Is(err, crushclient.ErrUnsupported) && !slices.ContainsFunc(ops, works) {
		// On an older server, calls just do not wait for a sign-in.
		return nil
	}
	return p.supported(ctx, err)
}

func (p *remoteProject) HostOutput(ctx context.Context, callID, chunk string) error {
	return p.c.HostOutput(ctx, p.ID(), callID, chunk)
}

func (p *remoteProject) AnswerHost(ctx context.Context, callID string, res proto.HostResult) error {
	return p.c.RespondHost(ctx, p.ID(), callID, res)
}

func (p *remoteProject) MCPPendingAuth(ctx context.Context) ([]mcp.PendingAuthServer, error) {
	pending, err := p.c.MCPPendingAuth(ctx, p.ID())
	servers := make([]mcp.PendingAuthServer, len(pending))
	for i, s := range pending {
		servers[i] = mcp.PendingAuthServer{ID: s.ID, Name: s.Name, URL: s.URL, Scopes: s.Scopes, Callers: s.Callers, Sessions: s.Sessions}
	}
	return servers, err
}

func (p *remoteProject) MCPDeclineAuth(ctx context.Context, req proto.MCPDeclineAuthRequest) error {
	return p.c.MCPDeclineAuth(ctx, p.ID(), req)
}

func (p *remoteProject) MCPAuthenticate(ctx context.Context, name string) error {
	err := p.c.MCPAuthenticate(ctx, p.ID(), name)
	if errors.Is(err, crushclient.ErrAuthInProgress) {
		return mcp.ErrAuthInProgress
	}
	return err
}

func (p *remoteProject) MCPAuthURL(ctx context.Context, name string) string {
	link, err := p.c.MCPAuthURL(ctx, p.ID(), name)
	if err != nil {
		return ""
	}
	return link
}

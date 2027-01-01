// Package acp runs Crush as an Agent Client Protocol (ACP) v1 agent: an
// editor starts `crush acp` and speaks JSON-RPC 2.0 with it over stdio.
//
// One ACP session is one Crush session. Sessions are grouped by the
// client's working directory: the sessions on one directory share a
// backend workspace, as the TUI and `crush run` do for a project.
package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	crushclient "github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/version"
)

// Options configures [Serve].
type Options struct {
	// Config is the configuration of the directory Crush started in. It
	// answers initialize, before any session names a directory, and
	// session/list when the client names none.
	Config *config.ConfigStore
	// DataDir overrides where each workspace keeps its data, as --data-dir
	// does. Empty means each project's own.
	DataDir string
	Debug   bool
	// PermissionMode is the mode new workspaces start in; empty means the
	// configured default.
	PermissionMode proto.WorkspacePermissionMode
	// Prompts replaces built-in prompts, as --prompt does.
	Prompts config.PromptPaths
	// Server is the Crush server to work through, shared with the other
	// front ends on it. Without one, Crush runs in this process for this
	// client alone.
	Server *crushclient.Client
	// RespawnServer starts the server again when it is gone.
	RespawnServer func(context.Context) error
}

const (
	loginMethodID = "crush-login"
	noProvider    = "No model provider is configured. Run `crush login` in a terminal, or set a provider API key such as ANTHROPIC_API_KEY or OPENAI_API_KEY, then try again."

	// shutdownTimeout bounds how long tearing down the workspaces may take
	// once the client goes away.
	shutdownTimeout = 30 * time.Second

	// restoreTimeout bounds how long setting the sessions of a project up
	// again may take after a reconnect.
	restoreTimeout = 10 * time.Second
)

// Serve speaks ACP over in and out until in closes or ctx ends, then tears
// down every workspace it opened. Nothing but JSON-RPC messages is ever
// written to out.
func Serve(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var c crush
	clientID := uuid.NewString()
	if opts.Server != nil {
		c = newRemote(opts.Server, opts.RespawnServer)
	} else {
		c = newLocal(ctx, opts.Config, clientID)
	}

	a := &agent{
		c:          c,
		opts:       opts,
		ctx:        ctx,
		out:        &writer{w: out},
		workspaces: make(map[string]*workspace),
		sessions:   make(map[string]*session),
		subagents:  make(map[string]*session),
		pending:    make(map[string]context.CancelFunc),
		runs:       make(map[string]chan runResult),
	}
	// The SDK starts reading the client's messages before its constructor
	// returns, and handlers use the connection: hold them back until it is
	// set up.
	ready := make(chan struct{})
	a.conn = acp.NewAgentSideConnection(a, a.out, gate{in, ready})
	a.conn.SetLogger(slog.Default())
	close(ready)

	select {
	case <-a.conn.Done():
	case <-ctx.Done():
	}
	// Taken before the turns still running answer that Crush is shutting
	// down.
	leaving := a.leaving()
	cancel()
	a.goMu.Lock()
	a.closed = true
	a.goMu.Unlock()
	a.wg.Wait()

	stop, stopCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer stopCancel()
	leaving(stop)
	return c.Close(stop)
}

// leaving returns what stops the work this client started in projects it
// shares with other front ends, which stay open when it goes: the turns
// running now and the MCP servers it added. Crush in this process goes
// with the client and stops everything itself.
func (a *agent) leaving() func(context.Context) {
	type left struct {
		s                                 *session
		running, servers, context, hosted bool
	}
	var sessions []left
	a.mu.Lock()
	for _, s := range a.sessions {
		if s.w.p.Shared() {
			sessions = append(sessions, left{s: s})
		}
	}
	a.mu.Unlock()
	for i, l := range sessions {
		l.s.mu.Lock()
		sessions[i].running, sessions[i].servers = l.s.turns > 0, len(l.s.mcp) > 0
		sessions[i].context = !l.s.context.Empty()
		sessions[i].hosted = l.s.hosted
		l.s.mu.Unlock()
	}
	return func(ctx context.Context) {
		for _, l := range sessions {
			if l.running {
				_ = l.s.w.p.CancelOwnRuns(ctx, l.s.id)
			}
			if l.servers {
				if err := l.s.w.p.SetSessionMCP(ctx, l.s.id, nil); err != nil {
					slog.Warn("Failed to stop the MCP servers of a session", "session", l.s.id, "error", err)
				}
			}
			if l.hosted {
				_ = l.s.w.p.SetSessionHost(ctx, l.s.id, nil)
			}
			if l.context {
				if err := l.s.w.p.SetSessionContext(ctx, l.s.id, config.SessionContext{}); err != nil {
					slog.Warn("Failed to clear the context of a session", "session", l.s.id, "error", err)
				}
			}
		}
	}
}

// agent implements the ACP agent on top of a Crush.
type agent struct {
	c    crush
	opts Options
	conn *acp.AgentSideConnection
	out  *writer
	// ctx lives as long as the connection. Updates are sent with it rather
	// than with a request's context, which ends when the request is
	// cancelled while its updates must still go out.
	ctx context.Context

	// goMu guards closed. It is never held while taking another lock, so
	// goroutines can be started from anywhere, even while the SDK holds
	// its write lock.
	goMu sync.Mutex
	// wg tracks the goroutines that must end before teardown.
	wg sync.WaitGroup
	// closed is set once teardown waits for the goroutines to end.
	closed bool

	// openMu serializes opening workspaces.
	openMu sync.Mutex

	mu   sync.Mutex
	caps acp.ClientCapabilities
	// inited is set once the client initialized the connection.
	inited     bool
	workspaces map[string]*workspace // by directory
	sessions   map[string]*session   // by session ID
	// subagents are the open sessions subagents' sessions work for.
	subagents map[string]*session
	// pending cancels the client requests in flight for a permission
	// prompt or question that Crush may resolve on its own, keyed by tool
	// call ID or question batch ID.
	pending map[string]context.CancelFunc
	// runs ends the prompt turn waiting on a run, by run ID.
	runs map[string]chan runResult
}

var (
	_ acp.Agent       = (*agent)(nil)
	_ acp.AgentLoader = (*agent)(nil)
)

// recoverTo turns a panic in a request handler into an internal error, so
// one bad request cannot take the connection down. The SDK does not recover
// panics in handlers.
func recoverTo(err *error) {
	if r := recover(); r != nil {
		slog.Error("Recovered from panic in ACP handler", "panic", r, "stack", string(debug.Stack()))
		*err = acp.NewInternalError(map[string]any{"error": fmt.Sprint(r)})
	}
}

// goSafe runs fn on a goroutine that teardown waits for and that logs
// rather than crashes on a panic. Once teardown started, fn does not run.
func (a *agent) goSafe(name string, fn func()) {
	a.goMu.Lock()
	defer a.goMu.Unlock()
	if a.closed {
		return
	}
	a.wg.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("Recovered from panic in ACP goroutine", "name", name, "panic", r, "stack", string(debug.Stack()))
			}
		}()
		fn()
	})
}

func (a *agent) Initialize(_ context.Context, p acp.InitializeRequest) (_ acp.InitializeResponse, err error) {
	defer recoverTo(&err)
	a.mu.Lock()
	a.caps = p.ClientCapabilities
	a.inited = true
	a.mu.Unlock()

	cfg := a.opts.Config.Config()
	auth := []acp.AuthMethod{}
	if !signedIn(cfg) {
		auth = append(auth, acp.AuthMethod{Agent: &acp.AuthMethodAgent{
			Id:          loginMethodID,
			Name:        "Log in with Crush",
			Description: new(noProvider),
		}})
	}
	// An editor that can run Crush in a terminal signs in there, with the
	// same sign-in `crush login` runs.
	if p.ClientCapabilities.Auth.Terminal {
		for _, platform := range loginPlatforms {
			auth = append(auth, acp.AuthMethod{Terminal: &acp.AuthMethodTerminalInline{
				Type: "terminal",
				Id:   acp.AuthMethodId("crush-login-" + platform.id),
				Name: "Log in to " + platform.name,
				Args: []string{"login", platform.id},
			}})
		}
	}
	var image, audio bool
	if m := cfg.LargeModel(); m != nil {
		image = m.Capabilities.Vision
		audio = m.Capabilities.Audio
	}
	return acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersionNumber,
		AgentCapabilities: acp.AgentCapabilities{
			LoadSession: true,
			PromptCapabilities: acp.PromptCapabilities{
				Image:           image,
				Audio:           audio,
				EmbeddedContext: true,
			},
			McpCapabilities: acp.McpCapabilities{Http: true, Sse: true},
			Auth:            acp.AgentAuthCapabilities{Logout: &acp.LogoutCapabilities{}},
			SessionCapabilities: acp.SessionCapabilities{
				List:   &acp.SessionListCapabilities{},
				Close:  &acp.SessionCloseCapabilities{},
				Resume: &acp.SessionResumeCapabilities{},
				Delete: &acp.SessionDeleteCapabilities{},
				// The directories widen what the tools read without asking.
				AdditionalDirectories: &acp.SessionAdditionalDirectoriesCapabilities{},
				SystemPrompt: &acp.SessionSystemPromptCapabilities{
					Mode: &acp.SessionSystemPromptModeCapabilities{Override: &acp.SessionSystemPromptOverrideCapabilities{}},
				},
			},
		},
		AgentInfo: &acp.Implementation{
			Name:    "crush",
			Title:   new("Crush"),
			Version: version.Version,
		},
		AuthMethods: auth,
	}, nil
}

// Authenticate checks again for a configured provider: the user signs in
// outside ACP, with `crush login` or an API key.
func (a *agent) Authenticate(ctx context.Context, p acp.AuthenticateRequest) (_ acp.AuthenticateResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.AuthenticateResponse{}, err
	}
	if p.MethodId != loginMethodID {
		return acp.AuthenticateResponse{}, acp.NewInvalidParams(map[string]string{"error": fmt.Sprintf("unknown auth method %q", p.MethodId)})
	}
	if !configured(ctx, a.opts.Config) {
		return acp.AuthenticateResponse{}, acp.NewAuthRequired(map[string]string{"error": noProvider})
	}
	return acp.AuthenticateResponse{}, nil
}

// configured reports whether cfg has a provider, rereading it from disk
// first when it has none: the user may have signed in since it was read.
func configured(ctx context.Context, cfg *config.ConfigStore) bool {
	if signedIn(cfg.Config()) {
		return true
	}
	if err := cfg.ReloadFromDisk(ctx); err != nil {
		slog.Warn("Failed to reload config", "error", err)
	}
	return signedIn(cfg.Config())
}

// loginPlatforms are the platforms an editor that runs Crush in a terminal
// can sign in to.
var loginPlatforms = []struct{ id, name string }{
	{"hyper", "Charm Hyper"},
	{"copilot", "GitHub Copilot"},
	{"openai", "ChatGPT"},
	{"xai", "Grok"},
}

// Logout signs out of every platform Crush signed in to, as `crush logout`
// does for one. API keys from the environment or written by hand stay:
// signing in did not store them. Turns after it need a sign-in again.
func (a *agent) Logout(ctx context.Context, _ acp.LogoutRequest) (_ acp.LogoutResponse, err error) {
	defer recoverTo(&err)
	if err := a.initialized(); err != nil {
		return acp.LogoutResponse{}, err
	}
	if _, err := a.workspace(a.opts.Config.WorkingDir()); err != nil {
		return acp.LogoutResponse{}, err
	}
	a.mu.Lock()
	var projects []project
	for _, w := range a.workspaces {
		if !slices.Contains(projects, w.p) {
			projects = append(projects, w.p)
		}
	}
	a.mu.Unlock()
	for _, p := range projects {
		for _, provider := range p.Config().SignedIn() {
			for _, key := range config.CredentialFields(provider) {
				if err := p.RemoveGlobalConfig(ctx, key); err != nil {
					return acp.LogoutResponse{}, err
				}
			}
		}
	}
	if err := a.opts.Config.ReloadFromDisk(ctx); err != nil {
		slog.Warn("Failed to reload config", "error", err)
	}
	return acp.LogoutResponse{}, nil
}

// initialized refuses a request that came before initialize, as the
// spec asks.
func (a *agent) initialized() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.inited {
		return acp.NewInvalidRequest(map[string]string{"error": "the connection is not initialized: send initialize first"})
	}
	return nil
}

func (a *agent) elicitation() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.caps.Elicitation != nil && a.caps.Elicitation.Form != nil
}

// workspace is a project open in Crush and the ACP sessions open on it.
type workspace struct {
	p project

	mu sync.Mutex
	// overflow is closed when the workspace's event stream dropped an
	// event; the prompts running then can no longer be reported in full.
	overflow chan struct{}
	// signIns are the MCP servers the user is being signed in to. A signal
	// says to look again at who waits for it.
	signIns map[string]chan struct{}
	// declined are the IDs of the sign-ins the user declined, by server name,
	// since a session was last opened.
	declined map[string]string
}

func (w *workspace) overflowed() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.overflow
}

// workspace opens, or finds the open, workspace for the client's working
// directory, which must be absolute.
func (a *agent) workspace(cwd string) (*workspace, error) {
	if !filepath.IsAbs(cwd) {
		return nil, acp.NewInvalidParams(map[string]string{"error": fmt.Sprintf("cwd must be an absolute path, got %q", cwd)})
	}
	cwd = filepath.Clean(cwd)

	a.openMu.Lock()
	defer a.openMu.Unlock()
	a.mu.Lock()
	w := a.workspaces[cwd]
	a.mu.Unlock()
	if w != nil {
		return w, nil
	}

	p, err := a.c.Open(a.ctx, proto.Workspace{
		Path:           cwd,
		DataDir:        a.opts.DataDir,
		Debug:          a.opts.Debug,
		PermissionMode: a.opts.PermissionMode,
		Prompts:        a.opts.Prompts,
		Version:        version.Version,
	})
	if err != nil {
		return nil, err
	}
	// Two spellings of one directory share a workspace.
	a.mu.Lock()
	for _, other := range a.workspaces {
		if other.p.ID() == p.ID() {
			a.workspaces[cwd] = other
			a.mu.Unlock()
			return other, nil
		}
	}
	a.mu.Unlock()

	w = &workspace{p: p, overflow: make(chan struct{}), declined: make(map[string]string)}
	p.OnReconnect(func() {
		a.restoreSetup(w)
		// The event asking for a sign-in may have been lost.
		a.goSafe("mcp sign-ins", func() { a.mcpSignIns(w) })
	})
	if err := a.watch(w); err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.workspaces[cwd] = w
	a.mu.Unlock()
	return w, nil
}

// ready makes the workspace's agent ready to take prompts.
func (a *agent) ready(ctx context.Context, w *workspace) error {
	if !w.p.Configured(ctx) {
		return acp.NewAuthRequired(map[string]string{"error": noProvider})
	}
	// Crush's interactive agent comes with tools only its own UI can host
	// and runs subagents in the background, waking sessions outside a
	// prompt turn, so ACP gets the headless agent `crush run` uses. The
	// question tool joins it only when the client can show questions. A
	// project another front end opened first keeps the agent it got, and one
	// that a TUI joins later gets the interactive agent.
	return w.p.InitAgent(ctx, a.elicitation())
}

// writer is the connection's output. A session is only known to the
// client once the session/new response naming it is written, so updates
// for a new session wait for that response.
type writer struct {
	w io.Writer

	mu      sync.Mutex
	pending map[string]func() // by session ID
}

func (o *writer) Write(p []byte) (int, error) {
	n, err := o.w.Write(p)
	o.mu.Lock()
	var fn func()
	if len(o.pending) > 0 {
		var msg struct {
			Method string `json:"method"`
			Result struct {
				SessionID string `json:"sessionId"`
			} `json:"result"`
		}
		if json.Unmarshal(p, &msg) == nil && msg.Method == "" {
			fn = o.pending[msg.Result.SessionID]
			delete(o.pending, msg.Result.SessionID)
		}
	}
	o.mu.Unlock()
	if fn != nil {
		fn()
	}
	return n, err
}

// afterResponse calls fn once the response that names sessionID is
// written. The SDK holds its write lock while it writes, so fn must not
// write itself: it should start a goroutine that does.
func (o *writer) afterResponse(sessionID string, fn func()) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.pending == nil {
		o.pending = make(map[string]func())
	}
	o.pending[sessionID] = fn
}

// gate is a reader that reads nothing until ready is closed.
type gate struct {
	r     io.Reader
	ready <-chan struct{}
}

func (g gate) Read(p []byte) (int, error) {
	<-g.ready
	return g.r.Read(p)
}

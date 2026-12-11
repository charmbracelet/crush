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
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"github.com/charmbracelet/crush/internal/backend"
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
}

const (
	loginMethodID = "crush-login"
	noProvider    = "No model provider is configured. Run `crush login` in a terminal, or set a provider API key such as ANTHROPIC_API_KEY or OPENAI_API_KEY, then try again."

	// shutdownTimeout bounds how long tearing down the workspaces may take
	// once the client goes away.
	shutdownTimeout = 30 * time.Second
)

// Serve speaks ACP over in and out until in closes or ctx ends, then tears
// down every workspace it opened. Nothing but JSON-RPC messages is ever
// written to out.
func Serve(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	b := backend.New(ctx, opts.Config, func() {})
	b.DisableIdleShutdown()

	a := &agent{
		b:          b,
		opts:       opts,
		ctx:        ctx,
		clientID:   uuid.NewString(),
		out:        &writer{w: out},
		workspaces: make(map[string]*workspace),
		sessions:   make(map[string]*session),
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
	cancel()
	a.goMu.Lock()
	a.closed = true
	a.goMu.Unlock()
	a.wg.Wait()

	stop, stopCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer stopCancel()
	return b.ShutdownWorkspaces(stop)
}

// agent implements the ACP agent on top of a [backend.Backend].
type agent struct {
	b    *backend.Backend
	opts Options
	conn *acp.AgentSideConnection
	out  *writer
	// ctx lives as long as the connection. Updates are sent with it rather
	// than with a request's context, which ends when the request is
	// cancelled while its updates must still go out.
	ctx context.Context
	// clientID is the backend client this connection attaches as.
	clientID string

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

	mu         sync.Mutex
	caps       acp.ClientCapabilities
	workspaces map[string]*workspace // by directory
	sessions   map[string]*session   // by session ID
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
	a.mu.Unlock()

	cfg := a.opts.Config.Config()
	auth := []acp.AuthMethod{}
	if !cfg.IsConfigured() {
		auth = append(auth, acp.AuthMethod{Agent: &acp.AuthMethodAgent{
			Id:          loginMethodID,
			Name:        "Log in with Crush",
			Description: new(noProvider),
		}})
	}
	var image bool
	if m := cfg.LargeModel(); m != nil {
		image = m.Capabilities.Vision
	}
	return acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersionNumber,
		AgentCapabilities: acp.AgentCapabilities{
			LoadSession: true,
			PromptCapabilities: acp.PromptCapabilities{
				Image:           image,
				EmbeddedContext: true,
			},
			McpCapabilities: acp.McpCapabilities{Http: true, Sse: true},
			SessionCapabilities: acp.SessionCapabilities{
				List: &acp.SessionListCapabilities{},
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
	if cfg.Config().IsConfigured() {
		return true
	}
	if err := cfg.ReloadFromDisk(ctx); err != nil {
		slog.Warn("Failed to reload config", "error", err)
	}
	return cfg.Config().IsConfigured()
}

func (a *agent) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, acp.NewMethodNotFound(acp.AgentMethodLogout)
}

func (a *agent) CloseSession(context.Context, acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, acp.NewMethodNotFound(acp.AgentMethodSessionClose)
}

func (a *agent) DeleteSession(context.Context, acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, acp.NewMethodNotFound(acp.AgentMethodSessionDelete)
}

func (a *agent) ResumeSession(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	return acp.ResumeSessionResponse{}, acp.NewMethodNotFound(acp.AgentMethodSessionResume)
}

func (a *agent) elicitation() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.caps.Elicitation != nil && a.caps.Elicitation.Form != nil
}

// workspace is a backend workspace and the ACP sessions open on it.
type workspace struct {
	ws *backend.Workspace

	mu sync.Mutex
	// overflow is closed when the workspace's event stream dropped an
	// event; the prompts running then can no longer be reported in full.
	overflow chan struct{}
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

	ws, _, err := a.b.CreateWorkspace(proto.Workspace{
		Path:           cwd,
		DataDir:        a.opts.DataDir,
		Debug:          a.opts.Debug,
		ClientID:       a.clientID,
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
		if other.ws.ID == ws.ID {
			a.workspaces[cwd] = other
			a.mu.Unlock()
			return other, nil
		}
	}
	a.mu.Unlock()

	// Attaching turns the creation hold into a stream, so the workspace
	// stays up until teardown.
	if err := a.b.AttachClient(ws.ID, a.clientID); err != nil {
		return nil, err
	}
	w = &workspace{ws: ws, overflow: make(chan struct{})}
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
	if !configured(ctx, w.ws.Cfg) {
		return acp.NewAuthRequired(map[string]string{"error": noProvider})
	}
	// Crush's interactive agent comes with tools only its own UI can host
	// and runs subagents in the background, waking sessions outside a
	// prompt turn, so ACP gets the headless agent `crush run` uses. The
	// question tool joins it only when the client can show questions.
	if a.elicitation() {
		return a.b.InitAskingAgent(ctx, w.ws.ID)
	}
	return a.b.InitAgent(ctx, w.ws.ID, false)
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

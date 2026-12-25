// Package backend provides transport-agnostic operations for managing
// workspaces, sessions, agents, permissions, and events. It is consumed
// by protocol-specific layers such as HTTP (server) and ACP.
package backend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/app"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/dirid"
	"github.com/charmbracelet/crush/internal/projects"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/charmbracelet/crush/internal/skills"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/google/uuid"
)

// Common errors returned by backend operations.
var (
	ErrWorkspaceNotFound       = errors.New("workspace not found")
	ErrLSPClientNotFound       = errors.New("LSP client not found")
	ErrAgentNotInitialized     = errors.New("agent coordinator not initialized")
	ErrAgentBusy               = errors.New("agent is busy with a run")
	ErrPathRequired            = errors.New("path is required")
	ErrInvalidPath             = errors.New("invalid workspace path")
	ErrInvalidPermissionAction = errors.New("invalid permission action")
	ErrUnknownCommand          = errors.New("unknown command")
	ErrInvalidClientID         = errors.New("invalid client_id")
	ErrClientNotAttached       = errors.New("client not attached")
	ErrWorkspaceClosing        = errors.New("workspace closing")
	ErrServerShuttingDown      = errors.New("server is shutting down")
	ErrServerNotIdle           = errors.New("server is hosting live workspaces")
	ErrClientRetired           = errors.New("client has been retired")
	ErrInvalidTheme            = errors.New("invalid host theme")
	ErrInvalidLSPHost          = errors.New("invalid LSP host")
	ErrClientNoClaim           = errors.New("client holds no claim on the workspace")
	ErrInvalidSessionContext   = errors.New("invalid session context")
	ErrInvalidModel            = errors.New("invalid model selection")
	ErrChannelOptInMismatch    = errors.New("requested channels differ from the existing workspace; channels are an explicit opt-in and are not shared across duplicate creates")
	ErrPromptOverrideMismatch  = errors.New("another Crush session already has this directory open with different prompts; --prompt only applies to the session that opens it, so close the others and try again")
)

// DefaultCreateGrace is the window in which a client must open an SSE
// stream after creating a workspace before its creation hold is
// released. An explicitly started server disables this and its other
// automatic workspace reaping with [Backend.DisableWorkspaceAutoClose],
// allowing work to continue headlessly after the creating client exits.
// Exposed as a package variable so tests can shorten it.
var DefaultCreateGrace = 30 * time.Second

// DefaultIdleShutdownDelay is how long the server stays alive after its
// last workspace is released before it shuts itself down. The delay
// exists so a client that closes one session and opens another moments
// later (the same directory or a different one) reuses the still-running
// server instead of racing its shutdown: with an immediate shutdown the
// new client can attach to — or create a workspace on — a server that is
// already tearing down, and then observe its coder agent as "offline".
// Any workspace create within the window cancels the pending shutdown.
// A server that never hosts a workspace waits it out from the moment it
// starts listening (see [Backend.ArmIdleShutdown]).
// Overridable via CRUSH_SERVER_IDLE_TIMEOUT (seconds; 0 restores the
// old shut-down-immediately behavior).
var DefaultIdleShutdownDelay = 60 * time.Second

// DefaultDetachGrace is how long a client's claim on a workspace survives
// after its last SSE stream drops without an explicit release. The stream
// is the client's refcount claim, so tearing the workspace down the instant
// it closes turns any momentary drop (a hiccup, a suspended laptop, a proxy
// timeout) into a permanently lost workspace: the client's reconnect comes
// back milliseconds later to an ID the server no longer knows. A client
// that released its claim first (a clean exit) skips the grace. Overridable
// via CRUSH_SERVER_DETACH_GRACE (seconds; 0 restores immediate teardown).
var DefaultDetachGrace = 10 * time.Second

// ShutdownFunc is called when the backend needs to trigger a server
// shutdown (e.g. when the last workspace is removed).
type ShutdownFunc func()

// Backend provides transport-agnostic business logic for the Crush
// server. It manages workspaces and delegates to [app.App] services.
//
// Locking order: when both [Backend.mu] and [Workspace.clientsMu] are
// held at once, [Backend.mu] is acquired first. Detach paths
// ([detachStream], [releaseHoldLocked], [expireHold]) only hold
// [Workspace.clientsMu] briefly, drop it, then call [teardown] which
// takes [Backend.mu] (and then re-takes [Workspace.clientsMu] to
// re-check that the workspace has not been re-claimed). This avoids
// the AB/BA hazard with [CreateWorkspace], which holds [Backend.mu]
// while calling [registerClient] so that a workspace cannot be torn
// down beneath it.
type Backend struct {
	// eventEncoder encodes workspace events for client event streams;
	// see [Backend.SetEventEncoder].
	eventEncoder EventEncoder
	workspaces   *csync.Map[string, *Workspace]
	// pathIndex maps a resolved absolute workspace path to its
	// workspace ID. Reads and writes are serialised via mu so
	// concurrent CreateWorkspace calls at the same path deduplicate
	// deterministically.
	pathIndex map[string]string
	// pending counts CreateWorkspace calls that have committed to the
	// slow initialization path (config/db/app setup) but have not yet
	// registered their workspace in the map. It is guarded by mu.
	// teardown must observe pending == 0 in addition to an empty
	// workspace map before triggering server shutdown: otherwise a
	// teardown of the last live workspace could race ahead of a
	// concurrent create — which releases mu during its slow init — and
	// shut the whole server down out from under the workspace being
	// born.
	pending int
	// shutdownTimer, when non-nil, is an armed idle-shutdown timer
	// waiting out lingerDelay before it shuts the server down. It is
	// guarded by mu and cancelled the moment a new create arrives.
	shutdownTimer *time.Timer
	// idleShutdown, when true (the default), lets the server shut itself
	// down once it goes idle: the arm at startup and the linger after the
	// last workspace leaves both stop it. It is cleared on a server
	// started explicitly with `crush server`, which runs until it is
	// stopped; one spawned on demand by a client keeps the default.
	// Guarded by mu.
	idleShutdown bool
	// autoClose, when true (the default), lets client claims expire and
	// releases workspaces once their last claim is gone. It is cleared on
	// a server started explicitly with `crush server`, where a headless
	// caller may exit after starting work that must keep running. Guarded
	// by mu.
	autoClose bool
	// closing latches the decision to exit. Every site that commits to
	// a shutdown sets it while still holding mu, because shutdownFn has
	// to run unlocked; CreateWorkspace refuses once it is set. That
	// makes the shutdown-vs-create decision atomic: a create can never
	// be handed a workspace on a process that is already leaving.
	// [Backend.ShutdownWorkspaces] sets it too, for an external stop.
	closing bool
	// teardowns counts the workspace shutdowns [Backend.teardown] has taken
	// over but not finished. Their workspaces have left the map, so
	// [Backend.ShutdownWorkspaces] waits on this too rather than let the
	// process exit halfway through one. Add happens under mu right after a
	// workspace is unregistered, which cannot happen once ShutdownWorkspaces
	// has latched closing and emptied the map, so no Add races its Wait.
	teardowns sync.WaitGroup
	// retired holds the IDs of clients that announced their exit via
	// RetireClient. Creates from a retired client are refused, which is what
	// lets a client release a workspace whose ID it never learned.
	//
	// Entries are never pruned, and deliberately so: an entry is exactly
	// what refuses a create that was already on the wire when the client
	// said goodbye, and HTTP gives no ordering between two requests, so
	// there is no moment at which the server can prove none is still coming.
	// Dropping an entry to save memory would reintroduce the orphaned
	// workspace this mechanism exists to prevent. The cost is one UUID per
	// client process, and the server only outlives its clients for as long
	// as sessions keep arriving inside the idle-shutdown window.
	retired map[string]struct{}
	mu      sync.Mutex

	cfg         *config.ConfigStore
	ctx         context.Context
	shutdownFn  ShutdownFunc
	createGrace time.Duration
	lingerDelay time.Duration
	detachGrace time.Duration
	// addr is the hosting server's address, recorded in each workspace's data-dir lock.
	addr string
}

// clientState tracks one client's claim on a workspace.
//
//   - streams counts the number of live SSE event streams the client
//     currently has open against the workspace.
//   - holdTimer is non-nil in the two timer-held states: the client
//     created the workspace but has not yet attached an SSE stream
//     (fires after createGrace), or the client's last SSE stream dropped
//     without an explicit release (fires after detachGrace, giving the
//     client's reconnect loop a window to re-attach). Either way the
//     timer releases the claim when it expires.
//   - currentSessionID records which session this client is currently
//     viewing. Empty string means the client has no session selected
//     (e.g. the landing screen). Cleared automatically when the
//     clientState entry is removed.
//   - sessionReported records whether the client has ever reported a
//     current session via [Backend.SetCurrentSession]. Clients that
//     never report one (e.g. API clients predating session reporting)
//     are indistinguishable from landing-screen clients by session ID
//     alone; this flag lets the SSE filter fail open for them.
//   - released marks that the client gave up its claim explicitly while
//     streams were still open, which a clean exit does. The final stream
//     detach then tears down immediately instead of waiting out the
//     detach grace for a client that is not coming back.
//   - lspHost is the LSP host the client registered with
//     [Backend.SetLSPHost], or nil, and lspHostSeq orders the
//     registrations of a workspace: the highest is the newest. Stored
//     hosts are never mutated, only replaced. The registration is part of
//     the claim and is gone when the entry is removed.
//   - terminalStreams counts the live streams whose client declared that
//     it runs a TUI able to open the agent's interactive terminals. Only
//     those clients are routed terminal calls: an API client that merely
//     follows a session, such as an editor plugin, would never answer one.
//   - viewStreams counts the live streams whose client shows terminals but
//     cannot run them, such as a phone. The server then runs the agent's
//     terminals itself, and such a client is never routed a call.
//
// streams and holdTimer are mutually exclusive in practice (the hold
// timer is stopped the moment an SSE stream attaches), but both being
// zero/nil means the entry has been released and should be removed.
type clientState struct {
	streams          int
	terminalStreams  int
	viewStreams      int
	holdTimer        *time.Timer
	currentSessionID string
	sessionReported  bool
	released         bool
	lspHost          *proto.LSPHost
	lspHostSeq       uint64
}

// Workspace represents a running [app.App] workspace with its
// associated resources and state.
type Workspace struct {
	*app.App
	ID     string
	Path   string
	Cfg    *config.ConfigStore
	Env    []string
	Skills *skills.Manager

	// resolvedPath is the path used as the dedup key in
	// Backend.pathIndex. It is filepath.EvalSymlinks(filepath.Abs(Path))
	// with fallback to the cleaned absolute path.
	resolvedPath string
	// dirID identifies the directory found at resolvedPath when the
	// workspace was created, or is the zero (unknown) ID. It dedupes
	// spellings of the directory that resolvedPath does not unify. It
	// is not re-validated: this assumes the directory outlives the
	// workspace, so its inode or file ID is not reused by another one.
	dirID dirid.ID

	// ctx is the workspace-scoped run context. It is derived from
	// the backend context in CreateWorkspace and lives for the
	// lifetime of the workspace; cancel tears it down. Agent runs
	// dispatched on behalf of this workspace are bound to ctx so
	// their lifetime is owned by the workspace, not by any single
	// client's HTTP request.
	ctx    context.Context
	cancel context.CancelFunc

	// runMu guards closing and gates dispatch of new agent runs.
	// closing is set by Shutdown so no new runs are accepted once
	// teardown has begun. runWG tracks dispatched agent goroutines
	// and running shell commands so Shutdown can wait for them to
	// return before app cleanup.
	runMu   sync.Mutex
	closing bool
	runWG   sync.WaitGroup

	// sessionMCPMu serializes starting and stopping the MCP servers front
	// ends add for sessions, which sessions share (see
	// [Backend.SetSessionMCP]).
	sessionMCPMu sync.Mutex
	// ownersMu guards owners, the client that set up each session it
	// added MCP servers, context or a tool host for (see [Backend.OwnSession]).
	ownersMu sync.Mutex
	owners   map[string]string
	// hostCallSet holds the host calls waiting on clients.
	hostCallsOnce sync.Once
	hostCallSet   *hostCallSet

	// agentMu serializes initAgent's check-closing-then-create against
	// other initAgent calls and against Shutdown's read of the coordinator.
	agentMu sync.Mutex
	// unwatchedMu, keyed by session ID, orders cancelUnwatchedRun against a
	// client starting to view that session; it is taken before clientsMu.
	unwatchedMu keyedMutex

	// clientsMu guards clients. It is held only briefly (no IO).
	clientsMu sync.Mutex
	// clients tracks each client's claim on this workspace. Refcount
	// is a derived value: len(clients).
	clients map[string]*clientState

	// sessions announces when a client of the workspace changes the session
	// it views. It is apart from the app's events, which the agent's
	// sessions publish on, so that it reaches the streams on its own.
	sessions     *pubsub.Broker[proto.ClientSession]
	sessionsOnce sync.Once

	// terminalsMu guards terminals, the interactive sessions the server
	// runs for the workspace's terminal viewers, by session ID.
	terminalsMu sync.Mutex
	terminals   map[string]*hostedTerminal
	// terminalLinger overrides [hostedTerminalLinger] in tests.
	terminalLinger time.Duration
	// terminalEvents announces the hosted terminals to the event streams.
	terminalEvents     *pubsub.Broker[proto.Terminal]
	terminalEventsOnce sync.Once

	// sequencer numbers the workspace's events for client event streams
	// and buffers the recent ones so a dropped stream can resume. It is
	// started on first use; see [Workspace.eventSequencer].
	sequencer     *eventSequencer
	sequencerOnce sync.Once

	// themeMu guards hostTheme. It is held only briefly (no IO) and never
	// together with clientsMu.
	themeMu sync.Mutex
	// hostTheme is the theme a host application set for every client of
	// the workspace, or nil. It is never persisted and is not tied to the
	// setting client: it stays until a host clears it or the workspace
	// goes away. Stored themes are never mutated, only replaced.
	hostTheme *proto.HostTheme

	// lspHostSeq numbers the LSP host registrations of the workspace's
	// clients, and lspHost is the one in effect, the newest, as it was
	// last announced. Both are guarded by clientsMu.
	lspHostSeq uint64
	lspHost    *proto.LSPHost

	// roots memoizes [Backend.RootSessionID] resolutions. Session
	// parentage is fixed at creation, so entries never go stale; the
	// cache keeps a DB read per event per client off the SSE hot path.
	roots session.Roots

	// shutdownFn is the function invoked by [Backend.teardown] to
	// release the workspace's underlying resources. It defaults to the
	// embedded [app.App.Shutdown]; tests may override it to avoid
	// driving a full [app.App] through shutdown.
	shutdownFn func()
}

// invokeShutdown calls the workspace shutdown hook if set, falling
// back to the workspace [Workspace.Shutdown] wrapper when not.
func (w *Workspace) invokeShutdown() {
	if w.shutdownFn != nil {
		w.shutdownFn()
		return
	}
	if w.App != nil {
		w.Shutdown()
	}
}

// Shutdown tears the workspace down in an order that is safe for
// agent runs whose lifetime is bound to the workspace context. It
// shadows the promoted [app.App.Shutdown] so callers reaching
// ws.Shutdown() always observe this ordering:
//
//  1. Mark the workspace closing so no new agent runs are accepted.
//  2. Cancel the workspace run context so any dispatched goroutine
//     that has not yet registered its per-session cancel still
//     observes cancellation.
//  3. Cancel active coordinator work for runs that already
//     registered their per-session cancel function.
//  4. Wait for dispatched agent goroutines to return.
//  5. Run the embedded [app.App.Shutdown] cleanup (DB, LSP, etc).
//
// CancelAll is idempotent, so the second call inside app.App.Shutdown
// is harmless; the important guarantee is that cancel -> CancelAll ->
// runWG.Wait completes before the embedded cleanup touches the DB.
func (w *Workspace) Shutdown() {
	w.stopRuns()
	if w.App != nil {
		w.App.Shutdown()
	}
}

// stopRuns performs steps 1-4 of [Workspace.Shutdown]: it refuses new
// runs and shell commands, cancels the ones under way, and waits for them
// to return.
func (w *Workspace) stopRuns() {
	w.runMu.Lock()
	w.closing = true
	w.runMu.Unlock()

	if w.cancel != nil {
		w.cancel()
	}
	// Wait out an initAgent past its closing check so its coordinator is cancelled too.
	w.agentMu.Lock()
	coord := w.Coordinator()
	w.agentMu.Unlock()
	if coord != nil {
		coord.CancelAll()
	}
	w.runWG.Wait()
}

// New creates a new [Backend] for the server listening on addr. Each
// hosted workspace routes its own MCP channel events; see
// [Backend.startChannelRouter].
func New(ctx context.Context, cfg *config.ConfigStore, addr string, shutdownFn ShutdownFunc) *Backend {
	b := &Backend{
		workspaces:   csync.NewMap[string, *Workspace](),
		pathIndex:    make(map[string]string),
		retired:      make(map[string]struct{}),
		cfg:          cfg,
		ctx:          ctx,
		shutdownFn:   shutdownFn,
		addr:         addr,
		createGrace:  DefaultCreateGrace,
		lingerDelay:  idleShutdownDelayFromEnv(),
		detachGrace:  durationFromEnv("CRUSH_SERVER_DETACH_GRACE", DefaultDetachGrace),
		idleShutdown: true,
		autoClose:    true,
	}
	return b
}

// idleShutdownDelayFromEnv returns the idle-shutdown delay, honoring a
// CRUSH_SERVER_IDLE_TIMEOUT override (in seconds; 0 disables lingering).
func idleShutdownDelayFromEnv() time.Duration {
	return durationFromEnv("CRUSH_SERVER_IDLE_TIMEOUT", DefaultIdleShutdownDelay)
}

// durationFromEnv reads a whole number of seconds from the named
// environment variable, falling back to def when it is unset or
// unparseable. Zero is a meaningful value for both lifecycle windows it
// configures, so it is accepted.
func durationFromEnv(name string, def time.Duration) time.Duration {
	if v := os.Getenv(name); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return def
}

// SetCreateGrace overrides the create-grace window. Intended for tests
// that need short timeouts.
func (b *Backend) SetCreateGrace(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.createGrace = d
}

// SetDetachGrace overrides how long a client's claim survives after its
// last SSE stream drops. A value <= 0 restores the tear-down-immediately
// behavior. Intended for tests.
func (b *Backend) SetDetachGrace(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.detachGrace = d
}

// SetIdleShutdownDelay overrides how long the server lingers after its
// last workspace is released before shutting down. A value <= 0 restores
// the shut-down-immediately behavior. Intended for tests.
func (b *Backend) SetIdleShutdownDelay(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lingerDelay = d
}

// DisableIdleShutdown turns off the automatic idle shutdown: the server
// keeps running with no workspaces and no creates in flight until it is
// stopped explicitly. A server spawned on demand by a client shuts down
// once its client is gone, but one started explicitly with `crush server`
// was asked for on purpose. Intended to be called before the server starts
// serving.
func (b *Backend) DisableIdleShutdown() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.idleShutdown = false
	b.cancelShutdownLocked()
}

// DisableWorkspaceAutoClose keeps hosted workspaces open after their
// client claims go away. Creation holds no longer expire, interrupted
// streams no longer tear the workspace down, and retired clients do not
// release their claims. Workspaces remain hosted until they are deleted
// explicitly or the server shuts down, which is what an explicitly
// started server needs for headless work. Intended to be called before
// the server starts serving.
func (b *Backend) DisableWorkspaceAutoClose() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.autoClose = false
}

// GetWorkspace retrieves a workspace by ID.
func (b *Backend) GetWorkspace(id string) (*Workspace, error) {
	ws, ok := b.workspaces.Get(id)
	if !ok {
		return nil, ErrWorkspaceNotFound
	}
	return ws, nil
}

// ListWorkspaces returns all running workspaces.
func (b *Backend) ListWorkspaces() []proto.Workspace {
	workspaces := []proto.Workspace{}
	for _, ws := range b.workspaces.Seq2() {
		workspaces = append(workspaces, workspaceToProto(ws))
	}
	return workspaces
}

// ListProjects returns the projects Crush was used in on this machine, open
// or not, the latest first. As in `crush projects`, some may be gone by now.
func (b *Backend) ListProjects() ([]proto.Project, error) {
	list, err := projects.List()
	if err != nil {
		return nil, err
	}
	result := make([]proto.Project, len(list))
	for i, p := range list {
		result[i] = proto.Project(p)
	}
	return result, nil
}

// CreateWorkspace initializes a new workspace from the given
// parameters, or returns an existing workspace if one already exists for
// the same directory (first-wins semantics).
//
// args.ClientID must be a valid UUID identifying the calling client;
// the resulting workspace registers a creation hold on behalf of that
// client which is released either by the first SSE attach (which
// converts it into a stream claim) or by the grace window expiring.
func (b *Backend) CreateWorkspace(args proto.Workspace) (*Workspace, proto.Workspace, error) {
	if args.Path == "" {
		return nil, proto.Workspace{}, ErrPathRequired
	}
	clientID, err := validateClientID(args.ClientID)
	if err != nil {
		return nil, proto.Workspace{}, err
	}
	if args.PermissionMode != "" {
		if _, err := proto.ProtoModeToPermission(args.PermissionMode); err != nil {
			return nil, proto.Workspace{}, err
		}
	}
	// The path comes from the client, which cannot check it when this
	// server runs on another machine.
	if info, err := os.Stat(args.Path); err != nil {
		return nil, proto.Workspace{}, fmt.Errorf("%w: %v", ErrInvalidPath, err)
	} else if !info.IsDir() {
		return nil, proto.Workspace{}, fmt.Errorf("%w: %s is not a directory", ErrInvalidPath, args.Path)
	}

	key, err := resolveWorkspaceKey(args.Path)
	if err != nil {
		return nil, proto.Workspace{}, fmt.Errorf("failed to resolve workspace path: %w", err)
	}
	dirID, _ := dirid.Of(key)

	b.mu.Lock()
	if err := b.admitLocked(clientID); err != nil {
		b.mu.Unlock()
		return nil, proto.Workspace{}, err
	}
	// A client is arriving: cancel any pending idle shutdown so we never
	// hand back a workspace on a server that is about to tear itself down.
	b.cancelShutdownLocked()
	if existingID, ok := b.lookupLocked(key, dirID); ok {
		if ws, found := b.workspaces.Get(existingID); found {
			// Hold b.mu while registering: teardown also
			// acquires b.mu before tearing the workspace
			// down, so this guarantees the workspace we
			// return cannot be torn out from under us
			// between lookup and registerClient. Lock order
			// here is b.mu -> ws.clientsMu.
			if err := joinMismatch(ws, args); err != nil {
				b.mu.Unlock()
				return nil, proto.Workspace{}, err
			}
			logFirstWinsMismatch(ws, args)
			b.registerClient(ws, clientID)
			b.mu.Unlock()
			return ws, b.opened(ws, args), nil
		}
		// pathIndex referenced a workspace that has since been
		// removed; clean the stale entry and fall through.
		delete(b.pathIndex, key)
	}
	// Commit to the slow creation path. Mark this create as pending
	// while mu is still held so a teardown that runs during the
	// unlocked init below cannot observe an empty backend and shut the
	// server down. The deferred decrement runs after the workspace has
	// been registered (or the create has failed), keeping the invariant
	// that pending only drops once the workspace is visible in the map.
	b.pending++
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.pending--
		// If this create ended up registering nothing (it failed, or
		// deduped onto an existing workspace that has since gone) and
		// it was holding the last teardown back, the server may now be
		// idle with no pending work. Arm the idle-shutdown timer here so
		// a failed create racing the last teardown does not leak an
		// empty server that a plain teardown already declined to reap.
		shutdownNow := b.scheduleShutdownIfIdleLocked()
		b.mu.Unlock()
		if shutdownNow {
			slog.Info("No workspaces remain after create settled, shutting down server...")
			b.shutdownFn()
		}
	}()

	if err := config.ValidatePromptNames(args.Prompts); err != nil {
		return nil, proto.Workspace{}, err
	}

	id := uuid.New().String()
	cfg, err := config.Init(context.Background(), args.Path, args.DataDir, args.Debug)
	if err != nil {
		return nil, proto.Workspace{}, fmt.Errorf("failed to initialize config: %w", err)
	}

	cfg.UpdateOverrides(func(o *config.RuntimeOverrides) {
		o.EnabledChannels = args.Channels
		o.PermissionMode, _ = proto.ProtoModeToPermission(args.PermissionMode)
		if args.PermissionMode == "" {
			// The client did not ask for a mode: start in the configured one.
			o.PermissionMode = cfg.Config().Options.DefaultPermissionMode()
		}
		o.Prompts = args.Prompts
	})

	if err := createDotCrushDir(cfg.Config().Options.DataDirectory); err != nil {
		return nil, proto.Workspace{}, fmt.Errorf("failed to create data directory: %w", err)
	}

	// Record the project as local mode does, so `crush projects` and
	// `crush stats --all` know about it. The list is only bookkeeping, so
	// failing to update it must not keep the workspace from opening.
	if err := projects.Register(args.Path, cfg.Config().Options.DataDirectory); err != nil {
		slog.Warn("Failed to register project", "path", args.Path, "error", err)
	}

	conn, err := db.Connect(b.ctx, cfg.Config().Options.DataDirectory,
		db.WithDataDirLock(true), db.WithLockOwnerServer(b.addr))
	if err != nil {
		if locked, ok := errors.AsType[*db.DataDirLockedError](err); ok && locked.Owner.PID != 0 {
			return nil, proto.Workspace{}, fmt.Errorf("%w; %s", err, locked.Hint())
		}
		return nil, proto.Workspace{}, fmt.Errorf("failed to connect to database: %w", err)
	}

	// Discover skills once per workspace, before app.New. The backend
	// hosts multiple workspaces concurrently, so the manager is
	// constructed WITHOUT WithGlobalMirror to prevent last-writer-wins
	// cross-talk between workspaces.
	skillsMgr := skills.NewManagerFromConfig(skillsDiscoveryConfig(b.ctx, cfg, conn), config.ProjectBoundary(cfg.WorkingDir()))

	appWorkspace := app.New(b.ctx, conn, cfg, skillsMgr)

	wsCtx, wsCancel := context.WithCancel(b.ctx)
	ws := &Workspace{
		App:          appWorkspace,
		ID:           id,
		Path:         args.Path,
		Cfg:          cfg,
		Env:          args.Env,
		Skills:       skillsMgr,
		resolvedPath: key,
		dirID:        dirID,
		ctx:          wsCtx,
		cancel:       wsCancel,
		clients:      make(map[string]*clientState),
	}
	scopePermissionPrompts(ws)
	scopeCredentialPrompts(ws)
	// Route channel pushes before starting MCP so an early push is not dropped.
	b.startChannelRouter(ws)
	appWorkspace.StartMCP(b.ctx)
	// The TUIs run in client processes, so the agent's terminals open
	// on their machines, or here for clients that can only show them.
	appWorkspace.Terminal.SetRouter(ws.terminalClient)
	ws.hostTerminals()

	b.mu.Lock()
	// Re-check admission: the client may have retired while the slow
	// init above ran with b.mu released, and registering a claim for a
	// client that has already announced its exit would strand the
	// workspace, or the server may have been told to stop meanwhile.
	if err := b.admitLocked(clientID); err != nil {
		b.mu.Unlock()
		ws.invokeShutdown()
		return nil, proto.Workspace{}, err
	}
	// Re-check the index under the lock: a concurrent caller may have
	// won the race between the initial unlock and here.
	if existingID, ok := b.lookupLocked(key, dirID); ok {
		if existing, found := b.workspaces.Get(existingID); found {
			// Register under b.mu so teardown cannot run
			// between lookup and registerClient. Lock order
			// is b.mu -> ws.clientsMu.
			if err := joinMismatch(existing, args); err != nil {
				b.mu.Unlock()
				ws.invokeShutdown()
				return nil, proto.Workspace{}, err
			}
			logFirstWinsMismatch(existing, args)
			b.registerClient(existing, clientID)
			b.mu.Unlock()
			ws.invokeShutdown()
			return existing, b.opened(existing, args), nil
		}
		delete(b.pathIndex, key)
	}
	b.workspaces.Set(id, ws)
	b.pathIndex[key] = id
	// Register the originating client's hold while still holding
	// b.mu so the workspace is observable with its claim from the
	// moment it appears in the index.
	b.registerClient(ws, clientID)
	b.mu.Unlock()

	// Clients warn their users themselves, from the version every
	// returned workspace carries.
	if args.Version != "" && args.Version != version.Version {
		slog.Warn(
			"Client/server version mismatch",
			"client", args.Version,
			"server", version.Version,
		)
	}

	return ws, b.opened(ws, args), nil
}

// opened returns the workspace for the client that opened it with args. The
// first one that is there for more than the configuration starts the Lua
// plugins.
func (b *Backend) opened(ws *Workspace, args proto.Workspace) proto.Workspace {
	if !args.IdlePlugins && ws.App != nil {
		if b.eventEncoder != nil {
			// The client connects in a moment, and should not miss what the
			// plugins tell it until then.
			ws.eventSequencer(b.eventEncoder)
		}
		ws.Plugins.Start()
	}
	return workspaceToProto(ws)
}

// skillsDiscoveryConfig adapts a *config.ConfigStore to the
// skills.DiscoveryConfig that DiscoverFromConfig consumes, including the
// repository-scoped skill toggle overrides read from the database. Read
// failures fail open: the overrides are ignored and discovery proceeds
// on the config alone.
func skillsDiscoveryConfig(ctx context.Context, cfg *config.ConfigStore, conn *sql.DB) skills.DiscoveryConfig {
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
	repoDisabled, repoEnabled := skillOverrides(ctx, conn)
	return skills.DiscoveryConfig{
		SkillsPaths:    paths,
		DisabledSkills: disabled,
		RepoDisabled:   repoDisabled,
		RepoEnabled:    repoEnabled,
		WorkingDir:     cfg.WorkingDir(),
		Resolver:       resolver,
	}
}

// skillOverrides reads the repository-scoped skill toggle overrides;
// read failures are logged and yield no overrides.
func skillOverrides(ctx context.Context, conn *sql.DB) (repoDisabled, repoEnabled []string) {
	repoDisabled, repoEnabled, err := session.ListSkillOverrides(ctx, conn)
	if err != nil {
		slog.Warn("Failed to read repository-scoped skill overrides; ignoring overrides", "error", err)
		return nil, nil
	}
	return repoDisabled, repoEnabled
}

// skillStatesToProto converts internal skill discovery states into the
// wire format.
func skillStatesToProto(states []*skills.SkillState) []proto.SkillState {
	if len(states) == 0 {
		return nil
	}
	out := make([]proto.SkillState, len(states))
	for i, s := range states {
		entry := proto.SkillState{
			Name:  s.Name,
			Path:  s.Path,
			State: proto.SkillDiscoveryState(s.State),
		}
		if s.Err != nil {
			entry.Error = s.Err.Error()
		}
		out[i] = entry
	}
	return out
}

// AttachClient registers a new SSE stream for the given client on the
// workspace. The stream's deferred cleanup must call DetachClient with
// the same arguments to release the claim.
//
// The lookup and the clients-map mutation are performed under
// [Backend.mu] so that AttachClient cannot race with [Backend.teardown]:
// teardown also holds [Backend.mu] while removing the workspace from
// b.workspaces, so once AttachClient observes the workspace and takes
// ws.clientsMu (under b.mu), no concurrent teardown can succeed without
// re-checking the (now non-empty) clients map. Lock order is the
// canonical b.mu -> ws.clientsMu.
func (b *Backend) AttachClient(workspaceID, clientID string) error {
	if _, err := validateClientID(clientID); err != nil {
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return ErrWorkspaceNotFound
	}

	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	cs, ok := ws.clients[clientID]
	if !ok {
		// Defensive: SSE attach without a prior CreateWorkspace by
		// this client still installs a stream claim so the stream
		// stays alive for its duration.
		ws.clients[clientID] = &clientState{streams: 1}
		return nil
	}
	if cs.holdTimer != nil {
		cs.holdTimer.Stop()
		cs.holdTimer = nil
	}
	cs.streams++
	return nil
}

// DetachClient releases one SSE stream's hold on the workspace. When the
// client has no streams left and no pending creation hold, its claim
// either enters the detach grace — giving a reconnecting client time to
// re-attach — or, if the grace is disabled or the client already released
// its claim, is removed, tearing the workspace down once the refcount
// hits zero.
func (b *Backend) DetachClient(workspaceID, clientID string) {
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return
	}
	b.detachStream(ws, clientID)
}

// admitLocked reports whether clientID may still take a claim on this
// server. It must be called with b.mu held, which is what makes the
// answer atomic with respect to the shutdown latch and to RetireClient.
func (b *Backend) admitLocked(clientID string) error {
	if b.closing {
		return ErrServerShuttingDown
	}
	if _, ok := b.retired[clientID]; ok {
		return ErrClientRetired
	}
	return nil
}

// RetireClient records that a client has exited and releases every claim it
// holds, across every workspace. It is the authoritative "this client is
// gone" signal, and the reason a client never has to guess whether a create
// whose response it lost left a workspace behind: either the create landed
// first and this call releases its claim, or it arrives later and is
// refused, registering nothing.
//
// When workspace auto-close is disabled, the client's claims are still
// released, but its workspaces and their runs keep going for headless work,
// except those it had already deleted.
//
// Idempotent. Lock order is the canonical b.mu -> ws.clientsMu; teardowns
// for workspaces the client was last on run after b.mu is released and
// re-check under both locks.
func (b *Backend) RetireClient(clientID string) error {
	if _, err := validateClientID(clientID); err != nil {
		return err
	}

	b.mu.Lock()
	if b.retired == nil {
		b.retired = make(map[string]struct{})
	}
	b.retired[clientID] = struct{}{}
	var orphaned []*Workspace
	viewing := make(map[*Workspace]string)
	for _, ws := range b.workspaces.Seq2() {
		ws.clientsMu.Lock()
		if cs, ok := ws.clients[clientID]; ok {
			if cs.holdTimer != nil {
				cs.holdTimer.Stop()
			}
			forgetClient(ws, clientID, cs)
			if b.autoClose || cs.released {
				viewing[ws] = cs.currentSessionID
				if len(ws.clients) == 0 {
					orphaned = append(orphaned, ws)
				}
			}
		}
		ws.clientsMu.Unlock()
	}
	b.mu.Unlock()

	for ws, sessionID := range viewing {
		ws.cancelUnwatchedRun(sessionID)
	}
	for _, ws := range orphaned {
		b.teardown(ws)
	}
	return nil
}

// releaseHold releases the creation hold for a client, if any. Active
// stream claims are unaffected. Idempotent: returns nil if the
// workspace or the client's hold no longer exist.
func (b *Backend) releaseHold(workspaceID, clientID string) error {
	if _, err := validateClientID(clientID); err != nil {
		return err
	}
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return nil
	}
	b.releaseHoldLocked(ws, clientID)
	return nil
}

// registerClient installs (idempotently) the given client's claim on
// the workspace and starts a grace timer if the entry is fresh.
//
// A duplicate create from a client whose claim is timer-held (waiting to
// attach, or waiting out the detach grace) re-arms it for a full create
// grace and supersedes any earlier explicit release: the client is coming
// back. The re-arm installs a fresh clientState rather than resetting the
// old timer, so an already-fired timer racing this call fails expireHold's
// identity check instead of killing the new claim.
func (b *Backend) registerClient(ws *Workspace, clientID string) {
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	if old, ok := ws.clients[clientID]; ok {
		old.released = false
		if old.holdTimer == nil {
			// Live streams hold the claim; nothing to re-arm.
			return
		}
		old.holdTimer.Stop()
		held := b.newHeldClient(ws, clientID, old.currentSessionID, old.sessionReported, b.createGrace)
		held.lspHost, held.lspHostSeq = old.lspHost, old.lspHostSeq
		ws.clients[clientID] = held
		return
	}
	ws.clients[clientID] = b.newHeldClient(ws, clientID, "", false, b.createGrace)
}

// newHeldClient builds a clientState whose claim is held only by a timer
// that releases it after grace. Callers must hold ws.clientsMu.
func (b *Backend) newHeldClient(ws *Workspace, clientID, sessionID string, reported bool, grace time.Duration) *clientState {
	cs := &clientState{currentSessionID: sessionID, sessionReported: reported}
	cs.holdTimer = time.AfterFunc(grace, func() {
		b.expireHold(ws, clientID, cs)
	})
	return cs
}

// expireHold is the body of the grace timer. It runs in its own
// goroutine and races against AttachClient/releaseHold; the timer
// stays valid only while the entry's holdTimer still points at it.
func (b *Backend) expireHold(ws *Workspace, clientID string, timer *clientState) {
	ws.clientsMu.Lock()
	cs, ok := ws.clients[clientID]
	if !ok || cs != timer || cs.holdTimer == nil || cs.streams > 0 {
		ws.clientsMu.Unlock()
		return
	}
	cs.holdTimer = nil
	forgetClient(ws, clientID, cs)
	viewing := cs.currentSessionID
	teardown := len(ws.clients) == 0
	ws.clientsMu.Unlock()
	b.claimEnded(ws, viewing, teardown, false)
}

// claimEnded cancels the run a departed client was viewing if nobody else
// views it, and tears the workspace down once no claims are left. With
// workspace auto-close disabled it does neither, since the workspace and
// its runs belong to the server and carry on headless, unless the client
// released its claim by deleting the workspace.
func (b *Backend) claimEnded(ws *Workspace, viewing string, teardown, released bool) {
	b.mu.Lock()
	autoClose := b.autoClose
	b.mu.Unlock()
	if !autoClose && !released {
		return
	}
	ws.cancelUnwatchedRun(viewing)
	if teardown {
		b.teardown(ws)
	}
}

// releaseHoldLocked releases a client's claim on an explicit delete. With
// workspace auto-close disabled, a workspace left with no clients is closed
// by a delete from any client, since none holds it any more.
func (b *Backend) releaseHoldLocked(ws *Workspace, clientID string) {
	ws.clientsMu.Lock()
	cs, ok := ws.clients[clientID]
	if !ok {
		unclaimed := len(ws.clients) == 0
		ws.clientsMu.Unlock()
		b.mu.Lock()
		autoClose := b.autoClose
		b.mu.Unlock()
		if unclaimed && !autoClose {
			b.teardown(ws)
		}
		return
	}
	if cs.holdTimer != nil {
		cs.holdTimer.Stop()
		cs.holdTimer = nil
	}
	teardown := false
	viewing := ""
	if cs.streams == 0 {
		forgetClient(ws, clientID, cs)
		viewing = cs.currentSessionID
		teardown = len(ws.clients) == 0
	} else {
		// The client gave up its claim while streams are still open, which
		// is what a clean exit looks like. Remember it so the final detach
		// skips the reconnect grace.
		cs.released = true
	}
	ws.clientsMu.Unlock()
	ws.cancelUnwatchedRun(viewing)
	if teardown {
		b.teardown(ws)
	}
}

func (b *Backend) detachStream(ws *Workspace, clientID string) {
	b.mu.Lock()
	grace := b.detachGrace
	b.mu.Unlock()

	ws.clientsMu.Lock()
	cs, ok := ws.clients[clientID]
	if !ok {
		ws.clientsMu.Unlock()
		return
	}
	if cs.streams > 0 {
		cs.streams--
	}
	teardown := false
	viewing := ""
	released := false
	if cs.streams == 0 && cs.holdTimer == nil {
		if grace > 0 && !cs.released {
			// The stream dropped without the client releasing its claim, so
			// treat it as an interruption rather than an exit: hold the
			// workspace under a timer long enough for the client's
			// reconnect to re-attach (AttachClient stops the timer).
			cs.holdTimer = time.AfterFunc(grace, func() {
				b.expireHold(ws, clientID, cs)
			})
		} else {
			forgetClient(ws, clientID, cs)
			viewing = cs.currentSessionID
			teardown = len(ws.clients) == 0
			released = cs.released
		}
	}
	ws.clientsMu.Unlock()
	b.claimEnded(ws, viewing, teardown, released)
}

// cancelUnwatchedRun cancels sessionID's run when no client still views it
// (one in detach grace counts); callers must not hold clientsMu.
func (w *Workspace) cancelUnwatchedRun(sessionID string) {
	if sessionID == "" {
		return
	}
	coord := w.Coordinator()
	if coord == nil {
		return
	}
	// A viewer arriving after the check waits here, so its next prompt is accepted after the cancel and survives it.
	defer w.unwatchedMu.lock(sessionID)()
	w.clientsMu.Lock()
	watched := false
	for _, cs := range w.clients {
		if cs.currentSessionID == sessionID {
			watched = true
			break
		}
	}
	w.clientsMu.Unlock()
	if watched {
		return
	}
	if coord.IsSessionBusy(sessionID) {
		slog.Info("Cancelling run in a session no client is viewing",
			"workspace", w.ID, "session_id", sessionID)
	}
	coord.Cancel(sessionID)
}

// publishClientSession tells the workspace's event streams which session
// a client now views. It is called with clientsMu held; publishing never
// blocks.
func publishClientSession(ws *Workspace, clientID, sessionID string) {
	ws.clientSessionBroker().Publish(pubsub.UpdatedEvent, proto.ClientSession{ClientID: clientID, SessionID: sessionID})
}

// clientSessionBroker returns the broker of client session changes,
// creating it on first use.
func (ws *Workspace) clientSessionBroker() *pubsub.Broker[proto.ClientSession] {
	ws.sessionsOnce.Do(func() { ws.sessions = pubsub.NewBroker[proto.ClientSession]() })
	return ws.sessions
}

// forgetClient removes a client's claim on the workspace. Its session is
// cleared for the event streams first, so that they do not keep showing a
// client that is gone, and its LSP host registration goes with it. It is
// called with clientsMu held.
func forgetClient(ws *Workspace, clientID string, cs *clientState) {
	if cs.currentSessionID != "" {
		publishClientSession(ws, clientID, "")
	}
	delete(ws.clients, clientID)
	if cs.lspHost != nil {
		syncLSPHost(ws)
	}
	// The terminal calls the client was running can no longer be answered.
	// A stream that merely dropped keeps them: the client may be back
	// within the detach grace, still running them.
	if ws.App != nil && ws.Terminal != nil {
		ws.Terminal.DropClient(clientID)
	}
	ws.updateTerminalViewersLocked()
	ws.hostCalls().dropClient(clientID)
	// What the client set up for its sessions goes with it, even when it
	// left without undoing it, as a client that crashed does.
	if sessions := ws.disown(clientID); len(sessions) > 0 {
		go ws.releaseSessions(clientID, sessions)
	}
}

// ClientSessions returns the session each client of the workspace views,
// for the clients that have one. It is sent to an event stream as it
// opens, so a client that starts after another one learns its session.
func (b *Backend) ClientSessions(workspaceID string) ([]proto.ClientSession, error) {
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return nil, ErrWorkspaceNotFound
	}
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	var out []proto.ClientSession
	for id, cs := range ws.clients {
		if cs.currentSessionID != "" {
			out = append(out, proto.ClientSession{ClientID: id, SessionID: cs.currentSessionID})
		}
	}
	return out, nil
}

// teardown removes the workspace from the index, shuts down its
// underlying [app.App], and triggers a server shutdown if it was the
// last workspace alive.
//
// Callers reach teardown after observing len(ws.clients) == 0 while
// holding ws.clientsMu and then releasing it. Between that release
// and the b.mu.Lock below, a concurrent CreateWorkspace may have
// re-registered a client (CreateWorkspace holds b.mu while doing so,
// so it is mutually exclusive with this critical section). teardown
// re-checks under both locks (in the canonical b.mu -> ws.clientsMu
// order) and aborts if the workspace has been re-claimed.
func (b *Backend) teardown(ws *Workspace) {
	b.mu.Lock()
	ws.clientsMu.Lock()
	if len(ws.clients) > 0 {
		// Race: a CreateWorkspace re-registered a client
		// between the detach path dropping ws.clientsMu and us
		// taking b.mu. Abort: the workspace is still alive.
		ws.clientsMu.Unlock()
		b.mu.Unlock()
		return
	}
	ws.clientsMu.Unlock()
	if !b.unregisterLocked(ws) {
		b.mu.Unlock()
		return
	}
	// This call now owns the shutdown; count it while mu is still held so
	// a concurrent ShutdownWorkspaces waits for it (see b.teardowns).
	b.teardowns.Add(1)
	// Arm (or, with lingering disabled, request) the idle shutdown. It
	// only proceeds once there is genuinely nothing left: no live
	// workspaces AND no create in flight. Deferring via the linger lets a
	// client returning moments later reuse this server instead of racing
	// its shutdown.
	shutdownNow := b.scheduleShutdownIfIdleLocked()
	b.mu.Unlock()

	// Done is deferred so a shutdown that panics, which the HTTP layer
	// recovers from, cannot leave a server stop waiting on it.
	func() {
		defer b.teardowns.Done()
		ws.invokeShutdown()
	}()

	if shutdownNow {
		slog.Info("Last workspace removed, shutting down server...")
		b.shutdownFn()
	}
}

// lookupLocked returns the ID of the workspace registered for the
// directory at key. It matches the resolved path first and then, when dir
// is known, the directory itself: EvalSymlinks leaves some spellings of
// one directory apart (another case on a case-insensitive filesystem; on
// Windows a junction, subst drive or UNC path), and each of them must join
// the same workspace rather than open its data directory a second time.
// It does no IO and must be called with b.mu held.
func (b *Backend) lookupLocked(key string, dir dirid.ID) (string, bool) {
	if id, ok := b.pathIndex[key]; ok {
		return id, true
	}
	for id, ws := range b.workspaces.Seq2() {
		if dir.Same(ws.dirID) {
			return id, true
		}
	}
	return "", false
}

// unregisterLocked removes ws from the backend and reports whether this
// caller now owns its shutdown. It must be called with b.mu held.
func (b *Backend) unregisterLocked(ws *Workspace) bool {
	if !b.workspaces.CompareAndDelete(ws.ID, ws) {
		return false
	}
	if id, ok := b.pathIndex[ws.resolvedPath]; ok && id == ws.ID {
		delete(b.pathIndex, ws.resolvedPath)
	}
	return true
}

// scheduleShutdownIfIdleLocked decides what to do about server shutdown
// after a workspace count or pending-create change. It must be called
// with b.mu held.
//
// It returns true only when the caller should shut the server down
// synchronously (after releasing b.mu) — that is, when the server is idle
// and lingering is disabled (lingerDelay <= 0). When lingering is enabled
// it instead arms a one-shot timer that re-checks idleness after
// lingerDelay and shuts down then, and returns false. When the server is
// not idle (a workspace is live or a create is in flight) it does
// nothing and returns false.
//
// Returning true also latches [Backend.closing], since the caller has to
// release b.mu before it can run shutdownFn.
func (b *Backend) scheduleShutdownIfIdleLocked() (shutdownNow bool) {
	if b.shutdownFn == nil || b.closing || !b.idleShutdown {
		return false
	}
	if b.workspaces.Len() != 0 || b.pending != 0 {
		return false
	}
	if b.lingerDelay <= 0 {
		b.closing = true
		return true
	}
	if b.shutdownTimer == nil {
		b.shutdownTimer = time.AfterFunc(b.lingerDelay, b.maybeShutdown)
	}
	return false
}

// ArmIdleShutdown starts the idle-shutdown timer on a server that is not
// hosting anything yet. It is meant to be called once the server is
// reachable. The timer is otherwise armed only when a workspace or a
// create goes away, so a server whose spawning client never got as far as
// creating a workspace (it was interrupted, or failed first) would run
// forever. The first create cancels the timer, and [Backend.maybeShutdown]
// re-checks idleness when it fires.
//
// With lingering disabled (lingerDelay <= 0) a fresh server would exit
// before its client could create anything, so it waits out the create
// grace instead.
func (b *Backend) ArmIdleShutdown() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.shutdownFn == nil || b.closing || b.shutdownTimer != nil || !b.idleShutdown {
		return
	}
	if b.workspaces.Len() != 0 || b.pending != 0 {
		return
	}
	delay := b.lingerDelay
	if delay <= 0 {
		delay = b.createGrace
	}
	b.shutdownTimer = time.AfterFunc(delay, b.maybeShutdown)
}

// cancelShutdownLocked stops any armed idle-shutdown timer. It must be
// called with b.mu held.
func (b *Backend) cancelShutdownLocked() {
	if b.shutdownTimer != nil {
		b.shutdownTimer.Stop()
		b.shutdownTimer = nil
	}
}

// maybeShutdown is the idle-shutdown timer callback. It shuts the server
// down only if it is still idle when the linger window elapses; any
// create that arrived in the meantime cancelled the timer (or bumped
// pending / the workspace count), so this re-check makes the linger
// race-free. Deciding to exit latches [Backend.closing] under the same
// lock, so a create arriving in the gap before shutdownFn runs is
// refused instead of being initialized on a departing process.
func (b *Backend) maybeShutdown() {
	b.mu.Lock()
	b.shutdownTimer = nil
	idle := b.workspaces.Len() == 0 && b.pending == 0
	if idle {
		b.closing = true
	}
	fn := b.shutdownFn
	b.mu.Unlock()
	if idle && fn != nil {
		slog.Info("Server idle, shutting down...")
		fn()
	}
}

// DeleteWorkspace is the public entry point used by the HTTP DELETE
// handler. It releases the named client's creation hold; live streams
// from the same client remain attached and continue holding the
// workspace open until their own deferred DetachClient runs.
func (b *Backend) DeleteWorkspace(id, clientID string) error {
	return b.releaseHold(id, clientID)
}

// SetCurrentSession records which session the given client is
// currently viewing within the workspace. Passing an empty sessionID
// clears the client's current-session entry (e.g. the client has
// returned to the landing screen). The recorded session scopes the
// client's SSE stream: permission and question prompts are only
// delivered to clients viewing the session that raised them.
//
// The client must be actually attached — i.e. its [clientState] entry
// must exist and have at least one live stream. A bare creation hold
// (streams == 0) is rejected with [ErrClientNotAttached]. This
// guards against zombie writes from a client that has detached and
// against ghost presence from a hold-only client that never opened an
// SSE stream.
func (b *Backend) SetCurrentSession(ctx context.Context, workspaceID, clientID, sessionID string) error {
	if err := b.SetCurrentSessionOnAttach(workspaceID, clientID, sessionID); err != nil {
		return err
	}

	// A prompt that was raised while no client viewed the session
	// would otherwise stay unanswered until the run is cancelled.
	// Re-publish any pending prompt for the session the client just
	// switched to; the per-client stream filter limits delivery to
	// that session's viewers.
	if ws, ok := b.workspaces.Get(workspaceID); ok && sessionID != "" {
		b.republishPendingPrompts(ctx, ws, sessionID)
	}
	return nil
}

// SetCurrentSessionOnAttach is [Backend.SetCurrentSession] for a client that
// names its session as it attaches. It is sent the pending prompts by itself,
// so they are not published again to everyone who views the session.
func (b *Backend) SetCurrentSessionOnAttach(workspaceID, clientID, sessionID string) error {
	if _, err := validateClientID(clientID); err != nil {
		return err
	}
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return ErrWorkspaceNotFound
	}
	// Wait out an in-flight cancelUnwatchedRun so the prompt this client sends next outlives it.
	unlockSession := func() {}
	if sessionID != "" {
		unlockSession = ws.unwatchedMu.lock(sessionID)
	}
	ws.clientsMu.Lock()
	cs, ok := ws.clients[clientID]
	if !ok || cs.streams == 0 {
		// No entry, or hold-only (no live stream): refuse the
		// write. The presence record this is meant to feed
		// should only reflect clients that can actually observe
		// session events.
		ws.clientsMu.Unlock()
		unlockSession()
		return ErrClientNotAttached
	}
	changed := cs.currentSessionID != sessionID
	cs.currentSessionID = sessionID
	cs.sessionReported = true
	if changed {
		publishClientSession(ws, clientID, sessionID)
	}
	ws.clientsMu.Unlock()
	unlockSession()
	if changed {
		ws.setCurrentSession(sessionID)
	}
	return nil
}

// setCurrentSession tells the Lua plugins that a client went to a session,
// which is the current one for them until another client does. A client that
// goes back to the landing screen changes nothing: a prompt that a plugin
// sends then would start a session that nobody sees.
func (w *Workspace) setCurrentSession(sessionID string) {
	if sessionID != "" && w.App != nil {
		w.SetCurrentSession(sessionID)
	}
}

// ClientCurrentSession returns the session the given client is
// currently viewing within the workspace, or "" when the client has
// no session selected (e.g. the landing screen) or is unknown. The
// second return value reports whether the client has ever reported a
// session: a client that never did (e.g. an API client predating
// session reporting) is treated differently from one that explicitly
// cleared its selection.
func (b *Backend) ClientCurrentSession(workspaceID, clientID string) (string, bool) {
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return "", false
	}
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	cs, ok := ws.clients[clientID]
	if !ok {
		return "", false
	}
	return cs.currentSessionID, cs.sessionReported
}

// AttachedClients returns the number of clients currently viewing
// sessionID in the given workspace. Only clients with at least one live
// SSE stream (streams > 0) AND a matching currentSessionID are counted;
// pure creation holds do not contribute. Returns [ErrWorkspaceNotFound]
// if the workspace is unknown.
func (b *Backend) AttachedClients(workspaceID, sessionID string) (int, error) {
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return 0, ErrWorkspaceNotFound
	}
	return ws.AttachedClientsForSession(sessionID), nil
}

// AttachedClientsForSession returns the number of clients in this
// workspace whose currentSessionID equals sessionID and which have at
// least one live SSE stream. Hold-only clients (streams == 0) do not
// contribute. Acquires the workspace's [clientsMu] briefly; the
// returned count is a point-in-time snapshot.
func (w *Workspace) AttachedClientsForSession(sessionID string) int {
	w.clientsMu.Lock()
	defer w.clientsMu.Unlock()
	n := 0
	for _, cs := range w.clients {
		if cs.streams > 0 && cs.currentSessionID == sessionID {
			n++
		}
	}
	return n
}

// GetWorkspaceProto returns the proto representation of a workspace.
func (b *Backend) GetWorkspaceProto(id string) (proto.Workspace, error) {
	ws, err := b.GetWorkspace(id)
	if err != nil {
		return proto.Workspace{}, err
	}
	return workspaceToProto(ws), nil
}

// VersionInfo returns server version information.
func (b *Backend) VersionInfo() proto.VersionInfo {
	return proto.VersionInfo{
		Version:   version.Version,
		Commit:    version.Commit,
		BuildID:   version.BuildID,
		GoVersion: runtime.Version(),
		Platform:  fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),

		ProtocolVersion: proto.ProtocolVersion,
	}
}

// Config returns the server-level configuration.
func (b *Backend) Config() *config.ConfigStore {
	return b.cfg
}

// ShutdownWorkspaces refuses new creates and tears down every hosted
// workspace in parallel, so interrupted work is recorded before exit. It
// also waits for teardowns already under way, such as one started by an
// expired detach grace. It returns ctx's error, naming the stragglers in
// the log, if ctx ends first.
func (b *Backend) ShutdownWorkspaces(ctx context.Context) error {
	b.mu.Lock()
	b.closing = true
	b.cancelShutdownLocked()
	var owned []*Workspace
	for _, ws := range slices.Collect(b.workspaces.Seq()) {
		if b.unregisterLocked(ws) {
			owned = append(owned, ws)
		}
	}
	b.mu.Unlock()

	remaining := csync.NewMap[string, struct{}]()
	var wg sync.WaitGroup
	for _, ws := range owned {
		slog.Info("Shutting down workspace", "workspace", ws.ID)
		remaining.Set(ws.ID, struct{}{})
		wg.Go(func() {
			ws.invokeShutdown()
			remaining.Del(ws.ID)
		})
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		b.teardowns.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		slog.Warn("Gave up waiting for workspaces to shut down; their final state may not be recorded",
			"workspaces", slices.Sorted(maps.Keys(remaining.Copy())))
		return ctx.Err()
	}
}

// ShutdownIfIdle shuts the server down only when it is hosting no
// workspaces and has no creates in flight, reporting false when it declined
// because work is live.
//
// This is the only shutdown a client may request. A client asks in order to
// replace a version-mismatched server, and it cannot check idleness itself
// without a second round trip a new session can slip into. Deciding here,
// under the lock creates and teardowns take, closes that window: the answer
// is atomic, and granting it latches the decision so creates arriving
// afterwards are refused.
//
// A server started explicitly always declines: the user asked for it, and
// the replacement a client spawns would not keep running the way it does.
func (b *Backend) ShutdownIfIdle() bool {
	b.mu.Lock()
	if !b.idleShutdown {
		b.mu.Unlock()
		slog.Warn("Refusing shutdown request: the server was started explicitly")
		return false
	}
	live, pending := b.workspaces.Len(), b.pending
	idle := live == 0 && pending == 0
	if idle {
		b.closing = true
	}
	fn := b.shutdownFn
	b.mu.Unlock()
	if !idle {
		slog.Warn("Refusing shutdown request: server is not idle",
			"workspaces", live, "pending_creates", pending)
		return false
	}
	if fn != nil {
		fn()
	}
	return true
}

// Closing reports whether the server has committed to shutting down. The
// decision is final: once it reports true, it always will.
func (b *Backend) Closing() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closing
}

// resolveWorkspaceKey returns a stable canonical form of path suitable
// for use as a dedup key. It applies filepath.Abs, then attempts
// filepath.EvalSymlinks; because EvalSymlinks errors on non-existent
// paths, it falls back to the cleaned absolute path in that case.
func resolveWorkspaceKey(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	return abs, nil
}

// validateClientID returns the trimmed UUID string or an error if the
// input is empty or not a valid UUID.
func validateClientID(id string) (string, error) {
	if id == "" {
		return "", ErrInvalidClientID
	}
	if _, err := uuid.Parse(id); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidClientID, err)
	}
	return id, nil
}

func workspaceToProto(ws *Workspace) proto.Workspace {
	cfg := ws.Cfg.Config()
	// Report the mode the permission service actually enforces rather
	// than the startup override. The override is a one-shot seed that
	// app.New reads at construction; runtime toggles reach only the
	// service, so reporting the override would show a client "normal"
	// while the server auto-approves everything.
	//
	// ws.Permissions is safe to dereference here: it is promoted from
	// the embedded app.App, which CreateWorkspace always populates
	// alongside ws.Cfg, and ws.Cfg is already dereferenced above.
	out := proto.Workspace{
		ID:             ws.ID,
		Path:           ws.Path,
		PermissionMode: proto.PermissionModeToProto(ws.Permissions.PermissionMode()),
		Channels:       ws.Cfg.Overrides().EnabledChannels,
		Prompts:        ws.Cfg.Overrides().Prompts,
		DataDir:        cfg.Options.DataDirectory,
		Debug:          cfg.Options.Debug,
		Config:         cfg.Redacted(),
		ShouldOnboard:  ws.Cfg.ShouldOnboard(),
		Version:        version.Version,

		ProtocolVersion: proto.ProtocolVersion,
	}
	if ws.Skills != nil {
		out.Skills = skillStatesToProto(ws.Skills.States())
	}
	return out
}

// joinMismatch reports why a duplicate create may not join existing.
// Channels must match exactly. Prompts only have to match when the caller
// asked for some: a plain client may join a workspace opened with --prompt,
// but a --prompt the existing workspace would ignore must not be dropped
// without a word.
func joinMismatch(existing *Workspace, args proto.Workspace) error {
	if !stringSlicesEqual(existing.Cfg.Overrides().EnabledChannels, args.Channels) {
		return ErrChannelOptInMismatch
	}
	if len(args.Prompts) > 0 && !maps.Equal(existing.Cfg.Overrides().Prompts, args.Prompts) {
		return ErrPromptOverrideMismatch
	}
	return nil
}

// logFirstWinsMismatch emits a debug line whenever a second
// CreateWorkspace at the same resolved path arrives with flags that
// differ from the originating workspace. The existing workspace wins;
// the incoming flags are silently ignored.
//
// The comparison is done against the incoming args as the caller sent
// them — including empty/zero values — rather than after defaulting.
// This means that, for example, a second caller who omits DataDir
// while the first set one will still log the mismatch.
func logFirstWinsMismatch(existing *Workspace, args proto.Workspace) {
	existingCfg := existing.Cfg.Config()
	existingChannels := existing.Cfg.Overrides().EnabledChannels
	// Compare the internal modes. An unset request ("") asks for whatever
	// mode the project starts in, so it never counts as a mismatch.
	existingMode := existing.Cfg.Overrides().PermissionMode
	requestedMode := existingMode
	if args.PermissionMode != "" {
		requestedMode, _ = proto.ProtoModeToPermission(args.PermissionMode)
	}
	envDiffers := !stringSlicesEqual(existing.Env, args.Env)
	if existingMode == requestedMode &&
		existingCfg.Options.Debug == args.Debug &&
		existingCfg.Options.DataDirectory == args.DataDir &&
		!envDiffers &&
		stringSlicesEqual(existingChannels, args.Channels) &&
		maps.Equal(existing.Cfg.Overrides().Prompts, args.Prompts) {
		return
	}
	slog.Debug(
		"Workspace flag mismatch on duplicate create; first wins",
		"workspace_id", existing.ID,
		"path", existing.Path,
		"existing_permission_mode", proto.PermissionModeToProto(existingMode),
		"requested_permission_mode", proto.PermissionModeToProto(requestedMode),
		"existing_debug", existingCfg.Options.Debug,
		"requested_debug", args.Debug,
		"existing_data_dir", existingCfg.Options.DataDirectory,
		"requested_data_dir", args.DataDir,
		// Only flag the difference: the env values may hold secrets.
		"env_differs", envDiffers,
		"existing_channels", existingChannels,
		"requested_channels", args.Channels,
		"existing_prompts", existing.Cfg.Overrides().Prompts,
		"requested_prompts", args.Prompts,
	)
}

// stringSlicesEqual reports whether a and b contain the same strings
// in the same order. nil and empty are treated as equal.
func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

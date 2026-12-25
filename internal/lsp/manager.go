// Package lsp provides a manager for Language Server Protocol (LSP) clients.
package lsp

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	powernapconfig "charm.land/powernap/config"
	powernap "charm.land/powernap/lsp"
	"charm.land/powernap/lsp/protocol"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/fsext"
	"github.com/charmbracelet/crush/internal/log"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/sourcegraph/jsonrpc2"
)

const (
	// unavailableRetryDelay is how long a server whose command is missing,
	// or could not be spawned, is skipped before Crush looks for it again.
	unavailableRetryDelay = 30 * time.Second
	// maxStartFailureRetryDelay caps how long a server that keeps failing to
	// initialize is skipped. The first failure waits unavailableRetryDelay,
	// so a server that was only slow once comes back soon, and each further
	// failure doubles the wait, because each retry spawns a process and may
	// block for the full init timeout.
	maxStartFailureRetryDelay = 5 * time.Minute
)

// Manager handles lazy initialization of LSP clients based on file types.
type Manager struct {
	clients *csync.Map[string, *Client]
	// unavailable maps server names to the time they may be retried.
	unavailable *csync.Map[string, time.Time]
	// startFailures counts initialize failures in a row per server.
	startFailures *csync.Map[string, *atomic.Int32]
	cfg           *config.ConfigStore
	manager       *powernapconfig.Manager // replaced under mu, see servers
	states        *csync.Map[string, ClientInfo]
	// stateMu serializes recording client states, see handleClientUpdate.
	stateMu  sync.Mutex
	broker   *pubsub.Broker[Event]
	throttle *keyedThrottle
	now      func() time.Time
	lookPath func(string) (string, error)

	// starting holds a semaphore per server name, held while starting
	// it, so each server starts once without one server's start holding
	// up another's.
	starting *csync.Map[string, chan struct{}]

	// mu guards the lifetime: life is cancelled, and work tracks the
	// goroutines it bounds, when StopAll or KillAll begins. It also
	// serializes replacing the client of a server in clients with the
	// checks that decide it.
	mu   sync.Mutex
	life context.Context
	stop context.CancelFunc
	work *sync.WaitGroup

	// onClientUpdate, when set, sees every client state
	// handleClientUpdate records. Tests use it.
	onClientUpdate func(client *Client, state ServerState)

	// defaults is the server catalog as it was before the user's
	// configuration was merged into manager. Never modified.
	defaults map[string]*powernapconfig.ServerConfig
	// sharedHost is the application that shares its language servers, or
	// nil. See [Manager.SetHost].
	sharedHost atomic.Pointer[Host]
	// hostSkipLogged holds the servers already reported as not shared
	// with the host because of their configuration.
	hostSkipLogged sync.Map
	// crushExecutable returns the executable hosted clients run to reach
	// the host. Nil means os.Executable.
	crushExecutable func() (string, error)
	// supersededCloseDelay overrides [supersededCloseDelay] when positive.
	supersededCloseDelay time.Duration
	// rehosting holds the servers [Manager.rehost] is moving to the host,
	// so that the starts of one server make one attempt between them.
	rehosting sync.Map
	// superseded holds the clients that were replaced by hosted ones and
	// are still running, with the timers that close them. They are no
	// longer in clients, and still have to be stopped with them. Guarded
	// by mu.
	superseded map[*Client]*time.Timer
}

// newServers returns the bundled servers with the user's merged in, and those
// as they were before, by all of their names.
func newServers(cfg *config.Config) (manager *powernapconfig.Manager, defaults map[string]*powernapconfig.ServerConfig) {
	manager = powernapconfig.NewManager()
	_ = manager.LoadDefaults()
	defaults = maps.Clone(manager.GetServers())
	for _, server := range manager.GetServers() {
		for _, alias := range server.Aliases {
			defaults[alias] = server
		}
	}
	// The bundled servers without file types are for no file unless the user
	// asks for them. Here they would start for all files, as the user's do.
	maps.DeleteFunc(manager.GetServers(), func(_ string, server *powernapconfig.ServerConfig) bool {
		return len(server.FileTypes) == 0
	})

	for name, clientConfig := range cfg.LSP {
		if clientConfig.Disabled {
			slog.Debug("LSP disabled by user config", "name", name)
			manager.RemoveServer(name)
			continue
		}

		// HACK: the user might have the command name in their config instead
		// of the actual name. Find and use the correct name.
		actualName := resolveServerName(manager, name)
		// That can be an alias. The server has to go by it from here on, since
		// that is where its configuration is.
		manager.RemoveServer(actualName)
		manager.AddServer(actualName, &powernapconfig.ServerConfig{
			Command:     clientConfig.Command,
			Args:        clientConfig.Args,
			Environment: clientConfig.Env,
			FileTypes:   clientConfig.FileTypes,
			RootMarkers: clientConfig.RootMarkers,
			InitOptions: clientConfig.InitOptions,
			Settings:    clientConfig.Options,
		})
	}
	return manager, defaults
}

// NewManager creates a new LSP manager service.
func NewManager(cfg *config.ConfigStore) *Manager {
	life, stop := context.WithCancel(context.Background())
	manager, defaults := newServers(cfg.Config())
	return &Manager{
		clients:       csync.NewMap[string, *Client](),
		unavailable:   csync.NewMap[string, time.Time](),
		startFailures: csync.NewMap[string, *atomic.Int32](),
		starting:      csync.NewMap[string, chan struct{}](),
		life:          life,
		stop:          stop,
		work:          new(sync.WaitGroup),
		cfg:           cfg,
		manager:       manager,
		defaults:      defaults,
		states:        csync.NewMap[string, ClientInfo](),
		broker:        pubsub.NewBroker[Event](),
		throttle:      newKeyedThrottle(diagnosticsPublishInterval),
		now:           time.Now,
		lookPath:      exec.LookPath,
	}
}

// servers returns the configured servers by name.
func (s *Manager) servers() map[string]*powernapconfig.ServerConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.manager.GetServers()
}

// Reconfigure follows a change of the config. A server that is set up in
// another way now stops, and starts anew when it is next needed.
func (s *Manager) Reconfigure(ctx context.Context) {
	before := s.servers()
	s.mu.Lock()
	s.manager, _ = newServers(s.cfg.Config())
	s.mu.Unlock()
	after := s.servers()

	names := maps.Clone(before)
	maps.Copy(names, after)
	for name := range names {
		if reflect.DeepEqual(before[name], after[name]) {
			continue
		}
		if client, ok := s.clients.Take(name); ok {
			client.Shutdown()
			// A start that this cuts short is recorded as a failure, which
			// the rest forgets.
			_ = client.WaitReady(ctx)
			client.SetServerState(StateStopped)
		}
		s.ResetUnavailable(name)
		if s.isUserConfigured(name) {
			s.handleClientUpdate(name, nil)
		} else if _, ok := s.states.Take(name); ok {
			s.broker.Publish(pubsub.DeletedEvent, Event{Type: EventStateChanged, Name: name, State: StateStopped})
		}
	}
}

// Clients returns the map of LSP clients; a nil manager has none.
func (s *Manager) Clients() *csync.Map[string, *Client] {
	if s == nil {
		return csync.NewMap[string, *Client]()
	}
	return s.clients
}

// TrackConfigured notifies the UI about user-configured LSP servers without
// starting them. Servers start on demand via Start().
func (s *Manager) TrackConfigured(ctx context.Context) {
	var wg sync.WaitGroup
	for name := range s.servers() {
		if !s.isUserConfigured(name) {
			continue
		}
		wg.Go(func() {
			s.handleClientUpdate(name, nil)
		})
	}
	wg.Wait()
}

// Start starts an LSP server that can handle the given file path.
// If an appropriate LSP is already running, this is a no-op.
func (s *Manager) Start(ctx context.Context, path string) {
	if ctx.Err() != nil {
		return
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if !fsext.HasPrefix(path, s.cfg.WorkingDir()) {
		return
	}

	// Most of the bundled servers do not handle this file. Filter them out
	// here so only servers that already have a client, or whose file types
	// match, get a goroutine and the full start checks.
	var (
		wg   sync.WaitGroup
		base = strings.ToLower(filepath.Base(path))
		kind = powernap.DetectLanguage(path)
	)
	for name, server := range s.servers() {
		if _, ok := s.clients.Get(name); !ok && !matchesFiletype(server.FileTypes, base, kind) {
			continue
		}
		wg.Go(func() {
			s.startServer(ctx, name, path, server)
		})
	}
	wg.Wait()
}

// OpenInBackground opens path in its servers, starting them, without waiting.
func (s *Manager) OpenInBackground(path string) {
	if s == nil || path == "" {
		return
	}
	life, done := s.track()
	go func() {
		defer done()
		defer log.RecoverPanic("lsp.OpenInBackground", nil)
		s.Start(life, path)
		for client := range s.clients.Seq() {
			_ = client.OpenFile(life, path)
		}
	}()
}

// track counts a goroutine bound by the current lifetime until done is called.
func (s *Manager) track() (life context.Context, done func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.work.Add(1)
	return s.life, s.work.Done
}

// endLife ends the current lifetime, begins anew, and returns the ended
// lifetime's goroutines. Wait for them only once the servers are gone: they
// may be blocked on a server until it dies.
func (s *Manager) endLife() (work *sync.WaitGroup) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop()
	work = s.work
	s.life, s.stop = context.WithCancel(context.Background())
	s.work = new(sync.WaitGroup)
	return work
}

// skipAutoStartCommands contains commands that are too generic or ambiguous to
// auto-start without explicit user configuration.
var skipAutoStartCommands = map[string]bool{
	"buck2":   true,
	"buf":     true,
	"cue":     true,
	"dart":    true,
	"deno":    true,
	"dotnet":  true,
	"dprint":  true,
	"gleam":   true,
	"java":    true,
	"julia":   true,
	"koka":    true,
	"node":    true,
	"npx":     true,
	"perl":    true,
	"plz":     true,
	"python":  true,
	"python3": true,
	"R":       true,
	"racket":  true,
	"rome":    true,
	"rubocop": true,
	"ruff":    true,
	"scarb":   true,
	"solc":    true,
	"stylua":  true,
	"swipl":   true,
	"tflint":  true,
}

func (s *Manager) startServer(ctx context.Context, name, filepath string, server *powernapconfig.ServerConfig) {
	var (
		isUserConfigured = s.isUserConfigured(name)
		autoLSP          = s.cfg.Config().Options.AutoLSP
	)
	if !isUserConfigured && autoLSP != nil && !*autoLSP {
		slog.Debug("Auto-start LSP disabled", "name", name)
		return
	}

	cfg := s.buildConfig(name, server)
	if cfg.Disabled {
		return
	}

	// Each server starts once: a start waits for the one under way, and
	// then finds its client.
	starting, _ := s.starting.LoadOrStore(name, make(chan struct{}, 1))
	select {
	case starting <- struct{}{}:
	case <-ctx.Done():
		return
	}
	defer func() { <-starting }()

	// A restart stops the client for a while; it is waited on, not
	// replaced.
	if client, ok := s.clients.Get(name); ok && client.restarting.Load() {
		if client.WaitReady(ctx) != nil {
			return
		}
	}

	if client, ok := s.running(name); ok {
		s.handleClientUpdate(name, client)
		// Already done, unless the host can take the server over now.
		s.rehost(name, client, server)
		return
	}

	// A server the host application offers is reached on the host, so it
	// does not have to be installed here. Whether the server is wanted at
	// all is decided as for a local one.
	target := s.hostTarget(name, server)
	switch {
	case target != nil:
		if !isUserConfigured && skipAutoStartCommands[server.Command] {
			return
		}
		if !handles(server, filepath, s.cfg.WorkingDir()) {
			return
		}
	case isUserConfigured:
		if !handles(server, filepath, s.cfg.WorkingDir()) {
			return
		}
		if s.recentlyUnavailable(name) {
			return
		}
	default:
		if !s.canAutoStart(name, filepath, s.cfg.WorkingDir(), server) {
			return
		}
	}

	if target != nil {
		if s.launch(ctx, name, cfg, target) {
			return
		}
		// The host did not serve it: leave the host alone for a while,
		// and run the server here like any other.
		s.markUnavailable(hostKeyPrefix + name)
		if !isUserConfigured && !s.commandAvailable(name, server) {
			return
		}
		if client, ok := s.running(name); ok {
			s.handleClientUpdate(name, client)
			return
		}
	}
	s.launch(ctx, name, cfg, nil)
}

// running returns the client of the server name when there is nothing to
// start: the client is ready, starting or disabled, and its connection is
// not known to be gone.
func (s *Manager) running(name string) (*Client, bool) {
	client, ok := s.clients.Get(name)
	if !ok || !reusable(client) {
		return nil, false
	}
	return client, true
}

func reusable(client *Client) bool {
	switch client.GetServerState() {
	case StateReady, StateStarting, StateDisabled:
		return client.alive()
	}
	return false
}

// create makes the client of the server name: of the host's server when
// target is not nil, of a server of its own otherwise.
func (s *Manager) create(name string, cfg config.LSPConfig, target *hostTarget) (*Client, error) {
	client, err := newClient(
		name,
		cfg,
		s.cfg.Resolver,
		s.cfg.Env,
		s.cfg.WorkingDir(),
		s.cfg.Config().Options.DebugLSP,
		target,
	)
	if err != nil {
		return nil, err
	}
	client.onLost = func(c *Client) { s.clientLost(name, c) }
	return client, nil
}

// initialize runs the LSP handshake of a new client. A client that fails
// it is shut down. A client that was stopped on purpose meanwhile, by
// [Manager.StopAll] or [Manager.KillAll], is left to whoever stopped it,
// and the error is [errStopped]: the server did not fail.
//
// Initialization is bound by the manager's lifetime, life, not the
// caller's request: it can take seconds, and the server must outlive any
// single request.
func (s *Manager) initialize(life context.Context, name string, client *Client, cfg config.LSPConfig) error {
	client.serverState.Store(StateStarting)

	initCtx, cancel := context.WithTimeout(life, time.Duration(cmp.Or(cfg.Timeout, 30))*time.Second)
	defer cancel()
	// Shutting down the client, as Reconfigure does, cuts the start short too.
	defer context.AfterFunc(client.ctx, cancel)()

	if _, err := client.Initialize(initCtx, s.cfg.WorkingDir()); err != nil {
		// A restart closed the connection under the handshake, and goes
		// on with the client.
		if client.restarting.Load() {
			return errRestarted
		}
		// Asked before the client is shut down here, which marks it as
		// stopped too.
		if errors.Is(client.interrupted(), errStopped) {
			return errStopped
		}
		client.Shutdown()
		// Ending the lifetime, as StopAll and KillAll do, cuts the start
		// short, which is no failure.
		if life.Err() != nil {
			client.SetServerState(StateStopped)
			return errStopped
		}
		return err
	}
	s.clearUnavailable(name)
	s.startFailures.Del(name)

	err := client.WaitForServerReady(initCtx)
	switch {
	case err == nil:
		client.SetServerState(StateReady)
	case errors.Is(err, errStopped), errors.Is(err, errConnectionLost):
		// Handled below.
	default:
		slog.Warn("LSP server not fully ready, continuing anyway", "name", name, "error", err)
		client.SetServerState(StateError)
	}

	// The client may have been stopped, or its connection may have gone
	// away, while it was starting, which the states set above would hide.
	switch client.interrupted() {
	case errStopped:
		client.SetServerState(StateStopped)
		return errStopped
	case errConnectionLost:
		client.SetServerState(StateError)
		client.Shutdown()
		return errConnectionLost
	}
	if life.Err() != nil {
		client.SetServerState(StateStopped)
		return errStopped
	}
	return nil
}

// connect returns an initialized client of the host's server, without
// making it the client of the server name.
func (s *Manager) connect(name string, cfg config.LSPConfig, target *hostTarget) (*Client, error) {
	life, done := s.track()
	defer done()
	client, err := s.create(name, cfg, target)
	if err != nil {
		return nil, err
	}
	if err := s.initialize(life, name, client, cfg); err != nil {
		return nil, err
	}
	return client, nil
}

// launch starts the server name, on the host when target is not nil, and
// makes it the server's client. It reports whether the server is taken
// care of; false means it could not be started.
func (s *Manager) launch(ctx context.Context, name string, cfg config.LSPConfig, target *hostTarget) bool {
	client, err := s.create(name, cfg, target)
	if err != nil {
		if target != nil {
			slog.Warn("Failed to create LSP client for the host's server", "name", name, "host", target.name, "error", err)
		} else {
			slog.Error("Failed to create LSP client", "name", name, "error", err)
			// Usually the command is missing. Retrying that is cheap, so a
			// server installed mid-session is picked up soon.
			s.markUnavailable(name)
		}
		return false
	}

	// Only store non-nil clients. If another goroutine raced us,
	// prefer the already-stored client. A caller bound by a lifetime that
	// has ended must not start anything; checking under mu means StopAll
	// and KillAll find any client added.
	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		client.Shutdown()
		return true
	}
	if existing, ok := s.running(name); ok {
		s.mu.Unlock()
		client.Shutdown()
		s.handleClientUpdate(name, existing)
		return true
	}
	if existing, ok := s.clients.Get(name); ok && existing.GetServerState() == StateError {
		// A client left in the error state (for example by a failed
		// restart) may still have a live server process. Shut it down
		// before replacing it so the process is not orphaned.
		existing.Shutdown()
	}
	life, work := s.life, s.work
	work.Add(1)
	defer work.Done()
	end := client.beginStart()
	client.serverState.Store(StateStarting)
	s.clients.Set(name, client)
	s.mu.Unlock()
	s.handleClientUpdate(name, client)

	err = s.initialize(life, name, client, cfg)
	end()
	if err != nil {
		if errors.Is(err, errRestarted) {
			// The client stays: the restart has it now.
			return true
		}
		s.clients.CompareAndDelete(name, client)
		if errors.Is(err, errStopped) {
			// Stopped on purpose: there is nothing to fall back to,
			// and nothing to hold against the host.
			slog.Debug("LSP client stopped while starting", "name", name)
			s.handleClientUpdate(name, client)
			return true
		}
		client.SetServerState(StateError)
		if target != nil {
			// Not an error: the server is started locally instead.
			slog.Warn("LSP host did not serve the server, starting it locally", "name", name, "host", target.name, "error", err)
			return false
		}
		slog.Error("LSP client initialization failed", "name", name, "error", err)
		s.markStartFailure(name)
		s.handleClientUpdate(name, client)
		return false
	}

	// The client may have been replaced while it was starting, by one of
	// a host that announced itself meanwhile.
	if current, ok := s.clients.Get(name); ok {
		client = current
	}
	s.handleClientUpdate(name, client)

	// A host may also have announced itself after this start looked for
	// one and before its client was there for [Manager.reconcile] to see.
	// SetHost stores the host and then looks at the clients; this stored
	// the client and now looks at the host: one of them sees the other.
	if server, ok := s.servers()[name]; ok {
		s.rehost(name, client, server)
	}

	if host, ok := client.Host(); ok {
		slog.Debug("LSP client started", "name", name, "host", host)
	} else {
		slog.Debug("LSP client started", "name", name)
	}
	return true
}

// clientLost is called when the connection of a client to its server went
// away: the server exited, or the host application closed the connection.
// The client is dropped, so that the next start connects or spawns again
// instead of finding a client that looks ready.
func (s *Manager) clientLost(name string, client *Client) {
	stored := s.clients.CompareAndDelete(name, client)
	client.Shutdown()
	if stored {
		s.handleClientUpdate(name, client)
	}
}

// executable returns the crush executable hosted clients run.
func (s *Manager) executable() (string, error) {
	if s.crushExecutable != nil {
		return s.crushExecutable()
	}
	return os.Executable()
}

func (s *Manager) canAutoStart(
	name, filePath, workDir string,
	server *powernapconfig.ServerConfig,
) bool {
	if skipAutoStartCommands[server.Command] {
		slog.Debug("LSP command too generic for auto-start, skipping", "name", name, "command", server.Command)
		return false
	}

	// The unavailable check is a map lookup. Filtering by file type is cheap
	// and usually rejects a server before the root marker check, which may
	// read the working directory. Do all of them before searching PATH,
	// which can require a stat for every directory in PATH.
	if s.recentlyUnavailable(name) {
		return false
	}
	if !handles(server, filePath, workDir) {
		return false
	}
	return s.commandAvailable(name, server)
}

// commandAvailable reports whether the server's command is installed. A
// missing command is remembered for a while, so PATH is not searched on
// every start.
func (s *Manager) commandAvailable(name string, server *powernapconfig.ServerConfig) bool {
	if s.recentlyUnavailable(name) {
		return false
	}
	if _, err := s.lookPath(server.Command); err != nil {
		slog.Debug("LSP server not installed, skipping", "name", name, "command", server.Command)
		s.markUnavailable(name)
		return false
	}
	s.clearUnavailable(name)
	return true
}

func (s *Manager) isUserConfigured(name string) bool {
	cfg, ok := s.cfg.Config().LSP[name]
	return ok && !cfg.Disabled
}

func (s *Manager) recentlyUnavailable(name string) bool {
	retryAt, exists := s.unavailable.Get(name)
	if !exists {
		return false
	}
	if s.now().Before(retryAt) {
		return true
	}
	s.unavailable.Del(name)
	return false
}

func (s *Manager) markUnavailable(name string) {
	s.markUnavailableFor(name, unavailableRetryDelay)
}

// markUnavailableFor skips the server for the given duration.
func (s *Manager) markUnavailableFor(name string, delay time.Duration) {
	s.unavailable.Set(name, s.now().Add(delay))
}

func (s *Manager) clearUnavailable(name string) {
	s.unavailable.Del(name)
}

// markStartFailure skips a server that failed to initialize, doubling the
// wait with each failure in a row.
func (s *Manager) markStartFailure(name string) {
	failures := s.startFailures.GetOrSet(name, func() *atomic.Int32 {
		return new(atomic.Int32)
	}).Add(1)
	delay := unavailableRetryDelay << min(failures-1, 4)
	s.markUnavailableFor(name, min(delay, maxStartFailureRetryDelay))
}

// ResetUnavailable lets a server that was skipped after failing to start be
// tried again on its next use. An empty name resets every server.
func (s *Manager) ResetUnavailable(name string) {
	if name != "" {
		s.unavailable.Del(name)
		s.startFailures.Del(name)
		return
	}
	s.unavailable.Reset(map[string]time.Time{})
	s.startFailures.Reset(map[string]*atomic.Int32{})
}

func (s *Manager) buildConfig(name string, server *powernapconfig.ServerConfig) config.LSPConfig {
	cfg := config.LSPConfig{
		Command:     server.Command,
		Args:        server.Args,
		Env:         server.Environment,
		FileTypes:   server.FileTypes,
		RootMarkers: server.RootMarkers,
		InitOptions: server.InitOptions,
		Options:     server.Settings,
	}
	if userCfg, ok := s.cfg.Config().LSP[name]; ok {
		cfg.Timeout = userCfg.Timeout
	}
	return cfg
}

func resolveServerName(manager *powernapconfig.Manager, name string) string {
	if _, ok := manager.GetServer(name); ok {
		return name
	}
	for sname, server := range manager.GetServers() {
		if server.Command == name {
			return sname
		}
	}
	return name
}

func handlesFiletype(sname string, fileTypes []string, filePath string) bool {
	if len(fileTypes) == 0 {
		return true
	}

	kind := powernap.DetectLanguage(filePath)
	name := strings.ToLower(filepath.Base(filePath))
	if matchesFiletype(fileTypes, name, kind) {
		slog.Debug("Handles file", "name", sname, "file", name, "kind", kind)
		return true
	}

	slog.Debug("Doesn't handle file", "name", sname, "file", name)
	return false
}

// matchesFiletype reports whether a file with the given lowercased base name
// and detected language matches any of fileTypes. An empty fileTypes matches
// every file.
func matchesFiletype(fileTypes []string, base string, kind protocol.LanguageKind) bool {
	if len(fileTypes) == 0 {
		return true
	}
	for _, filetype := range fileTypes {
		if filetype == string(kind) {
			return true
		}
		// Match base against "." + filetype without allocating.
		ext := strings.TrimPrefix(strings.ToLower(filetype), ".")
		if len(base) > len(ext) &&
			base[len(base)-len(ext)-1] == '.' &&
			strings.HasSuffix(base, ext) {
			return true
		}
	}
	return false
}

func hasRootMarkers(dir string, markers []string) bool {
	if len(markers) == 0 {
		return true
	}
	for _, pattern := range markers {
		// Use filepath.Glob for a non-recursive check in the root
		// directory. This avoids walking the entire tree (which is
		// catastrophic in large monorepos with node_modules, etc.).
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err == nil && len(matches) > 0 {
			return true
		}
	}
	return false
}

func handles(server *powernapconfig.ServerConfig, filePath, workDir string) bool {
	return handlesFiletype(server.Command, server.FileTypes, filePath) &&
		hasRootMarkers(workDir, server.RootMarkers)
}

// KillAll force-kills all the LSP clients. It waits for the goroutines
// using them until ctx is done.
//
// This is generally faster than [Manager.StopAll] because it doesn't wait for
// the server to exit gracefully, but it can lead to data loss if the server is
// in the middle of writing something.
// Generally it doesn't matter when shutting down Crush, though.
func (s *Manager) KillAll(ctx context.Context) {
	work := s.endLife()
	clients, superseded := s.stopping()
	var wg sync.WaitGroup
	for _, client := range superseded {
		wg.Go(client.Shutdown)
	}
	for name, client := range clients {
		wg.Go(func() {
			defer func() { s.handleClientUpdate(name, client) }()
			client.Shutdown()
			client.SetServerState(StateStopped)
			s.clients.CompareAndDelete(name, client)
			slog.Debug("Killed LSP client", "name", name)
		})
	}
	wg.Wait()
	done := make(chan struct{})
	go func() {
		work.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// stopping returns the clients to stop: the client of every server, and
// the clients that were replaced by hosted ones and are not closed yet,
// which are the caller's to close from here on.
//
// The clients are marked as being stopped under the lock that replacing a
// client takes. A replacement is therefore either in what is returned, or
// finds its client marked and gives up: nothing is left running behind the
// stop.
func (s *Manager) stopping() (clients map[string]*Client, superseded []*Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clients = s.clients.Copy()
	for _, client := range clients {
		client.closing.Store(true)
	}
	for client, timer := range s.superseded {
		timer.Stop()
		superseded = append(superseded, client)
	}
	clear(s.superseded)
	return clients, superseded
}

// StopAll stops all running LSP clients and clears the client map.
func (s *Manager) StopAll(ctx context.Context) {
	work := s.endLife()
	clients, superseded := s.stopping()
	var wg sync.WaitGroup
	for _, client := range superseded {
		wg.Go(func() {
			_ = client.Close(ctx)
			client.cancelCtx()
		})
	}
	for name, client := range clients {
		wg.Go(func() {
			defer func() { s.handleClientUpdate(name, client) }()
			if err := client.Close(ctx); err != nil &&
				!errors.Is(err, io.EOF) &&
				!errors.Is(err, context.Canceled) &&
				!errors.Is(err, jsonrpc2.ErrClosed) &&
				err.Error() != "signal: killed" {
				slog.Warn("Failed to stop LSP client", "name", name, "error", err)
			}
			client.cancelCtx()
			client.SetServerState(StateStopped)
			s.clients.CompareAndDelete(name, client)
			slog.Debug("Stopped LSP client", "name", name)
		})
	}
	wg.Wait()
	work.Wait()
}

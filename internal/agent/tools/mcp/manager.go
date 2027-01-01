package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sync/semaphore"
)

// ErrClientNotFound reports that a Manager has no live session for the
// named MCP server, either because no such server is configured or because
// it is not currently connected.
var ErrClientNotFound = errors.New("MCP client not found")

// Manager owns one app's MCP clients, registries and events, so workspaces never share servers.
type Manager struct {
	cfg       *config.ConfigStore
	sessions  *csync.Map[string, *ClientSession]
	states    *csync.Map[string, ClientInfo]
	authURLs  *csync.Map[string, *mcpoauth.Handler]
	tools     *csync.Map[string, []*Tool]
	prompts   *csync.Map[string, []*Prompt]
	resources *csync.Map[string, []*Resource]
	broker    *pubsub.Broker[Event]
	init      *initGate

	// renewals serialize session renewals per server.
	renewals *csync.Map[string, *semaphore.Weighted]
	// stale holds how to refresh the lists that failed, for when their server
	// answers again.
	stale     *csync.Map[staleList, func()]
	canSignIn atomic.Pointer[func(context.Context) (string, bool)]
	// suppressMus allows one browser-suppressed OAuth flow per server.
	suppressMus keyedMutex
	reinit      coalescer
	// prompter is nil when nobody will ever answer a server's questions.
	prompter *Prompter

	// commitMu makes committing a session atomic against teardown and Close.
	commitMu sync.Mutex
	// gens is bumped by teardown so in-flight attempts fail to commit; guarded by commitMu.
	gens map[string]uint64
	// signIns are the servers that want more scopes, one each; guarded by commitMu.
	signIns map[string]*pendingSignIn
	// closed is set by Close; guarded by commitMu.
	closed bool

	// signInWait is how long a call waits for a sign-in to start; a seam for tests.
	signInWait time.Duration
	// newTransport connects to a server; a seam so tests can run one in memory.
	newTransport func(ctx context.Context, cfg *config.ConfigStore, name string, m config.MCPConfig, resolver config.VariableResolver) (mcp.Transport, *mcpoauth.Handler, error)
	// newSession creates a client session; a seam so tests can skip real transports.
	newSession func(ctx context.Context, name string, m config.MCPConfig, resolver config.VariableResolver, channelOptIn bool) (*ClientSession, error)
}

// NewManager returns an empty Manager for the app whose config is cfg.
func NewManager(cfg *config.ConfigStore) *Manager {
	mgr := &Manager{
		cfg:       cfg,
		sessions:  csync.NewMap[string, *ClientSession](),
		states:    csync.NewMap[string, ClientInfo](),
		authURLs:  csync.NewMap[string, *mcpoauth.Handler](),
		tools:     csync.NewMap[string, []*Tool](),
		prompts:   csync.NewMap[string, []*Prompt](),
		resources: csync.NewMap[string, []*Resource](),
		renewals:  csync.NewMap[string, *semaphore.Weighted](),
		stale:     csync.NewMap[staleList, func()](),

		broker:  pubsub.NewBroker[Event](),
		init:    newInitGate(),
		gens:    map[string]uint64{},
		signIns: map[string]*pendingSignIn{},
	}
	mgr.signInWait = signInWait
	mgr.newTransport = createTransport
	mgr.newSession = mgr.createSession
	return mgr
}

// channelOptIn reports whether server name is opted in as a channel.
func (mgr *Manager) channelOptIn(name string, m config.MCPConfig) bool {
	return ChannelOptIn(m, mgr.cfg.Overrides().EnabledChannels, name)
}

// SubscribeEvents returns a channel for MCP events, excluding channel
// messages; see SubscribeChannelEvents.
func (mgr *Manager) SubscribeEvents(ctx context.Context) <-chan pubsub.Event[Event] {
	return mgr.subscribeFiltered(ctx, func(t EventType) bool { return t != EventChannelMessage })
}

// SubscribeChannelEvents returns a channel carrying only EventChannelMessage
// events. Consumers must check that the server is declared and opted in.
func (mgr *Manager) SubscribeChannelEvents(ctx context.Context) <-chan pubsub.Event[Event] {
	return mgr.subscribeFiltered(ctx, func(t EventType) bool { return t == EventChannelMessage })
}

func (mgr *Manager) subscribeFiltered(ctx context.Context, keep func(EventType) bool) <-chan pubsub.Event[Event] {
	raw := mgr.broker.Subscribe(ctx)
	out := make(chan pubsub.Event[Event], 64)
	go func() {
		defer close(out)
		for ev := range raw {
			if !keep(ev.Payload.Type) {
				continue
			}
			select {
			case out <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// GetStates returns the current state of all MCP clients. A nil Manager has
// no servers, which callers read as an empty set.
func (mgr *Manager) GetStates() map[string]ClientInfo {
	if mgr == nil {
		return nil
	}
	return mgr.states.Copy()
}

// GetState returns the state of a specific MCP client. A nil Manager has no
// servers, so the lookup always misses.
func (mgr *Manager) GetState(name string) (ClientInfo, bool) {
	if mgr == nil {
		return ClientInfo{}, false
	}
	return mgr.states.Get(name)
}

// Close tears down every server this Manager owns; later commits are rejected and a second Close is a no-op.
func (mgr *Manager) Close(ctx context.Context) error {
	mgr.commitMu.Lock()
	mgr.closed = true
	open := map[string]*ClientSession{}
	for name := range mgr.sessions.Copy() {
		open[name] = mgr.drop(name, ErrClientNotFound)
	}
	mgr.commitMu.Unlock()

	var wg sync.WaitGroup
	for name, session := range open {
		wg.Go(func() {
			done := make(chan error, 1)
			go func() {
				done <- session.Close()
			}()
			select {
			case err := <-done:
				if err != nil &&
					!errors.Is(err, io.EOF) &&
					!errors.Is(err, context.Canceled) &&
					err.Error() != "signal: killed" {
					slog.Warn("Failed to shutdown MCP client", "name", name, "error", err)
				}
			case <-ctx.Done():
			}
		})
	}
	wg.Wait()
	for name := range mgr.authURLs.Copy() {
		mgr.teardown(name)
	}
	for name := range mgr.states.Copy() {
		mgr.teardown(name)
		mgr.states.Del(name)
	}
	return nil
}

// drop takes a server's session, which the caller closes, along with what it
// offers and the sign-in its calls wait for. The caller holds commitMu.
func (mgr *Manager) drop(name string, err error) *ClientSession {
	session, _ := mgr.sessions.Take(name)
	mgr.tools.Del(name)
	mgr.prompts.Del(name)
	mgr.resources.Del(name)
	mgr.clearStale(name)
	mgr.endSignIn(name, err)
	if h, ok := mgr.authURLs.Take(name); ok {
		h.Close()
	}
	return session
}

// commit registers s as name's session and runs publish, atomically with
// respect to teardown and Close. It returns false, registering nothing, if
// the Manager is closed or name was torn down since generation gen.
func (mgr *Manager) commit(name string, gen uint64, s *ClientSession, publish func()) bool {
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	if mgr.closed || mgr.gens[name] != gen {
		return false
	}
	if old, ok := mgr.sessions.Swap(name, s); ok && old != s {
		go closeSession(name, old)
	}
	mgr.clearStale(name)
	mgr.endSignIn(name, nil)
	publish()
	return true
}

// lockRenewal waits until no renewal or refresh of a server is under way, or
// ctx ends. The returned func lets the next one in.
func (mgr *Manager) lockRenewal(ctx context.Context, name string) (func(), error) {
	mu, _ := mgr.renewals.LoadOrStore(name, semaphore.NewWeighted(1))
	if err := mu.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	return func() { mu.Release(1) }, nil
}

// listKinds are the kinds of lists a server has.
var listKinds = []string{"tools", "prompts", "resources"}

// refresh re-lists one kind of a server's capabilities. If the server does not
// answer in time, it tries once more after the next call the server finishes.
func (mgr *Manager) refresh(ctx context.Context, name, kind string, count func(*Counts) *int, list func(context.Context, *ClientSession) (int, error)) error {
	err := mgr.refreshOnce(ctx, name, kind, count, list)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		mgr.stale.Set(staleList{name, kind}, func() {
			if err := mgr.refreshOnce(context.WithoutCancel(ctx), name, kind, count, list); err != nil {
				slog.Warn("Failed to refresh MCP list again", "error", err)
			}
		})
	}
	return err
}

// refreshOnce re-lists under the renewal lock, so a stale error cannot tear
// down a replacement session. list returns the new count, which is merged into
// the server's existing counts.
func (mgr *Manager) refreshOnce(ctx context.Context, name, kind string, count func(*Counts) *int, list func(context.Context, *ClientSession) (int, error)) error {
	refreshed, err := mgr.lockRenewal(ctx, name)
	if err != nil {
		return err
	}
	defer refreshed()

	session, ok := mgr.sessions.Get(name)
	if !ok {
		return fmt.Errorf("%w: %s", ErrClientNotFound, name)
	}
	// The server asked for this, so it is no time to open a browser.
	n, err := list(mcpoauth.WithoutInteractive(ctx), session)
	if err != nil {
		// An error state closes the session. That would end the calls of a
		// server that is only busy, and keep the next call from asking the
		// user to sign in again.
		current, _ := mgr.sessions.Get(name)
		if refused := (*mcpoauth.InsufficientScopeError)(nil); errors.As(err, &refused) && kind != "resources" {
			mgr.askToList(name, session, refused)
		}
		if current == session && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) && !isOAuthInitErr(err) && !mcpoauth.IsRefusal(err) {
			mgr.updateState(name, StateError, err, session, Counts{})
		}
		return fmt.Errorf("refresh %s for MCP %s: %w", kind, name, err)
	}
	mgr.stale.Del(staleList{name, kind})
	mgr.updateCount(name, session, count, n)
	return nil
}

// updateCount records how long one of a session's lists is, unless the session
// was replaced since.
func (mgr *Manager) updateCount(name string, session *ClientSession, count func(*Counts) *int, n int) {
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	if current, ok := mgr.sessions.Get(name); !ok || current != session {
		return
	}
	info, _ := mgr.states.Get(name)
	*count(&info.Counts) = n
	mgr.setState(name, info.State, nil, session, info.Counts)
}

// clearStale forgets the lists of a server that were to be refreshed.
func (mgr *Manager) clearStale(name string) {
	for _, kind := range listKinds {
		mgr.stale.Del(staleList{name, kind})
	}
}

// currentGen returns a server's current generation without bumping it.
func (mgr *Manager) currentGen(name string) uint64 {
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	return mgr.gens[name]
}

// teardown bumps name's generation, closes its session and clears its
// registries, leaving its states entry to the caller.
func (mgr *Manager) teardown(name string) {
	mgr.commitMu.Lock()
	mgr.gens[name]++
	session := mgr.drop(name, ErrClientNotFound)
	mgr.commitMu.Unlock()
	closeSession(name, session)
}

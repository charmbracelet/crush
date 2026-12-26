package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"github.com/charmbracelet/crush/internal/pubsub"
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

	// renewMus serializes session renewals per server.
	renewMus keyedMutex
	// suppressMus allows one browser-suppressed OAuth flow per server.
	suppressMus keyedMutex
	reinit      coalescer

	// commitMu makes committing a session atomic against teardown and Close.
	commitMu sync.Mutex
	// gens is bumped by teardown so in-flight attempts fail to commit; guarded by commitMu.
	gens map[string]uint64
	// closed is set by Close; guarded by commitMu.
	closed bool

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
		broker:    pubsub.NewBroker[Event](),
		init:      newInitGate(),
		gens:      map[string]uint64{},
	}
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
		if session, ok := mgr.sessions.Take(name); ok {
			open[name] = session
		}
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
		mgr.clearMCPData(name)
	}
	for name := range mgr.states.Copy() {
		mgr.clearMCPData(name)
		mgr.states.Del(name)
	}
	return nil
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
	publish()
	return true
}

// refresh re-lists one kind of a server's capabilities under the renew lock,
// so a stale error cannot tear down a replacement session. list returns the
// new count, which is merged into the server's existing counts.
func (mgr *Manager) refresh(name, kind string, count func(*Counts) *int, list func(*ClientSession) (int, error)) error {
	mu := mgr.renewMus.Get(name)
	mu.Lock()
	defer mu.Unlock()

	session, ok := mgr.sessions.Get(name)
	if !ok {
		return fmt.Errorf("%w: %s", ErrClientNotFound, name)
	}
	n, err := list(session)
	if err != nil {
		// A server busy with a tool call can be too slow to answer, and an
		// error state would close its session and end the call.
		if !errors.Is(err, context.DeadlineExceeded) {
			mgr.updateState(name, StateError, err, session, Counts{})
		}
		return fmt.Errorf("refresh %s for MCP %s: %w", kind, name, err)
	}
	prev, _ := mgr.states.Get(name)
	*count(&prev.Counts) = n
	mgr.updateState(name, StateConnected, nil, session, prev.Counts)
	return nil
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
	session, ok := mgr.sessions.Take(name)
	mgr.commitMu.Unlock()
	if ok {
		closeSession(name, session)
	}
	mgr.clearMCPData(name)
}

// clearMCPData removes a server's tools, prompts, resources and auth handler.
func (mgr *Manager) clearMCPData(name string) {
	mgr.tools.Del(name)
	mgr.prompts.Del(name)
	mgr.resources.Del(name)
	if h, ok := mgr.authURLs.Take(name); ok {
		h.Close()
	}
}

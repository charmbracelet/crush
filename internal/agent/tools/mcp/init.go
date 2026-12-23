// Package mcp provides functionality for managing Model Context Protocol (MCP)
// clients within the Crush application.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"github.com/charmbracelet/crush/internal/pubsub"
	"github.com/charmbracelet/crush/internal/version"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// parseLevel converts an MCP logging level string to a slog.Level. The
// entire MCP logging feature is deprecated per SEP-2577 but remains
// functional; servers may still send log notifications during the
// deprecation window.
func parseLevel(level string) slog.Level {
	switch level {
	case "info":
		return slog.LevelInfo
	case "notice":
		return slog.LevelInfo
	case "warning":
		return slog.LevelWarn
	default:
		return slog.LevelDebug
	}
}

// ClientSession wraps an mcp.ClientSession with a context cancel function so
// that the context created during session establishment is properly cleaned up
// on close.
type ClientSession struct {
	*mcp.ClientSession
	cancel       context.CancelFunc
	oauthHandler *mcpoauth.Handler
	// channel reports whether this server is an active channel (it declared
	// the claude/channel capability and was opted in via --channels or
	// channel_enabled in config).
	channel bool
	// channelCapable reports whether the server declared the claude/channel
	// capability, whether or not it was opted in.
	channelCapable bool
}

// Close cancels the session context and then closes the underlying session.
func (s *ClientSession) Close() error {
	s.cancel()
	if s.oauthHandler != nil {
		s.oauthHandler.Close()
	}
	return s.ClientSession.Close()
}

// State represents the current state of an MCP client
type State int

const (
	StateDisabled State = iota
	StateStarting
	StateConnected
	StateError
	StateNeedsAuth
)

func (s State) String() string {
	switch s {
	case StateDisabled:
		return "disabled"
	case StateStarting:
		return "starting"
	case StateConnected:
		return "connected"
	case StateError:
		return "error"
	case StateNeedsAuth:
		return "needs auth"
	default:
		return "unknown"
	}
}

// EventType represents the type of MCP event
type EventType uint

const (
	EventStateChanged EventType = iota
	EventToolsListChanged
	EventPromptsListChanged
	EventResourcesListChanged
	// EventChannelMessage is published when a channel server pushes a
	// notifications/claude/channel event. ChannelMessage carries the rendered,
	// escaped <channel> element ready for injection into the session.
	EventChannelMessage
)

// Event represents an event in the MCP system
type Event struct {
	Type   EventType
	Name   string
	State  State
	Error  error
	Counts Counts
	// ChannelMessage is set only for EventChannelMessage: the fully rendered
	// and escaped <channel>...</channel> element to inject into the session.
	ChannelMessage string
}

// Counts number of available tools, prompts, etc.
type Counts struct {
	Tools     int
	Prompts   int
	Resources int
}

// ClientInfo holds information about an MCP client's state.
type ClientInfo struct {
	Name        string
	State       State
	Error       error
	Client      *ClientSession
	Counts      Counts
	ConnectedAt time.Time

	// Config is the configuration the server last successfully connected
	// with. Reconcile compares it against the live config to decide whether
	// a connected server needs a restart. It is recorded by updateState on
	// StateConnected and cleared on StateDisabled, so it never has to be
	// synced by hand.
	Config config.MCPConfig

	// PendingConfig is the configuration an in-flight initialization is
	// connecting with. It is set on StateStarting so a config change that
	// arrives mid-connect is compared against the attempt actually in
	// progress rather than the last successful one, which would leave the
	// server skipped as "starting" and never restarted for the new config.
	PendingConfig *config.MCPConfig

	// Channel reports whether this server is an active channel (declared the
	// claude/channel capability and opted in via --channels or
	// channel_enabled in config).
	Channel bool

	// ChannelOptIn reports whether the server is opted in as a channel (via
	// --channels or channel_enabled), whatever its connection state. It is
	// recorded when a connect attempt starts, so a channel that is still
	// starting, has errored, or needs auth is still reported as one.
	ChannelOptIn bool

	// ChannelCapable reports whether the server declared the claude/channel
	// capability on its last connect, whether or not it is opted in, so the
	// UI can point out servers that could be channels but were never enabled.
	ChannelCapable bool
}

// Initialize initializes MCP clients based on the provided configuration.
// forceStart lists config-disabled servers with a repository-scoped enabled
// override; they are started even though their config entry is disabled.
// localDisabled lists servers with a repository-scoped disabled override;
// they are not started.
func (mgr *Manager) Initialize(ctx context.Context, forceStart, localDisabled []string) {
	mgr.init.Arm()
	slog.Info("Initializing MCP clients")
	start := time.Now()

	var wg sync.WaitGroup
	// Initialize states for all configured MCPs
	for name, m := range mgr.cfg.Config().MCP {
		if slices.Contains(localDisabled, name) {
			mgr.updateState(name, StateDisabled, nil, nil, Counts{})
			slog.Debug("Skipping MCP disabled for this repository", "name", name)
			continue
		}
		if m.Disabled {
			if !slices.Contains(forceStart, name) {
				mgr.updateState(name, StateDisabled, nil, nil, Counts{})
				slog.Debug("Skipping disabled MCP", "name", name)
				continue
			}
			slog.Info("Starting config-disabled MCP with repository enabled override", "name", name)
		}

		// Set initial starting state
		wg.Add(1)
		mgr.goInitClient(ctx, name, m, &wg)
	}
	wg.Wait()
	mgr.init.Done()
	// Non-interactive runs wait for this to finish before sending a prompt, so
	// the total is the floor on their startup latency. Interactive runs do not
	// wait, but the total still explains when late-arriving tools show up.
	slog.Debug("Finished initializing MCP clients", "duration", time.Since(start).Truncate(time.Millisecond).String())
}

// InitializeSingle initializes a single MCP client by name.
func (mgr *Manager) InitializeSingle(ctx context.Context, name string) error {
	m, exists := mgr.cfg.Config().MCP[name]
	if !exists {
		return fmt.Errorf("mcp '%s' not found in configuration", name)
	}

	if m.Disabled {
		mgr.updateState(name, StateDisabled, nil, nil, Counts{})
		slog.Debug("Skipping disabled MCP", "name", name)
		return nil
	}

	return mgr.initClient(ctx, name, m, mgr.currentGen(name))
}

// InitializeSingleForced starts the named MCP client even when its config
// entry is disabled. Used by the repository-scoped "Toggle MCPs" override.
// The startup counterpart is the forceStart argument of Initialize, which
// replays the persisted enabled overrides. Config files are not touched.
func (mgr *Manager) InitializeSingleForced(ctx context.Context, name string) error {
	m, exists := mgr.cfg.Config().MCP[name]
	if !exists {
		return fmt.Errorf("mcp '%s' not found in configuration", name)
	}

	return mgr.initClient(ctx, name, m, mgr.currentGen(name))
}

// initClient initializes a single MCP client with the given configuration.
// gen is the server generation captured when the attempt was launched; the
// resulting session is only committed if the generation is still current, so
// a config change that restarts the server mid-connect discards this attempt.
func (mgr *Manager) initClient(ctx context.Context, name string, m config.MCPConfig, gen uint64) error {
	// OAuth MCPs without a usable cached token require user interaction
	// (browser auth). If a cached token exists with an access token
	// (even if expired), try connecting first so the SDK can attempt a
	// silent refresh. Only defer to the UI if no token is available at
	// all or the token is structurally invalid (empty access token).
	if m.OAuth && m.Type == config.MCPHttp && !hasUsableToken(m.OAuthToken) {
		mgr.updateState(name, StateNeedsAuth, nil, nil, Counts{}, withChannelOptIn(mgr.channelOptIn(name, m)))
		mgr.clearMCPData(name)
		slog.Info("MCP server requires OAuth authentication", "name", name)
		return nil
	}

	mgr.updateState(name, StateStarting, nil, nil, Counts{}, withPending(m), withChannelOptIn(mgr.channelOptIn(name, m)))
	_, err := mgr.connectAndRegister(ctx, name, m, gen)
	if err != nil {
		// If an OAuth MCP fails because the saved token is no longer
		// valid (e.g. refresh token expired or revoked) or no token
		// could be obtained, prompt the user to re-authenticate instead
		// of leaving the server stuck in StateError.
		if m.OAuth && m.Type == config.MCPHttp && isOAuthInitErr(err) {
			mgr.updateState(name, StateNeedsAuth, nil, nil, Counts{})
			slog.Info("MCP OAuth token is no longer valid, re-authentication required", "name", name, "error", err)
			return nil
		}
		return err
	}
	return nil
}

// connectAndRegister creates a session, lists its tools, prompts and
// resources, and commits them with StateConnected unless name was torn down
// since gen.
func (mgr *Manager) connectAndRegister(ctx context.Context, name string, m config.MCPConfig, gen uint64) (*ClientSession, error) {
	session, err := mgr.openSession(ctx, name, m)
	if err != nil {
		return nil, err
	}
	// Bail early if a teardown already superseded this attempt, so its
	// errors below cannot clobber the newer attempt's state.
	if mgr.currentGen(name) != gen {
		closeSession(name, session)
		return nil, context.Canceled
	}

	tools, err := getTools(ctx, session)
	if err != nil {
		slog.Error("Error listing tools", "error", err)
		mgr.updateState(name, StateError, err, nil, Counts{})
		closeSession(name, session)
		return nil, err
	}

	prompts, err := getPrompts(ctx, session)
	if err != nil {
		slog.Error("Error listing prompts", "error", err)
		mgr.updateState(name, StateError, err, nil, Counts{})
		closeSession(name, session)
		return nil, err
	}

	// Tools and prompts work without the resources, so a server that can't
	// list them, or never answers, connects all the same.
	listCtx, cancel := context.WithTimeout(ctx, mcpTimeout(m))
	resources, err := getResources(listCtx, session)
	cancel()
	if err != nil {
		slog.Warn("Failed to list MCP resources", "name", name, "error", err)
	}

	if !mgr.commit(name, gen, session, func() {
		counts := Counts{
			Tools:     mgr.updateTools(name, tools),
			Prompts:   mgr.updatePrompts(name, prompts),
			Resources: mgr.updateResources(name, resources),
		}
		mgr.updateState(name, StateConnected, nil, session, counts, withConfig(m))
	}) {
		slog.Debug("Discarding stale MCP session", "name", name)
		closeSession(name, session)
		return nil, context.Canceled
	}
	return session, nil
}

// SetConfigDisabled persists the disabled flag of a single MCP server in
// the given config scope and applies the change to the running client:
// disabling tears the connection down, enabling starts it even if it was
// disabled before. A repository-scoped override takes precedence, so when
// localOverride is set only the config is written.
func (mgr *Manager) SetConfigDisabled(ctx context.Context, scope config.Scope, name string, disabled, localOverride bool) error {
	if err := mgr.cfg.SetMCPServerDisabledConfig(scope, name, disabled); err != nil {
		return err
	}
	if localOverride {
		return nil
	}
	return mgr.SetLocalDisabled(ctx, name, disabled)
}

// SetLocalDisabled applies a repository-scoped toggle to the running
// client: disabling tears the connection down, enabling starts it even if
// its config entry is disabled. Persisting the override is the caller's job.
func (mgr *Manager) SetLocalDisabled(ctx context.Context, name string, disabled bool) error {
	if disabled {
		return mgr.DisableSingle(name)
	}
	return mgr.InitializeSingleForced(ctx, name)
}

// DisableSingle disables and closes a single MCP client by name.
func (mgr *Manager) DisableSingle(name string) error {
	// teardown bumps the generation, invalidating any in-flight connect, and
	// the StateDisabled transition clears the recorded config so a later
	// re-enable (even with an unchanged config) is seen as new and restarts.
	mgr.teardown(name)
	mgr.updateState(name, StateDisabled, nil, nil, Counts{})
	slog.Info("Disabled MCP client", "name", name)
	return nil
}

// goInitClient launches initClient in a goroutine with panic recovery.
// Shared by Initialize and Reinitialize so the panic-to-state policy
// lives in one place. wg, if non-nil, is Done when the attempt finishes
// (success or failure); Initialize uses it to await startup. The goroutine
// captures the server's generation at launch so a concurrent teardown
// invalidates its result rather than letting it register a stale session.
func (mgr *Manager) goInitClient(ctx context.Context, name string, m config.MCPConfig, wg *sync.WaitGroup) {
	gen := mgr.currentGen(name)
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		defer func() {
			if r := recover(); r != nil {
				var err error
				switch v := r.(type) {
				case error:
					err = v
				case string:
					err = fmt.Errorf("panic: %s", v)
				default:
					err = fmt.Errorf("panic: %v", v)
				}
				mgr.updateState(name, StateError, err, nil, Counts{})
				slog.Error("Panic in MCP client initialization", "error", err, "name", name)
			}
		}()
		start := time.Now()
		err := mgr.initClient(ctx, name, m, gen)
		slog.Debug(
			"MCP client initialization finished",
			"name", name,
			"duration", time.Since(start).Truncate(time.Millisecond).String(),
			"error", err,
		)
	}()
}

func (mgr *Manager) getOrRenewClient(ctx context.Context, name string) (*ClientSession, error) {
	m := mgr.cfg.Config().MCP[name]
	timeout := mcpTimeout(m)

	// Fast path: reuse a healthy session without taking the renewal lock.
	pinged, _ := mgr.sessions.Get(name)
	var pingErr error
	if pinged != nil {
		if pingErr = pingSession(ctx, pinged, timeout); pingErr == nil {
			return pinged, nil
		}
	}

	// Serialize renewals per server. Two concurrent tool calls can both
	// observe a dead session and race to rebuild it: one may close the
	// session the other just registered, or overwrite and leak a live
	// replacement. Under this lock only the first arrival rebuilds; later
	// arrivals re-check and reuse the healthy result.
	mu := mgr.renewMus.Get(name)
	mu.Lock()
	defer mu.Unlock()

	// Under the lock the map is stable: any in-flight renewal has finished and
	// either re-registered its session or failed and left none. A renewal
	// removes the session transiently (StateError takes it before rebuilding),
	// so this check must happen here rather than before the lock — otherwise a
	// caller arriving mid-renewal sees no session and wrongly reports the
	// server unavailable.
	sess, ok := mgr.sessions.Get(name)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrClientNotFound, name)
	}

	// A concurrent goroutine may have already renewed the session while we
	// waited for the lock. Reuse it if it is now healthy.
	if sess != pinged {
		if pingErr = pingSession(ctx, sess, timeout); pingErr == nil {
			return sess, nil
		}
	}
	// A cancelled caller says nothing about the server's health.
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	state, _ := mgr.states.Get(name)
	// StateError closes the dead session and clears its tools, prompts, and
	// resources from the registry. Report the failure against the exact
	// session that failed the ping so only that session is torn down.
	mgr.updateState(name, StateError, maybeTimeoutErr(pingErr, timeout), sess, state.Counts)

	// Capture the generation so a reconcile teardown that lands mid-renewal
	// invalidates this rebuild instead of letting it clobber the newer one.
	gen := mgr.currentGen(name)
	newSess, err := mgr.openSession(ctx, name, m)
	if err != nil {
		mgr.clearMCPData(name)
		// If an OAuth MCP fails to reconnect, prompt the user to
		// re-authenticate instead of leaving it in an error state.
		if m.OAuth && m.Type == config.MCPHttp {
			mgr.updateState(name, StateNeedsAuth, nil, nil, Counts{})
			slog.Info("MCP OAuth session expired, re-authentication required", "name", name, "error", err)
		}
		return nil, err
	}

	// Bail early if a reconcile teardown superseded this rebuild, so its
	// errors below cannot clobber the newer attempt's state.
	if mgr.currentGen(name) != gen {
		closeSession(name, newSess)
		return nil, context.Canceled
	}

	// StateError cleared this server's registries; re-list everything on the
	// fresh session so the agent's tool list and counts match reality.
	tools, err := getTools(ctx, newSess)
	if err != nil {
		mgr.updateState(name, StateError, err, nil, Counts{})
		closeSession(name, newSess)
		return nil, err
	}
	prompts, err := getPrompts(ctx, newSess)
	if err != nil {
		mgr.updateState(name, StateError, err, nil, Counts{})
		closeSession(name, newSess)
		return nil, err
	}
	resources, err := getResources(ctx, newSess)
	if err != nil {
		mgr.updateState(name, StateError, err, nil, Counts{})
		closeSession(name, newSess)
		return nil, err
	}

	if !mgr.commit(name, gen, newSess, func() {
		counts := Counts{
			Tools:     mgr.updateTools(name, tools),
			Prompts:   mgr.updatePrompts(name, prompts),
			Resources: mgr.updateResources(name, resources),
		}
		mgr.updateState(name, StateConnected, nil, newSess, counts, withConfig(m))
	}) {
		closeSession(name, newSess)
		return nil, context.Canceled
	}
	return newSess, nil
}

// maxPingTimeout leaves a caller that gives up after 30 seconds, as prompts
// and channel replies do, time to rebuild a session that hangs.
const maxPingTimeout = 10 * time.Second

// pingSession pings a session with the server's configured timeout.
func pingSession(ctx context.Context, s *ClientSession, timeout time.Duration) error {
	pingCtx, cancel := context.WithTimeout(ctx, min(timeout, maxPingTimeout))
	defer cancel()
	var params *mcp.PingParams
	if version := s.InitializeResult().ProtocolVersion; version >= "2026-07-28" {
		// MCP has no ping since this version. Its servers answer with
		// MethodNotFound, but only to a request that has the metadata every
		// request must carry now.
		params = &mcp.PingParams{Meta: mcp.Meta{
			mcp.MetaKeyProtocolVersion:    version,
			mcp.MetaKeyClientCapabilities: map[string]any{},
		}}
	}
	// Nobody signs in that fast. Rebuilding the session asks them to.
	err := s.Ping(mcpoauth.WithoutInteractive(pingCtx), params)
	// MethodNotFound means the server answered; it just doesn't implement ping.
	var wireErr *jsonrpc.Error
	if errors.As(err, &wireErr) && wireErr.Code == jsonrpc.CodeMethodNotFound {
		return nil
	}
	return err
}

// closeSession closes an MCP session, logging only unexpected errors. EOF,
// context cancellation, and a killed child are the ordinary result of tearing
// a session down and are not worth surfacing.
func closeSession(name string, s *ClientSession) {
	if err := s.Close(); err != nil &&
		!errors.Is(err, io.EOF) &&
		!errors.Is(err, context.Canceled) &&
		err.Error() != "signal: killed" {
		slog.Warn("Error closing MCP session", "name", name, "error", err)
	}
}

// stateOpt mutates the ClientInfo a transition is about to publish. Config
// recording is opt-in: only the sites that actually own a config (the connect
// and starting paths) pass one, so the many error and count-refresh call sites
// can't accidentally clobber the recorded config by passing a zero value.
type stateOpt func(*ClientInfo)

// withConfig records the config now in effect. Used on StateConnected.
func withConfig(m config.MCPConfig) stateOpt {
	return func(i *ClientInfo) {
		i.Config = m
		i.PendingConfig = nil
	}
}

// withPending records the config an in-flight attempt is connecting with.
// Used on StateStarting.
func withPending(m config.MCPConfig) stateOpt {
	return func(i *ClientInfo) {
		mc := m
		i.PendingConfig = &mc
	}
}

// withChannelOptIn records whether the server is opted in as a channel.
// Applied on every connect attempt so it tracks the current config and the
// --channels overrides.
func withChannelOptIn(optIn bool) stateOpt {
	return func(i *ClientInfo) { i.ChannelOptIn = optIn }
}

// updateState updates the state of an MCP client and publishes an event.
//
// Config bookkeeping is split between the caller and the state machine:
//   - Callers that own a config opt in via withConfig (StateConnected) or
//     withPending (StateStarting). Everyone else leaves the recorded config
//     untouched, so an error or count refresh can't wipe it.
//   - The state machine owns the transitions with fixed semantics:
//     StateDisabled clears both so a later re-enable with an unchanged config
//     is seen as new rather than skipped as already initialized.
func (mgr *Manager) updateState(name string, state State, err error, client *ClientSession, counts Counts, opts ...stateOpt) {
	prev, _ := mgr.states.Get(name)
	info := prev
	info.Name = name
	info.State = state
	info.Error = err
	info.Client = client
	info.Counts = counts
	info.Channel = client != nil && client.channel
	if client != nil {
		info.ChannelCapable = client.channelCapable
	}
	for _, opt := range opts {
		opt(&info)
	}
	switch state {
	case StateConnected:
		info.ConnectedAt = time.Now()
	case StateDisabled:
		info.Config = config.MCPConfig{}
		info.PendingConfig = nil
		// A disabled server is not a channel, whatever its config says.
		info.ChannelOptIn = false
		info.ChannelCapable = false
	case StateError:
		// A session that has errored is dead to us: close it so the child
		// process and its stdio pipes are released, and clear its registry
		// entries so the agent stops advertising capabilities it can no
		// longer call (without that, crush_info / the `/mcp` menu and the
		// tool list handed to the LLM diverge). Crucially, close exactly the
		// session that errored (the client argument): if the registry
		// already holds a DIFFERENT session — a newer, healthy one another
		// path installed — leave it and its registrations alone. Closing
		// "whatever is in the map" here let a stale error transition (e.g. a
		// refresh that raced a renewal) tear down the healthy replacement.
		switch {
		case client != nil:
			if cur, ok := mgr.sessions.Get(name); ok && cur == client {
				mgr.sessions.Del(name)
				mgr.tools.Del(name)
				mgr.prompts.Del(name)
				mgr.resources.Del(name)
			}
			closeSession(name, client)
		default:
			// No specific session errored (e.g. connect itself failed);
			// anything still registered under this name is unusable.
			if old, ok := mgr.sessions.Take(name); ok {
				closeSession(name, old)
			}
			mgr.tools.Del(name)
			mgr.prompts.Del(name)
			mgr.resources.Del(name)
		}
		// Never publish a dead session on the state.
		info.Client = nil
	}
	mgr.states.Set(name, info)

	// Publish state change event
	mgr.broker.Publish(pubsub.UpdatedEvent, Event{
		Type:   EventStateChanged,
		Name:   name,
		State:  state,
		Error:  err,
		Counts: counts,
	})
}

func (mgr *Manager) createSession(ctx context.Context, name string, m config.MCPConfig, resolver config.VariableResolver, channelOptIn bool) (*ClientSession, error) {
	timeout := mcpTimeout(m)
	// The session lives until Close, not until ctx ends: callers pass
	// short-lived contexts (an HTTP request in client/server mode, the tool
	// call that renews a dead session), and a stdio server is killed when
	// mcpCtx ends. ctx can still abort the session while it is being set up.
	mcpCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	cancelTimer := time.AfterFunc(timeout, cancel)

	transport, oauthHandler, err := createTransport(mcpCtx, mgr.cfg, name, m, resolver)
	if err != nil {
		mgr.updateState(name, StateError, err, nil, Counts{})
		slog.Error("Error creating MCP client", "error", err, "name", name)
		cancel()
		cancelTimer.Stop()
		return nil, err
	}

	// If the caller requested a browser-suppressed flow (server-driven
	// remote auth), suppress the handler's local browser open; the caller
	// surfaces MCPAuthURL(name) to the user on their own machine.
	if oauthHandler != nil {
		mgr.authURLs.Set(name, oauthHandler)
		// The timeout is for the server, not for the user signing in.
		oauthHandler.OnSignIn(func() func() {
			if !cancelTimer.Stop() {
				// Nothing waits for the server any more.
				return func() {}
			}
			return func() { cancelTimer.Reset(timeout) }
		})
		if suppress, _ := ctx.Value(suppressBrowserKey{}).(bool); suppress {
			oauthHandler.SetBrowserSuppress(true)
		}
	}

	// Wrap the transport so channel notifications can be intercepted. The
	// gate starts undecided: notifications that arrive during capability
	// negotiation are buffered. After Connect resolves, the gate is opened
	// (and the buffer drained) only when the server declares the channel
	// capability AND was opted in (--channels or channel_enabled);
	// otherwise it is closed (buffer discarded). This prevents early
	// notifications from being lost.
	channelGate := newChannelGate(mgr.broker)
	transport = &channelTransport{inner: transport, name: name, gate: channelGate}

	// When the server is marked Sessionless, the tools/prompts/resources
	// list-changed handlers are omitted. The go-sdk opens a SEP-2575
	// "subscriptions/listen" stream whenever any of those handlers is set and
	// the server advertises listChanged (client.go), and sessionless
	// streamable-HTTP servers such as GitHub MCP answer that POST with 404.
	// The SDK tolerates that rejection, so the flag only skips the doomed
	// listen request.
	opts := &mcp.ClientOptions{
		LoggingMessageHandler: func(ctx context.Context, req *mcp.LoggingMessageRequest) {
			level := parseLevel(string(req.Params.Level))
			slog.Log(ctx, level, "MCP log", "name", name, "logger", req.Params.Logger, "data", req.Params.Data)
		},
	}
	if !m.IsSessionless(resolver) {
		opts.ToolListChangedHandler = func(context.Context, *mcp.ToolListChangedRequest) {
			mgr.broker.Publish(pubsub.UpdatedEvent, Event{
				Type: EventToolsListChanged,
				Name: name,
			})
		}
		opts.PromptListChangedHandler = func(context.Context, *mcp.PromptListChangedRequest) {
			mgr.broker.Publish(pubsub.UpdatedEvent, Event{
				Type: EventPromptsListChanged,
				Name: name,
			})
		}
		opts.ResourceListChangedHandler = func(context.Context, *mcp.ResourceListChangedRequest) {
			mgr.broker.Publish(pubsub.UpdatedEvent, Event{
				Type: EventResourcesListChanged,
				Name: name,
			})
		}
	}
	client := mcp.NewClient(
		&mcp.Implementation{
			Name:    "crush",
			Version: version.Version,
			Title:   "Crush",
		},
		opts,
	)
	// The SDK waits without a limit for the answer to its request to hear of
	// changes to the lists. A server that never gives one works without, so
	// only that request ends, early enough for a waiting turn to get the
	// server's tools.
	client.AddSendingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "subscriptions/listen" {
				var giveUp context.CancelFunc
				ctx, giveUp = context.WithCancel(ctx)
				context.AfterFunc(mcpCtx, giveUp)
				cancelTimer.Stop()
				cancelTimer = time.AfterFunc(min(timeout, InitWaitBudget/2), func() {
					slog.Warn("MCP server does not say when its lists change", "name", name)
					giveUp()
				})
			}
			return next(ctx, method, req)
		}
	})

	session, err := client.Connect(mcpCtx, transport, nil)
	if err != nil {
		err = maybeStdioErr(err, transport)
		mgr.updateState(name, StateError, maybeTimeoutErr(err, timeout), nil, Counts{})
		slog.Error("MCP client failed to initialize", "error", err, "name", name)
		cancel()
		cancelTimer.Stop()
		return nil, err
	}

	cancelTimer.Stop()
	slog.Debug("MCP client initialized", "name", name)

	// Resolve the channel gate: open only for a server that both declares
	// the claude/channel capability and was opted in — via --channels or
	// channel_enabled in config. Merely listing a server under mcp is not
	// enough. Otherwise close the gate (fail closed). Resolving drains buffered messages
	// that arrived during negotiation so a fast server does not lose early
	// events.
	channelCapable := hasChannelCapability(session.InitializeResult())
	isChannel := channelOptIn && channelCapable
	if isChannel {
		buffered := channelGate.resolve(true)
		for _, raw := range buffered {
			channelGate.publish(mcpCtx, name, raw)
		}
		slog.Info("MCP channel enabled", "name", name, "buffered", len(buffered))
	} else {
		channelGate.resolve(false)
	}

	return &ClientSession{
		ClientSession:  session,
		cancel:         cancel,
		oauthHandler:   oauthHandler,
		channel:        isChannel,
		channelCapable: channelCapable,
	}, nil
}

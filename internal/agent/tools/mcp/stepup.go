package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
)

var (
	// errSignInDeclined reports that the user closed the prompt to sign in.
	errSignInDeclined = errors.New("the user declined to sign in")
	// errSignInWithdrawn reports that no call waits for a sign-in any more.
	errSignInWithdrawn = errors.New("nothing waits for this sign-in any more")
)

const (
	// signInWait is how long a call waits for the user to start to sign in.
	signInWait = 5 * time.Minute
	// maxCallTries allows a second sign-in, for calls that ran in parallel
	// and need different scopes.
	maxCallTries = 3
)

// pendingSignIn is a server that needs a login with more scopes. commitMu
// guards it, but done and session never change and err is set before done closes.
// Its id changes once it is released, for clients to ask again.
type pendingSignIn struct {
	id      string
	session *ClientSession   // Goes on with the login it has; nil if the server never connected.
	config  config.MCPConfig // What the server was refused with.
	asks    []*ask
	cancel  context.CancelFunc // Stops the OAuth flow, if one is under way.
	// released reports that who started the OAuth flow left it to others.
	released bool
	done     chan struct{}
	err      error
}

func newPendingSignIn(session *ClientSession, m config.MCPConfig, asks ...*ask) *pendingSignIn {
	return &pendingSignIn{id: uuid.NewString(), session: session, config: m, asks: asks, done: make(chan struct{})}
}

// refused returns all that the sign-in is for now.
func (p *pendingSignIn) refused() *mcpoauth.InsufficientScopeError {
	var all *mcpoauth.InsufficientScopeError
	if p.session != nil {
		all = p.session.wanted
	}
	for _, a := range p.asks {
		all = a.refused.Merge(all)
	}
	return all
}

// add adds what was refused. An ask that nothing waits for stays for good, so
// there is only one for each caller.
func (p *pendingSignIn) add(a *ask) {
	if a.stop == nil {
		i := slices.IndexFunc(p.asks, func(old *ask) bool { return old.stop == nil && old.caller == a.caller })
		if i >= 0 {
			p.asks[i].refused = a.refused.Merge(p.asks[i].refused)
			return
		}
	}
	p.asks = append(p.asks, a)
}

// ask is a call, or the listing of what a server has, that was refused.
type ask struct {
	refused *mcpoauth.InsufficientScopeError
	caller  string // What was called, "" for listing.
	// The rest is only set for a call that waits.
	session string      // That makes the call, "" if unknown.
	canAsk  func() bool // Whether someone is there to ask its user.
	stop    func()
}

// SetCanSignIn sets how to tell which session makes the call under ctx, "" if
// none, and whether a client is there to show its user a prompt to sign in.
// Calls only wait for one if so.
func (mgr *Manager) SetCanSignIn(canSignIn func(ctx context.Context) (sessionID string, ok bool)) {
	mgr.canSignIn.Store(&canSignIn)
}

func (mgr *Manager) signInSession(ctx context.Context) (sessionID string, ok bool) {
	if canSignIn := mgr.canSignIn.Load(); canSignIn != nil {
		return (*canSignIn)(ctx)
	}
	return "", false
}

// RecheckSignIns ends the calls whose user nobody can ask to sign in any more.
func (mgr *Manager) RecheckSignIns() {
	mgr.commitMu.Lock()
	var asks []*ask
	for _, pending := range mgr.signIns {
		asks = append(asks, pending.asks...)
	}
	mgr.commitMu.Unlock()
	for _, a := range asks {
		if a.stop != nil && !a.canAsk() {
			a.stop()
		}
	}
}

// call runs do with a live session of a server. If the server refuses it for
// want of a scope, the user is asked to sign in again and do runs once more.
// caller names what is called, to tell the user what the sign-in is for.
func (mgr *Manager) call(ctx context.Context, name, caller string, do func(*ClientSession) error) error {
	for try := 1; ; try++ {
		session, err := mgr.getOrRenewClient(ctx, name)
		if err != nil {
			return err
		}
		err = do(session)
		var refused *mcpoauth.InsufficientScopeError
		if !errors.As(err, &refused) || try == maxCallTries {
			return err
		}
		if err := mgr.awaitSignIn(ctx, name, caller, session, refused); err != nil {
			return err
		}
	}
}

// awaitSignIn asks for the scopes a call was refused for and waits until the
// user signed in, if someone is there to ask them.
func (mgr *Manager) awaitSignIn(ctx context.Context, name, caller string, session *ClientSession, refused *mcpoauth.InsufficientScopeError) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	a := &ask{refused: refused, caller: caller}
	if sessionID, ok := mgr.signInSession(ctx); ok {
		a.session = sessionID
		a.canAsk = func() bool { _, ok := mgr.signInSession(ctx); return ok }
		a.stop = func() { stop(refused) }
	}
	pending, err := mgr.askForScopes(name, session, a)
	if err != nil || pending == nil {
		return err
	}
	if a.stop == nil {
		return refused
	}
	defer mgr.leave(name, pending, a)
	// Whoever left before the call was known to wait did not end it.
	if !a.canAsk() {
		return refused
	}
	timeout := time.NewTimer(mgr.signInWait)
	defer timeout.Stop()
	for {
		select {
		case <-pending.done:
			if pending.err != nil {
				return fmt.Errorf("%w (%w)", refused, pending.err)
			}
			return nil
		case <-timeout.C:
			if !mgr.signingIn(pending) {
				return refused
			}
			timeout.Reset(mgr.signInWait) // The sign-in has a limit of its own.
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

// askForScopes marks a server as needing a login with more scopes. It returns
// nil if session was replaced meanwhile, so that the call can try again.
func (mgr *Manager) askForScopes(name string, session *ClientSession, a *ask) (*pendingSignIn, error) {
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	current, ok := mgr.sessions.Get(name)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrClientNotFound, name)
	}
	if current != session {
		return nil, nil
	}
	info, _ := mgr.states.Get(name)
	pending := mgr.signIns[name]
	if pending == nil {
		pending = newPendingSignIn(session, info.Config)
		mgr.signIns[name] = pending
	}
	pending.add(a)
	mgr.setState(name, StateNeedsAuth, nil, session, info.Counts)
	return pending, nil
}

// askToList asks for the scopes that listing what a server has needs. It does
// so once per session: the server decides when to list, and could go on asking
// a user who declined.
func (mgr *Manager) askToList(name string, session *ClientSession, refused *mcpoauth.InsufficientScopeError) {
	mgr.commitMu.Lock()
	asked := session.askedToList
	session.askedToList = true
	mgr.commitMu.Unlock()
	if !asked {
		_, _ = mgr.askForScopes(name, session, &ask{refused: refused})
	}
}

// leave forgets a call that waited for a sign-in, and the sign-in if nothing
// else asks for it.
func (mgr *Manager) leave(name string, pending *pendingSignIn, left *ask) {
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	pending.asks = slices.DeleteFunc(pending.asks, func(a *ask) bool { return a == left })
	if len(pending.asks) == 0 {
		mgr.giveUp(name, pending, errSignInWithdrawn)
	} else if mgr.signIns[name] == pending {
		// An editor may have to ask in another session, or for less, now.
		info, _ := mgr.states.Get(name)
		mgr.setState(name, StateNeedsAuth, nil, pending.session, info.Counts)
	}
}

func (mgr *Manager) signingIn(pending *pendingSignIn) bool {
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	return pending.cancel != nil
}

// running returns the states of the servers, and the configs of those that want
// more scopes.
func (mgr *Manager) running() (states map[string]ClientInfo, asked map[string]config.MCPConfig) {
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	asked = make(map[string]config.MCPConfig, len(mgr.signIns))
	for name, pending := range mgr.signIns {
		asked[name] = pending.config
	}
	return mgr.states.Copy(), asked
}

// explainSignIn adds the scopes a server wants the login to add, and what for.
func (mgr *Manager) explainSignIn(server *PendingAuthServer) {
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	if pending := mgr.signIns[server.Name]; pending != nil {
		server.ID = pending.id
		server.Scopes = slices.Clone(pending.refused().Scopes)
		for _, a := range pending.asks {
			if a.caller != "" && !slices.Contains(server.Callers, a.caller) {
				server.Callers = append(server.Callers, a.caller)
			}
		}
		for _, a := range slices.Backward(pending.asks) {
			if a.session != "" && !slices.Contains(server.Sessions, a.session) {
				server.Sessions = append(server.Sessions, a.session)
			}
		}
	}
}

// endSignIn ends a server's sign-in, its OAuth flow, and the wait of its
// calls. The caller holds commitMu.
func (mgr *Manager) endSignIn(name string, err error) {
	pending := mgr.signIns[name]
	if pending == nil {
		return
	}
	delete(mgr.signIns, name)
	if pending.cancel != nil {
		pending.cancel()
	}
	pending.err = err
	close(pending.done)
}

// giveUp ends a sign-in, unless it is over, without a new login. The session
// goes on with the one it has. A server without one goes on asking, but not
// again by itself. The caller holds commitMu.
func (mgr *Manager) giveUp(name string, pending *pendingSignIn, err error) {
	if mgr.signIns[name] != pending {
		return
	}
	if pending.session == nil {
		if pending.cancel != nil {
			pending.cancel()
		}
		return
	}
	mgr.endSignIn(name, err)
	info, _ := mgr.states.Get(name)
	mgr.setState(name, StateConnected, nil, pending.session, info.Counts)
}

// DeclineAuth ends the calls that wait for the user to sign in to a server. If
// id is set, a later request than the one it names is left alone.
func (mgr *Manager) DeclineAuth(name, id string) {
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	if pending := mgr.signIns[name]; pending != nil && (id == "" || id == pending.id) {
		mgr.giveUp(name, pending, errSignInDeclined)
	}
}

// ReleaseAuth stops the OAuth flow of the request id names, for another client
// to ask the user. Its calls go on waiting, for a request with a new ID.
func (mgr *Manager) ReleaseAuth(name, id string) {
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	if pending := mgr.signIns[name]; pending != nil && id == pending.id && pending.cancel != nil {
		pending.released = true
		pending.cancel()
	}
}

// stepUp sends the user to sign in for more scopes, then connects with the new
// login. The current session, if there is one, stays until then.
func (mgr *Manager) stepUp(ctx context.Context, name string, m config.MCPConfig, gen uint64, pending *pendingSignIn, refused *mcpoauth.InsufficientScopeError) error {
	login, err := mgr.logIn(ctx, name, m, refused)
	if err == nil {
		m.OAuthToken = login
		mgr.restart(name, pending, m)
		// The user signed in, so this goes on even if nothing waits for it now.
		_, err = mgr.connectAndRegister(mcpoauth.WithoutInteractive(context.WithoutCancel(ctx)), name, m, gen)
		if err != nil && pending.session == nil {
			if !isOAuthInitErr(err) {
				mgr.connectFailed(name, m, gen, err, false)
				return err
			}
			more := refused
			errors.As(err, &more)
			mgr.connectFailed(name, m, gen, more.Merge(refused), true)
			return err
		}
	}

	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	pending.cancel = nil
	// Unless the next sign-in has its link there already.
	if next := mgr.signIns[name]; next == nil || next == pending {
		if current, _ := mgr.sessions.Get(name); current != nil && current == pending.session && current.oauthHandler != nil {
			mgr.authURLs.Set(name, current.oauthHandler)
		}
	}
	if err == nil {
		return nil // Connecting ended it.
	}
	if mgr.signIns[name] != pending {
		return pending.err // Someone else ended it.
	}
	if pending.released {
		pending.released = false
		pending.id = uuid.NewString()
		info, _ := mgr.states.Get(name)
		mgr.setState(name, StateNeedsAuth, nil, pending.session, info.Counts)
		return err
	}
	if more := (*mcpoauth.InsufficientScopeError)(nil); errors.As(err, &more) && pending.session != nil {
		pending.session.wanted = more.Merge(pending.refused())
	}
	mgr.giveUp(name, pending, err)
	return err
}

// restart shows that a server without a session connects. Not before there is
// a login: one that goes back to asking asks a user who just declined again.
func (mgr *Manager) restart(name string, pending *pendingSignIn, m config.MCPConfig) {
	optIn := withChannelOptIn(mgr.channelOptIn(name, m))
	mgr.commitMu.Lock()
	defer mgr.commitMu.Unlock()
	if pending.session == nil && mgr.signIns[name] == pending {
		mgr.setState(name, StateStarting, nil, nil, Counts{}, withPending(m), optIn)
	}
}

// logIn sends the user to sign in for more scopes.
func (mgr *Manager) logIn(ctx context.Context, name string, m config.MCPConfig, refused *mcpoauth.InsufficientScopeError) (*oauth.Token, error) {
	url, err := m.ResolvedURL(mgr.cfg.Resolver())
	if err != nil {
		return nil, err
	}
	handler, err := newOAuthHandler(ctx, mgr.cfg, name, url, m, mgr.cfg.Resolver(), true)
	if err != nil {
		return nil, err
	}
	defer handler.Close()
	if suppress, _ := ctx.Value(suppressBrowserKey{}).(bool); suppress {
		handler.SetBrowserSuppress(true)
	}
	mgr.authURLs.Set(name, handler)
	defer func() {
		if current, _ := mgr.authURLs.Get(name); current == handler {
			mgr.authURLs.Del(name)
		}
	}()
	return handler.StepUp(ctx, refused)
}

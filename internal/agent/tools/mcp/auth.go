package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"golang.org/x/oauth2"
)

// suppressBrowserKey marks a context as requesting the OAuth handler not
// open a local browser; the caller surfaces the authorization URL itself.
type suppressBrowserKey struct{}

var (
	// ErrAuthInProgress reports that the user is already signing in to a server.
	ErrAuthInProgress = errors.New("an authentication in progress")
	// errNothingToSignIn reports that a sign-in was over before it started.
	errNothingToSignIn = errors.New("is connected and no longer asks the user to sign in")
)

// AuthenticateMCP initiates the OAuth flow for an MCP server that is in
// StateNeedsAuth. It creates the OAuth handler (which starts a local
// callback server), connects to the server (which triggers the browser
// auth flow on 401), and transitions to StateConnected on success.
func (mgr *Manager) AuthenticateMCP(ctx context.Context, name string) error {
	m, exists := mgr.cfg.Config().MCP[name]
	if !exists {
		return fmt.Errorf("mcp '%s' not found in configuration", name)
	}

	if !m.OAuth || m.Type != config.MCPHttp {
		return fmt.Errorf("mcp '%s' does not use OAuth authentication", name)
	}

	// This is the user-initiated flow, so permit the interactive browser
	// authorization the handler otherwise withholds during startup.
	return mgr.signIn(mcpoauth.WithInteractive(ctx), name, m)
}

// signIn sends the user to sign in to a server and connects to it. The OAuth
// handler saves the token as soon as it has one.
func (mgr *Manager) signIn(ctx context.Context, name string, m config.MCPConfig) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	mgr.commitMu.Lock()
	gen, pending := mgr.gens[name], mgr.signIns[name]
	if pending != nil {
		if pending.cancel != nil {
			mgr.commitMu.Unlock()
			return fmt.Errorf("mcp '%s' already has %w", name, ErrAuthInProgress)
		}
		pending.cancel = cancel
		refused := pending.refused()
		mgr.commitMu.Unlock()
		return mgr.stepUp(ctx, name, m, gen, pending, refused)
	}
	if _, connected := mgr.sessions.Get(name); connected {
		mgr.commitMu.Unlock()
		return fmt.Errorf("mcp '%s' %w", name, errNothingToSignIn)
	}
	mgr.setState(name, StateStarting, nil, nil, Counts{}, withPending(m), withChannelOptIn(mgr.channelOptIn(name, m)))
	mgr.commitMu.Unlock()
	_, err := mgr.connectAndRegister(ctx, name, m, gen)
	if err != nil {
		mgr.connectFailed(name, m, gen, err, false)
	}
	return err
}

// PendingAuthServer describes an MCP server awaiting OAuth.
type PendingAuthServer struct {
	// ID tells one request for more scopes from the next, "" for a first login.
	ID   string
	Name string
	URL  string
	// Scopes are what a server the user is signed in to wants on top, and
	// Callers the tools, prompts and resources that need them.
	Scopes  []string
	Callers []string
	// Sessions are those whose calls wait for it, the latest first.
	Sessions []string
}

// MCPAuthURL returns the current OAuth authorization URL for the named
// MCP, or empty if none is in progress.
func (mgr *Manager) MCPAuthURL(name string) string {
	h, ok := mgr.authURLs.Get(name)
	if !ok || h == nil {
		return ""
	}
	return h.AuthURL()
}

// FinishAuth ends the sign-in in progress for the named MCP with the address
// its browser was sent to, for a browser that runs on another machine.
func (mgr *Manager) FinishAuth(name, address string) error {
	h, ok := mgr.authURLs.Get(name)
	if !ok || h == nil {
		return mcpoauth.ErrNotWaiting
	}
	return h.Redirected(address)
}

// PendingAuthMCPs returns MCP servers in StateNeedsAuth with their URLs.
func (mgr *Manager) PendingAuthMCPs() []PendingAuthServer {
	var pending []PendingAuthServer
	for name, info := range mgr.states.Seq2() {
		if info.State == StateNeedsAuth {
			url := ""
			if m, ok := mgr.cfg.Config().MCP[name]; ok {
				url = m.URL
			}
			server := PendingAuthServer{Name: name, URL: url}
			mgr.explainSignIn(&server)
			pending = append(pending, server)
		}
	}
	slices.SortFunc(pending, func(a, b PendingAuthServer) int {
		return strings.Compare(a.Name, b.Name)
	})
	return pending
}

// BeginAuth starts the OAuth flow for a server in StateNeedsAuth but
// suppresses opening a local browser; the caller is responsible for
// surfacing the authorization URL (via [MCPAuthURL]) to the user. It returns
// a finish function that must be called exactly once with the request
// context: finish blocks until the flow completes and returns the result.
//
// Only one browser-suppressed flow per server may be in progress. The
// returned cancel function aborts the flow without waiting; use it when the
// caller's context is cancelled.
func (mgr *Manager) BeginAuth(name string) (finish func(ctx context.Context) error, cancel context.CancelFunc, err error) {
	m, exists := mgr.cfg.Config().MCP[name]
	if !exists {
		return nil, nil, fmt.Errorf("%w: %s", ErrClientNotFound, name)
	}
	if !m.OAuth || m.Type != config.MCPHttp {
		return nil, nil, fmt.Errorf("mcp '%s' does not use OAuth authentication", name)
	}

	lock := mgr.suppressMus.Get(name)
	if !lock.TryLock() {
		return nil, nil, fmt.Errorf("mcp '%s' already has %w", name, ErrAuthInProgress)
	}

	flowCtx, flowCancel := context.WithCancel(context.Background())
	flowCtx = mcpoauth.WithInteractive(flowCtx)
	flowCtx = context.WithValue(flowCtx, suppressBrowserKey{}, true)

	finish = func(ctx context.Context) error {
		defer lock.Unlock()
		defer flowCancel()

		done := make(chan error, 1)
		go func() {
			done <- mgr.signIn(flowCtx, name, m)
		}()

		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			flowCancel()
			<-done
			return ctx.Err()
		}
	}
	return finish, flowCancel, nil
}

// hasUsableToken returns true if the saved OAuth token has an access
// token that can be used or refreshed. A token with an empty access
// token is structurally invalid and should be treated as missing.
func hasUsableToken(tok *oauth.Token) bool {
	return tok != nil && tok.AccessToken != ""
}

// isOAuthInitErr returns true if the error indicates the OAuth token
// is missing, no longer valid, or cannot be refreshed. This covers:
//   - invalid_grant: expired or revoked refresh tokens
//   - invalid_client: deleted or deactivated client registrations
//   - unauthorized_client: servers (e.g. Atlassian) that report a dead
//     refresh token this way instead of invalid_grant
//   - "no token available": the handler had no cached token to use
//   - "refresh token is not set": the token expired and cannot be renewed
//   - interactive authorization was required but withheld during startup
func isOAuthInitErr(err error) bool {
	if errors.Is(err, mcpoauth.ErrInteractiveAuthRequired) {
		return true
	}
	var rErr *oauth2.RetrieveError
	if errors.As(err, &rErr) {
		return rErr.ErrorCode == "invalid_grant" ||
			rErr.ErrorCode == "invalid_client" ||
			rErr.ErrorCode == "unauthorized_client"
	}
	msg := err.Error()
	return strings.Contains(msg, "invalid_grant") ||
		strings.Contains(msg, "invalid_client") ||
		strings.Contains(msg, "unauthorized_client") ||
		strings.Contains(msg, "no token available") ||
		strings.Contains(msg, "token expired and refresh token is not set")
}

// openSession connects to an MCP server. If the server rejects the saved OAuth
// token, it is removed, and one another process saved since is tried once.
func (mgr *Manager) openSession(ctx context.Context, name string, m config.MCPConfig) (*ClientSession, error) {
	var err error
	for range 2 {
		var session *ClientSession
		session, err = mgr.newSession(ctx, name, m, mgr.cfg.Resolver(), mgr.channelOptIn(name, m))
		if err == nil || !m.OAuth || m.OAuthToken == nil || !isOAuthInitErr(err) {
			return session, err
		}
		// The login is fine, only not for everything.
		if refused := (*mcpoauth.InsufficientScopeError)(nil); errors.As(err, &refused) {
			return nil, err
		}
		// The attempt may have refreshed the token before it was refused.
		rejected := m.OAuthToken
		if h, ok := mgr.authURLs.Get(name); ok {
			if tok := h.Token(); tok != nil {
				rejected = &oauth.Token{AccessToken: tok.AccessToken, RefreshToken: tok.RefreshToken}
			}
		}
		m.OAuthToken = configTokenStore{mgr.cfg, name}.Remove(rejected, err)
		if !hasUsableToken(m.OAuthToken) {
			break
		}
	}
	return nil, err
}

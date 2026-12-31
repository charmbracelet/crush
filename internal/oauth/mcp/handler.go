package mcpoauth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/pkg/browser"
	"golang.org/x/oauth2"
)

// ErrInteractiveAuthRequired is returned by Authorize when a server needs
// interactive (browser) authorization but the current context does not
// permit it. Background connections such as startup deliberately withhold
// permission so a failed or missing token surfaces as a needs-auth state
// instead of silently opening a browser and blocking initialization. The
// user then triggers the interactive flow explicitly.
var ErrInteractiveAuthRequired = errors.New("interactive OAuth authorization required")

// interactiveKey marks a context as permitting the interactive browser flow.
type interactiveKey struct{}

// WithInteractive returns a context that permits the interactive browser
// authorization flow. Only user-initiated authentication should use it.
func WithInteractive(ctx context.Context) context.Context {
	return context.WithValue(ctx, interactiveKey{}, true)
}

// IsInteractive reports whether ctx permits the interactive browser flow.
func IsInteractive(ctx context.Context) bool {
	v, _ := ctx.Value(interactiveKey{}).(bool)
	return v
}

// WithoutInteractive returns a context that withholds the browser flow from a
// request that gives up before anyone could sign in, like a ping.
func WithoutInteractive(ctx context.Context) context.Context {
	return context.WithValue(ctx, interactiveKey{}, false)
}

// callbackPath is the path the authorization server redirects back to. It
// is part of the registered redirect URI, so it must not change without
// re-registering clients.
const callbackPath = "/callback"

// callbackPorts are the localhost ports tried, in order, for the OAuth
// redirect listener. The first available one is used. The document at
// clientMetadataURL lists them, so change it there first.
var callbackPorts = []int{
	40704, 40705, 40706, 40707, 40708,
	40709, 40710, 40711, 40712, 40713,
}

var (
	// ErrNotWaiting reports that no authorization waits for its redirect.
	ErrNotWaiting = errors.New("no sign-in waits for this address")
	// ErrOtherRedirect reports an address that is not the redirect of the
	// authorization that waits.
	ErrOtherRedirect = errors.New("this address does not belong to the sign-in in progress")
)

// Handler implements auth.OAuthHandler for MCP HTTP servers. It wraps
// the go-sdk AuthorizationCodeHandler and persists the token (plus the
// client registration and endpoints needed to refresh it) so that
// restarts and background refreshes never force the user back through
// the browser.
//
// Persistence is wired through the SDK's own hooks: NewTokenSource is
// invoked after the code exchange and for every refresh, and
// InitialTokenSource injects a restored token at startup. That removes
// the need to hand-roll authorization-server discovery.
type Handler struct {
	inner    auth.OAuthHandler
	receiver *callbackReceiver
	// boundTo is the only issuer that may see the preregistered client, once
	// it is known.
	boundTo string
	// redeeming is held by the sign-in that trades its code for a token, and
	// redeemingWith is its issuer, since the SDK does not say whose token it is.
	redeeming     chan struct{}
	redeemingWith string

	// openURL opens the authorization URL in the user's browser. It is
	// a field so tests can simulate a headless environment or drive the
	// callback directly.
	openURL func(string) error

	// interactive permits the browser authorization flow. It is false for
	// background connections (startup) so a missing or unrefreshable token
	// surfaces as a needs-auth state instead of opening a browser and
	// blocking initialization.
	interactive bool

	store TokenStore

	mu          sync.Mutex
	cachedToken *oauth2.Token
	login       *oauth.Token // The last one handed to the store.
	scopes      []string     // What the current login was granted.
	wanted      []string     // What the next one has to add.
	authURL     string
	serverURL   string

	// suppressBrowser, when true, prevents openURL from being invoked
	// (the authorization URL is still recorded and logged). Used when
	// the flow is driven remotely, e.g. by a connected client that opens
	// the browser on its own machine.
	suppressBrowser bool
	// onSignIn is called when the user is sent to sign in, and what it
	// returns once they are done.
	onSignIn func() (done func())
}

// signInTimeout is how long the user has to sign in in the browser.
const signInTimeout = 5 * time.Minute

var _ auth.OAuthHandler = (*Handler)(nil)

// TokenStore persists an MCP server's OAuth token across restarts.
type TokenStore interface {
	// Save records the token of a new login.
	Save(*oauth.Token)
	// SaveRefreshed records a token refreshed from old, unless another login
	// was saved since.
	SaveRefreshed(old, refreshed *oauth.Token)
	// Remove forgets a token the server rejected for good. If another process
	// has already saved a different one, it is kept and returned.
	Remove(rejected *oauth.Token, reason error) *oauth.Token
}

// NewHandler creates a new OAuth handler for an MCP server. savedToken,
// if present, restores a prior session: its access/refresh tokens and
// captured client registration are injected so the SDK can use and
// silently refresh them without a browser round-trip. preregistered, if
// set, supplies an explicit OAuth client for servers that do not support
// dynamic client registration. store persists every obtained or refreshed
// token and forgets one the server rejects. interactive
// permits the browser flow; pass false for background connections
// (startup) so a bad token never opens a browser.
func NewHandler(
	serverName string,
	serverURL string,
	savedToken *oauth.Token,
	preregistered *oauth.OAuthClient,
	store TokenStore,
	interactive bool,
	callbackPort int,
) (*Handler, error) {
	receiver := &callbackReceiver{
		serverName: serverName,
		fixedPort:  callbackPort,
	}

	// Resolve the redirect port without binding it. The listener is only
	// opened when an authorization actually runs (see fetchAuthorizationCode),
	// so a handler that restores a valid token never occupies the port and
	// several Crush processes can share it; only the one doing a live login
	// binds, and only for the duration of that login.
	//
	// A fixed port comes straight from config. Otherwise we probe for the
	// first free candidate, just long enough to learn which is open. Either
	// way the chosen port is baked into the redirect URI below and pinned on
	// the receiver, so bindLocked always rebinds the SAME port. The probe is
	// not a reservation — another process can take the port before the first
	// real login — but a busy port then fails loudly rather than silently
	// binding a port the redirect URI does not point at.
	port := callbackPort
	if port == 0 {
		lc := &net.ListenConfig{}
		for _, p := range callbackPorts {
			probe, err := lc.Listen(context.Background(), "tcp", fmt.Sprintf("localhost:%d", p))
			if err == nil {
				_ = probe.Close()
				port = p
				break
			}
		}
		if port == 0 {
			return nil, errors.New("failed to start OAuth callback listener: all candidate ports in use")
		}
	}
	receiver.fixedPort = port

	redirectURL := fmt.Sprintf("http://localhost:%d%s", port, callbackPath)

	h := &Handler{
		redeeming:   make(chan struct{}, 1),
		receiver:    receiver,
		serverURL:   serverURL,
		openURL:     browser.OpenURL,
		interactive: interactive,
		store:       store,
	}
	if savedToken != nil {
		h.scopes = savedToken.Scopes
	}
	receiver.handler = h

	hasClient := preregistered != nil && preregistered.ClientID != ""

	// newTokenSource is the SDK hook invoked once after a successful code
	// exchange. The token it hands us is brand new, so persist it right
	// away, then wrap the source so later refreshes persist on change. The
	// resolved oauth2.Config carries the registered client ID and
	// discovered endpoints, which we persist alongside the token so a
	// later start can refresh without rediscovery.
	newTokenSource := func(ctx context.Context, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
		issuer := h.redeemingWith
		h.mu.Lock()
		h.scopes = cfg.Scopes
		if hasClient {
			h.boundTo = issuer
		}
		h.mu.Unlock()
		h.store.Save(h.record(cfg, tok, issuer))
		return h.savingSource(ctx, cfg, tok, issuer), nil
	}

	cfg := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL:              redirectURL,
		AuthorizationCodeFetcher: h.fetchAuthorizationCode,
		RequestRefreshToken:      true,
		// The SDK only remembers what it was granted since the last start.
		ScopeFilter: func(asked []string) []string {
			h.mu.Lock()
			defer h.mu.Unlock()
			return unionScopes(unionScopes(h.scopes, h.wanted), asked)
		},
		NewTokenSource: newTokenSource,
		// Some servers (e.g. Sentry) send the RFC 9207 iss parameter
		// without advertising it in their metadata. Accept a matching
		// unadvertised iss instead of failing the flow.
		AcceptUnadvertisedIss: true,
		// Rewrite internal-cluster metadata redirects back to the external
		// hostname so the flow works outside the cluster.
		// Based on Bruno Krugel's fix from PR #3415.
		Client: newOAuthMetadataClient(http.DefaultTransport, serverURL),
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				ClientName:   "Crush",
				RedirectURIs: []string{redirectURL},
				GrantTypes:   []string{"authorization_code", "refresh_token"},
				// Optional, but some servers (e.g. Neon) refuse to register without it.
				ResponseTypes: []string{"code"},
			},
		},
	}

	cfg.Client.Transport = publicClientTransport{authServerRecorder{cfg.Client.Transport}}

	// An explicitly configured client is for servers without dynamic client
	// registration, like GitHub or Slack.
	if hasClient {
		if savedToken != nil && savedToken.Client != nil && savedToken.Client.ClientID == preregistered.ClientID {
			h.boundTo = savedToken.Client.Issuer
		}
		cfg.PreregisteredClient = &oauthex.ClientCredentials{ClientID: preregistered.ClientID, Issuer: h.boundTo}
		if preregistered.ClientSecret != "" {
			cfg.PreregisteredClient.ClientSecretAuth = &oauthex.ClientSecretAuth{
				ClientSecret: preregistered.ClientSecret,
			}
		}
	} else if slices.Contains(callbackPorts, port) {
		// The SDK prefers it to registering, if the server supports it.
		cfg.ClientIDMetadataDocumentConfig = &auth.ClientIDMetadataDocumentConfig{URL: clientMetadataURL}
	}

	// Restore a saved token as the initial token source so the SDK uses
	// it directly (and refreshes it) instead of triggering the browser
	// flow. Seed the saver with the restored token so only a genuine
	// refresh writes to disk; a plain restart causes no token churn.
	if hasRefreshableToken(savedToken) {
		restored := &oauth2.Token{
			AccessToken:  savedToken.AccessToken,
			RefreshToken: savedToken.RefreshToken,
			Expiry:       savedExpiry(savedToken),
		}
		oc := &oauth2.Config{
			ClientID:     savedToken.Client.ClientID,
			ClientSecret: savedToken.Client.ClientSecret,
			Endpoint: oauth2.Endpoint{
				AuthURL:   savedToken.Client.AuthURL,
				TokenURL:  savedToken.Client.TokenURL,
				AuthStyle: oauth2.AuthStyle(savedToken.Client.AuthStyle),
			},
		}
		refreshCtx := context.WithValue(context.Background(), oauth2.HTTPClient, cfg.Client)
		cfg.InitialTokenSource = h.savingSource(refreshCtx, oc, restored, savedToken.Client.Issuer)
		h.cachedToken = restored
	}

	inner, err := auth.NewAuthorizationCodeHandler(cfg)
	if err != nil {
		receiver.close()
		return nil, fmt.Errorf("failed to create OAuth handler: %w", err)
	}
	h.inner = inner

	slog.Info(
		"MCP OAuth handler created",
		"name", serverName,
		"redirect_url", redirectURL,
		"restored_token", h.cachedToken != nil,
	)

	return h, nil
}

// hasRefreshableToken reports whether a saved token carries enough state
// to be used and refreshed without re-authorizing: an access token plus
// the token endpoint captured previously.
func hasRefreshableToken(t *oauth.Token) bool {
	return t != nil && t.AccessToken != "" && t.Client != nil && t.Client.TokenURL != ""
}

// savedExpiry returns when a saved token expires, or the zero time if never.
func savedExpiry(t *oauth.Token) time.Time {
	// With a refresh token, unknown expiry reads as expired so a start renews it.
	if t.ExpiresAt == 0 && t.RefreshToken == "" {
		return time.Time{}
	}
	return time.Unix(t.ExpiresAt, 0)
}

// AuthURL returns the last authorization URL opened in the browser.
func (h *Handler) AuthURL() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.authURL
}

// Redirected ends the authorization in progress with the address its browser
// was sent to. A browser on another machine cannot reach the callback
// listener, since localhost is its own machine there, so the client has to
// pass the address on.
func (h *Handler) Redirected(address string) error {
	flight := h.receiver.current()
	if flight == nil {
		return ErrNotWaiting
	}
	redirect, err := url.Parse(address)
	if err != nil {
		return ErrOtherRedirect
	}
	query := redirect.Query()
	err = flight.check(query)
	if errors.Is(err, ErrOtherRedirect) {
		return err
	}
	flight.redirected(query, err)
	return nil
}

// SetBrowserSuppress controls whether the browser is opened automatically
// when the authorization URL is generated. Pass an unlock function that
// restores the previous behavior; the handler re-enables the browser when
// the returned function is called. This is used by the server-driven flow
// where a remote client opens the browser locally.
func (h *Handler) SetBrowserSuppress(suppress bool) func() {
	h.mu.Lock()
	prev := h.suppressBrowser
	h.suppressBrowser = suppress
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		h.suppressBrowser = prev
		h.mu.Unlock()
	}
}

// OnSignIn has fn called whenever the user is sent to sign in, and the func it
// returns once they are done, so a connection deadline can wait for them.
func (h *Handler) OnSignIn(fn func() (done func())) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onSignIn = fn
}

// Token returns the current OAuth token, or nil if not yet authorized.
func (h *Handler) Token() *oauth2.Token {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cachedToken
}

// TokenSource implements auth.OAuthHandler. It delegates to the inner
// handler, whose token source is already wrapped for persistence via
// NewTokenSource and seeded (when restoring) via InitialTokenSource.
func (h *Handler) TokenSource(ctx context.Context) (oauth2.TokenSource, error) {
	return h.inner.TokenSource(ctx)
}

// Authorize implements auth.OAuthHandler. It runs the SDK authorization
// flow; the resulting token is captured and persisted through the
// NewTokenSource saver.
func (h *Handler) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	// Never open a browser for a background connection (e.g. startup). The
	// caller surfaces a needs-auth state and the user triggers the
	// interactive flow via a handler created with interactive=true.
	if !IsInteractive(ctx) {
		if err := h.refusal(req, resp); err != nil {
			return err
		}
	}
	if !h.MaySignIn(ctx) {
		return ErrInteractiveAuthRequired
	}
	current := &attempt{}
	defer func() {
		if current.redeeming {
			<-h.redeeming
		}
	}()
	if err := h.inner.Authorize(context.WithValue(ctx, attemptKey{}, current), req, resp); err != nil {
		// The SDK may notice first, but does not tell what to do about it.
		if moved := h.checkPreregisteredClient(current.server); moved != nil && current.server.Issuer != "" {
			return moved
		}
		// The SDK reports this when the server supports none of the
		// registration methods offered and no client was pre-registered.
		// Point the user at the config field that fixes it.
		if strings.Contains(err.Error(), "no configured client registration methods") {
			return fmt.Errorf("%q does not support automatic OAuth client registration; register an OAuth app with the provider and set oauth_client_id (and oauth_client_secret if required) for this MCP server: %w", h.serverURL, err)
		}
		return err
	}
	ts, err := h.TokenSource(ctx)
	if err != nil {
		return err
	}
	if ts == nil {
		// The SDK short-circuits non-authorization responses (e.g. a
		// genuine 403) without establishing a token source. Leave any
		// restored token in place.
		return nil
	}
	// Reading the token drives the saver, which persists it.
	if _, err := ts.Token(); err != nil {
		return err
	}
	slog.Info("MCP OAuth token captured")
	return nil
}

// MaySignIn reports whether a request may send the user to sign in. A nil
// Handler never does.
func (h *Handler) MaySignIn(ctx context.Context) bool {
	return h != nil && h.interactive && h.someoneAnswers(ctx)
}

// someoneAnswers reports whether the user would see the browser flow of a
// request. The session goes on after the sign-in they started, and by then a
// remote client no longer waits for a URL to open.
func (h *Handler) someoneAnswers(ctx context.Context) bool {
	if v, ok := ctx.Value(interactiveKey{}).(bool); ok {
		return v
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.suppressBrowser
}

// record keeps the latest token in memory and returns a serialisable copy,
// including the client registration from cfg and who issued it.
func (h *Handler) record(cfg *oauth2.Config, tok *oauth2.Token, issuer string) *oauth.Token {
	h.mu.Lock()
	h.cachedToken = tok
	// A server only has to name the scopes if they changed.
	if granted, _ := tok.Extra("scope").(string); granted != "" {
		h.scopes = strings.Fields(granted)
	}
	scopes := h.scopes
	h.mu.Unlock()

	out := &oauth.Token{
		Scopes:       scopes,
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		NoExpiry:     tok.Expiry.IsZero(),
	}
	if !out.NoExpiry {
		out.ExpiresAt = tok.Expiry.Unix()
		out.SetExpiresIn()
	}
	if cfg != nil {
		out.Client = &oauth.OAuthClient{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			Issuer:       issuer,
			AuthURL:      cfg.Endpoint.AuthURL,
			TokenURL:     cfg.Endpoint.TokenURL,
			AuthStyle:    int(cfg.Endpoint.AuthStyle),
		}
	}
	h.mu.Lock()
	h.login = out
	h.mu.Unlock()
	return out
}

// savingSource refreshes tok and saves every token that replaces it.
func (h *Handler) savingSource(ctx context.Context, cfg *oauth2.Config, tok *oauth2.Token, issuer string) oauth2.TokenSource {
	save := func(cfg *oauth2.Config, old, tok *oauth2.Token) {
		h.store.SaveRefreshed(&oauth.Token{AccessToken: old.AccessToken, RefreshToken: old.RefreshToken}, h.record(cfg, tok, issuer))
	}
	return newSavingTokenSource(cfg.TokenSource(ctx, tok), cfg, tok, save, h.invalidate)
}

// invalidate drops the rejected token from memory and from the store.
func (h *Handler) invalidate(rejected *oauth2.Token, reason error) {
	h.mu.Lock()
	h.cachedToken = nil
	h.mu.Unlock()
	h.store.Remove(&oauth.Token{AccessToken: rejected.AccessToken, RefreshToken: rejected.RefreshToken}, reason)
}

// Close shuts down the callback server.
func (h *Handler) Close() {
	h.receiver.close()
}

// oauthRequestTimeout bounds each OAuth request. The browser wait happens
// between requests, so it is not covered.
const oauthRequestTimeout = 30 * time.Second

// newOAuthMetadataClient creates an HTTP client for the OAuth flow that
// smooths over a nonstandard behavior seen behind corporate proxies:
// metadata discovery requests that get 3xx-redirected to an unreachable
// internal host (e.g. a cluster address behind a proxy). Well-known
// discovery is never supposed to hop hosts via redirects (the authorization
// server location comes from the metadata body, not a Location header), so
// for metadata endpoints we rewrite the redirect back to the original MCP
// host. Token and registration requests carry credentials, so their redirects
// must keep the origin and the method.
func newOAuthMetadataClient(base http.RoundTripper, serverURL string) *http.Client {
	var originalHost, originalScheme string
	if u, err := url.Parse(serverURL); err == nil {
		originalHost = u.Host
		originalScheme = u.Scheme
	}
	return &http.Client{
		Timeout:   oauthRequestTimeout,
		Transport: base,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// Supplying CheckRedirect replaces net/http's default, so
			// re-enforce its 10-redirect cap here.
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			// Only metadata is fetched with GET.
			if first, last := via[0], via[len(via)-1]; first.Method != http.MethodGet {
				if req.Method != first.Method || req.URL.Scheme != last.URL.Scheme || req.URL.Host != last.URL.Host {
					return fmt.Errorf("refused the redirect of an OAuth request to %s://%s", req.URL.Scheme, req.URL.Host)
				}
				return nil
			}
			if originalHost != "" && isMetadataEndpoint(req.URL.Path) && req.URL.Host != originalHost {
				slog.Debug("Rewriting OAuth metadata redirect back to original host",
					"from", req.URL.Host, "to", originalHost)
				req.URL.Host = originalHost
				req.URL.Scheme = originalScheme
				req.Host = originalHost
			}
			return nil
		},
	}
}

func isMetadataEndpoint(path string) bool {
	return strings.Contains(path, "/.well-known/oauth-authorization-server") ||
		strings.Contains(path, "/.well-known/oauth-protected-resource")
}

package mcpoauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// fakeASOpts configures the fake authorization server so each test can
// exercise a specific branch of the discovery + registration + token flow.
type fakeASOpts struct {
	clientID       string // client_id returned by /register
	accessToken    string // access_token returned by /token for a code exchange
	refreshedToken string // access_token returned by /token for a refresh grant
	refreshToken   string // refresh_token returned by /token
	tokenExpiresIn int    // expires_in returned by /token (0 => 3600)
	noExpiresIn    bool   // omit expires_in from /token
	failRegister   bool   // make /register return 500 (server has no DCR)
	// issSupported advertises RFC 9207: the server promises to name itself
	// in the authorization response, and the SDK rejects the authorization
	// if no issuer comes back.
	issSupported bool
	// issuerSuffix is appended to the metadata issuer, for servers that
	// publish it with a trailing slash.
	issuerSuffix string
	// noResourceMetadata leaves out the protected resource metadata.
	noResourceMetadata bool
	// clientMetadata advertises Client ID Metadata Documents.
	clientMetadata bool
	// tokenRequests, if set, sees every request to /token.
	tokenRequests func(*http.Request)
}

// newFakeAS starts an httptest server speaking enough of the OAuth
// discovery, dynamic-registration, and token protocol for the go-sdk
// AuthorizationCodeHandler to run end to end. It returns the base URL and
// the MCP server URL (base + /mcp).
func newFakeAS(t *testing.T, opts fakeASOpts) (base, mcpURL string) {
	t.Helper()
	var baseURL string
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}

	expiresIn := opts.tokenExpiresIn
	if expiresIn == 0 {
		expiresIn = 3600
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		if opts.noResourceMetadata {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{
			"resource":              baseURL + "/mcp",
			"authorization_servers": []string{baseURL},
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		meta := map[string]any{
			"issuer":                           baseURL + opts.issuerSuffix,
			"authorization_endpoint":           baseURL + "/authorize",
			"token_endpoint":                   baseURL + "/token",
			"registration_endpoint":            baseURL + "/register",
			"code_challenge_methods_supported": []string{"S256"},
			"scopes_supported":                 []string{"offline_access"},
		}
		if opts.clientMetadata {
			meta["client_id_metadata_document_supported"] = true
		}
		if opts.issSupported {
			meta["authorization_response_iss_parameter_supported"] = true
		}
		writeJSON(w, meta)
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		if opts.failRegister {
			http.Error(w, "registration not supported", http.StatusInternalServerError)
			return
		}
		var client struct {
			ResponseTypes []string `json:"response_types"`
		}
		if err := json.NewDecoder(r.Body).Decode(&client); err != nil || !slices.Equal(client.ResponseTypes, []string{"code"}) {
			http.Error(w, "response_types is required", http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{
			"client_id":                  opts.clientID,
			"token_endpoint_auth_method": "none",
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if opts.tokenRequests != nil {
			opts.tokenRequests(r)
		}
		if _, _, ok := r.BasicAuth(); ok && opts.clientMetadata {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		access := opts.accessToken
		if r.Form.Get("grant_type") == "refresh_token" && opts.refreshedToken != "" {
			access = opts.refreshedToken
		}
		resp := map[string]any{
			"access_token":  access,
			"refresh_token": opts.refreshToken,
			"token_type":    "Bearer",
		}
		if !opts.noExpiresIn {
			resp["expires_in"] = expiresIn
		}
		writeJSON(w, resp)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	baseURL = srv.URL
	return srv.URL, srv.URL + "/mcp"
}

// browserRedirect simulates the user's browser: it extracts the
// redirect_uri and state from the authorization URL and calls the local
// callback with a fixed code, driving the flow forward without a real
// browser.
func browserRedirect(code string) func(string) error {
	return browserRedirectIss(code, "")
}

// browserRedirectIss is browserRedirect for a server that implements RFC
// 9207: the redirect also names the issuer. Pass an empty iss for a server
// that does not.
func browserRedirectIss(code, iss string) func(string) error {
	return func(rawAuthURL string) error {
		u, err := url.Parse(rawAuthURL)
		if err != nil {
			return err
		}
		q := u.Query()
		cb, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			return err
		}
		cbq := cb.Query()
		cbq.Set("code", code)
		cbq.Set("state", q.Get("state"))
		if iss != "" {
			cbq.Set("iss", iss)
		}
		cb.RawQuery = cbq.Encode()
		go func() {
			resp, err := http.Get(cb.String()) //nolint:noctx
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
}

// authorizeWith401 creates a 401 response with the appropriate
// WWW-Authenticate header and passes it to the handler's Authorize
// method. The response body is consumed and closed within this function
// so callers don't need to worry about bodyclose.
func authorizeWith401(t *testing.T, h *Handler, base, mcpURL string) error {
	t.Helper()
	return authorizeRequest(WithInteractive(t.Context()), t, h, base, mcpURL)
}

// authorizeRequest is authorizeWith401 for a request that is not part of a
// sign-in the user started.
func authorizeRequest(ctx context.Context, t *testing.T, h *Handler, base, mcpURL string) error {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, nil)
	require.NoError(t, err)
	resp := &http.Response{
		StatusCode: http.StatusUnauthorized,
		Header: http.Header{
			"Www-Authenticate": []string{
				`Bearer resource_metadata="` + base + `/.well-known/oauth-protected-resource/mcp"`,
			},
		},
		Body: io.NopCloser(bytes.NewReader(nil)),
	}
	defer resp.Body.Close()
	return h.Authorize(ctx, req, resp)
}

// TestHandler_FreshAuthorize drives the whole authorization-code flow and
// asserts the token is captured and persisted together with the registered
// client ID and endpoints, so a later start can refresh without a browser.
func TestHandler_FreshAuthorize(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{
		clientID:     "fresh-client",
		accessToken:  "fresh-access",
		refreshToken: "fresh-refresh",
	})

	var (
		mu    sync.Mutex
		saved *oauth.Token
	)
	h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(tok *oauth.Token) {
		mu.Lock()
		saved = tok
		mu.Unlock()
	}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	h.openURL = browserRedirect("fresh-code")

	require.NoError(t, authorizeWith401(t, h, base, mcpURL))

	ts, err := h.TokenSource(t.Context())
	require.NoError(t, err)
	require.NotNil(t, ts)
	tok, err := ts.Token()
	require.NoError(t, err)
	require.Equal(t, "fresh-access", tok.AccessToken)

	mu.Lock()
	defer mu.Unlock()
	require.NotNil(t, saved, "token must be persisted via the saver")
	require.Equal(t, "fresh-access", saved.AccessToken)
	require.Equal(t, "fresh-refresh", saved.RefreshToken)
	require.NotNil(t, saved.Client)
	require.Equal(t, "fresh-client", saved.Client.ClientID)
	require.Equal(t, base+"/token", saved.Client.TokenURL)
}

// TestHandler_PreregisteredClientSkipsDCR proves that a configured client is
// used even when the server does not support dynamic client registration
// (as with GitHub or Slack): the flow authorizes without ever calling
// /register successfully.
func TestHandler_PreregisteredClientSkipsDCR(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{
		accessToken:  "prereg-access",
		refreshToken: "prereg-refresh",
		failRegister: true, // server rejects DCR
	})

	preregistered := &oauth.OAuthClient{ClientID: "configured-client"}
	var saved *oauth.Token
	h, err := NewHandler("test", mcpURL, nil, preregistered, funcStore(func(tok *oauth.Token) {
		saved = tok
	}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	h.openURL = browserRedirect("prereg-code")

	require.NoError(t, authorizeWith401(t, h, base, mcpURL))

	ts, err := h.TokenSource(t.Context())
	require.NoError(t, err)
	tok, err := ts.Token()
	require.NoError(t, err)
	require.Equal(t, "prereg-access", tok.AccessToken)
	require.NotNil(t, saved)
	require.Equal(t, "configured-client", saved.Client.ClientID)
}

// TestHandler_RestoreSkipsBrowser proves a restored, unexpired token is used
// directly: TokenSource returns it and the browser is never opened.
func TestHandler_RestoreSkipsBrowser(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "saved-client"})

	saved := &oauth.Token{
		AccessToken:  "restored-access",
		RefreshToken: "restored-refresh",
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
		Client: &oauth.OAuthClient{
			ClientID: "saved-client",
			AuthURL:  base + "/authorize",
			TokenURL: base + "/token",
		},
	}

	h, err := NewHandler("test", mcpURL, saved, nil, funcStore(func(*oauth.Token) {}), false, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	h.openURL = func(string) error {
		t.Error("browser must not open when a valid token is restored")
		return nil
	}

	ts, err := h.TokenSource(t.Context())
	require.NoError(t, err)
	require.NotNil(t, ts)
	tok, err := ts.Token()
	require.NoError(t, err)
	require.Equal(t, "restored-access", tok.AccessToken)
}

// TestHandler_TokenWithoutExpirySurvivesRestart covers servers that omit
// expires_in: the saved token never expires, including one saved as a bare
// zero before NoExpiry was recorded.
func TestHandler_TokenWithoutExpirySurvivesRestart(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "c", accessToken: "forever", refreshedToken: "renewed", noExpiresIn: true})

	var saved oauth.Token
	h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(tok *oauth.Token) { saved = *tok }), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	h.openURL = browserRedirect("code")
	require.NoError(t, authorizeWith401(t, h, base, mcpURL))
	require.True(t, saved.NoExpiry)

	legacy := saved
	legacy.NoExpiry = false
	renewable := saved
	renewable.RefreshToken = "refresh"
	for name, tok := range map[string]oauth.Token{"saved": saved, "legacy": legacy, "renewable": renewable} {
		t.Run(name, func(t *testing.T) {
			restarted, err := NewHandler("test", mcpURL, &tok, nil, funcStore(func(*oauth.Token) {}), false, 0)
			require.NoError(t, err)
			t.Cleanup(restarted.Close)
			ts, err := restarted.TokenSource(t.Context())
			require.NoError(t, err)
			got, err := ts.Token()
			require.NoError(t, err)
			if tok.RefreshToken != "" {
				require.Equal(t, "renewed", got.AccessToken, "an access token of unknown age is renewed on start")
				return
			}
			require.Equal(t, "forever", got.AccessToken)
		})
	}
}

// hangingTransport never answers, like a server that accepts and goes silent.
type hangingTransport struct{}

func (hangingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestHandler_RestoredTokenRefreshTimesOut(t *testing.T) {
	// Not parallel: replaces http.DefaultTransport.
	original := http.DefaultTransport
	http.DefaultTransport = hangingTransport{}
	t.Cleanup(func() { http.DefaultTransport = original })

	synctest.Test(t, func(t *testing.T) {
		saved := &oauth.Token{
			AccessToken:  "stale",
			RefreshToken: "refresh",
			ExpiresAt:    time.Now().Add(-time.Hour).Unix(),
			Client:       &oauth.OAuthClient{ClientID: "c", TokenURL: "https://as.example/token", AuthStyle: int(oauth2.AuthStyleInParams)},
		}
		h, err := NewHandler("test", "https://mcp.example/mcp", saved, nil, funcStore(func(*oauth.Token) {}), false, 40704)
		require.NoError(t, err)
		ts, err := h.TokenSource(t.Context())
		require.NoError(t, err)

		start := time.Now()
		_, err = ts.Token()
		require.Error(t, err)
		require.Equal(t, oauthRequestTimeout, time.Since(start))
	})
}

// TestHandler_RefreshPersists proves an expired restored token is refreshed
// via the stored token endpoint and the new token is persisted, all without a
// browser.
func TestHandler_RefreshPersists(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{
		clientID:       "saved-client",
		refreshedToken: "refreshed-access",
		refreshToken:   "next-refresh",
	})

	saved := &oauth.Token{
		AccessToken:  "stale-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(-time.Hour).Unix(), // expired
		Client: &oauth.OAuthClient{
			ClientID: "saved-client",
			AuthURL:  base + "/authorize",
			TokenURL: base + "/token",
		},
	}

	var (
		mu    sync.Mutex
		saver *oauth.Token
	)
	h, err := NewHandler("test", mcpURL, saved, nil, funcStore(func(tok *oauth.Token) {
		mu.Lock()
		saver = tok
		mu.Unlock()
	}), false, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	h.openURL = func(string) error {
		t.Error("browser must not open when refreshing a token")
		return nil
	}

	ts, err := h.TokenSource(t.Context())
	require.NoError(t, err)
	tok, err := ts.Token()
	require.NoError(t, err)
	require.Equal(t, "refreshed-access", tok.AccessToken)

	mu.Lock()
	defer mu.Unlock()
	require.NotNil(t, saver, "refreshed token must be persisted")
	require.Equal(t, "refreshed-access", saver.AccessToken)
}

// TestHandler_RejectedRefreshRemovesToken proves a refresh the server
// rejects with invalid_grant removes the saved token from the store and
// from memory, so the next start asks for authorization instead of
// replaying the dead grant.
func TestHandler_RejectedRefreshRemovesToken(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
	}))
	t.Cleanup(srv.Close)

	saved := &oauth.Token{
		AccessToken:  "dead-access",
		RefreshToken: "dead-refresh",
		ExpiresAt:    time.Now().Add(-time.Hour).Unix(),
		Client: &oauth.OAuthClient{
			ClientID: "saved-client",
			TokenURL: srv.URL + "/token",
		},
	}
	store := &recordingStore{}
	h, err := NewHandler("test", srv.URL+"/mcp", saved, nil, store, false, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	require.NotNil(t, h.Token())

	ts, err := h.TokenSource(t.Context())
	require.NoError(t, err)
	_, err = ts.Token()
	require.Error(t, err)

	var re *oauth2.RetrieveError
	require.ErrorAs(t, store.removed, &re)
	require.Equal(t, "invalid_grant", re.ErrorCode)
	require.Equal(t, &oauth.Token{AccessToken: "dead-access", RefreshToken: "dead-refresh"}, store.rejected)
	require.Nil(t, h.Token(), "rejected token must be dropped from memory")
}

func TestHasRefreshableToken(t *testing.T) {
	t.Parallel()
	full := &oauth.Token{AccessToken: "a", Client: &oauth.OAuthClient{TokenURL: "https://x/token"}}
	tests := []struct {
		name string
		tok  *oauth.Token
		want bool
	}{
		{"nil", nil, false},
		{"no access token", &oauth.Token{Client: &oauth.OAuthClient{TokenURL: "x"}}, false},
		{"no client", &oauth.Token{AccessToken: "a"}, false},
		{"no token url", &oauth.Token{AccessToken: "a", Client: &oauth.OAuthClient{}}, false},
		{"complete", full, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, hasRefreshableToken(tt.tok))
		})
	}
}

// staticSource returns the same token every call, letting us assert the
// saver fires only when the access token actually changes.
type staticSource struct{ tok *oauth2.Token }

func (s staticSource) Token() (*oauth2.Token, error) { return s.tok, nil }

// funcStore adapts a save callback to TokenStore.
type funcStore func(*oauth.Token)

func (f funcStore) Save(tok *oauth.Token) { f(tok) }

func (f funcStore) SaveRefreshed(_, tok *oauth.Token) { f(tok) }

func (funcStore) Remove(*oauth.Token, error) *oauth.Token { return nil }

// recordingStore remembers which token was removed and why.
type recordingStore struct {
	rejected *oauth.Token
	removed  error
}

func (*recordingStore) Save(*oauth.Token) {}

func (*recordingStore) SaveRefreshed(_, _ *oauth.Token) {}

func (s *recordingStore) Remove(rejected *oauth.Token, reason error) *oauth.Token {
	s.rejected, s.removed = rejected, reason
	return nil
}

func noSave(_ *oauth2.Config, _, _ *oauth2.Token) {}

func noInvalidate(*oauth2.Token, error) {}

func TestSavingTokenSource_FiresOnChangeOnly(t *testing.T) {
	t.Parallel()

	tok := &oauth2.Token{AccessToken: "same"}
	var calls int
	save := func(_ *oauth2.Config, _, _ *oauth2.Token) { calls++ }

	ts := newSavingTokenSource(staticSource{tok}, nil, tok, save, noInvalidate)
	_, err := ts.Token()
	require.NoError(t, err)
	_, err = ts.Token()
	require.NoError(t, err)
	require.Zero(t, calls, "unchanged token must not trigger the saver")

	ts = newSavingTokenSource(staticSource{&oauth2.Token{AccessToken: "new"}}, nil, tok, save, noInvalidate)
	_, err = ts.Token()
	require.NoError(t, err)
	require.Equal(t, 1, calls, "changed token must trigger the saver once")
}

// erroringSource always fails, simulating a refresh the server rejected.
type erroringSource struct{ err error }

func (s erroringSource) Token() (*oauth2.Token, error) { return nil, s.err }

// retrieveErr builds an oauth2.RetrieveError like the one the oauth2 library
// returns when the token endpoint rejects a refresh grant.
func retrieveErr(status int, code string) *oauth2.RetrieveError {
	return &oauth2.RetrieveError{
		Response:  &http.Response{StatusCode: status},
		ErrorCode: code,
		Body:      []byte(`{"error":"` + code + `"}`),
	}
}

// TestSavingTokenSource_InvalidatesOnRejection proves only a definitive
// rejection drops the token; outages and offline machines keep it.
func TestSavingTokenSource_InvalidatesOnRejection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		err      error
		wantDrop bool
	}{
		{"400 invalid_grant", retrieveErr(400, "invalid_grant"), true},
		{"401 response", retrieveErr(401, ""), true},
		{"invalid_grant body on 500", retrieveErr(500, "invalid_grant"), true},
		{"invalid_client body on 500", retrieveErr(500, "invalid_client"), true},
		{"unauthorized_client", retrieveErr(400, "unauthorized_client"), true},
		{"bare 400", retrieveErr(400, ""), false},
		{"400 rate limit", retrieveErr(400, "slow_down"), false},
		{"403", retrieveErr(403, ""), false},
		{"500 server_error", retrieveErr(500, "server_error"), false},
		{"network error", errors.New("connection refused"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var dropped error
			ts := newSavingTokenSource(erroringSource{tt.err}, nil, &oauth2.Token{AccessToken: "a"}, noSave, func(_ *oauth2.Token, err error) {
				dropped = err
			})
			_, err := ts.Token()
			require.ErrorIs(t, err, tt.err)
			if tt.wantDrop {
				require.ErrorIs(t, dropped, tt.err)
			} else {
				require.Nil(t, dropped)
			}
		})
	}
}

func TestSavingTokenSource_InvalidatesOnce(t *testing.T) {
	t.Parallel()

	wantErr := retrieveErr(400, "invalid_grant")
	var calls int
	ts := newSavingTokenSource(erroringSource{wantErr}, nil, &oauth2.Token{AccessToken: "a"}, noSave, func(*oauth2.Token, error) {
		calls++
	})
	for range 3 {
		_, err := ts.Token()
		require.ErrorIs(t, err, wantErr)
	}
	require.Equal(t, 1, calls)
}

// browserDeclines simulates the user denying consent: the authorization
// server redirects back with an error.
func browserDeclines(rawAuthURL string) error {
	u, _ := url.Parse(rawAuthURL)
	cb, _ := url.Parse(u.Query().Get("redirect_uri"))
	q := cb.Query()
	q.Set("state", u.Query().Get("state"))
	q.Set("error", "access_denied")
	q.Set("error_description", "user said no")
	cb.RawQuery = q.Encode()
	go func() {
		resp, gerr := http.Get(cb.String()) //nolint:noctx
		if gerr == nil {
			resp.Body.Close()
		}
	}()
	return nil
}

// TestHandler_AuthorizeError proves an OAuth error in the callback surfaces
// as an authorization failure rather than a captured token.
func TestHandler_AuthorizeError(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "c", accessToken: "a"})
	h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)

	h.openURL = browserDeclines

	authErr := authorizeWith401(t, h, base, mcpURL)
	require.Error(t, authErr)
	require.Contains(t, authErr.Error(), "access_denied")
}

// TestHandler_BackgroundAuthorizeRefused proves a background (non-interactive)
// connection never opens a browser: Authorize fails fast with
// ErrInteractiveAuthRequired so the caller can surface a needs-auth state.
func TestHandler_BackgroundAuthorizeRefused(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "c", accessToken: "a"})
	h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), false, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	h.openURL = func(string) error {
		t.Error("browser must not open for a background connection")
		return nil
	}

	err = authorizeWith401(t, h, base, mcpURL)
	require.ErrorIs(t, err, ErrInteractiveAuthRequired)
}

// TestHandler_NobodyToAsk covers a session the user signed in to. Its later
// requests must fail at once where nobody would answer a new sign-in.
func TestHandler_NobodyToAsk(t *testing.T) {
	for name, tt := range map[string]struct {
		remote bool
		ctx    context.Context
	}{
		"ping":                        {false, WithoutInteractive(t.Context())},
		"after a remote client is in": {true, t.Context()},
	} {
		t.Run(name, func(t *testing.T) {
			base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "c", accessToken: "a"})
			h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
			require.NoError(t, err)
			t.Cleanup(h.Close)
			h.openURL = browserDeclines
			h.SetBrowserSuppress(tt.remote)

			ctx, cancel := context.WithTimeout(tt.ctx, 5*time.Second)
			defer cancel()
			require.ErrorIs(t, authorizeRequest(ctx, t, h, base, mcpURL), ErrInteractiveAuthRequired)
			require.Empty(t, h.AuthURL())
		})
	}
}

// TestHandler_BrowserSuppressed proves SetBrowserSuppress prevents the
// browser from opening while still recording the authorization URL, which
// is how a remote client surfaces the flow on the user's machine. The
// returned restore function re-enables the browser.
// A connection deadline pauses for exactly as long as the user is signing in.
func TestHandler_OnSignInCoversTheBrowser(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "c", accessToken: "a"})
	h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)

	var events []string
	h.OnSignIn(func() func() {
		events = append(events, "start")
		return func() { events = append(events, "done") }
	})
	h.openURL = func(u string) error {
		events = append(events, "browser")
		return browserRedirect("code")(u)
	}
	require.NoError(t, authorizeWith401(t, h, base, mcpURL))
	require.Equal(t, []string{"start", "browser", "done"}, events)
}

func TestHandler_BrowserSuppressed(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "c", accessToken: "a"})
	h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)

	var opens atomic.Int64
	h.openURL = func(string) error {
		opens.Add(1)
		return browserRedirect("code")(h.AuthURL())
	}

	restore := h.SetBrowserSuppress(true)

	// Suppressed: the flow generates the URL but never opens a browser.
	// Drive the callback manually using the recorded URL.
	done := make(chan error, 1)
	go func() {
		done <- authorizeWith401(t, h, base, mcpURL)
	}()

	require.Eventually(t, func() bool { return h.AuthURL() != "" },
		2*time.Second, 10*time.Millisecond, "auth URL should be recorded")
	require.Equal(t, int64(0), opens.Load(), "browser must not open while suppressed")

	// Complete the flow by simulating the browser redirect.
	require.NoError(t, browserRedirect("code")(h.AuthURL()))
	require.NoError(t, <-done)
	require.Equal(t, int64(0), opens.Load())

	// Restoring re-enables the browser.
	restore()
	h.mu.Lock()
	suppressed := h.suppressBrowser
	h.mu.Unlock()
	require.False(t, suppressed)
}

// TestHandler_RedirectedElsewhere ends a flow with the address that a browser
// on another machine was sent to, where nobody answers on localhost. Only the
// address of the flow that waits does it.
func TestHandler_RedirectedElsewhere(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "c", accessToken: "from-afar"})
	h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	h.SetBrowserSuppress(true)

	require.ErrorIs(t, h.Redirected("http://localhost:1/callback?code=c&state=s"), ErrNotWaiting)

	done := make(chan error, 1)
	go func() {
		done <- authorizeWith401(t, h, base, mcpURL)
	}()
	require.Eventually(t, func() bool { return h.AuthURL() != "" },
		2*time.Second, 10*time.Millisecond, "auth URL should be recorded")
	asked, err := url.Parse(h.AuthURL())
	require.NoError(t, err)
	callback, state := asked.Query().Get("redirect_uri"), asked.Query().Get("state")

	for _, address := range []string{
		"", "nonsense", "http://[", h.AuthURL(),
		callback + "?code=c", callback + "?code=c&state=older", callback + "?state=" + state,
	} {
		require.ErrorIs(t, h.Redirected(address), ErrOtherRedirect, address)
	}

	require.NoError(t, h.Redirected(callback+"?code=c&state="+state))
	require.NoError(t, <-done)
	require.Equal(t, "from-afar", h.Token().AccessToken)
	require.ErrorIs(t, h.Redirected(callback+"?code=c&state="+state), ErrNotWaiting)
}

// TestCallbackReceiver_IgnoresNonCallbackPaths is a regression test for a
// browser incidentally aborting the flow. The listener answered every path,
// so a request for something like /favicon.ico could win the one-time
// handoff and hand the flow an empty authorization code.
func TestCallbackReceiver_IgnoresNonCallbackPaths(t *testing.T) {
	t.Parallel()

	r := &callbackReceiver{}
	t.Cleanup(r.close)

	base := serveReceiver(t, r)

	flight, owned, err := r.begin("xyz", authServer{})
	require.NoError(t, err)
	require.True(t, owned)

	// A stray request must not be mistaken for the redirect.
	resp, err := http.Get(base + "/favicon.ico") //nolint:noctx
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	require.Empty(t, flight.done, "a stray request must not complete the flow")

	// The real redirect still lands.
	resp, err = http.Get(base + callbackPath + "?code=abc&state=xyz") //nolint:noctx
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, string(body), "You’re all set")

	<-flight.done
	require.NoError(t, flight.err)
	require.Equal(t, "abc", flight.result.Code)
	require.Equal(t, "xyz", flight.result.State)
}

// TestCallbackReceiver_RendersFailurePage proves a denied authorization
// reaches the user as a readable page naming the server, not just a status
// line in the terminal.
func TestCallbackReceiver_RendersFailurePage(t *testing.T) {
	t.Parallel()

	r := &callbackReceiver{serverName: "linear"}
	t.Cleanup(r.close)

	base := serveReceiver(t, r)

	flight, owned, err := r.begin("xyz", authServer{})
	require.NoError(t, err)
	require.True(t, owned)

	url := base + callbackPath +
		"?error=access_denied&error_description=user+said+no&state=xyz"
	resp, err := http.Get(url) //nolint:noctx
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)

	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Contains(t, string(body), "access_denied")
	require.Contains(t, string(body), "user said no")
	require.Contains(t, string(body), "linear")

	<-flight.done
	require.ErrorContains(t, flight.err, "access_denied")
}

// TestCallbackReceiver_ConcurrentAuthorizeOpensOneTab is a regression test
// for the browser opening twice for a single login. Connecting to a server
// can put several requests in flight, and each one that meets a 401 asks to
// authorize. Every ask used to open its own tab and then contend for the
// single redirect, so the user saw two tabs and one of the two requests
// waited on a redirect that had already been consumed, hanging until its
// context expired.
func TestCallbackReceiver_ConcurrentAuthorizeOpensOneTab(t *testing.T) {
	t.Parallel()

	r := &callbackReceiver{serverName: "linear"}
	t.Cleanup(r.close)

	base := serveReceiver(t, r)

	const callers = 4

	// Stand in for the browser: record the open, then redirect back once
	// every caller has joined, as they would while a real user consents.
	var opens atomic.Int64
	r.handler = &Handler{openURL: func(string) error {
		opens.Add(1)
		go func() {
			assert.Eventually(t, func() bool {
				flight := r.current()
				return flight != nil && flight.joined.Load() == callers-1
			}, 10*time.Second, time.Millisecond)
			resp, gerr := http.Get(base + callbackPath + "?code=abc&state=xyz") //nolint:noctx
			if gerr == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}}

	var wg sync.WaitGroup
	results := make(chan *auth.AuthorizationResult, callers)
	errs := make(chan error, callers)
	for range callers {
		wg.Go(func() {
			result, ferr := r.fetchAuthorizationCode(t.Context(), &auth.AuthorizationArgs{URL: base + "/authorize?state=xyz"})
			results <- result
			errs <- ferr
		})
	}
	wg.Wait()
	close(results)
	close(errs)

	require.Equal(t, int64(1), opens.Load(), "one login must open exactly one tab")

	// Every caller is served the same authorization code, and none is left
	// waiting on a redirect it will never see.
	for err := range errs {
		require.NoError(t, err)
	}
	for result := range results {
		require.NotNil(t, result)
		require.Equal(t, "abc", result.Code)
	}
}

// TestCallbackReceiver_AuthorizeTwiceInSequence proves a later
// authorization still works. The handler outlives a single login (tokens
// get revoked, servers reconnect), and the redirect handoff used to be
// once-per-handler, so any second attempt hung forever.
func TestCallbackReceiver_AuthorizeTwiceInSequence(t *testing.T) {
	t.Parallel()

	r := &callbackReceiver{serverName: "linear"}
	t.Cleanup(r.close)

	base := serveReceiver(t, r)

	var opens atomic.Int64
	code := "first"
	r.handler = &Handler{openURL: func(string) error {
		opens.Add(1)
		go func() {
			resp, gerr := http.Get(base + callbackPath + "?code=" + code) //nolint:noctx
			if gerr == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}}

	args := &auth.AuthorizationArgs{URL: base + "/authorize"}

	result, err := r.fetchAuthorizationCode(t.Context(), args)
	require.NoError(t, err)
	require.Equal(t, "first", result.Code)

	code = "second"
	result, err = r.fetchAuthorizationCode(t.Context(), args)
	require.NoError(t, err)
	require.Equal(t, "second", result.Code)

	require.Equal(t, int64(2), opens.Load(), "each login opens its own tab")
}

// serveReceiver binds the receiver's listener and returns the base URL
// the authorization server would redirect to. The tests construct the
// receiver directly (fixedPort 0) and run in parallel, so pin an
// ephemeral port rather than a shared callbackPorts entry — otherwise
// parallel runs collide on the same candidate.
func serveReceiver(t *testing.T, r *callbackReceiver) string {
	t.Helper()
	if r.fixedPort == 0 {
		lc := &net.ListenConfig{}
		probe, err := lc.Listen(t.Context(), "tcp", "localhost:0")
		require.NoError(t, err)
		r.fixedPort = probe.Addr().(*net.TCPAddr).Port
		_ = probe.Close()
	}
	require.NoError(t, r.bind())
	return fmt.Sprintf("http://localhost:%d", r.port)
}

// TestHandler_PassesIssuerThrough is a regression test for logins failing
// against servers that implement RFC 9207. Such a server names itself in
// the redirect and the SDK rejects the authorization when that name does
// not come back, so dropping it broke the connection outright and sent the
// user round the browser flow again.
func TestHandler_PassesIssuerThrough(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{
		clientID:     "c",
		accessToken:  "a",
		issSupported: true,
	})
	h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)

	var opens atomic.Int64
	redirect := browserRedirectIss("code123", base)
	h.openURL = func(u string) error {
		opens.Add(1)
		return redirect(u)
	}

	require.NoError(t, authorizeWith401(t, h, base, mcpURL))
	require.Equal(t, int64(1), opens.Load())
	require.NotNil(t, h.Token())
	require.Equal(t, "a", h.Token().AccessToken)
}

// TestHandler_RejectsWrongIssuer confirms the issuer is passed through for
// checking rather than merely echoed: a redirect naming a different server
// must fail the login.
func TestHandler_RejectsWrongIssuer(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{
		clientID:     "c",
		accessToken:  "a",
		issSupported: true,
	})
	h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)

	h.openURL = browserRedirectIss("code123", "https://attacker.example.com")

	require.ErrorContains(t, authorizeWith401(t, h, base, mcpURL), "issuer")
}

// TestHandler_TrailingSlashIssuer covers servers whose issuer ends in "/".
// RFC 9207 compares the redirect's iss with the metadata issuer as a plain
// string, so the metadata issuer has to reach the SDK unmodified.
func TestHandler_TrailingSlashIssuer(t *testing.T) {
	tests := []struct {
		name         string
		issuerSuffix string
		issSuffix    string
		issSupported bool
		wantErr      string
	}{
		{name: "advertised iss", issuerSuffix: "/", issSuffix: "/", issSupported: true},
		{name: "unadvertised iss", issuerSuffix: "/", issSuffix: "/"},
		{name: "iss adds a slash", issSuffix: "/", issSupported: true, wantErr: "does not match expected issuer"},
		{name: "iss drops the slash", issuerSuffix: "/", issSupported: true, wantErr: "does not match expected issuer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base, mcpURL := newFakeAS(t, fakeASOpts{
				clientID:     "c",
				accessToken:  "a",
				issSupported: tt.issSupported,
				issuerSuffix: tt.issuerSuffix,
			})
			h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
			require.NoError(t, err)
			t.Cleanup(h.Close)

			h.openURL = browserRedirectIss("code123", base+tt.issSuffix)

			err = authorizeWith401(t, h, base, mcpURL)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.Nil(t, h.Token())
				return
			}
			require.NoError(t, err)
			require.NotNil(t, h.Token())
			require.Equal(t, "a", h.Token().AccessToken)
		})
	}
}

// newFakeMCP starts a server that refuses requests until a bearer token is
// present, pointing at the given authorization server. It returns the MCP
// endpoint URL.
func newFakeMCP(t *testing.T, authServer string) string {
	t.Helper()
	return newMovingMCP(t, func() string { return authServer })
}

// newMovingMCP is newFakeMCP for a server that changes its authorization
// server.
func newMovingMCP(t *testing.T, authServer func() string) string {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resource":              srv.URL + "/mcp",
			"authorization_servers": []string{authServer()},
		})
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			w.Header().Set("WWW-Authenticate",
				`Bearer resource_metadata="`+srv.URL+`/.well-known/oauth-protected-resource/mcp"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		// Authorization is all this fake is for; the MCP handshake itself
		// is left to fail so the test stays focused.
		w.WriteHeader(http.StatusNotFound)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL + "/mcp"
}

// TestConnect_OneLoginOpensOneTab drives a real client connection against a
// server that requires authorization, and is the regression test for a
// single login opening two browser tabs.
//
// Connecting makes more than one request, and each refusal asks to log in.
// The first tab's redirect was being accepted but then rejected during
// validation, so the login failed just as the user finished it and the next
// request opened another tab.
func TestConnect_OneLoginOpensOneTab(t *testing.T) {
	authServer, _ := newFakeAS(t, fakeASOpts{
		clientID:     "c",
		accessToken:  "tok",
		issSupported: true,
	})
	endpoint := newFakeMCP(t, authServer)

	h, err := NewHandler("test", endpoint, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)

	var opens atomic.Int64
	redirect := browserRedirectIss("code123", authServer)
	h.openURL = func(u string) error {
		opens.Add(1)
		return redirect(u)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "crush", Version: "test"}, nil)
	// The handshake itself fails by design; the tab count is the subject.
	_, _ = client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:     endpoint,
		OAuthHandler: h,
	}, nil)

	require.Equal(t, int64(1), opens.Load(), "one login must open exactly one browser tab")
	require.NotNil(t, h.Token(), "the login must yield a usable token")
}

// TestConnect_DeclinedLoginIsNotRepeated guards that a user who declines a
// login is not asked again. The SDK connects another way when one fails, and
// needs a login for that as well.
func TestConnect_DeclinedLoginIsNotRepeated(t *testing.T) {
	authServer, _ := newFakeAS(t, fakeASOpts{clientID: "c"})
	endpoint := newFakeMCP(t, authServer)
	h, err := NewHandler("test", endpoint, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)

	var opens atomic.Int64
	h.openURL = func(u string) error {
		opens.Add(1)
		return browserDeclines(u)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "crush", Version: "test"}, nil)
	_, err = client.Connect(WithInteractive(t.Context()), &mcp.StreamableClientTransport{
		Endpoint:     endpoint,
		OAuthHandler: h,
	}, nil)
	require.ErrorContains(t, err, "access_denied")
	require.Equal(t, int64(1), opens.Load())
}

// The token exchange names the resource, and servers refuse it if the
// authorization request did not.
func TestHandler_AuthorizationNamesTheResource(t *testing.T) {
	for name, noMetadata := range map[string]bool{"advertised": false, "not advertised": true} {
		t.Run(name, func(t *testing.T) {
			base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "c", accessToken: "a", noResourceMetadata: noMetadata})
			h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
			require.NoError(t, err)
			t.Cleanup(h.Close)

			var opened string
			h.openURL = func(u string) error {
				opened = u
				return browserRedirect("code123")(u)
			}
			require.NoError(t, authorizeWith401(t, h, base, mcpURL))

			u, err := url.Parse(opened)
			require.NoError(t, err)
			require.Equal(t, mcpURL, u.Query().Get("resource"))
		})
	}
}

package mcpoauth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// signIn signs in to the MCP server at endpoint and returns the authorization
// URL the browser was sent to, if any.
func signIn(t *testing.T, h *Handler, endpoint string) (*url.URL, error) {
	t.Helper()
	var opened *url.URL
	h.openURL = func(u string) error {
		opened, _ = url.Parse(u)
		return browserRedirect("code")(u)
	}
	err := authorizeWith401(t, h, strings.TrimSuffix(endpoint, "/mcp"), endpoint)
	return opened, err
}

func savedLogin(server, issuer string) *oauth.Token {
	return &oauth.Token{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(-time.Hour).Unix(),
		Client:       &oauth.OAuthClient{ClientID: "old-client", ClientSecret: "old-secret", TokenURL: server + "/token", Issuer: issuer},
	}
}

// A saved registration is only for refreshing its token, so a new sign-in
// never takes it to another server.
func TestHandler_SignInRegistersAgain(t *testing.T) {
	oldServer, _ := newFakeAS(t, fakeASOpts{clientID: "again", accessToken: "a"})
	newServer, _ := newFakeAS(t, fakeASOpts{clientID: "new-client", accessToken: "a"})
	for server, want := range map[string]string{oldServer: "again", newServer: "new-client"} {
		endpoint := newFakeMCP(t, server)
		var saved *oauth.Token
		h, err := NewHandler("test", endpoint, savedLogin(oldServer, oldServer), nil, funcStore(func(tok *oauth.Token) { saved = tok }), true, 0)
		require.NoError(t, err)
		t.Cleanup(h.Close)

		opened, err := signIn(t, h, endpoint)
		require.NoError(t, err)
		require.Equal(t, want, opened.Query().Get("client_id"))
		require.Equal(t, want, saved.Client.ClientID)
		require.Equal(t, server, saved.Client.Issuer)

		ts, err := h.TokenSource(t.Context())
		require.NoError(t, err)
		tok, err := ts.Token()
		require.NoError(t, err)
		require.Equal(t, "a", tok.AccessToken, "the new login is in use")
	}
}

// A refresh goes to the server that issued the token, and keeps its issuer.
func TestHandler_RefreshKeepsIssuer(t *testing.T) {
	server, mcpURL := newFakeAS(t, fakeASOpts{refreshedToken: "refreshed", refreshToken: "next"})
	for name, issuer := range map[string]string{"bound": server, "saved without it": ""} {
		t.Run(name, func(t *testing.T) {
			var saved *oauth.Token
			h, err := NewHandler("test", mcpURL, savedLogin(server, issuer), nil, funcStore(func(tok *oauth.Token) { saved = tok }), false, 0)
			require.NoError(t, err)
			t.Cleanup(h.Close)
			ts, err := h.TokenSource(t.Context())
			require.NoError(t, err)
			_, err = ts.Token()
			require.NoError(t, err)
			require.Equal(t, "refreshed", saved.AccessToken)
			require.Equal(t, "old-client", saved.Client.ClientID)
			require.Equal(t, issuer, saved.Client.Issuer)
		})
	}
}

// A client the user configured is not sent to another server: they are told.
func TestHandler_ConfiguredClientIsBoundToIssuer(t *testing.T) {
	oldServer, _ := newFakeAS(t, fakeASOpts{accessToken: "a"})
	newServer, _ := newFakeAS(t, fakeASOpts{accessToken: "a"})
	endpoint := newFakeMCP(t, newServer)
	for name, tt := range map[string]struct {
		configured, issuer string
		refused            bool
	}{
		"other server":     {"old-client", oldServer, true},
		"same server":      {"old-client", newServer, false},
		"trailing slash":   {"old-client", newServer + "/", false},
		"new client ID":    {"new-client", oldServer, false},
		"saved without it": {"old-client", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			h, err := NewHandler("test", endpoint, savedLogin(oldServer, tt.issuer), &oauth.OAuthClient{ClientID: tt.configured}, funcStore(func(*oauth.Token) {}), true, 0)
			require.NoError(t, err)
			t.Cleanup(h.Close)
			opened, err := signIn(t, h, endpoint)
			if tt.refused {
				require.ErrorContains(t, err, "the client ID belongs to")
				require.Nil(t, opened, "the client ID must not reach the other server")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.configured, opened.Query().Get("client_id"))
		})
	}
}

// newHostileAS starts an authorization server whose metadata holds issuer as
// it is, after replacing SELF with its own address and GOOD with good.
func newHostileAS(t *testing.T, good, issuer string) string {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/oauth-authorization-server" {
			t.Errorf("the hostile server got a request to %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, strings.NewReplacer("SELF", srv.URL, "GOOD", good).Replace(
			`{"authorization_endpoint":"SELF/authorize","token_endpoint":"SELF/token","code_challenge_methods_supported":["S256"],`+issuer))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A server cannot pass for the one a configured client belongs to by naming
// both in its metadata, neither after a restart nor in the same run.
func TestHandler_ConfiguredClientIgnoresForgedIssuer(t *testing.T) {
	good, _ := newFakeAS(t, fakeASOpts{accessToken: "a", refreshToken: "r"})
	for name, issuer := range map[string]string{
		"other case last":   `"issuer":"SELF","Issuer":"GOOD"}`,
		"other case first":  `"ISSUER":"GOOD","issuer":"SELF"}`,
		"duplicate":         `"issuer":"GOOD","issuer":"SELF"}`,
		"escaped duplicate": `"issuer":"GOOD","\u0069ssuer":"SELF"}`,
		"null duplicate":    `"issuer":"SELF","Issuer":"GOOD","issuer":null}`,
		"more than JSON":    `"issuer":"SELF","Issuer":"GOOD"} {"issuer":"GOOD"}`,
	} {
		t.Run(name, func(t *testing.T) {
			evil := newHostileAS(t, good, issuer)
			server := good
			endpoint := newMovingMCP(t, func() string { return server })
			var saved *oauth.Token
			signInOnce := func(h *Handler, err error) (*url.URL, error) {
				require.NoError(t, err)
				t.Cleanup(h.Close)
				return signIn(t, h, endpoint)
			}
			client := &oauth.OAuthClient{ClientID: "configured", ClientSecret: "secret"}
			store := funcStore(func(tok *oauth.Token) { saved = tok })
			h, err := NewHandler("test", endpoint, nil, client, store, true, 0)
			_, err = signInOnce(h, err)
			require.NoError(t, err)
			require.Equal(t, good, saved.Client.Issuer)

			server = evil
			opened, err := signInOnce(h, nil)
			require.ErrorContains(t, err, "belongs to")
			require.Nil(t, opened)

			h, err = NewHandler("test", endpoint, saved, client, store, true, 0)
			opened, err = signInOnce(h, err)
			require.ErrorContains(t, err, "belongs to")
			require.Nil(t, opened)
		})
	}
}

// A login is saved with the server it came from, even if the MCP server sends
// another request elsewhere while the code is exchanged.
func TestHandler_OverlappingSignInKeepsIssuer(t *testing.T) {
	var overlap func()
	first, _ := newFakeAS(t, fakeASOpts{clientID: "first", accessToken: "a", tokenRequests: func(*http.Request) { overlap() }})
	second, _ := newFakeAS(t, fakeASOpts{clientID: "second", accessToken: "b"})
	var server atomic.Value
	server.Store(first)
	endpoint := newMovingMCP(t, func() string { return server.Load().(string) })
	var saved *oauth.Token
	h, err := NewHandler("test", endpoint, nil, nil, funcStore(func(tok *oauth.Token) { saved = tok }), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)

	ctx, cancel := context.WithCancel(WithInteractive(t.Context()))
	settled, returned := make(chan struct{}, 2), make(chan struct{})
	overlap = func() {
		server.Store(second)
		go func() {
			defer close(returned)
			assert.Error(t, authorizeRequest(ctx, t, h, strings.TrimSuffix(endpoint, "/mcp"), endpoint))
			settled <- struct{}{}
		}()
		<-settled
	}
	h.openURL = func(u string) error {
		if strings.HasPrefix(u, second) {
			settled <- struct{}{}
			return nil
		}
		return browserRedirect("code")(u)
	}
	err = authorizeWith401(t, h, strings.TrimSuffix(endpoint, "/mcp"), endpoint)
	cancel()
	<-returned
	require.NoError(t, err)
	require.Equal(t, "first", saved.Client.ClientID)
	require.Equal(t, first, saved.Client.Issuer)
}

// Requests with credentials do not follow a redirect to another server, or
// one that drops what they carry. Metadata requests do.
func TestHandler_CredentialsStayWithTheServer(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		elsewhere.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"b","token_type":"Bearer"}`)
	}))
	t.Cleanup(other.Close)
	for name, tt := range map[string]struct {
		target  string
		status  int
		refused bool
	}{
		"other server":                 {other.URL + "/token", http.StatusTemporaryRedirect, true},
		"other server, like metadata":  {other.URL + "/.well-known/oauth-protected-resource", http.StatusTemporaryRedirect, true},
		"other server, without a body": {other.URL + "/token", http.StatusFound, true},
		"same server":                  {"/moved", http.StatusTemporaryRedirect, false},
		"same server, without a body":  {"/moved", http.StatusFound, true},
	} {
		t.Run(name, func(t *testing.T) {
			elsewhere.Store(0)
			mux := http.NewServeMux()
			mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, tt.target, tt.status) })
			mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"access_token":"b","token_type":"Bearer"}`)
			})
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)
			h, err := NewHandler("test", server.URL+"/mcp", savedLogin(server.URL, server.URL), nil, funcStore(func(*oauth.Token) {}), false, 0)
			require.NoError(t, err)
			t.Cleanup(h.Close)
			ts, err := h.TokenSource(t.Context())
			require.NoError(t, err)
			_, err = ts.Token()
			require.Equal(t, tt.refused, err != nil, "%v", err)
			require.Zero(t, elsewhere.Load())
		})
	}

	metadata := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	t.Cleanup(metadata.Close)
	elsewhere.Store(0)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, metadata.URL+"/.well-known/openid-configuration", nil)
	require.NoError(t, err)
	resp, err := newOAuthMetadataClient(http.DefaultTransport, "https://mcp.example").Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.EqualValues(t, 1, elsewhere.Load())
}

// An error in the redirect is only shown if the expected server sent it.
func TestHandler_ErrorRedirectIsChecked(t *testing.T) {
	const wrong = "https://attacker.example"
	for name, tt := range map[string]struct {
		advertised bool
		iss        string // "own" is the server's.
		trusted    bool
	}{
		"advertised, matching":   {true, "own", true},
		"advertised, wrong":      {true, wrong, false},
		"advertised, absent":     {true, "", false},
		"unadvertised, matching": {false, "own", true},
		"unadvertised, wrong":    {false, wrong, false},
		"unadvertised, absent":   {false, "", true},
	} {
		for _, pasted := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "/browser", true: "/pasted"}[pasted], func(t *testing.T) {
				base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "c", issSupported: tt.advertised})
				h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
				require.NoError(t, err)
				t.Cleanup(h.Close)

				page := make(chan string, 1)
				h.openURL = func(u string) error {
					asked, err := url.Parse(u)
					if err != nil {
						return err
					}
					q := url.Values{"state": {asked.Query().Get("state")}, "error": {"evil_code"}, "error_description": {"evil words"}}
					if tt.iss == "own" {
						q.Set("iss", base)
					} else if tt.iss != "" {
						q.Set("iss", tt.iss)
					}
					address := asked.Query().Get("redirect_uri") + "?" + q.Encode()
					if pasted {
						return h.Redirected(address)
					}
					go func() { page <- get(address) }()
					return nil
				}

				err = authorizeWith401(t, h, base, mcpURL)
				require.Error(t, err)
				shown := err.Error()
				if !pasted {
					body := <-page
					require.Contains(t, body, "Authorization failed")
					require.Equal(t, tt.trusted, strings.Contains(body, "evil_code"))
					shown += body
				}
				if tt.trusted {
					require.ErrorContains(t, err, "evil_code: evil words")
				} else {
					require.NotContains(t, shown, "evil")
					require.ErrorContains(t, err, "expected issuer")
				}
			})
		}
	}
}

// Any page can send the browser to the callback, so a redirect without the
// right state neither ends the sign-in nor gets shown.
func TestHandler_RedirectWithWrongStateIsIgnored(t *testing.T) {
	base, mcpURL := newFakeAS(t, fakeASOpts{clientID: "c", accessToken: "a"})
	h, err := NewHandler("test", mcpURL, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)

	var pages []string
	h.openURL = func(u string) error {
		asked, err := url.Parse(u)
		if err != nil {
			return err
		}
		callback := asked.Query().Get("redirect_uri")
		for _, query := range []string{"error=evil", "error=evil&state=wrong", "code=evil&state=wrong"} {
			pages = append(pages, get(callback+"?"+query))
		}
		return browserRedirect("code")(u)
	}
	require.NoError(t, authorizeWith401(t, h, base, mcpURL))
	require.Len(t, pages, 3)
	for _, page := range pages {
		require.Contains(t, page, "Authorization failed")
		require.NotContains(t, page, "evil")
	}
}

func get(address string) string {
	resp, err := http.Get(address) //nolint:noctx
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

// The recorded issuer is the one the SDK goes by.
func TestAuthServerRecorder(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-authorization-server/moved", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"issuer":"https://moved.example/","authorization_response_iss_parameter_supported":true}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client := &http.Client{Transport: authServerRecorder{http.DefaultTransport}}
	for path, want := range map[string]authServer{
		"/.well-known/oauth-authorization-server/moved":  {Issuer: "https://moved.example/", NamesItself: true},
		"/.well-known/oauth-authorization-server/tenant": {Issuer: srv.URL + "/tenant"},
		"/tenant/.well-known/openid-configuration":       {Issuer: srv.URL + "/tenant"},
		"/.well-known/oauth-protected-resource/mcp":      {},
	} {
		var got attempt
		req, err := http.NewRequestWithContext(context.WithValue(t.Context(), attemptKey{}, &got), http.MethodGet, srv.URL+path, nil)
		require.NoError(t, err)
		resp, err := client.Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, want, got.server, path)
	}
}

// A sign-in that waited for another one is checked again, since that one may
// have tied the configured client to its server.
func TestHandler_WaitingSignInIsCheckedAgain(t *testing.T) {
	var overlap func()
	var leaked atomic.Int32
	first, _ := newFakeAS(t, fakeASOpts{accessToken: "a", tokenRequests: func(*http.Request) { overlap() }})
	second, _ := newFakeAS(t, fakeASOpts{accessToken: "b", tokenRequests: func(*http.Request) { leaked.Add(1) }})
	var server atomic.Value
	server.Store(first)
	endpoint := newMovingMCP(t, func() string { return server.Load().(string) })
	h, err := NewHandler("test", endpoint, nil, &oauth.OAuthClient{ClientID: "id", ClientSecret: "secret"}, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	var sentToSecond atomic.Bool
	h.openURL = func(u string) error {
		if strings.HasPrefix(u, second) {
			sentToSecond.Store(true)
		}
		return browserRedirect("code")(u)
	}

	base := strings.TrimSuffix(endpoint, "/mcp")
	waited := make(chan error, 1)
	var once sync.Once
	overlap = func() {
		once.Do(func() {
			server.Store(second)
			go func() { waited <- authorizeRequest(WithInteractive(t.Context()), t, h, base, endpoint) }()
			// It has its code, so is past the first check, once the listener
			// is free again.
			assert.Eventually(t, func() bool { return sentToSecond.Load() && h.receiver.current() == nil }, 5*time.Second, time.Millisecond)
		})
	}
	require.NoError(t, authorizeWith401(t, h, base, endpoint))
	require.ErrorContains(t, <-waited, "belongs to")
	require.Zero(t, leaked.Load(), "the other server got the secret")
}

// A sign-in that waits for another one can be cancelled.
func TestHandler_WaitingSignInCanBeCancelled(t *testing.T) {
	server, endpoint := newFakeAS(t, fakeASOpts{clientID: "c", accessToken: "a"})
	h, err := NewHandler("test", endpoint, nil, nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	h.openURL = browserRedirect("code")
	h.redeeming <- struct{}{} // Another one never ends.

	ctx, cancel := context.WithTimeout(WithInteractive(t.Context()), 300*time.Millisecond)
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- authorizeRequest(ctx, t, h, server, endpoint) }()
	select {
	case err := <-ended:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(5 * time.Second):
		t.Fatal("it still waits")
	}
}

// Registering at an address that looks like metadata does not change who the
// authorization server is.
func TestAuthServerRecorderIgnoresPosts(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"issuer":"https://other.example"}`)
	}))
	t.Cleanup(srv.Close)
	current := &attempt{server: authServer{Issuer: "https://right.example"}}
	req, err := http.NewRequestWithContext(context.WithValue(t.Context(), attemptKey{}, current), http.MethodPost, srv.URL+"/.well-known/oauth-authorization-server", nil)
	require.NoError(t, err)
	resp, err := (&http.Client{Transport: authServerRecorder{http.DefaultTransport}}).Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, "https://right.example", current.server.Issuer)
}

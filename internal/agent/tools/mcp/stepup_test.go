package mcp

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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	mcpoauth "github.com/charmbracelet/crush/internal/oauth/mcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

type scopedServer struct {
	URL string
	// failing is the MCP method that the server answers with an error.
	failing atomic.Value
	// guarded is the MCP method that needs the write scope.
	guarded atomic.Value
	// refusing is an MCP method and the challenge that the server refuses it with.
	refusing atomic.Pointer[[2]string]
	// advertised are the scopes that the server says it has.
	advertised atomic.Pointer[[]string]
}

// newScopedServer starts an MCP server whose tools each need the scope they
// are named after. Its access tokens are the scopes they grant. An anonymous
// one lists its tools without a login.
func newScopedServer(t *testing.T, anonymous bool) *scopedServer {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "scoped"}, nil)
	server.AddPrompt(&mcp.Prompt{Name: "prompt"}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{}, nil
	})
	server.AddResource(&mcp.Resource{Name: "resource", URI: "test://resource"}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{}, nil
	})
	tools := []string{"read", "write"}
	for _, name := range tools {
		server.AddTool(&mcp.Tool{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "did " + name}}}, nil
		})
	}
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)

	scoped := &scopedServer{}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Cleanup(srv.CloseClientConnections)
	serve := func(path string, answer func(*http.Request) map[string]any) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(answer(r))
		})
	}
	serve("/.well-known/oauth-protected-resource/mcp", func(*http.Request) map[string]any {
		return map[string]any{"resource": srv.URL + "/mcp", "authorization_servers": []string{srv.URL}, "scopes_supported": scoped.advertised.Load()}
	})
	serve("/.well-known/oauth-authorization-server", func(*http.Request) map[string]any {
		return map[string]any{
			"issuer":                           srv.URL,
			"authorization_endpoint":           srv.URL + "/authorize",
			"token_endpoint":                   srv.URL + "/token",
			"code_challenge_methods_supported": []string{"S256"},
		}
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.FormValue("code") == "bad" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": r.FormValue("code"), "refresh_token": "r", "token_type": "Bearer", "expires_in": 3600})
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if method, _ := scoped.failing.Load().(string); method != "" && bytes.Contains(body, []byte(`"method":"`+method+`"`)) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if refusing := scoped.refusing.Load(); refusing != nil && bytes.Contains(body, []byte(`"method":"`+refusing[0]+`"`)) {
			w.Header().Set("WWW-Authenticate", refusing[1])
			w.WriteHeader(http.StatusForbidden)
			return
		}
		login, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok && !anonymous {
			w.Header().Set("WWW-Authenticate", `Bearer scope="read"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		guarded, _ := scoped.guarded.Load().(string)
		for _, name := range tools {
			needed := bytes.Contains(body, []byte(`"name":"`+name+`"`)) || name == "write" && guarded != "" && bytes.Contains(body, []byte(`"method":"`+guarded+`"`))
			if needed && !slices.Contains(strings.Split(login, "+"), name) {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope=%q`, name))
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		handler.ServeHTTP(w, r)
	})
	scoped.URL = srv.URL
	return scoped
}

// startScoped connects to server with a login saved before Crush
// started, which only has the read scope.
func startScoped(t *testing.T, server *scopedServer) (*Manager, *config.ConfigStore) {
	t.Helper()
	base := server.URL
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(root, "config"))
	t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(root, "data"))
	// Its own port: every Crush on the machine shares the ones it picks from.
	free, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "localhost:0")
	require.NoError(t, err)
	port := free.Addr().(*net.TCPAddr).Port
	require.NoError(t, free.Close())
	saved := fmt.Sprintf(`{"mcp":{"srv":{"type":"http","url":%q,"oauth":true,"oauth_callback_port":%d,"oauth_token":{
		"access_token":"read","refresh_token":"r","expires_at":%d,"scopes":["read"],
		"client":{"client_id":"crush","issuer":%q,"auth_url":%q,"token_url":%q}}}}}`,
		base+"/mcp", port, time.Now().Add(time.Hour).Unix(), base, base+"/authorize", base+"/token")
	require.NoError(t, os.MkdirAll(filepath.Dir(config.GlobalConfigData()), 0o755))
	require.NoError(t, os.WriteFile(config.GlobalConfigData(), []byte(saved), 0o600))
	store, err := config.Load(t.Context(), t.TempDir(), "", false)
	require.NoError(t, err)

	mgr := NewManager(store)
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	require.NoError(t, mgr.InitializeSingle(t.Context(), "srv"))
	return mgr, store
}

// signInAs runs the sign-in that the UI starts. answer turns the scopes asked
// for into the query of the redirect.
func signInAs(t *testing.T, mgr *Manager, answer func(scope string) url.Values) (asked string, err error) {
	t.Helper()
	finish, cancel, err := mgr.BeginAuth("srv")
	require.NoError(t, err)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- finish(t.Context()) }()

	var link string
	var ended error
	require.Eventually(t, func() bool {
		select {
		case ended = <-done:
			return true
		default:
			link = mgr.MCPAuthURL("srv")
			return link != ""
		}
	}, 5*time.Second, 5*time.Millisecond)
	require.NotEmpty(t, link, "the sign-in ended before it had a link: %v", ended)
	u, err := url.Parse(link)
	require.NoError(t, err)
	asked = u.Query().Get("scope")
	query := answer(asked)
	query.Set("state", u.Query().Get("state"))
	require.NoError(t, mgr.FinishAuth("srv", u.Query().Get("redirect_uri")+"?"+query.Encode()))
	return asked, <-done
}

func requireState(t *testing.T, mgr *Manager, want State) {
	t.Helper()
	info, _ := mgr.GetState("srv")
	require.Equal(t, want.String(), info.State.String())
}

func TestStepUp(t *testing.T) {
	server := newScopedServer(t, false)
	mgr, store := startScoped(t, server)
	requireState(t, mgr, StateConnected)

	_, err := mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.ErrorContains(t, err, "sign in again to grant: write")
	requireState(t, mgr, StateNeedsAuth)
	pending := mgr.PendingAuthMCPs()
	require.Len(t, pending, 1)
	require.Equal(t, []string{"write"}, pending[0].Scopes)
	require.Equal(t, []string{"write"}, pending[0].Callers)

	result, err := mgr.RunTool(t.Context(), "srv", "read", "{}")
	require.NoError(t, err, "the login still does for other tools")
	require.Equal(t, "did read", result.Content)

	asked, err := signInAs(t, mgr, func(scope string) url.Values {
		return url.Values{"code": {strings.ReplaceAll(scope, " ", "+")}}
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"read", "write"}, strings.Fields(asked))
	requireState(t, mgr, StateConnected)
	for _, tool := range []string{"read", "write"} {
		result, err := mgr.RunTool(t.Context(), "srv", tool, "{}")
		require.NoError(t, err)
		require.Equal(t, "did "+tool, result.Content)
	}
	require.ElementsMatch(t, []string{"read", "write"}, store.Config().MCP["srv"].OAuthToken.Scopes)
	client := store.Config().MCP["srv"].OAuthToken.Client
	require.Equal(t, "crush", client.ClientID, "the saved registration is reused")
	require.Equal(t, server.URL, client.Issuer)
}

func TestStepUpOnAnonymousServer(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, true))
	_, err := mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.ErrorContains(t, err, "sign in again to grant: write")
	_, err = signInAs(t, mgr, grantAsked)
	require.NoError(t, err)
	for _, tool := range []string{"read", "write"} {
		_, err := mgr.RunTool(t.Context(), "srv", tool, "{}")
		require.NoError(t, err)
	}
}

// Every sign-in has a link of its own, also in the same run of Crush.
func TestStepUpTwice(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	for range 2 {
		_, err := mgr.RunTool(t.Context(), "srv", "write", "{}")
		require.ErrorContains(t, err, "sign in again to grant: write")
		_, err = signInAs(t, mgr, func(string) url.Values { return url.Values{"code": {"bad"}} })
		require.ErrorContains(t, err, "invalid_grant")
		require.Empty(t, mgr.MCPAuthURL("srv"))
		requireState(t, mgr, StateConnected)
	}
	_, err := mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.ErrorContains(t, err, "sign in again to grant: write")
	_, err = signInAs(t, mgr, grantAsked)
	require.NoError(t, err)
	_, err = mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.NoError(t, err)
}

func TestStepUpDeclinedKeepsTheLogin(t *testing.T) {
	mgr, store := startScoped(t, newScopedServer(t, false))
	_, err := mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.Error(t, err)

	_, err = signInAs(t, mgr, func(string) url.Values { return url.Values{"error": {"access_denied"}} })
	require.ErrorContains(t, err, "access_denied")

	requireState(t, mgr, StateConnected)
	require.Equal(t, "read", store.Config().MCP["srv"].OAuthToken.AccessToken)
	result, err := mgr.RunTool(t.Context(), "srv", "read", "{}")
	require.NoError(t, err)
	require.Equal(t, "did read", result.Content)
}

// A server that refuses scopes the login has would refuse the next login too.
func TestStepUpDoesNotRepeatItself(t *testing.T) {
	mgr, store := startScoped(t, newScopedServer(t, false))
	m := store.Config().MCP["srv"]
	m.OAuthToken.Scopes = []string{"read", "write"}
	require.NoError(t, mgr.InitializeSingle(t.Context(), "srv"))

	_, err := mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.ErrorContains(t, err, "even though the login has every scope")
	requireState(t, mgr, StateConnected)
}

func grantAsked(scope string) url.Values {
	return url.Values{"code": {strings.ReplaceAll(scope, " ", "+")}}
}

// goCall runs a tool while the test goes on, once it waits for a sign-in.
func goCall(t *testing.T, ctx context.Context, mgr *Manager, tool string) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		result, err := mgr.RunTool(ctx, "srv", tool, "{}")
		if err == nil && result.Content != "did "+tool {
			err = fmt.Errorf("unexpected result %q", result.Content)
		}
		done <- err
	}()
	require.Eventually(t, func() bool {
		info, _ := mgr.GetState("srv")
		return info.State == StateNeedsAuth
	}, 5*time.Second, 5*time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("the call did not wait: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	return done
}

func requireEnds(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the call still waits")
		return nil
	}
}

func TestCallWaitsForSignIn(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	first, second := goCall(t, t.Context(), mgr, "write"), goCall(t, t.Context(), mgr, "write")

	_, err := signInAs(t, mgr, grantAsked)
	require.NoError(t, err)
	require.NoError(t, requireEnds(t, first))
	require.NoError(t, requireEnds(t, second))
	requireState(t, mgr, StateConnected)
}

func TestCallEndsWithoutSignIn(t *testing.T) {
	for name, tt := range map[string]struct {
		end  func(*testing.T, *Manager, context.CancelFunc)
		want string
	}{
		"the user closes the prompt": {func(_ *testing.T, mgr *Manager, _ context.CancelFunc) { mgr.DeclineAuth("srv", "") }, "declined"},
		"the user stops the call":    {func(_ *testing.T, _ *Manager, stop context.CancelFunc) { stop() }, "context canceled"},
		"the server is turned off": {func(t *testing.T, mgr *Manager, _ context.CancelFunc) {
			require.NoError(t, mgr.DisableSingle("srv"))
		}, "client not found"},
		"the sign-in fails": {func(t *testing.T, mgr *Manager, _ context.CancelFunc) {
			_, err := signInAs(t, mgr, func(string) url.Values { return url.Values{"error": {"access_denied"}} })
			require.Error(t, err)
		}, "access_denied"},
	} {
		t.Run(name, func(t *testing.T) {
			mgr, _ := startScoped(t, newScopedServer(t, false))
			mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			done := goCall(t, ctx, mgr, "write")
			tt.end(t, mgr, stop)
			require.ErrorContains(t, requireEnds(t, done), tt.want)
		})
	}
}

// A refresh must not take the prompt away that a call waits for.
func TestRefreshKeepsThePrompt(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	done := goCall(t, t.Context(), mgr, "write")
	require.NoError(t, mgr.RefreshTools(t.Context(), "srv"))
	require.Len(t, mgr.PendingAuthMCPs(), 1)
	mgr.DeclineAuth("srv", "")
	require.ErrorIs(t, requireEnds(t, done), errSignInDeclined)
}

// A refusal of a session that was replaced since says nothing about the new
// login.
func TestAskForScopesIgnoresAnOldSession(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	refused := &mcpoauth.InsufficientScopeError{Scopes: []string{"write"}}
	pending, err := mgr.askForScopes("srv", &ClientSession{}, &ask{refused: refused})
	require.NoError(t, err)
	require.Nil(t, pending)
	requireState(t, mgr, StateConnected)

	old, _ := mgr.sessions.Get("srv")
	require.NoError(t, mgr.DisableSingle("srv"))
	_, err = mgr.askForScopes("srv", old, &ask{refused: refused})
	require.ErrorIs(t, err, ErrClientNotFound)
}

func TestDeclinedSignInKeepsTheServer(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	done := goCall(t, t.Context(), mgr, "write")
	mgr.DeclineAuth("srv", "")
	require.ErrorIs(t, requireEnds(t, done), errSignInDeclined)
	requireState(t, mgr, StateConnected)
	_, err := mgr.RunTool(t.Context(), "srv", "read", "{}")
	require.NoError(t, err)
}

// Saving any setting reconciles the servers, which must not end the calls
// that wait for one.
func TestReconcileSparesAServerThatAsks(t *testing.T) {
	mgr, store := startScoped(t, newScopedServer(t, false))
	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	done := goCall(t, t.Context(), mgr, "write")
	mgr.reconcileOnce(t.Context())
	require.Len(t, mgr.PendingAuthMCPs(), 1)

	m := store.Config().MCP["srv"]
	m.Timeout++
	store.Config().MCP["srv"] = m
	mgr.reconcileOnce(t.Context())
	require.ErrorIs(t, requireEnds(t, done), ErrClientNotFound)
}

// The new login is saved, but the server fails before it can be used.
func TestStepUpKeepsTheSessionIfConnectingFails(t *testing.T) {
	server := newScopedServer(t, false)
	mgr, _ := startScoped(t, server)
	_, err := mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.Error(t, err)
	server.failing.Store("tools/list")
	_, err = signInAs(t, mgr, grantAsked)
	require.Error(t, err)
	requireState(t, mgr, StateConnected)
	_, err = mgr.RunTool(t.Context(), "srv", "read", "{}")
	require.NoError(t, err)
}

func TestCallEndsWhenItsSessionFails(t *testing.T) {
	server := newScopedServer(t, false)
	mgr, _ := startScoped(t, server)
	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	done := goCall(t, t.Context(), mgr, "write")
	server.failing.Store("tools/list")
	require.Error(t, mgr.RefreshTools(t.Context(), "srv"))
	requireState(t, mgr, StateError)
	require.ErrorContains(t, requireEnds(t, done), "Internal Server Error")
}

// The replaced session may refresh its login once more while it closes.
func TestLateRefreshSparesTheNewLogin(t *testing.T) {
	_, store := startScoped(t, newScopedServer(t, false))
	tokens := configTokenStore{store, "srv"}
	old := store.Config().MCP["srv"].OAuthToken
	tokens.Save(&oauth.Token{AccessToken: "new", RefreshToken: "r2"})
	tokens.SaveRefreshed(old, &oauth.Token{AccessToken: "late", RefreshToken: "r"})
	require.Equal(t, "new", store.Config().MCP["srv"].OAuthToken.AccessToken)
	tokens.SaveRefreshed(&oauth.Token{AccessToken: "new", RefreshToken: "r2"}, &oauth.Token{AccessToken: "newer", RefreshToken: "r2"})
	require.Equal(t, "newer", store.Config().MCP["srv"].OAuthToken.AccessToken)
}

// The session may fail at the very moment a call asks for more scopes.
func TestAskingWhileTheSessionFails(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	session, _ := mgr.sessions.Get("srv")
	asked := make(chan struct{})
	var pending *pendingSignIn
	mgr.updateState("srv", StateError, errors.New("gone"), session, Counts{}, func(*ClientInfo) {
		go func() {
			defer close(asked)
			pending, _ = mgr.askForScopes("srv", session, &ask{refused: &mcpoauth.InsufficientScopeError{Scopes: []string{"write"}}})
		}()
		select {
		case <-asked:
		case <-time.After(100 * time.Millisecond):
		}
	})
	<-asked
	if pending != nil {
		select {
		case <-pending.done:
		case <-time.After(time.Second):
			t.Fatal("nothing ends the sign-in")
		}
	}
	requireState(t, mgr, StateError)
}

// Another client may decline before this one starts the sign-in.
func TestSigningInToAConnectedServerSparesIt(t *testing.T) {
	server := newScopedServer(t, false)
	mgr, _ := startScoped(t, server)
	server.failing.Store("tools/list")
	finish, cancel, err := mgr.BeginAuth("srv")
	require.NoError(t, err)
	defer cancel()
	require.Error(t, finish(t.Context()))
	requireState(t, mgr, StateConnected)
	_, err = mgr.RunTool(t.Context(), "srv", "read", "{}")
	require.NoError(t, err)
}

func TestStartingAServerThatAsks(t *testing.T) {
	server := newScopedServer(t, false)
	mgr, _ := startScoped(t, server)
	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	done := goCall(t, t.Context(), mgr, "write")
	server.failing.Store("tools/list")
	require.Error(t, mgr.InitializeSingle(t.Context(), "srv"))
	requireState(t, mgr, StateError)
	require.ErrorContains(t, requireEnds(t, done), "Internal Server Error")
}

// A login saved by an older version may allow more than is known.
func TestStepUpFromUnknownScopes(t *testing.T) {
	server := newScopedServer(t, false)
	server.advertised.Store(&[]string{"read", "admin"})
	mgr, store := startScoped(t, server)
	store.Config().MCP["srv"].OAuthToken.Scopes = nil
	_, err := mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.Error(t, err)
	asked, err := signInAs(t, mgr, grantAsked)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"read", "admin", "write"}, strings.Fields(asked))
	_, err = mgr.RunTool(t.Context(), "srv", "read", "{}")
	require.NoError(t, err)
}

// What the new login is refused for is asked for the next time.
func TestStepUpRefusedAgain(t *testing.T) {
	server := newScopedServer(t, false)
	mgr, _ := startScoped(t, server)
	_, err := mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.Error(t, err)
	server.refusing.Store(&[2]string{"tools/list", `Bearer error="insufficient_scope", scope="list"`})
	_, err = signInAs(t, mgr, grantAsked)
	require.ErrorContains(t, err, "grant: list")
	requireState(t, mgr, StateConnected)

	_, err = mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.Error(t, err)
	require.ElementsMatch(t, []string{"write", "list"}, mgr.PendingAuthMCPs()[0].Scopes)
}

func TestRefusedRefreshKeepsTheSession(t *testing.T) {
	for name, challenge := range map[string]string{
		"scope unknown":      `Bearer error="insufficient_scope"`,
		"scopes do not help": `Bearer error="insufficient_scope", scope="read"`,
		"more scopes needed": `Bearer error="insufficient_scope", scope="list"`,
	} {
		t.Run(name, func(t *testing.T) {
			server := newScopedServer(t, false)
			mgr, _ := startScoped(t, server)
			server.refusing.Store(&[2]string{"tools/list", challenge})
			require.Error(t, mgr.RefreshTools(t.Context(), "srv"))
			_, err := mgr.RunTool(t.Context(), "srv", "read", "{}")
			require.NoError(t, err)
		})
	}
}

// startSignIn starts the sign-in that the UI starts, and returns once it has a
// link.
func startSignIn(t *testing.T, mgr *Manager) <-chan error {
	t.Helper()
	finish, cancel, err := mgr.BeginAuth("srv")
	require.NoError(t, err)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- finish(context.Background()) }()
	require.Eventually(t, func() bool { return mgr.MCPAuthURL("srv") != "" }, 5*time.Second, 5*time.Millisecond)
	return done
}

func TestEndingASignInStopsItsFlow(t *testing.T) {
	for name, end := range map[string]func(*Manager, context.CancelFunc){
		"declined":             func(mgr *Manager, _ context.CancelFunc) { mgr.DeclineAuth("srv", "") },
		"the last call leaves": func(_ *Manager, stop context.CancelFunc) { stop() },
		"the last client leaves": func(mgr *Manager, _ context.CancelFunc) {
			mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", false })
			mgr.RecheckSignIns()
		},
	} {
		t.Run(name, func(t *testing.T) {
			mgr, _ := startScoped(t, newScopedServer(t, false))
			mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			done := goCall(t, ctx, mgr, "write")
			flow := startSignIn(t, mgr)
			end(mgr, stop)
			require.Error(t, requireEnds(t, done))
			require.Error(t, requireEnds(t, flow))
			requireState(t, mgr, StateConnected)
			require.Empty(t, mgr.MCPAuthURL("srv"))
		})
	}
}

func TestSignInStaysForTheOtherCalls(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	ctx, stop := context.WithCancel(t.Context())
	first, second := goCall(t, ctx, mgr, "write"), goCall(t, t.Context(), mgr, "write")
	stop()
	require.ErrorIs(t, requireEnds(t, first), context.Canceled)
	requireState(t, mgr, StateNeedsAuth)
	_, err := signInAs(t, mgr, grantAsked)
	require.NoError(t, err)
	require.NoError(t, requireEnds(t, second))
}

// A call does not give up on a user who is just signing in.
func TestCallOutwaitsARunningSignIn(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	mgr.signInWait = 300 * time.Millisecond
	done := goCall(t, t.Context(), mgr, "write")
	flow := startSignIn(t, mgr)
	select {
	case err := <-done:
		t.Fatalf("the call gave up: %v", err)
	case <-time.After(600 * time.Millisecond):
	}
	mgr.DeclineAuth("srv", "")
	require.ErrorIs(t, requireEnds(t, done), errSignInDeclined)
	require.ErrorIs(t, requireEnds(t, flow), errSignInDeclined)
}

// A new login is used even if the last call leaves while it connects.
func TestSignInOutlivesItsCalls(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	call, connect := goCall(t, ctx, mgr, "write"), mgr.newSession
	left := make(chan error, 1)
	mgr.newSession = func(ctx context.Context, name string, m config.MCPConfig, resolver config.VariableResolver, channelOptIn bool) (*ClientSession, error) {
		stop()
		left <- <-call
		return connect(ctx, name, m, resolver, channelOptIn)
	}
	_, err := signInAs(t, mgr, grantAsked)
	require.NoError(t, err)
	require.ErrorIs(t, requireEnds(t, left), context.Canceled)
	requireState(t, mgr, StateConnected)

	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", false })
	_, err = mgr.RunTool(t.Context(), "srv", "write", "{}")
	require.NoError(t, err, "the user has to sign in again")
}

// requireAsksFor checks that the user is asked for the write scope, for the
// server itself rather than one of its tools.
func requireAsksFor(t *testing.T, mgr *Manager) {
	t.Helper()
	requireState(t, mgr, StateNeedsAuth)
	pending := mgr.PendingAuthMCPs()
	require.Len(t, pending, 1)
	require.Equal(t, []string{"write"}, pending[0].Scopes)
	require.Empty(t, pending[0].Callers)
}

func TestStepUpToConnect(t *testing.T) {
	for _, method := range []string{"initialize", "tools/list", "prompts/list"} {
		t.Run(method, func(t *testing.T) {
			server := newScopedServer(t, false)
			server.guarded.Store(method)
			mgr, store := startScoped(t, server)
			requireAsksFor(t, mgr)

			states, asking := mgr.running()
			require.Empty(t, reconcile(store.Config().MCP, states, asking), "saving a setting does not end the sign-in")

			events := mgr.broker.Subscribe(t.Context())
			_, err := signInAs(t, mgr, func(string) url.Values { return url.Values{"code": {"bad"}} })
			require.Error(t, err)
			requireAsksFor(t, mgr)
			require.Never(t, func() bool {
				select {
				case e := <-events:
					return e.Payload.Type == EventStateChanged
				default:
					return false
				}
			}, 200*time.Millisecond, 5*time.Millisecond, "a user who declined is not asked again")
			require.Equal(t, "read", store.Config().MCP["srv"].OAuthToken.AccessToken, "the login it has stays")

			asked, err := signInAs(t, mgr, grantAsked)
			require.NoError(t, err)
			require.ElementsMatch(t, []string{"read", "write"}, strings.Fields(asked))
			requireState(t, mgr, StateConnected)
			require.Empty(t, mgr.PendingAuthMCPs())
			_, err = mgr.RunTool(t.Context(), "srv", "write", "{}")
			require.NoError(t, err)
		})
	}
}

// The server works without its resources, so they are no reason to ask.
func TestConnectsWithoutScopeForResources(t *testing.T) {
	server := newScopedServer(t, false)
	server.guarded.Store("resources/list")
	mgr, _ := startScoped(t, server)
	requireState(t, mgr, StateConnected)
	require.Error(t, mgr.RefreshResources(t.Context(), "srv"))
	requireState(t, mgr, StateConnected)
}

func TestStepUpToRefresh(t *testing.T) {
	for method, refresh := range map[string]func(*Manager) error{
		"tools/list":   func(mgr *Manager) error { return mgr.RefreshTools(t.Context(), "srv") },
		"prompts/list": func(mgr *Manager) error { return mgr.RefreshPrompts(t.Context(), "srv") },
	} {
		t.Run(method, func(t *testing.T) {
			server := newScopedServer(t, false)
			mgr, _ := startScoped(t, server)
			server.guarded.Store(method)
			require.Error(t, refresh(mgr))
			requireAsksFor(t, mgr)
			_, err := mgr.RunTool(t.Context(), "srv", "read", "{}")
			require.NoError(t, err, "the session goes on")

			mgr.DeclineAuth("srv", "")
			requireState(t, mgr, StateConnected)
			require.Error(t, refresh(mgr))
			requireState(t, mgr, StateConnected)

			// A call still asks, and the new login lists again.
			_, err = mgr.RunTool(t.Context(), "srv", "write", "{}")
			require.Error(t, err)
			_, err = signInAs(t, mgr, grantAsked)
			require.NoError(t, err)
			require.NoError(t, refresh(mgr))
		})
	}
}

// A call that stops does not take the prompt that listing raised with it.
func TestStoppedCallKeepsThePromptToList(t *testing.T) {
	server := newScopedServer(t, false)
	mgr, _ := startScoped(t, server)
	server.guarded.Store("tools/list")
	require.Error(t, mgr.RefreshTools(t.Context(), "srv"))
	requireAsksFor(t, mgr)

	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	ctx, stop := context.WithCancel(t.Context())
	done := goCall(t, ctx, mgr, "write")
	stop()
	require.ErrorIs(t, requireEnds(t, done), context.Canceled)
	requireAsksFor(t, mgr)
	_, err := signInAs(t, mgr, grantAsked)
	require.NoError(t, err)
	require.NoError(t, mgr.RefreshTools(t.Context(), "srv"))
}

// A call that stops takes what it needed along: the user is only asked for what
// listing needs.
func TestStoppedCallTakesItsScopes(t *testing.T) {
	server := newScopedServer(t, false)
	mgr, _ := startScoped(t, server)
	server.refusing.Store(&[2]string{"tools/list", `Bearer error="insufficient_scope", scope="list"`})
	require.Error(t, mgr.RefreshTools(t.Context(), "srv"))

	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	ctx, stop := context.WithCancel(t.Context())
	done := goCall(t, ctx, mgr, "write")
	require.Equal(t, []string{"write"}, mgr.PendingAuthMCPs()[0].Callers)
	stop()
	require.ErrorIs(t, requireEnds(t, done), context.Canceled)
	server.refusing.Store(nil)

	pending := mgr.PendingAuthMCPs()
	require.Len(t, pending, 1)
	require.Equal(t, []string{"list"}, pending[0].Scopes)
	require.Empty(t, pending[0].Callers)
	asked, err := signInAs(t, mgr, grantAsked)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"read", "list"}, strings.Fields(asked))
}

// A released request goes on under a new ID, which tells clients to ask again.
func TestReleasedSignInGetsANewID(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	mgr.SetCanSignIn(func(context.Context) (string, bool) { return "", true })
	done := goCall(t, t.Context(), mgr, "write")
	before, _ := mgr.GetState("srv")
	require.NotEmpty(t, before.SignInID)
	flow := startSignIn(t, mgr)
	mgr.ReleaseAuth("srv", before.SignInID)
	require.Error(t, requireEnds(t, flow))
	after, _ := mgr.GetState("srv")
	require.Equal(t, StateNeedsAuth, after.State)
	require.NotEmpty(t, after.SignInID)
	require.NotEqual(t, before.SignInID, after.SignInID)
	require.Equal(t, after.SignInID, mgr.PendingAuthMCPs()[0].ID)
	_, err := signInAs(t, mgr, grantAsked)
	require.NoError(t, err)
	require.NoError(t, requireEnds(t, done))
}

// Declining is too late once the user signed in.
func TestDecliningWhileItConnects(t *testing.T) {
	server := newScopedServer(t, false)
	server.guarded.Store("initialize")
	mgr, _ := startScoped(t, server)
	connect := mgr.newSession
	mgr.newSession = func(ctx context.Context, name string, m config.MCPConfig, resolver config.VariableResolver, channelOptIn bool) (*ClientSession, error) {
		mgr.DeclineAuth(name, "")
		return connect(ctx, name, m, resolver, channelOptIn)
	}
	_, err := signInAs(t, mgr, grantAsked)
	require.NoError(t, err)
	requireState(t, mgr, StateConnected)
}

// A client may start the sign-in the moment it hears that a server needs it.
func TestSignInMayStartAtOnce(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	m := config.MCPConfig{Type: config.MCPHttp, URL: "https://example.com", OAuth: true}
	for range 2000 {
		mgr.broker.Subscribe(t.Context()) // Telling them all takes a moment.
	}
	for range 20 {
		mgr.states.Del("new")
		handler := &mcpoauth.Handler{}
		started := make(chan struct{})
		go func() {
			defer close(started)
			for {
				if info, _ := mgr.states.Get("new"); info.State == StateNeedsAuth {
					mgr.authURLs.Set("new", handler)
					return
				}
			}
		}()
		require.NoError(t, mgr.initClient(t.Context(), "new", m, mgr.currentGen("new")))
		<-started
		current, _ := mgr.authURLs.Take("new")
		require.Same(t, handler, current)
	}
}

// A refused renewal asks for more access, and saving a
// setting does not end that sign-in.
func TestStepUpToRenew(t *testing.T) {
	for _, method := range []string{"initialize", "tools/list"} {
		t.Run(method, func(t *testing.T) {
			server := newScopedServer(t, false)
			mgr, _ := startScoped(t, server)
			session, _ := mgr.sessions.Get("srv")
			server.guarded.Store(method)
			require.NoError(t, session.Close())
			_, err := mgr.RunTool(t.Context(), "srv", "read", "{}")
			require.Error(t, err)
			requireAsksFor(t, mgr)

			flow := startSignIn(t, mgr)
			mgr.reconcileOnce(t.Context())
			require.NotEmpty(t, mgr.MCPAuthURL("srv"), "saving a setting ended the sign-in")
			mgr.DeclineAuth("srv", "")
			require.Error(t, requireEnds(t, flow))
			requireAsksFor(t, mgr)

			_, err = signInAs(t, mgr, grantAsked)
			require.NoError(t, err)
			requireState(t, mgr, StateConnected)
		})
	}
}

// A server that never connected asks for what the new login lacks as well.
func TestStepUpToConnectRefusedAgain(t *testing.T) {
	server := newScopedServer(t, false)
	server.guarded.Store("initialize")
	mgr, _ := startScoped(t, server)
	server.refusing.Store(&[2]string{"tools/list", `Bearer error="insufficient_scope", scope="list"`})
	_, err := signInAs(t, mgr, grantAsked)
	require.ErrorContains(t, err, "grant: list")
	requireState(t, mgr, StateNeedsAuth)
	require.ElementsMatch(t, []string{"write", "list"}, mgr.PendingAuthMCPs()[0].Scopes)
}

func TestDecliningSparesALaterRequest(t *testing.T) {
	mgr, _ := startScoped(t, newScopedServer(t, false))
	mgr.SetCanSignIn(func(ctx context.Context) (string, bool) { return "thread", true })
	first := goCall(t, t.Context(), mgr, "write")
	asked := mgr.PendingAuthMCPs()[0]
	require.Equal(t, []string{"thread"}, asked.Sessions)
	mgr.DeclineAuth("srv", asked.ID)
	require.ErrorIs(t, requireEnds(t, first), errSignInDeclined)
	second := goCall(t, t.Context(), mgr, "write")
	mgr.DeclineAuth("srv", asked.ID)
	requireState(t, mgr, StateNeedsAuth)
	mgr.DeclineAuth("srv", mgr.PendingAuthMCPs()[0].ID)
	require.ErrorIs(t, requireEnds(t, second), errSignInDeclined)
}

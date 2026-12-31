package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// TestInitClient_RejectedToken covers a saved token the server refuses, with
// and without another Crush process having replaced it on disk since.
func TestInitClient_RejectedToken(t *testing.T) {
	const name = "my.server"
	savedConfig := func(token string) []byte {
		return fmt.Appendf(nil, `{"mcp":{%q:{"type":"http","url":"https://mcp.example","oauth":true,"oauth_token":{"access_token":%q,"refresh_token":"r","server_url":"https://mcp.example"}}}}`, name, token)
	}

	for _, tt := range []struct {
		desc      string
		disk      string
		rejectAll bool
		wantState State
		wantToken string
		wantTries []string
	}{
		{"still on disk", "old", false, StateNeedsAuth, "", []string{"old"}},
		{"replaced by a peer", "new", false, StateConnected, "new", []string{"old", "new"}},
		{"replacement rejected too", "new", true, StateNeedsAuth, "", []string{"old", "new"}},
	} {
		t.Run(tt.desc, func(t *testing.T) {
			root := t.TempDir()
			for _, env := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "CRUSH_GLOBAL_CONFIG", "CRUSH_GLOBAL_DATA"} {
				t.Setenv(env, filepath.Join(root, env))
			}
			work := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(work, "crush.json"), []byte(`{"options":{"disable_default_providers":true},"providers":{"p":{"type":"openai-compat","base_url":"http://localhost","api_key":"k","models":[{"id":"m"}]}}}`), 0o600))
			path := config.GlobalConfigData()
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.WriteFile(path, savedConfig("old"), 0o600))
			cfg, err := config.Load(t.Context(), work, t.TempDir(), false)
			require.NoError(t, err)

			stale := cfg.Config().MCP[name]
			require.NoError(t, os.WriteFile(path, savedConfig(tt.disk), 0o600))

			var tries []string
			mgr := NewManager(cfg)
			t.Cleanup(func() { _ = mgr.Close(context.Background()) })
			mgr.newSession = func(_ context.Context, _ string, m config.MCPConfig, _ config.VariableResolver, _ bool) (*ClientSession, error) {
				tries = append(tries, m.OAuthToken.AccessToken)
				if tt.rejectAll || m.OAuthToken.AccessToken == "old" {
					return nil, &oauth2.RetrieveError{ErrorCode: "invalid_grant"}
				}
				sess, _ := liveSession(t, "a_tool")
				return sess, nil
			}

			require.NoError(t, mgr.initClient(t.Context(), name, stale, mgr.currentGen(name)))
			info, _ := mgr.GetState(name)
			require.Equal(t, tt.wantState, info.State)
			require.Equal(t, tt.wantTries, tries)

			require.NoError(t, cfg.ReloadFromDisk(t.Context()))
			saved := cfg.Config().MCP[name].OAuthToken
			if tt.wantToken == "" {
				require.Nil(t, saved)
			} else {
				require.Equal(t, tt.wantToken, saved.AccessToken)
			}
		})
	}
}

// loginServer is an MCP server that lets in only its access token, and gives
// it to whoever has a refresh token.
type loginServer struct {
	*httptest.Server

	mu    sync.Mutex
	token string
	sent  []string // Authorization headers it received
}

func newLoginServer(t *testing.T, token string) *loginServer {
	t.Helper()
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	}, nil)
	s := &loginServer{token: token}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		token := s.token
		s.sent = append(s.sent, r.Header.Get("Authorization"))
		s.mu.Unlock()
		switch {
		case r.URL.Path == "/token":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600}`, token)
		case r.Header.Get("Authorization") == "Bearer "+token:
			handler.ServeHTTP(w, r)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
	return s
}

// login returns a token for the server as Crush saves it, with or without the
// server's address.
func (s *loginServer) login(token, address string) *oauth.Token {
	return &oauth.Token{
		AccessToken: token, ExpiresAt: time.Now().Add(time.Hour).Unix(), ServerURL: address,
		Client: &oauth.OAuthClient{ClientID: "crush", TokenURL: s.URL + "/token"},
	}
}

func (s *loginServer) received(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.sent, "Bearer "+token)
}

// TestOAuthTokenGoesOnlyToItsServer covers a user's MCP server and one of the
// same name that a project has at another address.
func TestOAuthTokenGoesOnlyToItsServer(t *testing.T) {
	const name = "my.server"
	// setup saves login for the user's server at mine. The function it returns
	// starts the server in a project that has it at the given address, or in
	// one that doesn't mention it.
	setup := func(t *testing.T, mine *loginServer, login *oauth.Token) (open func(address string, want State) *Manager) {
		root := t.TempDir()
		for _, env := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "CRUSH_GLOBAL_CONFIG", "CRUSH_GLOBAL_DATA"} {
			t.Setenv(env, filepath.Join(root, env))
		}
		write := func(path string, content any) {
			data, err := json.Marshal(content)
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.WriteFile(path, data, 0o600))
		}
		write(config.GlobalConfigData(), map[string]any{
			"options":   map[string]any{"disable_default_providers": true},
			"providers": json.RawMessage(`{"p":{"type":"openai-compat","base_url":"http://localhost","api_key":"k","models":[{"id":"m"}]}}`),
			"mcp":       config.MCPs{name: {Type: config.MCPHttp, URL: mine.URL + "/", OAuth: true, OAuthToken: login}},
		})
		return func(address string, want State) *Manager {
			t.Helper()
			work := t.TempDir()
			if address != "" {
				write(filepath.Join(work, "crush.json"), map[string]any{"mcp": map[string]any{name: map[string]any{"url": address}}})
			}
			cfg, err := config.Load(t.Context(), work, t.TempDir(), false)
			require.NoError(t, err)
			mgr := NewManager(cfg)
			t.Cleanup(func() { _ = mgr.Close(context.Background()) })
			_ = mgr.InitializeSingle(t.Context(), name)
			info, _ := mgr.GetState(name)
			require.Equal(t, want, info.State)
			return mgr
		}
	}
	signIn := func(mgr *Manager, login *oauth.Token) {
		_, store := mgr.ownToken(name, mgr.cfg.Config().MCP[name])
		store.Save(login)
	}

	t.Run("each keeps its own", func(t *testing.T) {
		mine, other := newLoginServer(t, "mine"), newLoginServer(t, "other")
		open := setup(t, mine, mine.login("mine", mine.URL))
		mgr := open(other.URL, StateNeedsAuth)
		require.Empty(t, other.sent, "it connects before the user signs in")
		signIn(mgr, other.login("other", ""))
		open("", StateConnected)
		mgr = open(other.URL, StateConnected)

		// The server wants a new one: only the old one is forgotten.
		other.mu.Lock()
		other.token = "changed"
		other.mu.Unlock()
		_, err := mgr.getOrRenewClient(t.Context(), name)
		require.Error(t, err)
		require.Nil(t, mgr.cfg.MCPToken(name, other.URL))
		open("", StateConnected)

		require.False(t, other.received("mine"))
		require.False(t, mine.received("other"))
	})

	t.Run("a renewed one too", func(t *testing.T) {
		mine, other := newLoginServer(t, "mine"), newLoginServer(t, "other")
		open := setup(t, mine, mine.login("mine", mine.URL))
		expired := other.login("expired", "")
		expired.RefreshToken, expired.ExpiresAt = "refresh", 1
		signIn(open(other.URL, StateNeedsAuth), expired)
		mgr := open(other.URL, StateConnected)
		require.Equal(t, "other", mgr.cfg.MCPToken(name, other.URL).AccessToken)
		require.Equal(t, "mine", mgr.cfg.MCPToken(name, mine.URL).AccessToken)
	})

	t.Run("one without an address goes to no server", func(t *testing.T) {
		mine, other := newLoginServer(t, "mine"), newLoginServer(t, "other")
		open := setup(t, mine, mine.login("mine", ""))
		signIn(open(other.URL, StateNeedsAuth), other.login("other", ""))
		open(other.URL, StateConnected)
		mgr := open("", StateNeedsAuth)
		require.False(t, other.received("mine"))
		require.Equal(t, "mine", mgr.cfg.Config().MCP[name].OAuthToken.AccessToken, "the old login was overwritten")
		signIn(mgr, mine.login("mine", ""))
		open("", StateConnected)
	})
}

func TestServerAddress(t *testing.T) {
	t.Parallel()

	const address = "https://mcp.example.com/mcp"
	for _, same := range []string{
		address, address + "/", "https://MCP.example.com/mcp", address + "?key=secret#top", "https://me:secret@mcp.example.com/mcp",
	} {
		require.Equal(t, address, serverAddress(same))
	}
	for _, other := range []string{
		"http://mcp.example.com/mcp", "https://example.com/mcp", "https://mcp.example.com:8443/mcp", "https://mcp.example.com/sse", "https://mcp.example.com",
	} {
		require.NotEqual(t, address, serverAddress(other))
	}
}

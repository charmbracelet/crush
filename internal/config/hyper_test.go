package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/catwalk/v3/pkg/catwalk"
	hyperp "github.com/charmbracelet/crush/internal/agent/hyper"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
)

type mockHyperClient struct {
	provider  catwalk.Provider
	err       error
	callCount int
}

func (m *mockHyperClient) Get(ctx context.Context, etag string) (catwalk.Provider, []byte, error) {
	m.callCount++
	if m.err != nil {
		return catwalk.Provider{}, nil, m.err
	}
	raw, err := json.Marshal(m.provider)
	return m.provider, raw, err
}

func TestHyperSync_GetPanicIfNotInit(t *testing.T) {
	t.Parallel()

	syncer := newHyperSync()
	require.Panics(t, func() {
		_, _ = syncer.Get(t.Context())
	})
}

func TestHyperSync_GetFreshProvider(t *testing.T) {
	t.Parallel()

	syncer := newHyperSync()
	client := &mockHyperClient{
		provider: catwalk.Provider{
			Name: "Hyper",
			ID:   "hyper",
			Models: []catwalk.Model{
				{ID: "model-1", Name: "Model 1"},
			},
		},
	}
	path := t.TempDir() + "/hyper.json"

	syncer.Init(client.Get, path, true)

	provider, err := syncer.Get(t.Context())
	require.NoError(t, err)
	require.Equal(t, "Hyper", provider.Name)
	require.Equal(t, 1, client.callCount)

	// Verify cache was written.
	fileInfo, err := os.Stat(path)
	require.NoError(t, err)
	require.False(t, fileInfo.IsDir())
}

func TestHyperSync_GetNotModifiedUsesCached(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	path := tmpDir + "/hyper.json"

	// Create cache file.
	cachedProvider := catwalk.Provider{
		Name:   "Cached Hyper",
		ID:     "hyper",
		Models: []catwalk.Model{{ID: "cached-model"}},
	}
	data, err := json.Marshal(cachedProvider)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o644))

	syncer := newHyperSync()
	client := &mockHyperClient{
		err: catwalk.ErrNotModified,
	}

	syncer.Init(client.Get, path, true)

	provider, err := syncer.Get(t.Context())
	require.NoError(t, err)
	require.Equal(t, "Cached Hyper", provider.Name)
	require.Equal(t, 0, client.callCount, "a cached provider is served without a request")

	changed, err := syncer.Revalidate(t.Context())
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, 1, client.callCount)
	provider, _ = syncer.Get(t.Context())
	require.Equal(t, "Cached Hyper", provider.Name)
}

func TestHyperSync_GetClientError(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	path := tmpDir + "/hyper.json"

	syncer := newHyperSync()
	client := &mockHyperClient{
		err: errors.New("network error"),
	}

	syncer.Init(client.Get, path, true)

	provider, err := syncer.Get(t.Context())
	require.NoError(t, err) // Should fall back to embedded.
	require.Equal(t, "Charm Hyper", provider.Name)
	require.Equal(t, catwalk.InferenceProvider("hyper"), provider.ID)
}

func TestHyperSync_GetEmptyCache(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	path := tmpDir + "/hyper.json"

	syncer := newHyperSync()
	client := &mockHyperClient{
		provider: catwalk.Provider{
			Name: "Fresh Hyper",
			ID:   "hyper",
			Models: []catwalk.Model{
				{ID: "model-1", Name: "Model 1"},
			},
		},
	}

	syncer.Init(client.Get, path, true)

	provider, err := syncer.Get(t.Context())
	require.NoError(t, err)
	require.Equal(t, "Fresh Hyper", provider.Name)
}

func TestHyperSync_GetCalledMultipleTimesUsesOnce(t *testing.T) {
	t.Parallel()

	syncer := newHyperSync()
	client := &mockHyperClient{
		provider: catwalk.Provider{
			Name: "Hyper",
			ID:   "hyper",
			Models: []catwalk.Model{
				{ID: "model-1", Name: "Model 1"},
			},
		},
	}
	path := t.TempDir() + "/hyper.json"

	syncer.Init(client.Get, path, true)

	// Call Get multiple times.
	provider1, err1 := syncer.Get(t.Context())
	require.NoError(t, err1)
	require.Equal(t, "Hyper", provider1.Name)

	provider2, err2 := syncer.Get(t.Context())
	require.NoError(t, err2)
	require.Equal(t, "Hyper", provider2.Name)

	// Client should only be called once due to sync.Once.
	require.Equal(t, 1, client.callCount)
}

func TestHyperSync_GetCacheStoreError(t *testing.T) {
	t.Parallel()

	// Create a file where we want a directory, causing mkdir to fail.
	tmpDir := t.TempDir()
	blockingFile := tmpDir + "/blocking"
	require.NoError(t, os.WriteFile(blockingFile, []byte("block"), 0o644))

	// Try to create cache in a subdirectory under the blocking file.
	path := blockingFile + "/subdir/hyper.json"

	syncer := newHyperSync()
	client := &mockHyperClient{
		provider: catwalk.Provider{
			Name: "Hyper",
			ID:   "hyper",
			Models: []catwalk.Model{
				{ID: "model-1", Name: "Model 1"},
			},
		},
	}

	syncer.Init(client.Get, path, true)

	provider, err := syncer.Get(t.Context())
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to create directory for provider cache")
	require.Equal(t, "Hyper", provider.Name) // Provider is still returned.
}

// Hyper serves an expired token its public catalog instead of a 401, so the
// catalog refresh renews the login before asking.
func TestFreshOAuthTokenRenewsExpiredLogin(t *testing.T) {
	t.Parallel()
	providers := csync.NewMap[string, ProviderConfig]()
	providers.Set("hyper", ProviderConfig{
		ID:         "hyper",
		APIKey:     "stale-at",
		OAuthToken: &oauth.Token{AccessToken: "stale-at", RefreshToken: "rt", ExpiresAt: 1},
	})
	store := &ConfigStore{
		config:         &Config{Providers: providers},
		resolver:       NewShellVariableResolver(env.NewFromMap(nil)),
		globalDataPath: filepath.Join(t.TempDir(), "crush.json"),
		exchangeToken: func(context.Context, string, string) (*oauth.Token, error) {
			return &oauth.Token{AccessToken: "fresh-at", RefreshToken: "rt2", ExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
		},
	}

	require.Equal(t, "fresh-at", store.freshOAuthToken(t.Context(), ScopeGlobal, "hyper").AccessToken)
	require.Equal(t, "fresh-at", store.hyperClient().resolveKey(t.Context()), "the catalog fetch presents the renewed key")
}

func TestRealHyperClient_RetryOn401(t *testing.T) {
	t.Parallel()

	var callCount atomic.Int32
	expectedProvider := catwalk.Provider{
		Name: "Hyper",
		ID:   "hyper",
		Models: []catwalk.Model{
			{ID: "model-1", Name: "Model 1"},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := callCount.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(expectedProvider) //nolint:errcheck
	}))
	defer server.Close()

	refreshCalled := false
	client := realHyperClient{
		baseURL:      server.URL,
		resolveKey:   func(context.Context) string { return "test-key" },
		refreshToken: func(ctx context.Context) error { refreshCalled = true; return nil },
	}

	provider, _, err := client.Get(t.Context(), "")
	require.NoError(t, err)
	require.Equal(t, "Hyper", provider.Name)
	require.True(t, refreshCalled, "token refresher should have been called")
	require.Equal(t, int32(2), callCount.Load(), "should have made two requests")
}

func TestRealHyperClient_NoRetryWithoutRefresher(t *testing.T) {
	t.Parallel()

	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	client := realHyperClient{
		baseURL:    server.URL,
		resolveKey: func(context.Context) string { return "test-key" },
	}

	_, _, err := client.Get(t.Context(), "")
	require.ErrorIs(t, err, errUnauthorized)
	require.Equal(t, int32(1), callCount.Load(), "should not retry without refresher")
}

func TestRealHyperClient_RefreshFailureReturnsOriginalError(t *testing.T) {
	t.Parallel()

	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	client := realHyperClient{
		baseURL:      server.URL,
		resolveKey:   func(context.Context) string { return "test-key" },
		refreshToken: func(ctx context.Context) error { return errors.New("refresh failed") },
	}

	_, _, err := client.Get(t.Context(), "")
	require.ErrorIs(t, err, errUnauthorized)
	require.Equal(t, int32(1), callCount.Load(), "should not retry when refresh fails")
}

func TestRealHyperClient_SuccessWithoutRetry(t *testing.T) {
	t.Parallel()

	expectedProvider := catwalk.Provider{
		Name: "Hyper",
		ID:   "hyper",
		Models: []catwalk.Model{
			{ID: "model-1", Name: "Model 1"},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(expectedProvider) //nolint:errcheck
	}))
	defer server.Close()

	refreshCalled := false
	client := realHyperClient{
		baseURL:      server.URL,
		resolveKey:   func(context.Context) string { return "test-key" },
		refreshToken: func(ctx context.Context) error { refreshCalled = true; return nil },
	}

	provider, _, err := client.Get(t.Context(), "")
	require.NoError(t, err)
	require.Equal(t, "Hyper", provider.Name)
	require.False(t, refreshCalled, "refresher should not be called on success")
}

// TestLoad_RefreshesHyperLoginDuringColdCatalogFetch covers a start with no
// cached catalog and a rejected Hyper token: saving the refreshed token must
// not reload the config, which would wait on the catalog being fetched.
func TestLoad_RefreshesHyperLoginDuringColdCatalogFetch(t *testing.T) {
	// Not parallel: swaps package-level provider state and the environment.
	workDir, dataDir := isolateLoadEnv(t)
	isolateHyperCredentials(t)
	resetProviderState()
	t.Cleanup(resetProviderState)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token/exchange":
			_ = json.NewEncoder(w).Encode(oauth.Token{AccessToken: "fresh", RefreshToken: "r2", ExpiresIn: 3600})
		case r.URL.Path == "/api/v1/provider/v3" && r.Header.Get("Authorization") == "Bearer fresh":
			_ = json.NewEncoder(w).Encode(catwalk.Provider{ID: "hyper", Name: "Hyper", Models: []catwalk.Model{{ID: "account-model"}}})
		case r.URL.Path == "/api/v1/provider/v3":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("CATWALK_URL", srv.URL)
	// HYPER_URL is read once per process, so replace the reader instead.
	originalBaseURL := hyperp.BaseURL
	hyperp.BaseURL = func() string { return srv.URL }
	t.Cleanup(func() { hyperp.BaseURL = originalBaseURL })

	require.NoError(t, os.MkdirAll(filepath.Dir(GlobalConfigData()), 0o755))
	writeTokenToDisk(t, GlobalConfigData(), &oauth.Token{
		AccessToken: "rejected", RefreshToken: "r1", ExpiresIn: 3600, ExpiresAt: time.Now().Add(-time.Hour).Unix(),
	})

	type result struct {
		store *ConfigStore
		err   error
	}
	done := make(chan result, 1)
	go func() {
		store, err := Load(t.Context(), workDir, dataDir, false)
		done <- result{store, err}
	}()
	select {
	case got := <-done:
		require.NoError(t, got.err)
		pc, ok := got.store.Config().Providers.Get("hyper")
		require.True(t, ok)
		require.Equal(t, "fresh", pc.OAuthToken.AccessToken)
		require.Equal(t, "account-model", pc.Models[0].ID)
		require.NoError(t, got.store.SetConfigField(ScopeGlobal, "options.notifications", "bell"))
		require.Equal(t, "bell", got.store.Config().Options.Notifications, "writes reload again once loaded")
	case <-time.After(20 * time.Second):
		t.Fatal("Load deadlocked refreshing the Hyper token")
	}
}

// A cold start fetches the Hyper catalog with the configured key, except one
// made by a command: startup must not wait for it, or run it a second time.
func TestLoad_HyperKeyForCatalogFetch(t *testing.T) {
	for _, tc := range []struct{ name, key, want string }{
		{"plain", "plain-key", "Bearer plain-key"},
		{"variable", "$PART-key", "Bearer made-key"},
		{"command", "$(echo run >> runs; echo made-key)", ""},
		{"backquotes", "`echo run >> runs; echo made-key`", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Not parallel: swaps package-level state and the environment.
			workDir, dataDir := isolateLoadEnv(t)
			isolateHyperCredentials(t)
			resetProviderState()
			t.Cleanup(resetProviderState)

			auth := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/provider/v3" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				select {
				case auth <- r.Header.Get("Authorization"):
				default:
				}
				_ = json.NewEncoder(w).Encode(catwalk.Provider{ID: "hyper", Name: "Hyper", Models: []catwalk.Model{{ID: "m"}}})
			}))
			t.Cleanup(srv.Close)
			t.Setenv("CATWALK_URL", srv.URL)
			originalBaseURL := hyperp.BaseURL
			hyperp.BaseURL = func() string { return srv.URL }
			t.Cleanup(func() { hyperp.BaseURL = originalBaseURL })

			require.NoError(t, os.WriteFile(filepath.Join(workDir, "crush.json"),
				fmt.Appendf(nil, `{"env": {"PART": "made"}, "providers": {"hyper": {"api_key": %q}}}`, tc.key), 0o644))
			store, err := Load(t.Context(), workDir, dataDir, false)
			require.NoError(t, err)
			_, ok := store.Config().Providers.Get("hyper")
			require.True(t, ok)
			select {
			case got := <-auth:
				require.Equal(t, tc.want, got)
			default:
				t.Fatal("the catalog was not fetched")
			}
			if tc.want == "" {
				runs, err := os.ReadFile(filepath.Join(workDir, "runs"))
				require.NoError(t, err)
				require.Equal(t, 1, strings.Count(string(runs), "run"))
			}
		})
	}
}

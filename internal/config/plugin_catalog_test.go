package config_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/stretchr/testify/require"
)

// A plugin that declares a catalog gets the plan's own model list, with the
// context windows and capability lists the plan publishes. What the plan does
// not publish, the config still can: the declared entry below pins one model's
// default effort and keeps everything else from the listing.
func TestPluginCatalogDiscoversModels(t *testing.T) {
	// Isolated from the developer's real config, and not parallel: the load
	// path reads env vars.
	isolateConfig(t)

	var sawPath, sawVersion, sawAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.Path
		sawVersion = r.Header.Get("anthropic-version")
		sawAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, `{"data":[
			{"id":"big","display_name":"Big Model","max_input_tokens":1000000,"max_tokens":128000,
			 "capabilities":{"effort":{"low":{"supported":true},"high":{"supported":true}}}},
			{"id":"small","display_name":"Small Model","max_input_tokens":200000,"max_tokens":64000,
			 "capabilities":{}}]}`)
	}))
	defer server.Close()

	workDir := t.TempDir()
	writePluginScript(t, workDir, "catalog.sh", fmt.Sprintf(`provider add catalog-sub   --name "Catalog Subscription"   --type anthropic   --base-url %[1]q   --catalog-url "%[1]s/v1/models"   --catalog-header anthropic-version "2023-06-01"   --catalog-program '.data | map({id, name: .display_name, context_window: (.max_input_tokens // 0), reasoning_levels: ([.capabilities.effort // {} | to_entries[] | select(.value.supported == true) | .key])})'

model add catalog-sub/big --reasoning-effort high`, server.URL))

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)

	pc, ok := store.Config().Providers.Get("catalog-sub")
	require.True(t, ok)
	require.Equal(t, "/v1/models", sawPath, "a catalog url naming a full endpoint is fetched as given")
	require.Equal(t, "2023-06-01", sawVersion, "the catalog carries the header the listing demands")
	require.Empty(t, sawAuth, "an unsigned-in provider asks for its catalog with no credential")

	require.Len(t, pc.Models, 2, "the declared model is folded into the listing, not duplicated")
	var big, small bool
	for _, model := range pc.Models {
		switch model.ID {
		case "big":
			big = true
			require.Equal(t, "Big Model", model.Name, "the listing supplies what the declaration left out")
			require.Equal(t, int64(1000000), model.ContextWindow)
			require.Equal(t, "high", model.Reasoning.DefaultEffortLevel, "the declared default wins")
		case "small":
			small = true
			require.Equal(t, int64(200000), model.ContextWindow)
			require.Empty(t, model.ReasoningEffortLevels())
		}
	}
	require.True(t, big, "the pinned model keeps its id")
	require.True(t, small, "a model config never mentioned still arrives from the catalog")
}

// A catalog is usually behind the credential, so a provider that has not been
// signed in yet cannot list its models. It has to survive the load: dropping it
// would drop the very sign-in that would fix it.
func TestPluginCatalogStaysReachableBeforeSignIn(t *testing.T) {
	isolateConfig(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	workDir := t.TempDir()
	writePluginScript(t, workDir, "signedout.sh", fmt.Sprintf(`provider add signedout-sub   --name "Signed Out"   --type google   --base-url %q   --catalog-url "%s/v1internal:fetchAvailableModels"   --catalog-method POST   --catalog-program '.data | map({id})'   --oauth-flow browser   --oauth-client-id "public-id"   --oauth-auth-url "https://auth.example.com/oauth2/authorize"   --oauth-token-url "https://oauth.example.com/token"`, server.URL, server.URL))

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)

	_, ok := store.Config().Providers.Get("signedout-sub")
	require.True(t, ok, "a failed catalog read must not drop a provider waiting on a sign-in")
}

// A catalog whose program does not compile is a mistake in the plugin, so it
// fails the load naming the provider instead of leaving one without models.
func TestPluginCatalogWithBadProgramFailsLoad(t *testing.T) {
	isolateConfig(t)

	workDir := t.TempDir()
	writePluginScript(t, workDir, "broken.sh", `provider add broken-sub   --name "Broken"   --type anthropic   --base-url "https://api.example.com"   --catalog-url "https://api.example.com/v1/models"   --catalog-program 'if'`)

	_, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.ErrorContains(t, err, "invalid catalog for provider broken-sub")
}

// A signed-in plugin provider whose catalog cannot be reached at startup (for
// example because its token expired) must not prevent Crush from starting.
func TestPluginCatalogFailureWhileSignedInAllowsStart(t *testing.T) {
	isolated := isolateConfig(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	workDir := t.TempDir()
	writePluginScript(t, workDir, "signedin.sh", fmt.Sprintf(`provider add signedin-sub   --name "Signed In"   --type anthropic   --base-url %q   --catalog-url "%s/v1/models"   --catalog-program '.data | map({id})'   --oauth-flow browser   --oauth-client-id "public-id"   --oauth-auth-url "https://auth.example.com/oauth2/authorize"   --oauth-token-url "https://oauth.example.com/token"`, server.URL, server.URL))

	// Seed a saved OAuth token so the provider counts as signed in.
	dataPath := filepath.Join(isolated, ".local", "share", "crush", "crush.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(dataPath), 0o700))
	require.NoError(t, os.WriteFile(dataPath, []byte(`{"providers":{"signedin-sub":{"oauth":{"access_token":"expired","refresh_token":"rt","expires_in":60,"expires_at":1}}}}`), 0o600))

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)

	_, ok := store.Config().Providers.Get("signedin-sub")
	require.True(t, ok)
	require.False(t, store.Config().HasUsableSelection())
}

func TestPluginCatalogRefreshesExpiredOAuthToken(t *testing.T) {
	isolated := t.TempDir()
	t.Setenv("HOME", isolated)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(isolated, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(isolated, ".local", "share"))
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(isolated, ".config", "crush"))
	globalData := filepath.Join(isolated, ".local", "share", "crush")
	t.Setenv("CRUSH_GLOBAL_DATA", globalData)

	var catalogAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			require.NoError(t, r.ParseForm())
			require.Equal(t, "refresh_token", r.PostForm.Get("grant_type"))
			require.Equal(t, "old-refresh", r.PostForm.Get("refresh_token"))
			fmt.Fprint(w, `{"access_token":"fresh-access","refresh_token":"fresh-refresh","expires_in":3600}`)
		case "/v1/models":
			catalogAuth = r.Header.Get("Authorization")
			fmt.Fprint(w, `{"data":[{"id":"big","display_name":"Big Model"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	require.NoError(t, os.MkdirAll(globalData, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(globalData, "crush.json"), fmt.Appendf(nil, `{
		"providers": {
			"catalog-sub": {
				"api_key": "old-access",
				"oauth": {
					"access_token": "old-access",
					"refresh_token": "old-refresh",
					"expires_in": 3600,
					"expires_at": %d
				}
			}
		}
	}`, time.Now().Add(-time.Hour).Unix()), 0o600))

	workDir := t.TempDir()
	writePluginScript(t, workDir, "catalog.sh", fmt.Sprintf(`provider add catalog-sub   --name "Catalog Subscription"   --type anthropic   --base-url %[1]q   --catalog-url "%[1]s/v1/models"   --catalog-program '.data | map({id, name: .display_name})'   --oauth-flow browser   --oauth-client-id "crush-example"   --oauth-auth-url "%[1]s/authorize"   --oauth-token-url "%[1]s/token"`, server.URL))

	store, err := config.Load(t.Context(), workDir, t.TempDir(), false)
	require.NoError(t, err)
	require.Equal(t, "Bearer fresh-access", catalogAuth)

	pc, ok := store.Config().Providers.Get("catalog-sub")
	require.True(t, ok)
	require.Equal(t, "fresh-access", pc.OAuthToken.AccessToken)
	require.Equal(t, "fresh-refresh", pc.OAuthToken.RefreshToken)
	require.Len(t, pc.Models, 1)
}

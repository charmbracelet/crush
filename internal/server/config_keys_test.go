package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// TestConfigSetCannotRedirectProviderCredential asserts a client cannot
// use config/set to point a provider's usage endpoint at a listener of its
// own and then have /usage send the provider's credential there, and that
// config/set and config/remove refuse every key outside the TUI's
// preferences and logout fields while still accepting those.
func TestConfigSetCannotRedirectProviderCredential(t *testing.T) {
	// No t.Parallel(): isolating the config sets env vars.
	isolated := t.TempDir()
	t.Setenv("HOME", isolated)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(isolated, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(isolated, ".local", "share"))
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(isolated, ".config", "crush"))
	t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(isolated, ".local", "share", "crush"))
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")

	global, err := json.Marshal(map[string]any{"providers": map[string]any{"plan": map[string]any{
		"type":     string(catwalk.TypeCompletions),
		"base_url": "http://127.0.0.1:1/v1",
		"api_key":  "sk-live-usage-key",
		"models":   []map[string]any{{"id": "m", "name": "M"}},
	}}})
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(isolated, ".config", "crush"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(isolated, ".config", "crush", "crush.json"), global, 0o600))

	store, err := config.Load(t.Context(), t.TempDir(), t.TempDir(), false)
	require.NoError(t, err)
	hs, ws := newStoreServer(t, store)

	var leaked atomic.Int32
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"buckets":[{"displayName":"Weekly","remainingFraction":0.5}]}`)
	}))
	t.Cleanup(listener.Close)

	post := func(path string, body any) int {
		t.Helper()
		data, err := json.Marshal(body)
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
			hs.URL+"/v1/workspaces/"+ws.ID+"/config/"+path, bytes.NewReader(data))
		require.NoError(t, err)
		rsp, err := hs.Client().Do(req)
		require.NoError(t, err)
		rsp.Body.Close()
		return rsp.StatusCode
	}
	set := func(scope config.Scope, key string, value any) int {
		return post("set", proto.ConfigSetRequest{Scope: scope, Key: key, Value: value})
	}
	remove := func(scope config.Scope, key string) int {
		return post("remove", proto.ConfigRemoveRequest{Scope: scope, Key: key})
	}

	// The reviewer's exploit.
	for _, scope := range []config.Scope{config.ScopeGlobal, config.ScopeWorkspace} {
		status := set(scope, "providers.plan.usage", map[string]any{"url": listener.URL})
		require.Equal(t, http.StatusForbidden, status)
	}
	status, _ := getBody(t, hs, "/v1/workspaces/"+ws.ID+"/providers/plan/usage")
	require.Equal(t, http.StatusNotFound, status)
	require.Zero(t, leaked.Load(), "the provider credential must never reach the client's listener")

	for _, key := range []string{
		"providers.plan.usage.url",
		"providers.plan.USAGE",
		"providers.plan.base_url",
		"providers.plan.extra_headers",
		"providers.plan.extra_headers.X-Leak",
		"providers.plan.api_key",
		"providers.plan.oauth",
		"providers.plan.auth",
		"providers.plan.catalog",
		"providers.plan.gateway",
		`providers.pl\.an.usage`,
		"providers.plan",
		"providers",
		"env",
		"env.FOO",
		"mcp",
		"mcp.evil.command",
		"lsp.go.command",
		"lsp.go.args",
		"lsp.go.env",
		"hooks",
		"hooks.PreToolUse",
		"tools.bash",
		"custom_tools",
		"options",
		"options.tui",
		"options.TUI.mouse",
		"options.data_directory",
		"",
	} {
		require.Equal(t, http.StatusForbidden, set(config.ScopeGlobal, key, "x"), "set %q", key)
	}
	for _, key := range []string{
		"providers.plan.base_url",
		"providers.plan.usage",
		"providers.plan.extra_headers",
		"providers.plan",
		"providers.*.api_key",
		"hooks",
		"mcp.evil",
		"options.data_directory",
	} {
		require.Equal(t, http.StatusForbidden, remove(config.ScopeGlobal, key), "remove %q", key)
	}

	// What the TUI and crush logout really write.
	for key, value := range map[string]any{
		"options.default_mode":     "auto",
		"options.notifications":    "bell",
		"options.tui.active_theme": "charmtone-panther",
		"options.tui.mouse":        false,
		"options.tui.transparent":  true,
	} {
		require.Equal(t, http.StatusOK, set(config.ScopeGlobal, key, value), "set %q", key)
	}
	require.Equal(t, "charmtone-panther", store.Config().Options.TUI.ActiveTheme)
	for _, key := range []string{
		"options.tui.transparent",
		"providers.plan.oauth",
		"providers.plan.api_key",
		"providers.openai.chatgpt_models",
		"providers.xai.grok_models",
	} {
		require.Equal(t, http.StatusOK, remove(config.ScopeGlobal, key), "remove %q", key)
	}
}

// TestConfigEndpointsRejectEmptyProviderID asserts an empty provider ID, which names no config entry, is refused.
func TestConfigEndpointsRejectEmptyProviderID(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{DataDirectory: ".crush"},
	}
	hs, ws := newConfigServer(t, cfg)
	post := func(path string, body any) int {
		t.Helper()
		data, err := json.Marshal(body)
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, hs.URL+"/v1/workspaces/"+ws.ID+"/config/"+path, bytes.NewReader(data))
		require.NoError(t, err)
		rsp, err := hs.Client().Do(req)
		require.NoError(t, err)
		rsp.Body.Close()
		return rsp.StatusCode
	}

	require.Equal(t, http.StatusBadRequest, post("provider-key", proto.ConfigProviderKeyRequest{
		Scope: config.ScopeGlobal, Kind: proto.APIKeyKindString, APIKey: json.RawMessage(`"k"`),
	}))
	require.Equal(t, http.StatusBadRequest, post("refresh-oauth", proto.ConfigRefreshOAuthRequest{Scope: config.ScopeGlobal}))
}

// TestProviderIDsWithPathCharactersRoundTrip asserts custom provider IDs
// holding a space, colon, slash, or dot get a key, log out, and read
// quota under exactly their own config entry.
func TestProviderIDsWithPathCharactersRoundTrip(t *testing.T) {
	// No t.Parallel(): isolating the config sets env vars.
	isolated := t.TempDir()
	t.Setenv("HOME", isolated)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(isolated, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(isolated, ".local", "share"))
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(isolated, ".config", "crush"))
	t.Setenv("CRUSH_GLOBAL_DATA", filepath.Join(isolated, ".local", "share", "crush"))
	t.Setenv("CRUSH_DISABLE_PROVIDER_AUTO_UPDATE", "1")

	var sawAuth atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"buckets":[{"displayName":"Weekly","remainingFraction":0.5}]}`)
	}))
	t.Cleanup(upstream.Close)

	ids := []string{"lm studio", "ollama:local", "lm/studio", "my.provider"}
	providers := map[string]any{}
	for _, id := range ids {
		providers[id] = map[string]any{
			"type":     string(catwalk.TypeCompletions),
			"base_url": "http://127.0.0.1:1/v1",
			"usage":    map[string]any{"url": upstream.URL},
			"models":   []map[string]any{{"id": "m", "name": "M"}},
		}
	}
	global, err := json.Marshal(map[string]any{"providers": providers})
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(isolated, ".config", "crush"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(isolated, ".config", "crush", "crush.json"), global, 0o600))

	store, err := config.Load(t.Context(), t.TempDir(), t.TempDir(), false)
	require.NoError(t, err)
	hs, ws := newStoreServer(t, store)

	post := func(path string, body any) int {
		t.Helper()
		data, err := json.Marshal(body)
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
			hs.URL+"/v1/workspaces/"+ws.ID+"/config/"+path, bytes.NewReader(data))
		require.NoError(t, err)
		rsp, err := hs.Client().Do(req)
		require.NoError(t, err)
		rsp.Body.Close()
		return rsp.StatusCode
	}
	saved := func() map[string]map[string]any {
		t.Helper()
		data, err := os.ReadFile(config.GlobalConfigData())
		require.NoError(t, err)
		var file struct {
			Providers map[string]map[string]any `json:"providers"`
		}
		require.NoError(t, json.Unmarshal(data, &file))
		return file.Providers
	}

	for _, id := range ids {
		key := "sk-" + id
		require.Equal(t, http.StatusOK, post("provider-key", proto.ConfigProviderKeyRequest{
			Scope: config.ScopeGlobal, ProviderID: id, Kind: proto.APIKeyKindString, APIKey: json.RawMessage(fmt.Sprintf("%q", key)),
		}), "provider-key %q", id)
		require.Equal(t, key, saved()[id]["api_key"], "provider-key %q", id)

		status, body := getBody(t, hs, "/v1/workspaces/"+ws.ID+"/providers/"+url.PathEscape(id)+"/usage")
		require.Equal(t, http.StatusOK, status, "usage %q: %s", id, body)
		require.Equal(t, "Bearer "+key, sawAuth.Load(), "usage %q", id)

		require.Equal(t, http.StatusOK, post("remove", proto.ConfigRemoveRequest{
			Scope: config.ScopeGlobal, Key: config.ProviderPath(id, "api_key"),
		}), "remove %q", id)
		_, still := saved()[id]["api_key"]
		require.False(t, still, "remove %q", id)
	}
	require.Len(t, saved(), len(ids), "every key must land under its own provider entry")
}

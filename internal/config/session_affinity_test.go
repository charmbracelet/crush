package config

import (
	"context"
	"os"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/env"
	"github.com/stretchr/testify/require"
)

// configureAffinity runs configureProviders over one catwalk provider
// ("opencode-go", whose catalog names x-opencode-session) and the given
// user provider configs, and returns the loaded providers.
func configureAffinity(t *testing.T, user map[string]ProviderConfig) *Config {
	t.Helper()
	known := []catwalk.Provider{{
		ID:                    "opencode-go",
		APIKey:                "$OPENCODE_API_KEY",
		APIEndpoint:           "https://opencode.ai/zen/go/v1",
		Type:                  catwalk.TypeCompletions,
		Models:                []catwalk.Model{{ID: "m"}},
		SessionAffinityHeader: "x-opencode-session",
	}}
	cfg := &Config{Providers: csync.NewMapFrom(user)}
	cfg.setDefaults("/tmp", "")
	testEnv := env.NewFromMap(map[string]string{
		"OPENCODE_API_KEY": "test-key",
		"PATH":             os.Getenv("PATH"),
	})
	err := cfg.configureProviders(context.Background(), testStore(cfg), testEnv, NewShellVariableResolver(testEnv), known)
	require.NoError(t, err)
	return cfg
}

// A known provider takes catwalk's session_affinity_header with no user
// config at all; this is what makes OpenCode pin sessions out of the box.
func TestSessionAffinityHeader_CatwalkDefault(t *testing.T) {
	cfg := configureAffinity(t, map[string]ProviderConfig{})
	pc, ok := cfg.Providers.Get("opencode-go")
	require.True(t, ok)
	require.Equal(t, "x-opencode-session", pc.SessionAffinityHeader)
}

// The user's value for a known provider wins over catwalk's.
func TestSessionAffinityHeader_UserOverridesCatwalk(t *testing.T) {
	cfg := configureAffinity(t, map[string]ProviderConfig{
		"opencode-go": {SessionAffinityHeader: "x-my-session"},
	})
	pc, _ := cfg.Providers.Get("opencode-go")
	require.Equal(t, "x-my-session", pc.SessionAffinityHeader)
}

// A custom provider (a LiteLLM proxy) has no catwalk entry, so it sends
// exactly what the user names, and nothing extra when the user names
// nothing.
func TestSessionAffinityHeader_CustomProvider(t *testing.T) {
	cfg := configureAffinity(t, map[string]ProviderConfig{
		"litellm": {
			APIKey:                "k",
			BaseURL:               "https://litellm.example.com/v1",
			Type:                  catwalk.TypeCompletions,
			Models:                []catwalk.Model{{ID: "m"}},
			SessionAffinityHeader: "  x-litellm-session-id ",
		},
		"plain": {
			APIKey:  "k",
			BaseURL: "https://plain.example.com/v1",
			Type:    catwalk.TypeCompletions,
			Models:  []catwalk.Model{{ID: "m"}},
		},
	})
	pc, _ := cfg.Providers.Get("litellm")
	require.Equal(t, "x-litellm-session-id", pc.SessionAffinityHeader, "surrounding space is trimmed")
	pc, _ = cfg.Providers.Get("plain")
	require.Empty(t, pc.SessionAffinityHeader)
}

// A name that is not a valid HTTP header fails the load with the
// provider named, rather than a request error later.
func TestSessionAffinityHeader_InvalidNameFailsLoad(t *testing.T) {
	cfg := &Config{Providers: csync.NewMapFrom(map[string]ProviderConfig{
		"litellm": {
			APIKey:                "k",
			BaseURL:               "https://litellm.example.com/v1",
			Type:                  catwalk.TypeCompletions,
			Models:                []catwalk.Model{{ID: "m"}},
			SessionAffinityHeader: "x session id",
		},
	})}
	cfg.setDefaults("/tmp", "")
	testEnv := env.NewFromMap(map[string]string{"PATH": os.Getenv("PATH")})
	err := cfg.configureProviders(context.Background(), testStore(cfg), testEnv, NewShellVariableResolver(testEnv), nil)
	require.ErrorContains(t, err, `provider litellm: session_affinity_header "x session id"`)
}

// A bad name in catwalk's list is dropped rather than failing the load,
// even for a provider the user has no key for, so one mistake in the
// remote list cannot stop Crush from starting.
func TestSessionAffinityHeader_InvalidCatwalkNameIgnored(t *testing.T) {
	known := []catwalk.Provider{{
		ID:                    "opencode-go",
		APIKey:                "$OPENCODE_API_KEY",
		APIEndpoint:           "https://opencode.ai/zen/go/v1",
		Type:                  catwalk.TypeCompletions,
		Models:                []catwalk.Model{{ID: "m"}},
		SessionAffinityHeader: "x opencode session",
	}}
	for name, vars := range map[string]map[string]string{
		"no key":   {},
		"with key": {"OPENCODE_API_KEY": "test-key"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := &Config{Providers: csync.NewMapFrom(map[string]ProviderConfig{})}
			cfg.setDefaults("/tmp", "")
			vars["PATH"] = os.Getenv("PATH")
			testEnv := env.NewFromMap(vars)
			err := cfg.configureProviders(context.Background(), testStore(cfg), testEnv, NewShellVariableResolver(testEnv), known)
			require.NoError(t, err)
			if pc, ok := cfg.Providers.Get("opencode-go"); ok {
				require.Empty(t, pc.SessionAffinityHeader)
			}
		})
	}
}

// A bad name the user sets on a known provider still fails the load.
func TestSessionAffinityHeader_InvalidUserNameOnKnownProviderFailsLoad(t *testing.T) {
	cfg := &Config{Providers: csync.NewMapFrom(map[string]ProviderConfig{
		"opencode-go": {SessionAffinityHeader: "x my session"},
	})}
	cfg.setDefaults("/tmp", "")
	testEnv := env.NewFromMap(map[string]string{"PATH": os.Getenv("PATH")})
	known := []catwalk.Provider{{
		ID:          "opencode-go",
		APIKey:      "$OPENCODE_API_KEY",
		APIEndpoint: "https://opencode.ai/zen/go/v1",
		Type:        catwalk.TypeCompletions,
		Models:      []catwalk.Model{{ID: "m"}},
	}}
	err := cfg.configureProviders(context.Background(), testStore(cfg), testEnv, NewShellVariableResolver(testEnv), known)
	require.ErrorContains(t, err, `provider opencode-go: session_affinity_header "x my session"`)
}

package config

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/stretchr/testify/require"

	"github.com/charmbracelet/crush/internal/env"
	"github.com/charmbracelet/crush/internal/oauth"
)

func TestTestConnection(t *testing.T) {
	t.Parallel()

	const goodKey = "good"

	// statusFor maps the request path to its status code for a given key.
	tests := []struct {
		name      string
		id        string
		typ       catwalk.Type
		key       string
		statusFor func(path, key string) int
		wantErr   bool
		check     APIKeyCheck
	}{
		{
			name: "public models endpoint rejects bad key via completions",
			id:   "venice", typ: catwalk.TypeCompletions, key: "bad",
			statusFor: func(path, key string) int {
				if path == "/models" || key == goodKey {
					return http.StatusOK
				}
				return http.StatusUnauthorized
			},
			wantErr: true,
			check:   APIKeyCheck{"rejection only", "rejected", "invalid credential"},
		},
		{
			name: "public models endpoint accepts good key",
			id:   "venice", typ: catwalk.TypeCompletions, key: goodKey,
			statusFor: func(path, key string) int {
				if path == "/models" {
					return http.StatusOK
				}
				return http.StatusBadRequest
			},
			check: APIKeyCheck{"rejection only", "inconclusive", "rejection only"},
		},
		{
			name: "models endpoint rejects bad key",
			id:   "xai", typ: catwalk.TypeCompletions, key: "bad",
			statusFor: func(string, string) int { return http.StatusBadRequest },
			wantErr:   true,
			check:     APIKeyCheck{"remote", "inconclusive", "unknown"},
		},
		{
			name: "messages provider",
			id:   "kimi-coding", typ: catwalk.TypeMessages, key: goodKey,
			statusFor: func(path, _ string) int {
				if path == "/v1/models" {
					return http.StatusOK
				}
				return http.StatusNotFound
			},
			check: APIKeyCheck{"remote", "accepted", ""},
		},
		{
			name: "azure tolerates missing models endpoint",
			id:   "azure", typ: catwalk.TypeCompletions, key: goodKey,
			statusFor: func(string, string) int { return http.StatusNotFound },
			check:     APIKeyCheck{"rejection only", "inconclusive", "rejection only"},
		},
		{
			name: "azure rejects bad key",
			id:   "azure", typ: catwalk.TypeCompletions, key: "bad",
			statusFor: func(string, string) int { return http.StatusUnauthorized },
			wantErr:   true,
			check:     APIKeyCheck{"rejection only", "rejected", "invalid credential"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key := r.Header.Get("x-api-key")
				switch {
				case tt.id == "azure":
					key = r.Header.Get("api-key")
				case key == "":
					key = r.Header.Get("Authorization")[len("Bearer "):]
				}
				require.Equal(t, "crush", r.Header.Get("X-Source"))
				w.WriteHeader(tt.statusFor(r.URL.Path, key))
			}))
			t.Cleanup(srv.Close)

			pc := ProviderConfig{
				ID:           tt.id,
				Type:         tt.typ,
				APIKey:       tt.key,
				BaseURL:      srv.URL + "/",
				ExtraHeaders: map[string]string{"X-Source": "crush"},
			}
			check, err := pc.CheckAPIKey(t.Context(), IdentityResolver())
			require.Equal(t, tt.check, check)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestAPIKeyCheckLocal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		id, key string
		want    APIKeyCheck
	}{
		{"minimax", "key", APIKeyCheck{"unsupported", "skipped", "unsupported"}},
		{"bedrock", "ABSK-test", APIKeyCheck{"format", "inconclusive", "format only"}},
		{"bedrock-europe", "bad", APIKeyCheck{"format", "rejected", "invalid format"}},
	} {
		pc := ProviderConfig{ID: tc.id, APIKey: tc.key}
		got, err := pc.CheckAPIKey(t.Context(), IdentityResolver())
		require.Equal(t, tc.want, got, tc.id)
		require.Equal(t, tc.want.Result == "rejected", errors.Is(err, ErrKeyRejected))
	}
}

func TestKeyProbeInconclusive(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status int
		err    error
		reason string
	}{
		{http.StatusForbidden, nil, "permission denied"},
		{http.StatusTooManyRequests, nil, "rate limit"},
		{http.StatusPaymentRequired, nil, "quota"},
		{http.StatusServiceUnavailable, nil, "service unavailable"},
		{0, context.DeadlineExceeded, "timeout"},
		{0, errors.New("error containing a secret endpoint"), "network"},
	} {
		require.Equal(t, APIKeyCheck{"remote", "inconclusive", tc.reason}, keyProbeResult(tc.status, false, tc.err))
	}
}

func TestAPIKeySource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		key, template, want string
	}{
		{"", "", "none"},
		{"secret", "", "configured"},
		{"secret", "$(fetch-secret)", "configured"},
		{"secret", "$PRIVATE_VARIABLE", "environment"},
		{"${KEY}", "", "environment"},
	} {
		pc := ProviderConfig{APIKey: tc.key, APIKeyTemplate: tc.template}
		require.Equal(t, tc.want, pc.APIKeySource())
	}
}

func TestCheckAPIKeyResolution(t *testing.T) {
	t.Parallel()
	resolver := NewShellVariableResolver(env.NewFromMap(nil))
	for _, tc := range []struct{ key, endpoint, reason string }{
		{"secret", "$MISSING", "invalid endpoint"},
		{"secret", "${MISSING:?private}", "invalid endpoint"},
		{"$MISSING", "https://example.invalid", "missing credential"},
		{oauth.RedactedValue, "https://example.invalid", "missing credential"},
	} {
		// A local format check needs no network even if resolution regresses.
		pc := ProviderConfig{ID: "bedrock", BaseURL: tc.endpoint, APIKey: tc.key}
		check, err := pc.CheckAPIKey(t.Context(), resolver)
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrKeyRejected)
		require.NotContains(t, err.Error(), "private")
		require.Equal(t, APIKeyCheck{"configuration", "inconclusive", tc.reason}, check)
	}
}

func TestKeyValidationRejectsCrossOriginRedirect(t *testing.T) {
	t.Parallel()
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("credential check followed a redirect to another server")
	}))
	t.Cleanup(destination.Close)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	t.Cleanup(origin.Close)
	pc := ProviderConfig{ID: "azure", BaseURL: origin.URL, APIKey: "test"}
	err := pc.TestConnectionContext(t.Context(), IdentityResolver())
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrKeyRejected)
}

package config

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"charm.land/catwalk/v3/pkg/catwalk"
	"github.com/stretchr/testify/require"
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
		},
		{
			name: "models endpoint rejects bad key",
			id:   "xai", typ: catwalk.TypeCompletions, key: "bad",
			statusFor: func(string, string) int { return http.StatusBadRequest },
			wantErr:   true,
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
		},
		{
			name: "azure tolerates missing models endpoint",
			id:   "azure", typ: catwalk.TypeCompletions, key: goodKey,
			statusFor: func(string, string) int { return http.StatusNotFound },
		},
		{
			name: "azure rejects bad key",
			id:   "azure", typ: catwalk.TypeCompletions, key: "bad",
			statusFor: func(string, string) int { return http.StatusUnauthorized },
			wantErr:   true,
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
			err := pc.TestConnection(IdentityResolver())
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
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

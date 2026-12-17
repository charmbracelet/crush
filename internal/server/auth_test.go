package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

const testToken = "s3cret-token-for-tests"

func doAuthRequest(t *testing.T, token, network, method, path, authz string) *httptest.ResponseRecorder {
	t.Helper()
	srv := NewServer(nil, network, "127.0.0.1:4141")
	srv.SetAuthToken(token)
	req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	req.Host = "127.0.0.1:4141"
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestAuthHandler(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, method, path, authz string
		want                      int
	}{
		{"missing token", "GET", "/v1/version", "", http.StatusUnauthorized},
		{"wrong token", "GET", "/v1/version", "Bearer nope", http.StatusUnauthorized},
		{"wrong scheme", "GET", "/v1/version", "Basic " + testToken, http.StatusUnauthorized},
		{"no scheme", "GET", "/v1/version", testToken, http.StatusUnauthorized},
		{"prefix of token", "GET", "/v1/version", "Bearer " + testToken[:10], http.StatusUnauthorized},
		{"token with suffix", "GET", "/v1/version", "Bearer " + testToken + "x", http.StatusUnauthorized},
		{"right token", "GET", "/v1/version", "Bearer " + testToken, http.StatusOK},
		{"scheme is case-insensitive", "GET", "/v1/version", "bearer " + testToken, http.StatusOK},
		{"health needs no token", "GET", "/v1/health", "", http.StatusOK},
		{"POST to health needs a token", "POST", "/v1/health", "", http.StatusUnauthorized},
		{"docs need a token", "GET", "/v1/docs/openapi.json", "", http.StatusUnauthorized},
		{"events need a token", "GET", "/v1/workspaces/x/events", "", http.StatusUnauthorized},
		{"unknown route needs a token", "GET", "/v1/nope", "", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := doAuthRequest(t, testToken, "tcp", tc.method, tc.path, tc.authz)
			require.Equal(t, tc.want, rec.Code)
			if tc.want != http.StatusUnauthorized {
				return
			}
			require.Equal(t, "Bearer", rec.Header().Get("WWW-Authenticate"))
			var e proto.Error
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e))
			require.NotEmpty(t, e.Message)
		})
	}
}

func TestAuthHandler_NoTokenAllowsEverything(t *testing.T) {
	t.Parallel()
	rec := doAuthRequest(t, "", "tcp", "GET", "/v1/version", "")
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestAuthHandler_UnixSocket(t *testing.T) {
	t.Parallel()
	require.Equal(t, http.StatusUnauthorized, doAuthRequest(t, testToken, "unix", "GET", "/v1/version", "").Code)
	require.Equal(t, http.StatusOK, doAuthRequest(t, testToken, "unix", "GET", "/v1/version", "Bearer "+testToken).Code)
}

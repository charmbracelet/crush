package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

const testToken = "a-token-for-tests-only"

// TestAuthHandler guards the TCP API against requests without its token.
func TestAuthHandler(t *testing.T) {
	t.Parallel()

	srv := NewServer(nil, "tcp", "127.0.0.1:4141")
	require.NoError(t, srv.RequireToken(testToken))

	for _, tc := range []struct {
		name, method, path, auth string
		want                     int
	}{
		{"right token", "GET", "/v1/version", "Bearer " + testToken, http.StatusOK},
		{"scheme in lower case", "GET", "/v1/version", "bearer " + testToken, http.StatusOK},
		{"no token", "GET", "/v1/version", "", http.StatusUnauthorized},
		{"empty token", "GET", "/v1/version", "Bearer ", http.StatusUnauthorized},
		{"wrong token", "GET", "/v1/version", "Bearer nope", http.StatusUnauthorized},
		{"part of the token", "GET", "/v1/version", "Bearer " + testToken[:8], http.StatusUnauthorized},
		{"other scheme", "GET", "/v1/version", "Basic " + testToken, http.StatusUnauthorized},
		{"events", "GET", "/v1/workspaces/x/events", "", http.StatusUnauthorized},
		{"control", "POST", "/v1/control", "", http.StatusUnauthorized},
		{"unknown route", "GET", "/v1/nope", "", http.StatusUnauthorized},
		{"health", "GET", "/v1/health", "", http.StatusOK},
		{"docs", "GET", "/v1/docs/", "", http.StatusOK},
		{"spec", "GET", "/v1/docs/openapi.json", "", http.StatusOK},
		{"path through docs", "GET", "/v1/docs/../version", "", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			req.Host = "127.0.0.1:4141"
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			require.Equal(t, tc.want, rec.Code)
		})
	}
}

// TestAuthHandler_Optional covers a server nobody gave a token, which must
// keep serving clients that send none, or one meant for another server.
func TestAuthHandler_Optional(t *testing.T) {
	t.Parallel()
	srv := NewServer(nil, "tcp", "127.0.0.1:4141")
	for _, auth := range []string{"", "Bearer " + testToken} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/version", nil)
		req.Host = "127.0.0.1:4141"
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}
}

// TestRequireToken_RejectsWeakToken also guards an empty token, as an unset
// variable in a start script gives, turning authentication off.
func TestRequireToken_RejectsWeakToken(t *testing.T) {
	t.Parallel()
	for _, token := range []string{"", "short"} {
		require.ErrorContains(t, NewServer(nil, "tcp", "127.0.0.1:0").RequireToken(token), "too short")
	}
}

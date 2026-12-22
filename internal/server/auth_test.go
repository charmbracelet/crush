package server

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const testToken = "a-token-for-tests-only"

// TestAuthHandler guards the TCP API against requests without its token.
func TestAuthHandler(t *testing.T) {
	t.Parallel()

	srv := NewServer(nil, "tcp", "127.0.0.1:4141")
	require.NoError(t, srv.RequireToken(testToken, ""))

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

func TestRequireToken_RejectsShortToken(t *testing.T) {
	t.Parallel()
	require.ErrorContains(t, NewServer(nil, "tcp", "127.0.0.1:0").RequireToken("short", ""), "too short")
}

// TestTokenFile covers the file clients find the token in: it exists, for
// the user only, exactly while the server runs, and a second server that
// cannot get the address leaves the first one's alone.
func TestTokenFile(t *testing.T) {
	t.Parallel()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	file := filepath.Join(t.TempDir(), "token")

	srv := NewServer(nil, "tcp", addr)
	require.NoError(t, srv.RequireToken(testToken, file))
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	t.Cleanup(func() { _ = srv.Close() })
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(file)
		return err == nil && string(data) == testToken
	}, 5*time.Second, 10*time.Millisecond)
	if info, err := os.Stat(file); os.PathSeparator == '/' {
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	second := NewServer(nil, "tcp", addr)
	require.NoError(t, second.RequireToken("a-different-test-token", file))
	require.Error(t, second.ListenAndServe())
	require.NoError(t, second.Close())
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, testToken, string(data))

	require.NoError(t, srv.Shutdown(t.Context()))
	require.ErrorIs(t, <-errc, ErrServerClosed)
	require.NoFileExists(t, file)
}

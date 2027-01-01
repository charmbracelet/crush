//go:build profile

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProfilingMuxServesOnlyPprof(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(profilingMux())
	t.Cleanup(srv.Close)

	for path, want := range map[string]int{
		"/debug/pprof/":   http.StatusOK,
		"/debug/requests": http.StatusNotFound,
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
		require.NoError(t, err)
		resp, err := srv.Client().Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, want, resp.StatusCode, path)
	}
}

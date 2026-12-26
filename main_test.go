//go:build !profile

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// Default builds must not register pprof on http.DefaultServeMux, where any
// server using the default mux would expose it.
func TestDefaultServeMuxHasNoPprof(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/debug/pprof/", nil)
	_, pattern := http.DefaultServeMux.Handler(req)
	require.Empty(t, pattern)
}

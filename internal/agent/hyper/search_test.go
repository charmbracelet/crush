package hyper

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSearch(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v1/search", r.URL.Path)
		require.Equal(t, "Bearer key", r.Header.Get("Authorization"))
		var body struct{ Query string }
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "charm tui", body.Query)
		_, _ = w.Write([]byte(`{"query":"charm tui","results":[{"title":"Bubble Tea","url":"https://github.com/charmbracelet/bubbletea","description":"A TUI framework"}],"total_results":1,"usage":{"hypercredits_used":0.5}}`))
	}))
	t.Cleanup(srv.Close)

	results, err := search(t.Context(), srv.Client(), srv.URL, "key", "charm tui")
	require.NoError(t, err)
	require.Equal(t, []SearchResult{{
		Title:       "Bubble Tea",
		URL:         "https://github.com/charmbracelet/bubbletea",
		Description: "A TUI framework",
	}}, results)
}

func TestSearchUnavailable(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "search is not available on your current plan", http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)

	_, err := search(t.Context(), srv.Client(), srv.URL, "key", "charm")
	require.ErrorContains(t, err, "status 403")
	require.ErrorContains(t, err, "not available on your current plan")
}

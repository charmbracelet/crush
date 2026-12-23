package client

import (
	"net/http"
	"testing"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/stretchr/testify/require"
)

func TestListFiles(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/workspaces/ws1/files" || r.URL.Query().Get("query") != "a&b" || r.URL.Query().Get("limit") != "5" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`["cmd/","cmd/a&b.go"]`))
	}))
	t.Cleanup(srv.Close)
	c := captureClient(t, srv)

	files, err := c.ListFiles(t.Context(), "ws1", "a&b", 5)
	require.NoError(t, err)
	require.Equal(t, []string{"cmd/", "cmd/a&b.go"}, files)

	_, err = c.ListFiles(t.Context(), "gone", "", 5)
	require.ErrorIs(t, err, ErrNotFound)
}

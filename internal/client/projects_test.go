package client

import (
	"net/http"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

func TestListProjects(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[{"path":"/src/app","data_dir":"/src/app/.crush","last_accessed":"2026-12-22T17:22:35Z"}]`))
	}))
	t.Cleanup(srv.Close)
	projects, err := captureClient(t, srv).ListProjects(t.Context())
	require.NoError(t, err)
	require.Equal(t, []proto.Project{{
		Path: "/src/app", DataDir: "/src/app/.crush", LastAccessed: time.Date(2026, 12, 22, 17, 22, 35, 0, time.UTC),
	}}, projects)

	older := clienttest.NewServer(http.NotFoundHandler())
	t.Cleanup(older.Close)
	_, err = captureClient(t, older).ListProjects(t.Context())
	require.ErrorIs(t, err, ErrUnsupported)
}

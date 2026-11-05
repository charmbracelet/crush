package workspace

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/session"
	"github.com/stretchr/testify/require"
)

func TestSessionActivityUnavailable(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		status    int
		body      string
		wantError bool
	}{
		{name: "old server", status: http.StatusOK, body: `[{"id":"root","is_busy":false}]`},
		{name: "failed read", status: http.StatusServiceUnavailable, body: `{}`, wantError: true},
		{name: "invalid response", status: http.StatusOK, body: `[`, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.status)
				_, err := io.WriteString(w, test.body)
				if err != nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			u, err := url.Parse(srv.URL)
			require.NoError(t, err)
			c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
			require.NoError(t, err)
			ws := NewClientWorkspace(c, proto.Workspace{ID: "workspace"})
			activities, err := ws.ListSessionActivity(t.Context())
			if test.wantError {
				require.Error(t, err)
				require.Nil(t, activities)
				return
			}
			require.NoError(t, err)
			require.Contains(t, activities, "root")
			require.Equal(t, session.ActivityUnknown, activities["root"].State)
		})
	}
}

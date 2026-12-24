package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/crush/internal/client"
	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/usage"
	"github.com/stretchr/testify/require"
)

// TestQuotaKeepsLastFigureWhenServerLacksRoutes asserts a server that
// stops serving the quota routes, as an older one never did, leaves the
// last usage and balance in place without an error.
func TestQuotaKeepsLastFigureWhenServerLacksRoutes(t *testing.T) {
	t.Parallel()

	var missing atomic.Bool
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if missing.Load() {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/v1/workspaces/ws-1/providers/plan/usage":
			require.NoError(t, json.NewEncoder(w).Encode(proto.ProviderUsageResponse{Meters: []usage.Meter{{Label: "Weekly", Left: 0.5}}}))
		case "/v1/workspaces/ws-1/hyper/credits":
			require.NoError(t, json.NewEncoder(w).Encode(proto.HyperCreditsResponse{Credits: new(42), Available: true}))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := client.NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)
	ws := NewClientWorkspace(c, proto.Workspace{ID: "ws-1"})

	meters, err := ws.ProviderUsage(context.Background(), "plan")
	require.NoError(t, err)
	require.Len(t, meters, 1)
	_, ok, err := ws.HyperCredits(context.Background())
	require.NoError(t, err)
	require.True(t, ok)

	missing.Store(true)
	for range 2 {
		meters, err = ws.ProviderUsage(context.Background(), "plan")
		require.NoError(t, err)
		require.Len(t, meters, 1)
		require.Equal(t, "Weekly", meters[0].Label)

		meters, err = ws.ProviderUsage(context.Background(), "other")
		require.NoError(t, err)
		require.Empty(t, meters)

		_, ok, err = ws.HyperCredits(context.Background())
		require.NoError(t, err)
		require.False(t, ok)
		require.Equal(t, 42, *ws.HyperBalance())
	}
}

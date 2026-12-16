package client

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/charmbracelet/crush/internal/usage"
	"github.com/stretchr/testify/require"
)

func TestProviderUsageAsksServer(t *testing.T) {
	t.Parallel()

	reset := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	var path string
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		require.NoError(t, json.NewEncoder(w).Encode(proto.ProviderUsageResponse{
			Meters: []usage.Meter{{Label: "Weekly", Left: 0.5, ResetAt: reset, HasReset: true}},
		}))
	}))
	defer srv.Close()

	meters, err := captureClient(t, srv).ProviderUsage(context.Background(), "ws1", "my plan")
	require.NoError(t, err)
	require.Equal(t, "/v1/workspaces/ws1/providers/my%20plan/usage", path)
	require.Len(t, meters, 1)
	require.Equal(t, "Weekly", meters[0].Label)
	require.True(t, meters[0].HasReset)
	require.True(t, reset.Equal(meters[0].ResetAt))
}

func TestProviderUsageReportsServerError(t *testing.T) {
	t.Parallel()

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		require.NoError(t, json.NewEncoder(w).Encode(proto.Error{Message: "usage endpoint returned 401"}))
	}))
	defer srv.Close()

	_, err := captureClient(t, srv).ProviderUsage(context.Background(), "ws1", "plan")
	require.ErrorContains(t, err, "usage endpoint returned 401")
}

func TestHyperCreditsAsksServer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		rsp       proto.HyperCreditsResponse
		wantNil   bool
		available bool
	}{
		{name: "balance", rsp: proto.HyperCreditsResponse{Credits: new(42), Available: true}, available: true},
		{name: "display off", rsp: proto.HyperCreditsResponse{Available: true}, wantNil: true, available: true},
		{name: "no credential", rsp: proto.HyperCreditsResponse{}, wantNil: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var path string
			srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				require.NoError(t, json.NewEncoder(w).Encode(tc.rsp))
			}))
			defer srv.Close()

			credits, ok, err := captureClient(t, srv).HyperCredits(context.Background(), "ws1")
			require.NoError(t, err)
			require.Equal(t, "/v1/workspaces/ws1/hyper/credits", path)
			require.Equal(t, tc.available, ok)
			if tc.wantNil {
				require.Nil(t, credits)
			} else {
				require.Equal(t, 42, *credits)
			}
		})
	}
}

func TestProviderUsageKeepsSlashInsideTheProviderSegment(t *testing.T) {
	t.Parallel()

	var path string
	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		require.NoError(t, json.NewEncoder(w).Encode(proto.ProviderUsageResponse{}))
	}))
	defer srv.Close()

	_, err := captureClient(t, srv).ProviderUsage(context.Background(), "ws1", "lm/studio")
	require.NoError(t, err)
	require.Equal(t, "/v1/workspaces/ws1/providers/lm%2Fstudio/usage", path)
}

func TestQuotaRoutesMissingOnOlderServerAreUnsupported(t *testing.T) {
	t.Parallel()

	older := clienttest.NewServer(http.NotFoundHandler())
	defer older.Close()
	c := captureClient(t, older)
	_, err := c.ProviderUsage(context.Background(), "ws1", "plan")
	require.ErrorIs(t, err, ErrUnsupported)
	_, _, err = c.HyperCredits(context.Background(), "ws1")
	require.ErrorIs(t, err, ErrUnsupported)

	// A handler's own 404, such as a provider with no usage endpoint, is a real answer.
	current := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		require.NoError(t, json.NewEncoder(w).Encode(proto.Error{Message: "provider declares no usage endpoint"}))
	}))
	defer current.Close()
	_, err = captureClient(t, current).ProviderUsage(context.Background(), "ws1", "plan")
	require.ErrorIs(t, err, ErrNotFound)
	require.NotErrorIs(t, err, ErrUnsupported)
}

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/crush/internal/csync"
	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// TestProviderUsageEndpointUsesServerCredential asserts the server reads a
// provider's quota with its real credential and hands the client only the
// meters.
func TestProviderUsageEndpointUsesServerCredential(t *testing.T) {
	t.Parallel()

	var sawAuth, sawHeader string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawHeader = r.Header.Get("X-Secret")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"buckets":[{"displayName":"Weekly","window":"7d","remainingFraction":0.25}]}`)
	}))
	t.Cleanup(upstream.Close)

	cfg := &config.Config{
		Providers: csync.NewMapFrom(map[string]config.ProviderConfig{
			"plan": {
				ID:           "plan",
				APIKey:       "sk-live-usage-key",
				ExtraHeaders: map[string]string{"X-Secret": "live-usage-header"},
				Usage:        &oauth.UsageSpec{URL: upstream.URL},
			},
		}),
		Options: &config.Options{DataDirectory: ".crush"},
	}
	hs, ws := newConfigServer(t, cfg)

	status, body := getBody(t, hs, "/v1/workspaces/"+ws.ID+"/providers/plan/usage")
	require.Equal(t, http.StatusOK, status, body)
	require.Equal(t, "Bearer sk-live-usage-key", sawAuth)
	require.Equal(t, "live-usage-header", sawHeader)
	require.NotContains(t, body, "sk-live-usage-key")
	require.NotContains(t, body, "live-usage-header")

	var rsp proto.ProviderUsageResponse
	require.NoError(t, json.Unmarshal([]byte(body), &rsp))
	require.Len(t, rsp.Meters, 1)
	require.Equal(t, "Weekly", rsp.Meters[0].Label)
	require.Equal(t, "7d", rsp.Meters[0].Short)
	require.InDelta(t, 0.25, rsp.Meters[0].Left, 1e-9)

	status, _ = getBody(t, hs, "/v1/workspaces/"+ws.ID+"/providers/missing/usage")
	require.Equal(t, http.StatusNotFound, status)
	status, _ = getBody(t, hs, "/v1/workspaces/"+ws.ID+"/providers/pl.an/usage")
	require.Equal(t, http.StatusNotFound, status, "a dotted ID names no other provider")
	status, _ = getBody(t, hs, "/v1/workspaces/nope/providers/plan/usage")
	require.Equal(t, http.StatusNotFound, status)
}

// TestHyperCreditsEndpointWithoutCredential asserts the endpoint reports
// that no balance is available rather than failing when Hyper has no
// credential.
func TestHyperCreditsEndpointWithoutCredential(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{DataDirectory: ".crush"},
	}
	hs, ws := newConfigServer(t, cfg)

	status, body := getBody(t, hs, "/v1/workspaces/"+ws.ID+"/hyper/credits")
	require.Equal(t, http.StatusOK, status, body)
	var rsp proto.HyperCreditsResponse
	require.NoError(t, json.Unmarshal([]byte(body), &rsp))
	require.False(t, rsp.Available)
	require.Nil(t, rsp.Credits)

	status, _ = getBody(t, hs, "/v1/workspaces/nope/hyper/credits")
	require.Equal(t, http.StatusNotFound, status)
}

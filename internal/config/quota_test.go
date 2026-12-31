package config

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
)

// TestProviderUsageReportsRefreshWhenSaveFails asserts a renewed login is reported even when the new token could not be saved and was only updated in memory.
func TestProviderUsageReportsRefreshWhenSaveFails(t *testing.T) {
	isolateHyperCredentials(t)

	var sawAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"buckets":[{"displayName":"Weekly","remainingFraction":0.5}]}`)
	}))
	t.Cleanup(upstream.Close)

	store := newRefreshTestStore(t, filepath.Join(t.TempDir(), "crush.json"), func(context.Context, string, string) (*oauth.Token, error) {
		return freshToken("at1", "rt1"), nil
	})
	store.persistTokenFields = func(Scope, map[string]any) error { return errors.New("disk full") }
	pc, _ := store.config.Providers.Get("hyper")
	pc.Usage = &oauth.UsageSpec{URL: upstream.URL}
	store.config.Providers.Set("hyper", pc)

	meters, refreshed, err := store.ProviderUsage(t.Context(), "hyper")
	require.NoError(t, err)
	require.Len(t, meters, 1)
	require.True(t, refreshed)
	require.Equal(t, "Bearer at1", sawAuth)

	_, refreshed, err = store.ProviderUsage(t.Context(), "hyper")
	require.NoError(t, err)
	require.False(t, refreshed, "a live token needs no renewal")

	_, _, err = store.ProviderUsage(t.Context(), "missing")
	require.ErrorIs(t, err, ErrNoUsageEndpoint)
}

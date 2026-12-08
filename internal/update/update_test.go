package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckForUpdate_Old(t *testing.T) {
	info, err := Check(t.Context(), "v0.10.0", testClient{"v0.11.0"})
	require.NoError(t, err)
	require.NotNil(t, info)
	require.True(t, info.Available())
}

func TestCheckForUpdate_Beta(t *testing.T) {
	t.Run("current is stable", func(t *testing.T) {
		info, err := Check(t.Context(), "v0.10.0", testClient{"v0.11.0-beta.1"})
		require.NoError(t, err)
		require.NotNil(t, info)
		require.False(t, info.Available())
	})

	t.Run("current is also beta", func(t *testing.T) {
		info, err := Check(t.Context(), "v0.11.0-beta.1", testClient{"v0.11.0-beta.2"})
		require.NoError(t, err)
		require.NotNil(t, info)
		require.True(t, info.Available())
	})

	t.Run("current is beta, latest isn't", func(t *testing.T) {
		info, err := Check(t.Context(), "v0.11.0-beta.1", testClient{"v0.11.0"})
		require.NoError(t, err)
		require.NotNil(t, info)
		require.True(t, info.Available())
	})
}

type testClient struct{ tag string }

// Latest implements Client.
func (t testClient) Latest(ctx context.Context) (*Release, error) {
	return &Release{
		TagName: t.tag,
		HTMLURL: "https://example.org",
		Body:    "## Fixed\n\n- Everything",
	}, nil
}

func TestCheckCarriesTheReleaseNotes(t *testing.T) {
	t.Parallel()
	info, err := Check(t.Context(), "v0.10.0", testClient{"v0.11.0"})
	require.NoError(t, err)
	require.Equal(t, "0.11.0", info.Latest)
	require.Equal(t, "https://example.org", info.URL)
	require.Equal(t, "## Fixed\n\n- Everything", info.Notes)
}

func TestIsStable(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{
		"0.12.3":                               true,
		"v0.12.3":                              true,
		"v0.12.3-beta.1":                       false,
		"devel":                                false,
		"unknown":                              false,
		"":                                     false,
		"v0.12.3-dirty":                        false,
		"v0.0.0-0.20251231235959-06c807842604": false,
	} {
		require.Equal(t, want, IsStable(v), v)
	}
}

func TestForVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tags/v0.12.3" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"tag_name":"v0.12.3","html_url":"https://example.org/v0.12.3","body":"## Changes\n- stuff"}`))
	}))
	defer srv.Close()
	old := releasesURL
	releasesURL = srv.URL
	t.Cleanup(func() { releasesURL = old })

	rel, err := ForVersion(t.Context(), "0.12.3")
	require.NoError(t, err)
	require.Equal(t, "v0.12.3", rel.TagName)
	require.Equal(t, "## Changes\n- stuff", rel.Body)

	_, err = ForVersion(t.Context(), "v9.9.9")
	require.Error(t, err)
}

func TestFetchReleaseAuthentication(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer stale":
			w.WriteHeader(http.StatusUnauthorized)
		case "Bearer good", "":
			if r.Header.Get("Authorization") == "" && r.URL.Path == "/limited/latest" {
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{"tag_name":"v1.2.3"}`))
		}
	}))
	defer srv.Close()
	old := releasesURL
	t.Cleanup(func() { releasesURL = old })

	releasesURL = srv.URL
	t.Setenv("GITHUB_TOKEN", "good")
	rel, err := Default.Latest(t.Context())
	require.NoError(t, err)
	require.Equal(t, "v1.2.3", rel.TagName)

	// A token GitHub rejects falls back to an anonymous request.
	t.Setenv("GITHUB_TOKEN", "stale")
	rel, err = Default.Latest(t.Context())
	require.NoError(t, err)
	require.Equal(t, "v1.2.3", rel.TagName)

	releasesURL = srv.URL + "/limited"
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	_, err = Default.Latest(t.Context())
	require.ErrorIs(t, err, ErrRateLimited)
}

package mcpoauth

import (
	"testing"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// A refresh that names no scopes keeps those granted, which may be fewer than
// were asked for.
func TestRefreshKeepsGrantedScopes(t *testing.T) {
	t.Parallel()
	var saved *oauth.Token
	h, err := NewHandler("srv", "https://example.com", nil, nil, funcStore(func(tok *oauth.Token) { saved = tok }), false, 40704)
	require.NoError(t, err)
	cfg := &oauth2.Config{Scopes: []string{"read", "write"}}

	first := (&oauth2.Token{AccessToken: "a"}).WithExtra(map[string]any{"scope": "read"})
	require.Equal(t, []string{"read"}, h.record(cfg, first).Scopes)
	h.persistRefreshed(cfg, first, &oauth2.Token{AccessToken: "b"})
	require.Equal(t, []string{"read"}, saved.Scopes)
}

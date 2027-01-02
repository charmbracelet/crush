package mcpoauth

import (
	"net/http"
	"strings"
	"testing"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/stretchr/testify/require"
)

func TestHandler_ClientMetadata(t *testing.T) {
	configured := &oauth.OAuthClient{ClientID: "configured"}
	for name, tt := range map[string]struct {
		supported  bool
		configured *oauth.OAuthClient
		saved      bool
		port       int
		want       string
	}{
		"supported":                {supported: true, want: clientMetadataURL},
		"not supported":            {want: "registered"},
		"configured client":        {supported: true, configured: configured, want: "configured"},
		"registered before":        {supported: true, saved: true, want: clientMetadataURL},
		"port not in the document": {supported: true, port: 45871, want: "registered"},
	} {
		t.Run(name, func(t *testing.T) {
			server, _ := newFakeAS(t, fakeASOpts{clientID: "registered", accessToken: "a", clientMetadata: tt.supported})
			endpoint := newFakeMCP(t, server)
			var before *oauth.Token
			if tt.saved {
				before = savedLogin(server, server)
			}
			var saved *oauth.Token
			h, err := NewHandler("test", endpoint, before, tt.configured, funcStore(func(tok *oauth.Token) { saved = tok }), true, tt.port)
			require.NoError(t, err)
			t.Cleanup(h.Close)
			opened, err := signIn(t, h, endpoint)
			require.NoError(t, err)
			require.Equal(t, tt.want, opened.Query().Get("client_id"))
			require.Equal(t, tt.want, saved.Client.ClientID)
		})
	}
}

// The client has no secret, so each request names it in the body, and is sent
// once: a second one would find the authorization code used up.
func TestHandler_ClientMetadataTokenRequests(t *testing.T) {
	var grants []string
	server, _ := newFakeAS(t, fakeASOpts{accessToken: "a", refreshedToken: "b", refreshToken: "r", tokenExpiresIn: -1, clientMetadata: true, tokenRequests: func(r *http.Request) {
		require.Empty(t, r.Header.Get("Authorization"))
		require.Equal(t, []string{clientMetadataURL}, r.Form["client_id"])
		grants = append(grants, r.Form.Get("grant_type"))
	}})
	endpoint := newFakeMCP(t, server)
	var saved *oauth.Token
	store := funcStore(func(tok *oauth.Token) { saved = tok })
	h, err := NewHandler("test", endpoint, nil, nil, store, true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	_, err = signIn(t, h, endpoint)
	require.NoError(t, err)
	require.Contains(t, grants, "authorization_code")
	require.Equal(t, 1, count(grants, "authorization_code"))

	// Asking for more scopes passes the client of the login.
	grants = nil
	stepUp, err := NewHandler("test", endpoint, saved, saved.Client, store, true, 0)
	require.NoError(t, err)
	t.Cleanup(stepUp.Close)
	_, err = signIn(t, stepUp, endpoint)
	require.NoError(t, err)
	require.Equal(t, 1, count(grants, "authorization_code"))

	grants = nil
	restarted, err := NewHandler("test", endpoint, saved, nil, store, false, 0)
	require.NoError(t, err)
	t.Cleanup(restarted.Close)
	ts, err := restarted.TokenSource(t.Context())
	require.NoError(t, err)
	_, err = ts.Token()
	require.NoError(t, err)
	require.Equal(t, []string{"refresh_token"}, grants)
}

func count(all []string, one string) (n int) {
	for _, s := range all {
		if s == one {
			n++
		}
	}
	return n
}

// A declined sign-in opens no second tab, also if the saved registration is
// from another server than the one that is asked now.
func TestHandler_DeclinedAfterServerMoved(t *testing.T) {
	oldServer, _ := newFakeAS(t, fakeASOpts{clientID: "old-client"})
	newServer, _ := newFakeAS(t, fakeASOpts{clientMetadata: true})
	endpoint := newFakeMCP(t, newServer)
	h, err := NewHandler("test", endpoint, savedLogin(oldServer, oldServer), nil, funcStore(func(*oauth.Token) {}), true, 0)
	require.NoError(t, err)
	t.Cleanup(h.Close)
	opens := 0
	h.openURL = func(u string) error {
		opens++
		return browserDeclines(u)
	}
	// Without the mark of a sign-in the user started, a failure is not kept.
	require.ErrorContains(t, authorizeRequest(t.Context(), t, h, strings.TrimSuffix(endpoint, "/mcp"), endpoint), "access_denied")
	require.Equal(t, 1, opens)
}

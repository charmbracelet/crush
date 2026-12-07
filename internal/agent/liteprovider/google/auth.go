//go:build liteprovider && !nogoogle

package google

import (
	"context"

	"golang.org/x/oauth2"
	goauth "golang.org/x/oauth2/google"
)

// vertexScope is the OAuth2 scope required by the Vertex AI API. An explicit
// scope is needed for external-account credentials to mint a token.
const vertexScope = "https://www.googleapis.com/auth/cloud-platform"

// tokenSourceFor returns an OAuth2 token source for Vertex AI. When auth is
// skipped, a static dummy token is returned so tests and local proxies can
// exercise the request path without credentials.
func tokenSourceFor(ctx context.Context, skipAuth bool) (oauth2.TokenSource, error) {
	if skipAuth {
		return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "dummy-token"}), nil
	}
	creds, err := goauth.FindDefaultCredentials(ctx, vertexScope)
	if err != nil {
		return nil, err
	}
	return creds.TokenSource, nil
}

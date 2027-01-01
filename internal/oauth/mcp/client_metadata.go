package mcpoauth

import (
	"io"
	"net/http"
	"net/url"
	"strings"
)

// clientMetadataURL identifies Crush to servers that support Client ID
// Metadata Documents. It serves a document from the crush-docs repository, and
// saved logins refer to it, so it can never change.
const clientMetadataURL = "https://crush.charm.land/oauth/client.json"

// publicClientTransport sends the client ID of the metadata document the way a
// client without a secret does. The SDK leaves that to the oauth2 package,
// which tries HTTP Basic first and may use up the authorization code.
type publicClientTransport struct {
	base http.RoundTripper
}

func (rt publicClientTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if user, _, ok := req.BasicAuth(); !ok || user != url.QueryEscape(clientMetadataURL) || req.Body == nil {
		return rt.base.RoundTrip(req)
	}
	body, err := io.ReadAll(req.Body)
	req.Body.Close()
	if err != nil {
		return nil, err
	}
	form := string(body) + "&client_id=" + url.QueryEscape(clientMetadataURL)
	req = req.Clone(req.Context())
	req.Header.Del("Authorization")
	req.Body = io.NopCloser(strings.NewReader(form))
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(form)), nil }
	req.ContentLength = int64(len(form))
	return rt.base.RoundTrip(req)
}

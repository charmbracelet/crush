package mcpoauth

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/segmentio/encoding/json"
)

// authServer is what an authorization server's metadata says about who it is.
type authServer struct {
	Issuer string `json:"issuer"`
	// NamesItself promises an iss in every redirect (RFC 9207).
	NamesItself bool `json:"authorization_response_iss_parameter_supported"`
}

// attempt is one sign-in. Its requests fill in the authorization server that
// the SDK discovers, since the SDK does not tell.
type attempt struct {
	server    authServer
	redeeming bool // Holds Handler.redeeming.
}

// attemptKey holds the *attempt that a request belongs to.
type attemptKey struct{}

// authServerRecorder records authorization server metadata on its way to the
// SDK, which validates it before it goes on with the sign-in.
type authServerRecorder struct {
	base http.RoundTripper
}

func (rt authServerRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := rt.base.RoundTrip(req)
	current, ok := req.Context().Value(attemptKey{}).(*attempt)
	if err != nil || !ok || req.Method != http.MethodGet {
		return resp, err // A registration may go to any address.
	}
	asked := req
	for asked.Response != nil {
		asked = asked.Response.Request // Undo redirects.
	}
	issuer, ok := metadataIssuer(asked)
	if !ok {
		return resp, nil
	}
	// The SDK goes by the address if the server has no metadata.
	current.server = authServer{Issuer: issuer}
	if resp.StatusCode != http.StatusOK {
		return resp, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // The SDK's limit.
	resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("read authorization server metadata: %w", err)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	// The SDK's parser and settings, so that both read the same issuer.
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DontMatchCaseInsensitiveStructFields()
	_ = dec.Decode(&current.server) // The SDK reports what is wrong with it.
	return resp, nil
}

// metadataIssuer returns the issuer whose metadata req asks for.
func metadataIssuer(req *http.Request) (string, bool) {
	for _, name := range []string{"/.well-known/oauth-authorization-server", "/.well-known/openid-configuration"} {
		if before, after, ok := strings.Cut(req.URL.Path, name); ok {
			return req.URL.Scheme + "://" + req.URL.Host + before + after, true
		}
	}
	return "", false
}

// fetchAuthorizationCode sends the user to sign in. Until the attempt is over,
// no other one can trade a code for a token.
func (h *Handler) fetchAuthorizationCode(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
	result, err := h.receiver.fetchAuthorizationCode(ctx, args)
	current, ok := ctx.Value(attemptKey{}).(*attempt)
	if err != nil || !ok {
		return result, err
	}
	select {
	case h.redeeming <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	current.redeeming = true
	h.redeemingWith = current.server.Issuer
	// The one it waited for may have tied the client to another server.
	return result, h.checkPreregisteredClient(current.server)
}

// checkPreregisteredClient refuses to use a client with another authorization
// server than the one it signed in to before.
func (h *Handler) checkPreregisteredClient(server authServer) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	// The SDK compares them like this as well.
	if h.boundTo == "" || strings.TrimSuffix(h.boundTo, "/") == strings.TrimSuffix(server.Issuer, "/") {
		return nil
	}
	return fmt.Errorf("%q now signs in with %q, but the client ID belongs to %q; remove the saved oauth_token of this MCP server to sign in from scratch, and if you set an oauth_client_id, replace it with one for the new server", h.serverURL, server.Issuer, h.boundTo)
}

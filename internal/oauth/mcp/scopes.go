package mcpoauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/charmbracelet/crush/internal/oauth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

var (
	errScopesDoNotHelp = errors.New("the server refuses this even though the login has every scope it asks for")
	errScopesUnknown   = errors.New("the login does not allow this, and the server does not say which scope it needs")
)

// InsufficientScopeError reports that a server refused a request because the
// login lacks scopes. Pass it to [Handler.StepUp] to get a login with them.
type InsufficientScopeError struct {
	Scopes []string

	request   *http.Request
	challenge http.Header
}

func (e *InsufficientScopeError) Error() string {
	return "the login does not allow this; the user has to sign in again to grant: " + strings.Join(e.Scopes, " ")
}

func (e *InsufficientScopeError) Unwrap() error { return ErrInteractiveAuthRequired }

// IsRefusal reports whether err says that the login does not allow a request.
func IsRefusal(err error) bool {
	var refused *InsufficientScopeError
	return errors.As(err, &refused) || errors.Is(err, errScopesUnknown) || errors.Is(err, errScopesDoNotHelp)
}

// Merge returns e with the scopes of an earlier refusal, if any, added.
func (e *InsufficientScopeError) Merge(earlier *InsufficientScopeError) *InsufficientScopeError {
	if earlier == nil {
		return e
	}
	merged := *e
	merged.Scopes = unionScopes(earlier.Scopes, e.Scopes)
	return &merged
}

// StepUp sends the user to sign in for the scopes a server refused a request
// for, on top of those the login has. The saved login stays if that fails.
func (h *Handler) StepUp(ctx context.Context, refused *InsufficientScopeError) (*oauth.Token, error) {
	h.mu.Lock()
	h.wanted = refused.Scopes
	unknown := h.cachedToken != nil && len(h.scopes) == 0
	h.mu.Unlock()
	challenge := refused.challenge
	if unknown {
		// Without a scope in the challenge, the SDK asks for all the server
		// advertises, so the new login allows no less than the one it replaces.
		challenge = withoutScope(challenge)
	}
	if err := h.Authorize(WithInteractive(ctx), refused.request, &http.Response{
		StatusCode: http.StatusForbidden,
		Header:     challenge,
		Body:       http.NoBody,
	}); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.login == nil {
		return nil, errors.New("the sign-in ended without a login")
	}
	return h.login, nil
}

// refusal returns the error for a response that asks for more scopes, or nil
// if it does not.
func (h *Handler) refusal(req *http.Request, resp *http.Response) error {
	if resp.StatusCode != http.StatusForbidden {
		return nil
	}
	challenges, err := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if err != nil {
		return nil
	}
	for _, c := range challenges {
		if c.Scheme != "bearer" || c.Params["error"] != "insufficient_scope" {
			continue
		}
		if c.Params["scope"] == "" {
			return errScopesUnknown
		}
		h.mu.Lock()
		missing := slices.DeleteFunc(strings.Fields(c.Params["scope"]), func(scope string) bool {
			return slices.Contains(h.scopes, scope)
		})
		h.mu.Unlock()
		if len(missing) == 0 {
			return errScopesDoNotHelp
		}
		return &InsufficientScopeError{Scopes: missing, request: req, challenge: resp.Header.Clone()}
	}
	return nil
}

// withoutScope returns a refusal's headers without the scope it names.
func withoutScope(challenge http.Header) http.Header {
	value := `Bearer error="insufficient_scope"`
	challenges, _ := oauthex.ParseWWWAuthenticate(challenge.Values("WWW-Authenticate"))
	for _, c := range challenges {
		if metadata := c.Params["resource_metadata"]; c.Scheme == "bearer" && metadata != "" {
			value += fmt.Sprintf(", resource_metadata=%q", metadata)
		}
	}
	return http.Header{"Www-Authenticate": {value}}
}

// unionScopes returns the scopes in a, then those only in b.
func unionScopes(a, b []string) []string {
	union := slices.Clone(a)
	for _, scope := range b {
		if !slices.Contains(union, scope) {
			union = append(union, scope)
		}
	}
	return union
}

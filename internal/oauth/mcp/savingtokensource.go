package mcpoauth

import (
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// staleAfter is how long a server-side refresh failure (5xx) must persist
// past the access token's expiry before the saved token is treated as
// unrecoverable. Definitive OAuth rejections (invalid_grant,
// invalid_client) are acted on immediately. A 5xx is tolerated while the
// token is plausibly still usable — an outage should not delete a grant —
// but a token that has been expired this long plus a 5xx means the
// registration is dead in practice and only re-authorization can fix it.
// Transport errors (offline, VPN down) never invalidate a token, no
// matter how stale.
const staleAfter = 24 * time.Hour

// grantRejectingErrors are the RFC 6749 error codes that mean the refresh
// can never succeed: the grant or the client registration is gone.
var grantRejectingErrors = map[string]bool{
	"invalid_grant":       true,
	"invalid_client":      true,
	"unauthorized_client": true,
}

// NewSavingTokenSource wraps an oauth2.TokenSource and calls saver whenever
// the access token changes (i.e. on refresh). This ensures refreshed tokens
// are persisted automatically without re-prompting the user.
//
// invalidator, if set, is called when a refresh fails in a way that cannot
// succeed on retry: the server explicitly rejected the grant or client, or
// a server-side failure has outlasted a long-expired access token.
// Transport errors (offline, VPN down) never trigger it. Callers use it to
// drop the saved token so the next connection starts a fresh authorization
// flow instead of failing forever.
//
// Returns nil if wrapped is nil. Returns wrapped directly if saver is nil.
func NewSavingTokenSource(wrapped oauth2.TokenSource, config *oauth2.Config, initialToken *oauth2.Token, saver func(*oauth2.Config, *oauth2.Token), invalidator func(error)) oauth2.TokenSource {
	if wrapped == nil {
		return nil
	}
	if saver == nil {
		return wrapped
	}
	return &savingTokenSource{
		src:         wrapped,
		saver:       saver,
		invalidator: invalidator,
		config:      config,
		lastToken:   initialToken,
	}
}

type savingTokenSource struct {
	mu          sync.Mutex
	src         oauth2.TokenSource
	saver       func(*oauth2.Config, *oauth2.Token)
	invalidator func(error)
	config      *oauth2.Config
	lastToken   *oauth2.Token
	invalidated bool
}

func (s *savingTokenSource) Token() (*oauth2.Token, error) {
	tok, err := s.src.Token()
	if err != nil {
		slog.Debug("Token refresh failed", "error", err)
		s.maybeInvalidate(err)
		return nil, err
	}
	s.mu.Lock()
	changed := s.lastToken == nil || s.lastToken.AccessToken != tok.AccessToken
	if changed {
		s.lastToken = tok
	}
	s.mu.Unlock()
	if changed {
		s.saver(s.config, tok)
	}
	return tok, nil
}

// maybeInvalidate reports an unrecoverable refresh failure to the
// invalidator callback, at most once. See NewSavingTokenSource for the
// rules.
func (s *savingTokenSource) maybeInvalidate(err error) {
	s.mu.Lock()
	invalidator := s.invalidator
	stale := refreshIsUnrecoverable(err, s.lastToken)
	fire := stale && !s.invalidated
	if fire {
		s.invalidated = true
	}
	s.mu.Unlock()
	if invalidator == nil || !fire {
		return
	}
	invalidator(err)
}

// refreshIsUnrecoverable classifies a token refresh error. Only HTTP
// responses from the token endpoint are classified — transport errors
// (offline, VPN down, timeouts) never invalidate the saved token. Two
// cases can never succeed on retry and justify dropping it:
//
//   - The server explicitly rejected the request: a 400/401 token response
//     or one of the RFC 6749 error codes that mean the grant or client
//     registration is gone (invalid_grant, invalid_client,
//     unauthorized_client).
//   - A server-side failure (5xx) that outlasts the access token's
//     staleness. Some gateways answer a dead registration with a plain 500
//     instead of a proper OAuth error, which would otherwise keep the
//     broken token alive forever. Waiting until the token is far past its
//     expiry keeps a transient outage from deleting a usable grant.
func refreshIsUnrecoverable(err error, lastToken *oauth2.Token) bool {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) {
		return false
	}
	switch re.Response.StatusCode {
	case http.StatusBadRequest, http.StatusUnauthorized:
		return true
	}
	if grantRejectingErrors[re.ErrorCode] {
		return true
	}
	if re.Response.StatusCode < http.StatusInternalServerError {
		return false
	}
	return lastToken != nil && !lastToken.Expiry.IsZero() &&
		time.Since(lastToken.Expiry) > staleAfter
}

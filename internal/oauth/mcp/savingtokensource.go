package mcpoauth

import (
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// failureGrace is how long ambiguous refresh failures (a 5xx, or a 400
// without a grant-rejecting error code) must keep happening, without a
// successful refresh in between, before the saved token is treated as
// unrecoverable. Definitive OAuth rejections (invalid_grant,
// invalid_client) are acted on immediately. A brief outage, rate limit or
// misbehaving proxy should not delete a grant, but failures that persist
// this long mean the registration is dead in practice and only
// re-authorization can fix it. Transport errors (offline, VPN down) never
// invalidate a token and do not count towards the grace period.
const failureGrace = 24 * time.Hour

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
// ambiguous server failures have persisted for failureGrace.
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
	// failingSince is when the current run of server-side refresh
	// failures began; zero while refreshes are succeeding.
	failingSince time.Time
}

func (s *savingTokenSource) Token() (*oauth2.Token, error) {
	tok, err := s.src.Token()
	if err != nil {
		slog.Debug("Token refresh failed", "error", err)
		s.maybeInvalidate(err)
		return nil, err
	}
	s.mu.Lock()
	s.failingSince = time.Time{}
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
	var re *oauth2.RetrieveError
	isServerFailure := errors.As(err, &re)
	s.mu.Lock()
	invalidator := s.invalidator
	var failingFor time.Duration
	if isServerFailure {
		if s.failingSince.IsZero() {
			s.failingSince = time.Now()
		}
		failingFor = time.Since(s.failingSince)
	}
	fire := refreshIsUnrecoverable(err, failingFor) && !s.invalidated
	if fire {
		s.invalidated = true
	}
	s.mu.Unlock()
	if invalidator == nil || !fire {
		return
	}
	invalidator(err)
}

// refreshIsUnrecoverable classifies a token refresh error given how long
// server-side refresh failures have been happening in a row. Only HTTP
// responses from the token endpoint are classified — transport errors
// (offline, VPN down, timeouts) never invalidate the saved token. Two
// cases can never succeed on retry and justify dropping it:
//
//   - The server explicitly rejected the request: a 401 token response or
//     one of the RFC 6749 error codes that mean the grant or client
//     registration is gone (invalid_grant, invalid_client,
//     unauthorized_client).
//   - An ambiguous failure (5xx, or a 400 without one of those codes) that
//     has kept happening for failureGrace. Some gateways answer a dead
//     registration with a plain 500 or 400 instead of a proper OAuth
//     error, which would otherwise keep the broken token alive forever,
//     while a rate limit or brief outage clears up well within the grace.
func refreshIsUnrecoverable(err error, failingFor time.Duration) bool {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) {
		return false
	}
	if grantRejectingErrors[re.ErrorCode] || re.Response.StatusCode == http.StatusUnauthorized {
		return true
	}
	if re.Response.StatusCode != http.StatusBadRequest && re.Response.StatusCode < http.StatusInternalServerError {
		return false
	}
	return failingFor > failureGrace
}

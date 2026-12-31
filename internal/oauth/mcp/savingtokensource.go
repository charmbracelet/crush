package mcpoauth

import (
	"errors"
	"log/slog"
	"net/http"
	"sync"

	"golang.org/x/oauth2"
)

// savingTokenSource saves every new access token and invalidates the saved
// one, at most once, when the server rejects the refresh for good.
type savingTokenSource struct {
	src        oauth2.TokenSource
	config     *oauth2.Config
	save       func(cfg *oauth2.Config, old, refreshed *oauth2.Token)
	invalidate func(*oauth2.Token, error)

	mu          sync.Mutex
	last        *oauth2.Token
	invalidated sync.Once
}

func newSavingTokenSource(src oauth2.TokenSource, config *oauth2.Config, initial *oauth2.Token, save func(cfg *oauth2.Config, old, refreshed *oauth2.Token), invalidate func(*oauth2.Token, error)) *savingTokenSource {
	return &savingTokenSource{
		src:        src,
		config:     config,
		save:       save,
		invalidate: invalidate,
		last:       initial,
	}
}

func (s *savingTokenSource) Token() (*oauth2.Token, error) {
	tok, err := s.src.Token()
	if err != nil {
		slog.Debug("Token refresh failed", "error", err)
		if grantRejected(err) {
			s.mu.Lock()
			rejected := s.last
			s.mu.Unlock()
			s.invalidated.Do(func() { s.invalidate(rejected, err) })
		}
		return nil, err
	}
	s.mu.Lock()
	old := s.last
	s.last = tok
	s.mu.Unlock()
	if old.AccessToken != tok.AccessToken {
		s.save(s.config, old, tok)
	}
	return tok, nil
}

// grantRejected reports whether the token endpoint refused the refresh in
// a way no retry can fix (RFC 6749 section 5.2). Outages, 5xx responses and
// transport errors are transient and never count.
func grantRejected(err error) bool {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) {
		return false
	}
	switch re.ErrorCode {
	case "invalid_grant", "invalid_client", "unauthorized_client":
		return true
	}
	return re.Response != nil && re.Response.StatusCode == http.StatusUnauthorized
}

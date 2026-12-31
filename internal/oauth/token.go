package oauth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// minRefreshBuffer is the minimum number of seconds before actual
// expiry at which IsExpired returns true. Prevents very short-lived
// tokens from having a meaningless refresh window.
const minRefreshBuffer = 30

// aheadRefreshMultiplier widens the expiry buffer to open a window in
// which a credential is renewed early, before anything is waiting on it.
// Inside that window the current token is still perfectly good, so the
// renewal runs off the critical path; only once the token crosses the
// IsExpired line does a turn have to stop and wait for one.
//
// Renewing early also keeps sessions from converging on the same moment.
// Providers that rotate refresh tokens retire the old one on every
// exchange, so two sessions that both wait for expiry and then exchange
// race to present the same credential, and the loser's is already dead.
const aheadRefreshMultiplier = 2

// OAuthClient stores the client registration and authorization-server
// endpoints captured on the first successful authorization. Persisting
// them lets a later start rebuild the oauth2 config and refresh a saved
// token without re-running discovery or the browser flow.
type OAuthClient struct {
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	AuthURL      string `json:"auth_url,omitempty"`
	TokenURL     string `json:"token_url,omitempty"`
	AuthStyle    int    `json:"auth_style,omitempty"`
}

// RedactedValue replaces a secret in a copy served to clients; it is non-empty so "is it set" checks still hold.
const RedactedValue = "[redacted]"

// RedactSecret returns RedactedValue for any non-empty v.
func RedactSecret(v string) string {
	if v == "" {
		return ""
	}
	return RedactedValue
}

// Redacted returns a copy of t with its credentials replaced and its expiry kept.
func (t *Token) Redacted() *Token {
	if t == nil {
		return nil
	}
	nt := *t
	nt.AccessToken = RedactSecret(t.AccessToken)
	nt.RefreshToken = RedactSecret(t.RefreshToken)
	nt.IDToken = RedactSecret(t.IDToken)
	if t.Client != nil {
		client := *t.Client
		client.ClientSecret = RedactSecret(t.Client.ClientSecret)
		nt.Client = &client
	}
	return &nt
}

// Token represents an OAuth2 token.
type Token struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	IDToken      string `json:"id_token,omitempty"`
	// AccountID is the provider account the token belongs to, extracted
	// from the ID token when the provider embeds one. The ChatGPT
	// backend requires it as a header on every request.
	AccountID string       `json:"account_id,omitempty"`
	ExpiresIn int          `json:"expires_in"`
	ExpiresAt int64        `json:"expires_at"`
	NoExpiry  bool         `json:"no_expiry,omitempty"`
	Client    *OAuthClient `json:"client,omitempty"`
}

// SetExpiresAt calculates and sets the ExpiresAt field based on the
// current time and ExpiresIn. If ExpiresIn is zero or negative and
// ExpiresAt is already set (e.g. from the provider response), it is
// left unchanged. If neither is usable, ExpiresAt is set to zero so
// IsExpired treats the token as immediately expired, forcing a refresh
// rather than guessing a lifetime.
func (t *Token) SetExpiresAt() {
	if t.NoExpiry {
		return
	}
	if t.ExpiresIn > 0 {
		t.ExpiresAt = time.Now().Add(time.Duration(t.ExpiresIn) * time.Second).Unix()
		return
	}
	// ExpiresIn is missing or invalid. If ExpiresAt was already
	// populated by the provider (some return exp directly), trust it.
	if t.ExpiresAt > 0 {
		slog.Warn("OAuth token has invalid expires_in but valid expires_at, using expires_at",
			"expires_in", t.ExpiresIn, "expires_at", t.ExpiresAt)
		return
	}
	// Neither field is usable. Mark as expired so the caller is forced
	// to refresh rather than operating with a fabricated lifetime.
	slog.Warn("OAuth token has no valid expiry information, marking as expired",
		"expires_in", t.ExpiresIn, "expires_at", t.ExpiresAt)
	t.ExpiresAt = 0
}

// IsExpired checks if the token is expired or about to expire. It
// uses a buffer of max(expires_in/10, minRefreshBuffer) seconds to
// trigger proactive refresh before the token actually expires.
func (t *Token) IsExpired() bool {
	if t.NoExpiry {
		return false
	}
	return time.Now().Unix() >= (t.ExpiresAt - t.refreshBuffer())
}

// ShouldRefreshAhead reports whether the token is near enough to its
// refresh deadline to be worth renewing now, while it is still usable.
// Callers renew in the background and carry on with the current token,
// so a turn only ever waits on an exchange when this window was missed.
func (t *Token) ShouldRefreshAhead() bool {
	if t.NoExpiry || t.IsExpired() {
		return false
	}
	return time.Now().Unix() >= (t.ExpiresAt - t.refreshBuffer()*aheadRefreshMultiplier)
}

// refreshBuffer is how long before actual expiry a token is treated as
// needing renewal.
func (t *Token) refreshBuffer() int64 {
	return max(int64(t.ExpiresIn)/10, minRefreshBuffer)
}

// JustIssued reports whether the provider minted this token within the
// given window, derived from its stated lifetime.
//
// It answers "has an exchange already happened here a moment ago", which
// is what separates a credential worth renewing from one that several
// independent triggers are all reacting to at once. A provider that
// rotates refresh tokens retires the previous one on every exchange, so
// renewing a credential that is seconds old gains nothing and costs the
// peers still carrying its predecessor.
//
// A token that does not state a lifetime has no issue time to reason
// about, so it is never considered fresh.
func (t *Token) JustIssued(window time.Duration) bool {
	if t == nil || t.ExpiresIn <= 0 || t.ExpiresAt <= 0 {
		return false
	}
	age := time.Since(time.Unix(t.ExpiresAt-int64(t.ExpiresIn), 0))
	return age >= 0 && age < window
}

// Fingerprint identifies a refresh token in logs without disclosing it: the
// first six bytes of its SHA-256, hex encoded. Enough to tell one credential
// from another, and to follow one across processes and restarts, which is
// how a rotation lost between the exchange and the write to disk becomes
// visible. Returns "none" when there is no refresh token to name.
func (t *Token) Fingerprint() string {
	if t == nil || t.RefreshToken == "" {
		return "none"
	}
	return FingerprintSecret(t.RefreshToken)
}

// FingerprintSecret names a secret for logs without disclosing it.
func FingerprintSecret(secret string) string {
	if secret == "" {
		return "none"
	}
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:6])
}

// ExpiresInSeconds reports how long the access token has left, negative once
// it has lapsed. Logged at decision points so a session that refuses to
// refresh can be told apart from one that never looked.
func (t *Token) ExpiresInSeconds() int64 {
	if t == nil {
		return 0
	}
	return t.ExpiresAt - time.Now().Unix()
}

// SetExpiresIn calculates and sets the ExpiresIn field based on the ExpiresAt field.
func (t *Token) SetExpiresIn() {
	t.ExpiresIn = int(time.Until(time.Unix(t.ExpiresAt, 0)).Seconds())
}

// AuthorizationError preserves the provider's grant outcome separately
// from its display text, which can contain sensitive information.
type AuthorizationError struct {
	Code    string
	Message string
}

func (e *AuthorizationError) Error() string { return e.Message }

// CallbackError represents an error returned to the browser redirect URI.
func CallbackError(code, description string) error {
	return &AuthorizationError{Code: code, Message: fmt.Sprintf("authorization failed: %s: %s", code, description)}
}

var (
	ErrDeviceCodeExpired = &AuthorizationError{Code: "expired_token", Message: "device code expired, please try again"}
	ErrAccessDenied      = &AuthorizationError{Code: "access_denied", Message: "authorization was denied"}
)

// TokenExchangeError represents a failed OAuth token exchange. It carries
// the HTTP status code and keeps the response body so callers can tell
// recoverable failures (a temporary server error) from terminal ones (a
// revoked refresh token).
//
// The body stays unexported and out of Error(): token endpoints are free to
// echo request parameters or other secrets back, and an error string ends up
// in logs and on screen. Only an allowlisted OAuth error code is ever shown.
type TokenExchangeError struct {
	StatusCode int
	body       string
}

// NewTokenExchangeError builds the error for a token endpoint that answered
// with a non-success status.
func NewTokenExchangeError(statusCode int, body string) *TokenExchangeError {
	return &TokenExchangeError{StatusCode: statusCode, body: body}
}

func (e *TokenExchangeError) Error() string {
	if code := e.ErrorCode(); code != "" {
		return fmt.Sprintf("token exchange failed: status %d (%s)", e.StatusCode, code)
	}
	return fmt.Sprintf("token exchange failed: status %d", e.StatusCode)
}

// Body returns the raw response body for classification. It may contain
// secrets, so it must never be logged or shown.
func (e *TokenExchangeError) Body() string {
	return e.body
}

// knownOAuthErrorCodes are the standard OAuth error codes (RFC 6749 section
// 5.2 and RFC 8628 section 3.5). They name a condition without carrying any
// part of a credential, so they are the only part of a body safe to log.
var knownOAuthErrorCodes = map[string]bool{
	"invalid_request":         true,
	"invalid_client":          true,
	"invalid_grant":           true,
	"unauthorized_client":     true,
	"unsupported_grant_type":  true,
	"invalid_scope":           true,
	"access_denied":           true,
	"server_error":            true,
	"temporarily_unavailable": true,
	"authorization_pending":   true,
	"slow_down":               true,
	"expired_token":           true,
}

// ErrorCode returns the OAuth error code from the response body when it is
// one of the standard codes, and the empty string otherwise.
func (e *TokenExchangeError) ErrorCode() string {
	var body struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(e.body), &body) != nil || !knownOAuthErrorCodes[body.Error] {
		return ""
	}
	return body.Error
}

// IsRefreshTokenRevoked reports whether the provider rejected the credential
// itself, so only a new sign-in can help: a 401, or the OAuth invalid_grant
// error (RFC 6749 section 5.2).
func (e *TokenExchangeError) IsRefreshTokenRevoked() bool {
	return e.StatusCode == http.StatusUnauthorized || e.ErrorCode() == "invalid_grant"
}

package oauth

import (
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"strings"
)

// EmailFromIDToken reads the account address out of an ID token's payload.
// The signature is not verified: the token arrives over TLS straight from the
// provider, and the value only labels which account is signed in, so it
// authorizes nothing and verification would add nothing.
//
// An empty result means the token carries no email claim, which is normal for
// providers that are not OpenID Connect.
func EmailFromIDToken(idToken string) string {
	payload, ok := decodeJWTPayload(idToken)
	if !ok {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	return claims.Email
}

// ExpiryFromJWT reads the numeric exp claim (Unix seconds) from a JWT payload.
// Returns 0 when the token is not a JWT or carries no positive exp claim.
func ExpiryFromJWT(token string) int64 {
	payload, ok := decodeJWTPayload(token)
	if !ok {
		return 0
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp <= 0 {
		return 0
	}
	return claims.Exp
}

func decodeJWTPayload(token string) ([]byte, bool) {
	if token == "" {
		return nil, false
	}
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			slog.Debug("Could not decode JWT payload")
			return nil, false
		}
	}
	return payload, true
}

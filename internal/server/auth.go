package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
)

// TokenEnv names the environment variable holding the bearer token that
// the server requires and clients send.
const TokenEnv = "CRUSH_SERVER_AUTH_TOKEN"

// SetAuthToken requires every request, except GET /v1/health, to carry the
// token as "Authorization: Bearer <token>". An empty token turns the
// requirement off. Call it before the server starts serving.
func (s *Server) SetAuthToken(token string) {
	if token == "" {
		s.authDigest = nil
		return
	}
	d := sha256.Sum256([]byte(token))
	s.authDigest = d[:]
}

// authHandler rejects requests that lack the configured bearer token. Health
// checks are exempt because clients poll them before they can authenticate.
func (s *Server) authHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.authDigest == nil || (r.Method == http.MethodGet && r.URL.Path == "/v1/health") {
			next.ServeHTTP(w, r)
			return
		}
		if !s.validBearer(r.Header.Get("Authorization")) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			jsonError(w, http.StatusUnauthorized, "missing or invalid bearer token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// validBearer reports whether header is "Bearer <token>" with the right
// token. Digests are compared so the length of the token isn't leaked.
func (s *Server) validBearer(header string) bool {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	got := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(got[:], s.authDigest) == 1
}

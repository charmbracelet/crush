package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/charmbracelet/crush/internal/fsext"
)

// TokenEnv names the environment variable that sets the token a server
// requires and its clients send.
const TokenEnv = "CRUSH_SERVER_AUTH_TOKEN"

// minTokenLen rejects tokens short enough to guess over the network.
const minTokenLen = 16

// publicRoutes are the mux patterns served without a token: the readiness
// probe, and the API reference, which is the same for every server.
var publicRoutes = map[string]bool{
	"GET /v1/health":            true,
	"GET /v1/docs/":             true,
	"GET /v1/docs/openapi.json": true,
}

// NeedsToken reports whether a server at u has to authenticate its clients
// with a token. Unix sockets and named pipes only let the user who runs the
// server connect, so they do not.
func NeedsToken(u *url.URL) bool {
	return u.Scheme != "unix" && u.Scheme != "npipe"
}

// RequireToken makes the server reject requests that do not carry token,
// except to publicRoutes. [Server.ListenAndServe] writes the token to file,
// where clients of the same user find it, and [Server.Shutdown] removes it.
// Call it before the server starts serving.
func (s *Server) RequireToken(token, file string) error {
	if len(token) < minTokenLen {
		return fmt.Errorf("server token is too short: use at least %d characters", minTokenLen)
	}
	s.token, s.tokenFile = token, file
	return nil
}

// publishToken writes the token to the token file. It must run only once the
// server holds its address, or it would replace a running server's token.
func (s *Server) publishToken() error {
	if s.tokenFile == "" {
		return nil
	}
	if err := fsext.AtomicWriteFile(s.tokenFile, []byte(s.token), 0o600); err != nil {
		return fmt.Errorf("failed to write server token: %w", err)
	}
	return nil
}

// unpublishToken removes the token file if it still holds this server's
// token. It must run while the server still holds its address.
func (s *Server) unpublishToken() {
	if s.tokenFile == "" {
		return
	}
	if data, err := os.ReadFile(s.tokenFile); err == nil && string(data) == s.token {
		_ = os.Remove(s.tokenFile)
	}
}

// authHandler rejects requests without the server's token, if it has one.
// The exemption goes by the route mux picks rather than by path, so no
// spelling of a path can pass for a public one.
func (s *Server) authHandler(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.token != "" && !s.hasToken(r) {
			if _, pattern := mux.Handler(r); !publicRoutes[pattern] {
				s.logError(r, "Rejected request without a valid token")
				w.Header().Set("WWW-Authenticate", "Bearer")
				jsonError(w, http.StatusUnauthorized, "missing or wrong token: set "+TokenEnv+" to the server's token")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// hasToken reports whether r carries the server's token. It compares hashes
// so that timing reveals neither the token nor its length.
func (s *Server) hasToken(r *http.Request) bool {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(s.token))
	return strings.EqualFold(scheme, "Bearer") && subtle.ConstantTimeCompare(got[:], want[:]) == 1
}

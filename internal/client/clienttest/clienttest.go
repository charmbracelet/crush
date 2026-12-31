// Package clienttest serves test handlers over the protocols a Crush server speaks, so a client can reach them.
package clienttest

import (
	"net/http"
	"net/http/httptest"
)

// NewServer starts an [httptest.Server] for h that, like a Crush server, accepts prior-knowledge h2c.
func NewServer(h http.Handler) *httptest.Server {
	s := NewUnstartedServer(h)
	s.Start()
	return s
}

// NewUnstartedServer is [NewServer] without starting the server.
func NewUnstartedServer(h http.Handler) *httptest.Server {
	s := httptest.NewUnstartedServer(h)
	s.Config.Protocols = Protocols()
	return s
}

// Protocols returns the protocols a Crush server accepts: HTTP/1 and prior-knowledge h2c.
func Protocols() *http.Protocols {
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	return p
}

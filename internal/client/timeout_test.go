package client

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/client/clienttest"
	"github.com/charmbracelet/crush/internal/proto"
	"github.com/stretchr/testify/require"
)

// shortPings makes the client give up on an unanswered connection within 100ms.
func shortPings(t *testing.T) {
	orig := http2Config
	http2Config = &http.HTTP2Config{SendPingTimeout: 50 * time.Millisecond, PingTimeout: 50 * time.Millisecond}
	t.Cleanup(func() { http2Config = orig })
}

// TestClient_GivesUpOnUnresponsiveServer guards TUI actions blocking forever
// on a stopped (SIGSTOP) or wedged server, whose connections the kernel
// still accepts.
func TestClient_GivesUpOnUnresponsiveServer(t *testing.T) {
	// Not parallel: it swaps a package var.
	shortPings(t)

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	c, err := NewClient(t.TempDir(), "tcp", ln.Addr().String())
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- c.Health(t.Context()) }()
	select {
	case err := <-done:
		require.ErrorContains(t, err, "connection lost")
	case <-time.After(5 * time.Second):
		t.Fatal("the request did not give up on a server that never answers")
	}
}

// TestClient_SlowEndpointsOutlivePings makes sure an endpoint that does its
// work before answering, such as a `!` shell command, is not cut short: a
// live server answers pings while it works.
func TestClient_SlowEndpointsOutlivePings(t *testing.T) {
	// Not parallel: it swaps a package var.
	shortPings(t)

	srv := clienttest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(500 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(proto.ShellCommandResponse{Output: "done"})
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	c, err := NewClient(t.TempDir(), "tcp", u.Host)
	require.NoError(t, err)

	rsp, err := c.RunShellCommand(t.Context(), "ws", "sess", "", "sleep 1", 80, false)
	require.NoError(t, err)
	require.Equal(t, "done", rsp.Output)
}

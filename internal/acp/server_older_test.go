package acp

import (
	"net/http"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"
)

// An editor that asks for more than the running server can do is told to
// restart it.
func TestOverAnOlderServer(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	script(t, cwd, func(request) reply { return say("Hi") })
	srv := newCrushServer(t)
	up := *srv.handler.Load()
	older := http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/host") {
			http.NotFound(w, r)
			return
		}
		up.ServeHTTP(w, r)
	}))
	srv.handler.Store(&older)
	h := connectServer(t, cwd, srv)
	h.init(acp.ClientCapabilities{Fs: acp.FileSystemCapabilities{ReadTextFile: true}})

	_, err := h.conn.NewSession(h.ctx(), acp.NewSessionRequest{Cwd: cwd, McpServers: []acp.McpServer{}})
	require.ErrorContains(t, err, "does not support this")
}
